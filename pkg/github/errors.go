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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ghdrope/court/pkg/vcs"
)

// Error kinds returned by the client. Check them with errors.Is:
//
//	if errors.Is(err, github.ErrRateLimited) { ... }
var (
	// ErrUnauthorized: the token is missing, invalid or expired (401).
	ErrUnauthorized = errors.New("github: unauthorized")
	// ErrForbidden: the token can't access the repository or issues (403).
	ErrForbidden = errors.New("github: forbidden")
	// ErrNotFound: the repository or issue doesn't exist, or the token
	// can't see it (404).
	ErrNotFound = errors.New("github: not found")
	// ErrValidation: GitHub rejected the request, e.g. an issue body that is
	// too long (422).
	ErrValidation = errors.New("github: validation failed")
	// ErrRateLimited: the API rate limit was reached (429, or 403 with no
	// requests left).
	ErrRateLimited = errors.New("github: rate limited")
	// ErrServer: GitHub failed to handle the request (5xx).
	ErrServer = errors.New("github: server error")
	// ErrNetwork: GitHub couldn't be reached (DNS, connection, timeout).
	ErrNetwork = errors.New("github: network error")
)

// APIError is a non-2xx response from the GitHub API.
type APIError struct {
	// StatusCode is the HTTP status of the response.
	StatusCode int
	// Message is the "message" field of GitHub's error body, or the raw body.
	Message string
	// Kind is one of the Err* values, or nil for an unexpected status.
	Kind error
}

// Error implements the error interface.
func (e *APIError) Error() string {
	return fmt.Sprintf("github: API error: status=%d: %s", e.StatusCode, e.Message)
}

// Unwrap lets errors.Is match the error kind, and vcs.ErrTemporary when
// retrying can succeed.
func (e *APIError) Unwrap() []error {
	errs := []error{}
	if e.Kind != nil {
		errs = append(errs, e.Kind)
	}
	if retryableKind(e.Kind) {
		errs = append(errs, vcs.ErrTemporary)
	}
	return errs
}

// IsRetryable reports whether retrying the request later can succeed:
// rate limits, GitHub server errors and network errors. Authentication,
// permission, not found and validation errors fail the same way every time.
func IsRetryable(err error) bool {
	return errors.Is(err, vcs.ErrTemporary)
}

// retryableKind reports whether an error kind is temporary.
func retryableKind(kind error) bool {
	return errors.Is(kind, ErrRateLimited) || errors.Is(kind, ErrServer) || errors.Is(kind, ErrNetwork)
}

// newAPIError classifies a non-2xx response.
func newAPIError(resp *http.Response, body []byte) *APIError {
	return &APIError{
		StatusCode: resp.StatusCode,
		Message:    errorMessage(body),
		Kind:       classify(resp),
	}
}

// classify maps a response status (and the rate limit headers) to an
// error kind.
func classify(resp *http.Response) error {
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return ErrRateLimited
	case resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		return ErrRateLimited
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusForbidden:
		return ErrForbidden
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusUnprocessableEntity:
		return ErrValidation
	case resp.StatusCode >= 500:
		return ErrServer
	default:
		return nil
	}
}

// errorMessage returns the "message" of a GitHub error body, falling back
// to the raw body.
func errorMessage(body []byte) string {
	var parsed struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Message != "" {
		return parsed.Message
	}
	return strings.TrimSpace(string(body))
}
