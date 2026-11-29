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
	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/pkg/vcs"
)

// maxBodyLength keeps the issue body under GitHub's limit of 65536
// characters, which rejects longer issues.
const maxBodyLength = 60000

// BuildFromIncidentReport converts an IncidentReport into a VCS issue.
//
// It generates a structured title and a detailed Markdown body
// optimized for debugging and automated analysis tool.
//
// When the body is too long, the oldest log lines are dropped first, since
// the failure is usually at the end of the logs.
func BuildFromIncidentReport(inc *incident.IncidentReport) vcs.Issue {
	body := buildBody(inc)

	for keep := maxLogLines(inc) / 2; len(body) > maxBodyLength && inc != nil; keep /= 2 {
		body = buildBody(withLastLogLines(inc, keep))
		if keep == 0 {
			break
		}
	}

	if len(body) > maxBodyLength {
		body = body[:maxBodyLength] + "\n\n_(truncated)_"
	}

	return vcs.Issue{
		Title: buildTitle(inc),
		Body:  body,
	}
}

// maxLogLines returns the number of log lines of the container with the most.
func maxLogLines(inc *incident.IncidentReport) int {
	if inc == nil {
		return 0
	}
	most := 0
	for _, c := range inc.ContainersMetadata {
		most = max(most, len(c.Logs))
	}
	return most
}

// withLastLogLines returns a copy of inc that keeps only the last n log
// lines of each container.
func withLastLogLines(inc *incident.IncidentReport, n int) *incident.IncidentReport {
	trimmed := *inc
	trimmed.ContainersMetadata = make([]incident.ContainerMetadata, len(inc.ContainersMetadata))

	for i, c := range inc.ContainersMetadata {
		if len(c.Logs) > n {
			c.Logs = append([]string{"... (earlier lines omitted)"}, c.Logs[len(c.Logs)-n:]...)
		}
		trimmed.ContainersMetadata[i] = c
	}

	return &trimmed
}
