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
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestWithLock verifies fn runs between taking and releasing the lock, and
// that its error is returned.
func TestWithLock(t *testing.T) {
	for _, fnErr := range []error{nil, errors.New("schema failed")} {
		sqlDB, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New() error: %v", err)
		}

		mock.ExpectExec(`SELECT pg_advisory_lock\(\$1\)`).WithArgs(SchemaLockKey).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`CREATE TABLE`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`SELECT pg_advisory_unlock\(\$1\)`).WithArgs(SchemaLockKey).WillReturnResult(sqlmock.NewResult(0, 0))

		db := &DB{DB: sqlDB}
		got := db.WithLock(context.Background(), SchemaLockKey, func(ctx context.Context) error {
			_, _ = sqlDB.ExecContext(ctx, "CREATE TABLE x (id int)")
			return fnErr
		})

		if !errors.Is(got, fnErr) {
			t.Errorf("WithLock() error = %v; want %v", got, fnErr)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet expectations: %v", err)
		}
		_ = sqlDB.Close()
	}
}

// TestWithLock_LockFails verifies fn doesn't run without the lock.
func TestWithLock_LockFails(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	mock.ExpectExec(`SELECT pg_advisory_lock`).WillReturnError(errors.New("connection lost"))

	db := &DB{DB: sqlDB}
	err = db.WithLock(context.Background(), SchemaLockKey, func(context.Context) error {
		t.Fatal("fn ran without the lock")
		return nil
	})
	if err == nil {
		t.Fatal("WithLock() error = nil; want the lock error")
	}
}
