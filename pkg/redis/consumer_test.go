/*
Copyright 2026 Pedro Cozinheiro.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package redis

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

// newTestClient returns a StreamClient on an in-memory Redis, with the
// consumer group already created.
func newTestClient(t *testing.T) (*StreamClient, *miniredis.Miniredis, *goredis.Client) {
	t.Helper()

	mr := miniredis.RunT(t)
	// A fixed clock, moved forward with advance: miniredis computes how long
	// a message has been pending from it.
	clocks[mr] = time.Now()
	mr.SetTime(clocks[mr])
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cfg := DefaultConfig("events", "group", "consumer-1")
	cfg.BlockTime = 10 * time.Millisecond
	client := NewStreamClient(rdb, cfg)

	if err := client.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("EnsureGroup() error: %v", err)
	}

	return client, mr, rdb
}

// clocks holds the current time of each test Redis (the tests in this
// package don't run in parallel).
var clocks = map[*miniredis.Miniredis]time.Time{}

// advance moves the clock of mr forward by d.
func advance(mr *miniredis.Miniredis, d time.Duration) {
	clocks[mr] = clocks[mr].Add(d)
	mr.SetTime(clocks[mr])
}

// publish adds a message with the given payload to the stream.
func publish(t *testing.T, rdb *goredis.Client, stream string, values map[string]any) {
	t.Helper()
	if err := rdb.XAdd(context.Background(), &goredis.XAddArgs{Stream: stream, Values: values}).Err(); err != nil {
		t.Fatalf("XAdd() error: %v", err)
	}
}

// pendingCount returns how many messages of the group are unacknowledged.
func pendingCount(t *testing.T, client *StreamClient) int64 {
	t.Helper()
	p, err := client.rdb.XPending(context.Background(), client.cfg.Stream, client.cfg.Group).Result()
	if err != nil {
		t.Fatalf("XPending() error: %v", err)
	}
	return p.Count
}

// TestConsumeBatch_AcknowledgesProcessedMessages verifies a successful
// handler acknowledges the message.
func TestConsumeBatch_AcknowledgesProcessedMessages(t *testing.T) {
	client, _, rdb := newTestClient(t)
	publish(t, rdb, "events", map[string]any{"payload": "hello"})

	var got []string
	handler := func(_ context.Context, data []byte) error {
		got = append(got, string(data))
		return nil
	}

	if err := client.consumeBatch(context.Background(), handler); err != nil {
		t.Fatalf("consumeBatch() error: %v", err)
	}

	if len(got) != 1 || got[0] != "hello" {
		t.Errorf("handler received %v; want [hello]", got)
	}
	if n := pendingCount(t, client); n != 0 {
		t.Errorf("pending messages = %d; want 0", n)
	}
}

// TestConsumeBatch_NoMessages verifies an empty stream is not an error.
func TestConsumeBatch_NoMessages(t *testing.T) {
	client, _, _ := newTestClient(t)

	err := client.consumeBatch(context.Background(), func(context.Context, []byte) error {
		t.Fatal("handler called without messages")
		return nil
	})
	if err != nil {
		t.Errorf("consumeBatch() error: %v; want nil", err)
	}
}

// TestRetryPending_RetriesFailedMessages verifies a message whose handler
// failed is delivered again after RetryAfter, and acknowledged once it works.
func TestRetryPending_RetriesFailedMessages(t *testing.T) {
	client, mr, rdb := newTestClient(t)
	publish(t, rdb, "events", map[string]any{"payload": "hello"})

	calls := 0
	handler := func(context.Context, []byte) error {
		calls++
		if calls == 1 {
			return errors.New("github is down")
		}
		return nil
	}
	ctx := context.Background()

	if err := client.consumeBatch(ctx, handler); err != nil {
		t.Fatalf("consumeBatch() error: %v", err)
	}
	if n := pendingCount(t, client); n != 1 {
		t.Fatalf("pending messages after failure = %d; want 1", n)
	}

	// Not idle long enough yet: nothing is retried
	if err := client.retryPending(ctx, handler); err != nil {
		t.Fatalf("retryPending() error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("handler calls before RetryAfter = %d; want 1", calls)
	}

	advance(mr, 2*client.cfg.RetryAfter)

	if err := client.retryPending(ctx, handler); err != nil {
		t.Fatalf("retryPending() error: %v", err)
	}
	if calls != 2 {
		t.Errorf("handler calls = %d; want 2", calls)
	}
	if n := pendingCount(t, client); n != 0 {
		t.Errorf("pending messages after retry = %d; want 0", n)
	}
}

// TestRetryPending_ClaimsMessagesOfOtherConsumers verifies a message left
// pending by a consumer that died (e.g. a restarted pod with a new name) is
// processed by another consumer.
func TestRetryPending_ClaimsMessagesOfOtherConsumers(t *testing.T) {
	client, mr, rdb := newTestClient(t)
	publish(t, rdb, "events", map[string]any{"payload": "hello"})
	ctx := context.Background()

	// Another consumer reads the message and never acknowledges it
	if err := rdb.XReadGroup(ctx, &goredis.XReadGroupArgs{
		Group: "group", Consumer: "dead-consumer", Streams: []string{"events", ">"}, Count: 1,
	}).Err(); err != nil {
		t.Fatalf("XReadGroup() error: %v", err)
	}

	advance(mr, 2*client.cfg.RetryAfter)

	processed := false
	err := client.retryPending(ctx, func(context.Context, []byte) error {
		processed = true
		return nil
	})
	if err != nil {
		t.Fatalf("retryPending() error: %v", err)
	}

	if !processed {
		t.Error("message of the dead consumer was not processed")
	}
	if n := pendingCount(t, client); n != 0 {
		t.Errorf("pending messages = %d; want 0", n)
	}
}

// TestRetryPending_DeadLettersAfterMaxDeliveries verifies a message that
// always fails is moved to the dead-letter stream instead of being retried
// forever.
func TestRetryPending_DeadLettersAfterMaxDeliveries(t *testing.T) {
	client, mr, rdb := newTestClient(t)
	publish(t, rdb, "events", map[string]any{"payload": "poison"})
	ctx := context.Background()

	calls := int64(0)
	failing := func(context.Context, []byte) error {
		calls++
		return errors.New("always fails")
	}

	if err := client.consumeBatch(ctx, failing); err != nil {
		t.Fatalf("consumeBatch() error: %v", err)
	}
	for range client.cfg.MaxDeliveries {
		advance(mr, 2*client.cfg.RetryAfter)
		if err := client.retryPending(ctx, failing); err != nil {
			t.Fatalf("retryPending() error: %v", err)
		}
	}

	if calls != client.cfg.MaxDeliveries {
		t.Errorf("handler calls = %d; want %d", calls, client.cfg.MaxDeliveries)
	}
	if n := pendingCount(t, client); n != 0 {
		t.Errorf("pending messages = %d; want 0", n)
	}

	dead, err := rdb.XRange(ctx, client.cfg.DeadLetterStream, "-", "+").Result()
	if err != nil {
		t.Fatalf("XRange() error: %v", err)
	}
	if len(dead) != 1 {
		t.Fatalf("dead-letter messages = %d; want 1", len(dead))
	}
	if dead[0].Values["payload"] != "poison" || dead[0].Values["original_stream"] != "events" {
		t.Errorf("dead-letter message = %v; want the original payload and stream", dead[0].Values)
	}
}

// TestProcessMessage_NoPayload verifies a message without payload goes
// straight to the dead-letter stream, since retrying can't fix it.
func TestProcessMessage_NoPayload(t *testing.T) {
	client, _, rdb := newTestClient(t)
	publish(t, rdb, "events", map[string]any{"other": "field"})
	ctx := context.Background()

	err := client.consumeBatch(ctx, func(context.Context, []byte) error {
		t.Fatal("handler called for a message without payload")
		return nil
	})
	if err != nil {
		t.Fatalf("consumeBatch() error: %v", err)
	}

	if n := pendingCount(t, client); n != 0 {
		t.Errorf("pending messages = %d; want 0", n)
	}
	if n, _ := rdb.XLen(ctx, client.cfg.DeadLetterStream).Result(); n != 1 {
		t.Errorf("dead-letter messages = %d; want 1", n)
	}
}

// TestConsume_StopsOnCancel verifies Consume returns when the context is
// cancelled.
func TestConsume_StopsOnCancel(t *testing.T) {
	client, _, _ := newTestClient(t)
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() { done <- client.Consume(ctx, func(context.Context, []byte) error { return nil }) }()

	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Consume() error = %v; want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Consume() did not stop after cancel")
	}
}

// TestConsume_ProcessesMessages verifies the loop delivers published messages.
func TestConsume_ProcessesMessages(t *testing.T) {
	client, _, rdb := newTestClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	received := make(chan string, 1)
	go func() {
		_ = client.Consume(ctx, func(_ context.Context, data []byte) error {
			received <- string(data)
			return nil
		})
	}()

	publish(t, rdb, "events", map[string]any{"payload": "hello"})

	select {
	case got := <-received:
		if got != "hello" {
			t.Errorf("received %q; want hello", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("message was not consumed")
	}
}
