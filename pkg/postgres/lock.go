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

package postgres

import (
	"context"
	"fmt"
)

// SchemaLockKey is the advisory lock that serializes schema creation
// between the processes sharing a database (Officer and Court start at the
// same time, and concurrent CREATE TABLE IF NOT EXISTS can fail).
const SchemaLockKey int64 = 0x636f757274 // "court"

// WithLock runs fn while holding the PostgreSQL advisory lock key, so only
// one process at a time runs it. The lock is taken on a dedicated connection
// and released when fn returns, or when that connection closes.
func (db *DB) WithLock(ctx context.Context, key int64, fn func(ctx context.Context) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("postgres: get connection for lock: %w", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return fmt.Errorf("postgres: acquire advisory lock: %w", err)
	}
	defer func() {
		// Released even if ctx is cancelled
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", key)
	}()

	return fn(ctx)
}
