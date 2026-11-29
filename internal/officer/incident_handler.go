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
	"fmt"

	"github.com/ghdrope/court/internal/incident"
	"github.com/ghdrope/court/internal/suit"
	goredis "github.com/redis/go-redis/v9"
)

// HandleIncident persists an incident and emits a creation event.
//
// Behavior:
//   - Inserts or updates the incident in the repository
//   - Emits an event when the incident is new, or when its suit was closed
//     and the pod fails again (Court then reopens the suit with a new issue)
//
// Otherwise the incident is only updated, so a failing pod that is
// reconciled many times doesn't flood the stream.
func (s *Service) HandleIncident(
	ctx context.Context,
	r *incident.IncidentReport,
) error {

	if r == nil {
		return fmt.Errorf("incident is nil")
	}

	logger := s.Log.WithValues(
		"incident_id", r.ID,
		"pod", r.Pod,
		"namespace", r.Namespace,
	)

	created, err := s.IncidentRepo.Insert(ctx, r)
	if err != nil {
		logger.Error(err, "failed to store incident")
		return err
	}

	reason := "new_incident"
	if !created {
		failedAgain, err := s.suitClosed(ctx, r.ID)
		if err != nil {
			logger.Error(err, "failed to load the incident's suit")
			return err
		}
		if !failedAgain {
			logger.V(1).Info("incident updated")
			return nil
		}
		reason = "failed_again"
	}

	logger.Info("incident detected", "reason", reason)

	if s.RDB == nil {
		logger.Info("redis client is nil, skipping event emission")
		return nil
	}

	data, err := json.Marshal(map[string]any{
		"incident_id": r.ID,
		"reason":      reason,
	})
	if err != nil {
		logger.Error(err, "failed to encode incident event payload")
		return err
	}

	err = s.RDB.XAdd(ctx, &goredis.XAddArgs{
		Stream: IncidentCreatedStream,
		Values: map[string]any{
			"payload": string(data),
		},
	}).Err()

	if err != nil {
		logger.Error(err, "failed to publish incident event")
		return err
	}

	logger.Info("incident event published", "reason", reason)

	return nil
}

// suitClosed reports whether the incident has a suit and it is closed,
// i.e. the pod recovered and is now failing again.
func (s *Service) suitClosed(ctx context.Context, incidentID string) (bool, error) {
	if s.SuitRepo == nil {
		return false, nil
	}

	existing, err := s.SuitRepo.GetByIncidentID(ctx, incidentID)
	if err != nil {
		return false, err
	}

	return existing != nil && existing.Status == suit.StatusClosed, nil
}
