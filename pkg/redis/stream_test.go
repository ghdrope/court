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

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

// TestEnsureGroup_Idempotent verifies the group is created, and that
// creating it again (BUSYGROUP) is not an error.
func TestEnsureGroup_Idempotent(t *testing.T) {
	client, _, rdb := newTestClient(t) // already calls EnsureGroup once

	if err := client.EnsureGroup(context.Background()); err != nil {
		t.Fatalf("second EnsureGroup() error: %v", err)
	}

	groups, err := rdb.XInfoGroups(context.Background(), "events").Result()
	if err != nil || len(groups) != 1 || groups[0].Name != "group" {
		t.Errorf("groups = %v (err %v); want one group named group", groups, err)
	}
}

// TestEnsureGroup_Error verifies that unexpected errors are returned.
func TestEnsureGroup_Error(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	mr.Close()

	client := NewStreamClient(rdb, DefaultConfig("events", "group", "consumer-1"))
	if err := client.EnsureGroup(context.Background()); err == nil {
		t.Fatal("expected an error when Redis is unreachable")
	}
}

// TestIsBusyGroupError verifies BUSYGROUP error detection.
func TestIsBusyGroupError(t *testing.T) {
	if !isBusyGroupError(errors.New("BUSYGROUP something")) {
		t.Error("expected BUSYGROUP error to be detected")
	}

	if isBusyGroupError(errors.New("other error")) {
		t.Error("did not expect BUSYGROUP match")
	}

	if isBusyGroupError(nil) {
		t.Error("did not expect nil error to match")
	}
}
