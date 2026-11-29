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

package officer

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/go-logr/logr"

	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/internal/suit"
)

// fakeIncidentRepo is a minimal in-memory implementation of IncidentRepository
// used to control insertion behavior during tests.
type fakeIncidentRepo struct {
	created bool
}

// Insert reports the incident as new (created=true) or already stored.
func (f *fakeIncidentRepo) Insert(context.Context, *incident.IncidentReport) (bool, error) {
	return f.created, nil
}

// TestHandleIncident verifies when an incident event is published.
func TestHandleIncident(t *testing.T) {
	const id = "payments/api/uid-1"

	tests := []struct {
		name    string
		created bool
		suits   []suit.Suit
		want    map[string]string
	}{
		{
			name:    "new incident",
			created: true,
			want:    map[string]string{id: "new_incident"},
		},
		{
			name:    "known incident, suit still open",
			created: false,
			suits:   []suit.Suit{{ID: "s1", IncidentID: id, Status: suit.StatusOpen}},
			want:    map[string]string{},
		},
		{
			name:    "known incident, Court hasn't created the suit yet",
			created: false,
			want:    map[string]string{},
		},
		{
			name:    "pod fails again after its suit was closed",
			created: false,
			suits:   []suit.Suit{{ID: "s1", IncidentID: id, Status: suit.StatusClosed}},
			want:    map[string]string{id: "failed_again"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := &fakePublisher{}
			svc := New(&fakeIncidentRepo{created: tt.created}, &fakeSuitRepo{suits: tt.suits}, pub, logr.Discard())

			if err := svc.HandleIncident(context.Background(), &incident.IncidentReport{ID: id}); err != nil {
				t.Fatalf("HandleIncident() error: %v", err)
			}

			if got := pub.published(IncidentCreatedStream); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("published events = %v; want %v", got, tt.want)
			}
		})
	}
}

// TestHandleIncident_SuitLookupError verifies a database error is returned,
// so the pod is reconciled again instead of the failure being missed.
func TestHandleIncident_SuitLookupError(t *testing.T) {
	pub := &fakePublisher{}
	svc := New(&fakeIncidentRepo{created: false}, &fakeSuitRepo{err: errors.New("db down")}, pub, logr.Discard())

	if err := svc.HandleIncident(context.Background(), &incident.IncidentReport{ID: "ns/pod/uid"}); err == nil {
		t.Fatal("HandleIncident() error = nil; want the suit lookup error")
	}
	if len(pub.events) != 0 {
		t.Errorf("published events = %v; want none", pub.events)
	}
}

// TestHandleIncident_Nil verifies a nil incident is rejected.
func TestHandleIncident_Nil(t *testing.T) {
	svc := New(&fakeIncidentRepo{}, nil, nil, logr.Discard())
	if err := svc.HandleIncident(context.Background(), nil); err == nil {
		t.Fatal("HandleIncident(nil) error = nil; want an error")
	}
}
