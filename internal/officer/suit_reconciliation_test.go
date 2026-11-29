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
	"sync"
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

// fakeSuitRepo implements SuitRepository with a fixed list of suits.
type fakeSuitRepo struct {
	suits []suit.Suit
	err   error
}

func (f *fakeSuitRepo) ListOpen(context.Context) ([]suit.Suit, error) {
	var open []suit.Suit
	for _, s := range f.suits {
		if s.Status == suit.StatusOpen {
			open = append(open, s)
		}
	}
	return open, f.err
}

func (f *fakeSuitRepo) GetByIncidentID(_ context.Context, id string) (*suit.Suit, error) {
	for i := range f.suits {
		if f.suits[i].IncidentID == id {
			return &f.suits[i], f.err
		}
	}
	return nil, f.err
}

// fakePublisher records the events published to Redis streams.
type fakePublisher struct {
	mu     sync.Mutex
	events []map[string]any
}

func (f *fakePublisher) XAdd(ctx context.Context, a *goredis.XAddArgs) *goredis.StringCmd {
	var payload map[string]any
	values, _ := a.Values.(map[string]any)
	raw, _ := values["payload"].(string)
	_ = json.Unmarshal([]byte(raw), &payload)
	payload["stream"] = a.Stream

	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, payload)
	return goredis.NewStringCmd(ctx)
}

// published returns the reason of each event published on stream, by incident.
func (f *fakePublisher) published(stream string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, e := range f.events {
		if e["stream"] == stream {
			out[e["incident_id"].(string)] = e["reason"].(string)
		}
	}
	return out
}

// closed returns the close reason requested for each incident.
func (f *fakePublisher) closed() map[string]string {
	return f.published(SuitCloseRequestedStream)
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

// readyStatus returns a running pod status that has been Ready for d.
func readyStatus(d time.Duration) v1.PodStatus {
	return v1.PodStatus{
		Phase: v1.PodRunning,
		Conditions: []v1.PodCondition{{
			Type:               v1.PodReady,
			Status:             v1.ConditionTrue,
			LastTransitionTime: metav1.NewTime(time.Now().Add(-d)),
		}},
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
	healthyStatus = readyStatus(10 * time.Minute)
)

// openSuits returns an open suit for each incident ID.
func openSuits(ids ...string) []suit.Suit {
	suits := make([]suit.Suit, 0, len(ids))
	for _, id := range ids {
		suits = append(suits, suit.Suit{ID: "suit-" + id, IncidentID: id, Status: suit.StatusOpen})
	}
	return suits
}

// newReconciler returns a PodReconciler on a fake cluster with the given pods
// and open suits, and the publisher that records its events.
func newReconciler(suits []suit.Suit, pods ...*v1.Pod) (*PodReconciler, *fake.Clientset, *fakePublisher) {
	objects := make([]runtime.Object, 0, len(pods))
	for _, p := range pods {
		objects = append(objects, p)
	}
	kube := fake.NewSimpleClientset(objects...)
	pub := &fakePublisher{}

	return &PodReconciler{
		KubeClient:  kube,
		Log:         logr.Discard(),
		SuitRepo:    &fakeSuitRepo{suits: suits},
		SuitManager: &SuitLifecycleManager{Log: logr.Discard(), RDB: pub},
	}, kube, pub
}

// TestReconcileOpenSuits verifies each open suit is closed or kept open
// according to the state of its pod.
func TestReconcileOpenSuits(t *testing.T) {
	r, _, pub := newReconciler(
		openSuits(
			"payments/api/uid-1",      // still crashing
			"payments/worker/uid-2",   // recovered a while ago
			"payments/batch/uid-3",    // ready, but only for a few seconds
			"payments/gone/uid-4",     // deleted
			"payments/web/uid-old",    // recreated with the same name
			"court/officer/uid-5",     // Court's own namespace
			"not-a-valid-incident-id", // corrupted
		),
		testPod("payments", "api", "uid-1", crashingStatus),
		testPod("payments", "worker", "uid-2", healthyStatus),
		testPod("payments", "batch", "uid-3", readyStatus(5*time.Second)),
		testPod("payments", "web", "uid-new", crashingStatus),
	)

	r.reconcileOpenSuits(context.Background())

	want := map[string]string{
		"payments/worker/uid-2":   "pod_resolved",
		"payments/gone/uid-4":     "pod_deleted",
		"payments/web/uid-old":    "pod_recreated",
		"not-a-valid-incident-id": "invalid_incident_id",
	}
	if got := pub.closed(); !reflect.DeepEqual(got, want) {
		t.Errorf("close requests = %v; want %v", got, want)
	}
}

// TestReconcileOpenSuitsKeepsSuitsOnAPIError verifies an API failure is not
// mistaken for a deleted pod.
func TestReconcileOpenSuitsKeepsSuitsOnAPIError(t *testing.T) {
	r, kube, pub := newReconciler(openSuits("payments/api/uid-1"))
	kube.PrependReactor("get", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})

	r.reconcileOpenSuits(context.Background())

	if got := pub.closed(); len(got) != 0 {
		t.Errorf("close requests = %v; want none", got)
	}
}

// TestRunSuitReconciliation verifies the loop runs right away, keeps running
// every interval, and stops when the context is cancelled.
func TestRunSuitReconciliation(t *testing.T) {
	r, kube, pub := newReconciler(openSuits("payments/gone/uid-1"))
	r.SuitResyncInterval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.RunSuitReconciliation(ctx) }()

	deadline := time.Now().Add(2 * time.Second)
	for len(pub.closed()) == 0 || countGets(kube) < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("loop didn't run twice (gets: %d, closed: %v)", countGets(kube), pub.closed())
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("RunSuitReconciliation() error = %v; want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("RunSuitReconciliation() did not stop after cancel")
	}
}

// countGets returns how many pod GET requests the fake cluster received.
func countGets(kube *fake.Clientset) int {
	n := 0
	for _, a := range kube.Actions() {
		if a.GetVerb() == "get" && a.GetResource().Resource == "pods" {
			n++
		}
	}
	return n
}
