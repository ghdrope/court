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

package court

import (
	"context"
	"testing"

	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/internal/suit"
	"go.uber.org/zap"
)

// TestCreateTrial_EndToEnd verifies full lifecycle:
// Suit creation + issue creation + persistence.
func TestCreateTrial_EndToEnd(t *testing.T) {
	ctx := context.Background()

	repo := NewFakeSuitRepository()
	vcs := &FakeVCSClient{}

	svc := New(repo, vcs, zap.NewNop())

	inc := &incident.IncidentReport{
		ID:         "inc-1",
		VCSRepoURL: "https://github.com/test/test",
	}

	err := svc.CreateTrial(ctx, inc)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	suitEntity, _ := repo.GetByIncidentID(ctx, inc.ID)

	if suitEntity == nil {
		t.Fatal("expected suit to exist")
	}

	if suitEntity.VCSIssueURL == "" {
		t.Fatal("expected issue URL to be set")
	}
}

// TestCloseTrial_NoSuit ensures graceful no-op when no suit exists.
func TestCloseTrial_NoSuit(t *testing.T) {
	ctx := context.Background()

	repo := NewFakeSuitRepository()
	svc := New(repo, &FakeVCSClient{}, zap.NewNop())

	err := svc.CloseTrial(ctx, "missing", "test")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

// TestCreateTrial_KeepsExistingIssue verifies an incident processed twice
// doesn't open a second issue.
func TestCreateTrial_KeepsExistingIssue(t *testing.T) {
	repo := NewFakeSuitRepository()
	vcsClient := &FakeVCSClient{}
	svc := New(repo, vcsClient, zap.NewNop())

	inc := &incident.IncidentReport{ID: "ns/pod/uid", VCSRepoURL: "https://github.com/org/repo"}

	for range 2 {
		if err := svc.CreateTrial(context.Background(), inc); err != nil {
			t.Fatalf("CreateTrial() error: %v", err)
		}
	}

	if len(vcsClient.CreatedIssues) != 1 {
		t.Errorf("created issues = %v; want 1", vcsClient.CreatedIssues)
	}
}

// TestCloseTrial_WithoutIssue verifies a suit whose issue was never created
// is still closed.
func TestCloseTrial_WithoutIssue(t *testing.T) {
	repo := NewFakeSuitRepository()
	vcsClient := &FakeVCSClient{}
	svc := New(repo, vcsClient, zap.NewNop())

	repo.Suits["ns/pod/uid"] = &suit.Suit{ID: "suit-1", IncidentID: "ns/pod/uid", Status: suit.StatusOpen}

	if err := svc.CloseTrial(context.Background(), "ns/pod/uid", "pod_deleted"); err != nil {
		t.Fatalf("CloseTrial() error: %v", err)
	}

	if got := repo.Suits["ns/pod/uid"].Status; got != suit.StatusClosed {
		t.Errorf("suit status = %s; want closed", got)
	}
	if len(vcsClient.ClosedIssues) != 0 {
		t.Errorf("closed issues = %v; want none", vcsClient.ClosedIssues)
	}
}

// TestCreateTrial_ReopensClosedSuit verifies a pod that fails again after
// its issue was closed gets a new issue on the same suit.
func TestCreateTrial_ReopensClosedSuit(t *testing.T) {
	repo := NewFakeSuitRepository()
	vcsClient := &FakeVCSClient{}
	svc := New(repo, vcsClient, zap.NewNop())

	inc := &incident.IncidentReport{ID: "ns/pod/uid", VCSRepoURL: "https://github.com/org/repo"}
	ctx := context.Background()

	if err := svc.CreateTrial(ctx, inc); err != nil {
		t.Fatalf("CreateTrial() error: %v", err)
	}
	if err := svc.CloseTrial(ctx, inc.ID, "pod_resolved"); err != nil {
		t.Fatalf("CloseTrial() error: %v", err)
	}
	if err := svc.CreateTrial(ctx, inc); err != nil {
		t.Fatalf("CreateTrial() after close error: %v", err)
	}

	got := repo.Suits[inc.ID]
	if got.Status != suit.StatusOpen || got.VCSIssueURL == "" {
		t.Errorf("suit = %+v; want open with an issue", got)
	}
	if len(vcsClient.CreatedIssues) != 2 || len(vcsClient.ClosedIssues) != 1 {
		t.Errorf("created %d and closed %d issues; want 2 and 1", len(vcsClient.CreatedIssues), len(vcsClient.ClosedIssues))
	}
}
