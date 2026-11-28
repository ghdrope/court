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

package incident

import (
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestParseIncidentID ensures valid IDs are parsed correctly.
func TestParseIncidentID(t *testing.T) {
	t.Parallel()

	pod, ns, uid, err := ParseIncidentID("ns-1/api/uid-123")

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if pod != "api" {
		t.Errorf("expected api as pod, got %s", pod)
	}

	if ns != "ns-1" {
		t.Errorf("expected ns-1 as namespace, got %s", ns)
	}

	if uid != "uid-123" {
		t.Errorf("expected uid-123, got %s", uid)
	}
}

// TestParseIncidentID_RoundTrip ensures ParseIncidentID reads back the ID
// built by BuildFromPod.
func TestParseIncidentID_RoundTrip(t *testing.T) {
	t.Parallel()

	report, err := BuildFromPod(&v1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "payments",
		Name:      "api-7d9f",
		UID:       "1234-abcd",
	}}, "cluster", "", nil, nil)
	if err != nil {
		t.Fatalf("BuildFromPod() error: %v", err)
	}

	pod, ns, uid, err := ParseIncidentID(report.ID)
	if err != nil {
		t.Fatalf("ParseIncidentID(%q) error: %v", report.ID, err)
	}
	if pod != "api-7d9f" || ns != "payments" || uid != "1234-abcd" {
		t.Errorf("ParseIncidentID(%q) = pod %q, namespace %q, uid %q", report.ID, pod, ns, uid)
	}
}

// TestParseIncidentID_Invalid ensures invalid formats return an error.
func TestParseIncidentID_Invalid(t *testing.T) {
	t.Parallel()

	for _, id := range []string{"invalid", "ns/pod", "ns/pod/uid/extra", "/pod/uid", "ns//uid"} {
		if _, _, _, err := ParseIncidentID(id); err == nil {
			t.Errorf("ParseIncidentID(%q): expected an error", id)
		}
	}
}
