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

package issue

import (
	"strings"
	"testing"

	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/internal/testhelper"
)

// TestBuildFromIncidentReport ensures an IncidentReport is correctly
// transformed into a VCS issue with title and body populated.
func TestBuildFromIncidentReport(t *testing.T) {
	t.Parallel()

	inc := testhelper.NewIncidentReport()

	issue := BuildFromIncidentReport(inc)

	if issue.Title == "" {
		t.Fatalf("expected title to be set")
	}

	if issue.Body == "" {
		t.Fatalf("expected body to be set")
	}
}

// TestBuildFromIncidentReport_LongLogs verifies the body stays under the
// GitHub limit and keeps the last log lines, where the failure usually is.
func TestBuildFromIncidentReport_LongLogs(t *testing.T) {
	logs := make([]string, 5000)
	for i := range logs {
		logs[i] = strings.Repeat("x", 100)
	}
	logs[len(logs)-1] = "panic: nil pointer dereference"

	inc := &incident.IncidentReport{
		ID: "ns/pod/uid",
		ContainersMetadata: []incident.ContainerMetadata{
			{Container: "api", ImageName: "api:1", Logs: logs},
		},
	}

	got := BuildFromIncidentReport(inc)

	if len(got.Body) > maxBodyLength {
		t.Errorf("body length = %d; want <= %d", len(got.Body), maxBodyLength)
	}
	if !strings.Contains(got.Body, "panic: nil pointer dereference") {
		t.Error("body lost the last log line")
	}
	if !strings.Contains(got.Body, "earlier lines omitted") {
		t.Error("body doesn't say lines were omitted")
	}
	if len(inc.ContainersMetadata[0].Logs) != 5000 {
		t.Error("BuildFromIncidentReport modified the incident")
	}
}
