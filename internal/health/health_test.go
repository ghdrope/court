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

package health

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func get(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

// TestHandler verifies liveness always passes and readiness reflects the
// checks.
func TestHandler(t *testing.T) {
	ok := func(context.Context) error { return nil }
	down := func(context.Context) error { return errors.New("connection refused") }

	if code, _ := get(t, Handler(map[string]Check{"database": down}), "/healthz"); code != http.StatusOK {
		t.Errorf("/healthz = %d; want 200 even when a dependency is down", code)
	}

	if code, _ := get(t, Handler(map[string]Check{"database": ok, "redis": ok}), "/readyz"); code != http.StatusOK {
		t.Errorf("/readyz = %d; want 200 when every check passes", code)
	}

	code, body := get(t, Handler(map[string]Check{"database": ok, "redis": down}), "/readyz")
	if code != http.StatusServiceUnavailable || !strings.Contains(body, "redis: connection refused") || strings.Contains(body, "database") {
		t.Errorf("/readyz = %d %q; want 503 naming only redis", code, body)
	}
}

// TestHandler_SlowCheck verifies a hanging dependency fails readiness
// instead of blocking the probe.
func TestHandler_SlowCheck(t *testing.T) {
	slow := func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}

	start := time.Now()
	code, _ := get(t, Handler(map[string]Check{"database": slow}), "/readyz")
	if code != http.StatusServiceUnavailable {
		t.Errorf("/readyz = %d; want 503", code)
	}
	if elapsed := time.Since(start); elapsed > checkTimeout+time.Second {
		t.Errorf("/readyz took %v; want about %v", elapsed, checkTimeout)
	}
}

// TestServe verifies the server answers and stops when ctx is cancelled.
func TestServe(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, addr, Handler(nil)) }()

	var resp *http.Response
	for range 50 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/healthz", nil)
		if resp, err = http.DefaultClient.Do(req); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("health server not reachable: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/healthz = %d; want 200", resp.StatusCode)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve() error = %v; want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve() did not stop after cancel")
	}
}
