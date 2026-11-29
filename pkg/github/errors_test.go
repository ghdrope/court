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

package github

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ghdrope/court/pkg/vcs"
)

// TestErrorClassification verifies each GitHub failure is returned as the
// right error kind, with GitHub's message and whether it can be retried.
func TestErrorClassification(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		header    map[string]string
		body      string
		kind      error
		retryable bool
	}{
		{"bad token", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`, ErrUnauthorized, false},
		{"no access", http.StatusForbidden, nil, `{"message":"Resource not accessible by personal access token"}`, ErrForbidden, false},
		{"rate limit (403)", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0"}, `{"message":"API rate limit exceeded"}`, ErrRateLimited, true},
		{"rate limit (429)", http.StatusTooManyRequests, nil, `{"message":"secondary rate limit"}`, ErrRateLimited, true},
		{"missing repo", http.StatusNotFound, nil, `{"message":"Not Found"}`, ErrNotFound, false},
		{"body too long", http.StatusUnprocessableEntity, nil, `{"message":"Validation Failed"}`, ErrValidation, false},
		{"github down", http.StatusBadGateway, nil, `<html>bad gateway</html>`, ErrServer, true},
		{"unexpected status", http.StatusTeapot, nil, `teapot`, nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tt.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			c := NewClient("token", WithBaseURL(server.URL))
			_, err := c.CreateIssue(context.Background(), "org", "repo", vcs.Issue{Title: "t"})

			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %v; want an *APIError", err)
			}
			if apiErr.StatusCode != tt.status {
				t.Errorf("StatusCode = %d; want %d", apiErr.StatusCode, tt.status)
			}
			if tt.kind != nil && !errors.Is(err, tt.kind) {
				t.Errorf("error = %v; want kind %v", err, tt.kind)
			}
			if got := IsRetryable(err); got != tt.retryable {
				t.Errorf("IsRetryable() = %v; want %v", got, tt.retryable)
			}
		})
	}
}

// TestErrorMessage verifies GitHub's JSON message is extracted, and the raw
// body is used otherwise.
func TestErrorMessage(t *testing.T) {
	if got := errorMessage([]byte(`{"message":"Bad credentials","documentation_url":"x"}`)); got != "Bad credentials" {
		t.Errorf("errorMessage(json) = %q", got)
	}
	if got := errorMessage([]byte("  plain text \n")); got != "plain text" {
		t.Errorf("errorMessage(text) = %q", got)
	}
}

// TestNetworkError verifies an unreachable GitHub is a retryable ErrNetwork.
func TestNetworkError(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()

	c := NewClient("token", WithBaseURL(url))
	_, err := c.CreateIssue(context.Background(), "org", "repo", vcs.Issue{Title: "t"})

	if !errors.Is(err, ErrNetwork) || !IsRetryable(err) {
		t.Errorf("error = %v; want a retryable ErrNetwork", err)
	}
}

// TestCancelledRequest verifies a cancelled context is reported as such, not
// as a network error.
func TestCancelledRequest(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := NewClient("token", WithBaseURL(server.URL))
	_, err := c.CreateIssue(ctx, "org", "repo", vcs.Issue{Title: "t"})

	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNetwork) {
		t.Errorf("error = %v; want context.Canceled", err)
	}
}
