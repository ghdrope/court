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
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// HandlerFunc defines the function signature for processing stream messages.
//
// The handler receives the raw payload extracted from the Redis Stream.
// If an error is returned, the message is not acknowledged and is delivered
// again after Config.RetryAfter, up to Config.MaxDeliveries times.
type HandlerFunc func(ctx context.Context, data []byte) error

// errorBackoff avoids a tight loop while Redis is unreachable.
const errorBackoff = 500 * time.Millisecond

// Consume starts a blocking loop that continuously reads messages
// from the Redis Stream consumer group and dispatches them to the handler.
//
// Each iteration first retries the messages that stayed unacknowledged for
// longer than Config.RetryAfter (their handler failed, or their consumer
// died), then reads new messages. Messages are acknowledged only after
// successful processing, so a crash never loses one.
//
// This function blocks until the provided context is cancelled.
func (c *StreamClient) Consume(ctx context.Context, handler HandlerFunc) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := c.retryPending(ctx, handler)
		if err == nil {
			err = c.consumeBatch(ctx, handler)
		}

		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			c.log.Warn("redis stream read failed", zap.Error(err))

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(errorBackoff):
			}
		}
	}
}

// consumeBatch performs a single XREADGROUP operation and processes messages.
func (c *StreamClient) consumeBatch(ctx context.Context, handler HandlerFunc) error {
	res, err := c.rdb.XReadGroup(ctx, &goredis.XReadGroupArgs{
		Group:    c.cfg.Group,
		Consumer: c.cfg.Consumer,
		Streams:  []string{c.cfg.Stream, ">"},
		Count:    int64(c.cfg.BatchSize),
		Block:    c.cfg.BlockTime,
	}).Result()

	// No new message within BlockTime
	if errors.Is(err, goredis.Nil) {
		return nil
	}
	if err != nil {
		return err
	}

	for _, stream := range res {
		for _, msg := range stream.Messages {
			c.processMessage(ctx, handler, msg)
		}
	}

	return nil
}

// retryPending claims the messages that have been pending for longer than
// RetryAfter, from any consumer of the group, and processes them again.
// Messages already delivered MaxDeliveries times go to the dead-letter stream.
func (c *StreamClient) retryPending(ctx context.Context, handler HandlerFunc) error {
	pending, err := c.rdb.XPendingExt(ctx, &goredis.XPendingExtArgs{
		Stream: c.cfg.Stream,
		Group:  c.cfg.Group,
		Idle:   c.cfg.RetryAfter,
		Start:  "-",
		End:    "+",
		Count:  int64(c.cfg.BatchSize),
	}).Result()
	if err != nil {
		return fmt.Errorf("redis: list pending messages: %w", err)
	}

	var retry []string
	for _, p := range pending {
		if p.RetryCount >= c.cfg.MaxDeliveries {
			c.deadLetter(ctx, p.ID, fmt.Sprintf("failed %d times", p.RetryCount))
			continue
		}
		retry = append(retry, p.ID)
	}

	if len(retry) == 0 {
		return nil
	}

	// XCLAIM only returns the messages that are still idle for RetryAfter,
	// so a message another consumer claimed in the meantime is skipped.
	messages, err := c.rdb.XClaim(ctx, &goredis.XClaimArgs{
		Stream:   c.cfg.Stream,
		Group:    c.cfg.Group,
		Consumer: c.cfg.Consumer,
		MinIdle:  c.cfg.RetryAfter,
		Messages: retry,
	}).Result()
	if err != nil {
		return fmt.Errorf("redis: claim pending messages: %w", err)
	}

	for _, msg := range messages {
		c.log.Info("retrying message", zap.String("id", msg.ID))
		c.processMessage(ctx, handler, msg)
	}

	return nil
}

// processMessage handles a single Redis Stream message.
//
// It extracts the payload, executes the handler, and acknowledges
// the message only if processing succeeds.
func (c *StreamClient) processMessage(
	ctx context.Context,
	handler HandlerFunc,
	msg goredis.XMessage,
) {
	raw, ok := msg.Values["payload"].(string)
	if !ok {
		// Retrying can't fix a message without a payload
		c.deadLetter(ctx, msg.ID, "no payload")
		return
	}

	if err := handler(ctx, []byte(raw)); err != nil {
		c.log.Warn("message handler failed, it will be retried",
			zap.String("id", msg.ID),
			zap.Duration("retry_after", c.cfg.RetryAfter),
			zap.Error(err),
		)
		return
	}

	c.ack(ctx, msg.ID)
}

// deadLetter copies the message to DeadLetterStream, with its original ID,
// stream and the reason, and acknowledges it so it isn't delivered again.
// If the copy fails, the message stays pending and is tried again later.
func (c *StreamClient) deadLetter(ctx context.Context, id, reason string) {
	log := c.log.With(zap.String("id", id), zap.String("reason", reason))

	messages, err := c.rdb.XRangeN(ctx, c.cfg.Stream, id, id, 1).Result()
	if err != nil {
		log.Error("failed to read message for the dead-letter stream", zap.Error(err))
		return
	}

	values := map[string]any{
		"original_id":     id,
		"original_stream": c.cfg.Stream,
		"reason":          reason,
	}
	if len(messages) == 1 {
		for k, v := range messages[0].Values {
			values[k] = v
		}
	}

	if err := c.rdb.XAdd(ctx, &goredis.XAddArgs{
		Stream: c.cfg.DeadLetterStream,
		Values: values,
	}).Err(); err != nil {
		log.Error("failed to move message to the dead-letter stream", zap.Error(err))
		return
	}

	c.ack(ctx, id)
	log.Error("message moved to the dead-letter stream", zap.String("dead_letter_stream", c.cfg.DeadLetterStream))
}

// ack acknowledges a message. A failed ack only means the message is
// delivered again, which the handlers are written to tolerate.
func (c *StreamClient) ack(ctx context.Context, id string) {
	if err := c.rdb.XAck(ctx, c.cfg.Stream, c.cfg.Group, id).Err(); err != nil {
		c.log.Warn("failed to acknowledge message", zap.String("id", id), zap.Error(err))
	}
}
