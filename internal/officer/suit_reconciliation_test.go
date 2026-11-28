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
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/go-logr/logr"
	goredis "github.com/redis/go-redis/v9"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/ghdrope/court/internal/suit"
)

// fakeSuitRepo implements SuitRepository using real domain type.
type fakeSuitRepo struct {
	suits []suit.Suit
	err   error
}

func (f *fakeSuitRepo) ListOpen(ctx context.Context) ([]suit.Suit, error) {
	return f.suits, f.err
}

// TestRecoverOpenIncidents verifies recovery executes safely when no suits exist
// and no recovery hints are generated.
func TestRecoverOpenIncidents(t *testing.T) {

	tests := []struct {
		name        string
		suits       []suit.Suit
		expectHints int
	}{
		{
			name:        "empty suits",
			suits:       []suit.Suit{},
			expectHints: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			svc := &Service{
				Log:      logr.Discard(),
				RDB:      nil,
				SuitRepo: &fakeSuitRepo{suits: tt.suits},
			}

			kube := fake.NewSimpleClientset()

			hints, err := svc.RecoverOpenIncidents(
				context.TODO(),
				"cluster-1",
				kube,
			)

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if len(hints) != tt.expectHints {
				t.Errorf("expected %d hints, got %d", tt.expectHints, len(hints))
			}
		})
	}
}

// fakePublisher records the events published to Redis streams.
type fakePublisher struct {
	events []map[string]any
}

func (f *fakePublisher) XAdd(ctx context.Context, a *goredis.XAddArgs) *goredis.StringCmd {
	var payload map[string]any
	values, _ := a.Values.(map[string]any)
	raw, _ := values["payload"].(string)
	_ = json.Unmarshal([]byte(raw), &payload)
	payload["stream"] = a.Stream
	f.events = append(f.events, payload)
	return goredis.NewStringCmd(ctx)
}

// closed returns the close reason requested for each incident.
func (f *fakePublisher) closed() map[string]string {
	out := map[string]string{}
	for _, e := range f.events {
		if e["stream"] == SuitCloseRequestedStream {
			out[e["incident_id"].(string)] = e["reason"].(string)
		}
	}
	return out
}

// testPod returns a pod old enough to be evaluated.
func testPod(namespace, name, uid string, status v1.PodStatus) *v1.Pod {
	return &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:         namespace,
			Name:              name,
			UID:               types.UID(uid),
			CreationTimestamp: metav1.NewTime(time.Now().Add(-10 * time.Minute)),
		},
		Status: status,
	}
}

var (
	crashingStatus = v1.PodStatus{
		Phase: v1.PodRunning,
		ContainerStatuses: []v1.ContainerStatus{{
			Name:  "api",
			State: v1.ContainerState{Waiting: &v1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		}},
	}
	healthyStatus = v1.PodStatus{
		Phase:      v1.PodRunning,
		Conditions: []v1.PodCondition{{Type: v1.PodReady, Status: v1.ConditionTrue}},
	}
)

// openSuits returns an open suit for each incident ID.
func openSuits(ids ...string) []suit.Suit {
	var suits []suit.Suit
	for _, id := range ids {
		suits = append(suits, suit.Suit{ID: "suit-" + id, IncidentID: id, Status: suit.StatusOpen})
	}
	return suits
}

// TestRecoverOpenIncidentsAgainstCluster verifies each open suit is closed or
// kept open according to the state of its pod.
func TestRecoverOpenIncidentsAgainstCluster(t *testing.T) {
	kube := fake.NewSimpleClientset(
		testPod("payments", "api", "uid-1", crashingStatus),
		testPod("payments", "worker", "uid-2", healthyStatus),
		testPod("payments", "web", "uid-new", crashingStatus),
	)
	pub := &fakePublisher{}
	svc := &Service{
		Log: logr.Discard(),
		RDB: pub,
		SuitRepo: &fakeSuitRepo{suits: openSuits(
			"payments/api/uid-1",    // still crashing
			"payments/worker/uid-2", // recovered
			"payments/gone/uid-3",   // deleted
			"payments/web/uid-old",  // recreated
		)},
	}

	hints, err := svc.RecoverOpenIncidents(context.Background(), "cluster-1", kube)
	if err != nil {
		t.Fatalf("RecoverOpenIncidents() error: %v", err)
	}

	want := map[string]string{
		"payments/worker/uid-2": "pod_resolved",
		"payments/gone/uid-3":   "pod_deleted",
	}
	if got := pub.closed(); !reflect.DeepEqual(got, want) {
		t.Errorf("close requests = %v; want %v", got, want)
	}
	if len(hints) != 1 || hints[0].IncidentID != "payments/web/uid-old" || hints[0].CurrentUID != "uid-new" {
		t.Errorf("hints = %+v; want one hint for payments/web/uid-old", hints)
	}
}

// TestRecoverOpenIncidentsKeepsSuitsOnAPIError verifies an API failure is not
// mistaken for a deleted pod.
func TestRecoverOpenIncidentsKeepsSuitsOnAPIError(t *testing.T) {
	kube := fake.NewSimpleClientset()
	kube.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	pub := &fakePublisher{}
	svc := &Service{
		Log:      logr.Discard(),
		RDB:      pub,
		SuitRepo: &fakeSuitRepo{suits: openSuits("payments/api/uid-1")},
	}

	if _, err := svc.RecoverOpenIncidents(context.Background(), "cluster-1", kube); err != nil {
		t.Fatalf("RecoverOpenIncidents() error: %v", err)
	}
	if got := pub.closed(); len(got) != 0 {
		t.Errorf("close requests = %v; want none", got)
	}
}

// TestReconcileOpenSuits verifies the controller closes only the suits whose
// pod is gone or recovered.
func TestReconcileOpenSuits(t *testing.T) {
	kube := fake.NewSimpleClientset(
		testPod("payments", "api", "uid-1", crashingStatus),
		testPod("payments", "worker", "uid-2", healthyStatus),
	)
	pub := &fakePublisher{}
	r := &PodReconciler{
		KubeClient:  kube,
		Log:         logr.Discard(),
		SuitRepo:    &fakeSuitRepo{suits: openSuits("payments/api/uid-1", "payments/worker/uid-2", "payments/gone/uid-3")},
		SuitManager: &SuitLifecycleManager{Log: logr.Discard(), RDB: pub},
	}

	r.reconcileOpenSuits(context.Background())

	want := map[string]string{
		"payments/worker/uid-2": "pod_resolved",
		"payments/gone/uid-3":   "pod_deleted",
	}
	if got := pub.closed(); !reflect.DeepEqual(got, want) {
		t.Errorf("close requests = %v; want %v", got, want)
	}
}
