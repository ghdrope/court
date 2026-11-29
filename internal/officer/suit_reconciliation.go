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
	"time"

	"github.com/ghdrope/court/internal/incident"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RunSuitReconciliation checks the open suits against the cluster right
// away (which also covers the suits whose pod changed while Officer was
// down) and then every SuitResyncInterval, until ctx is cancelled.
//
// It is meant to be added to the controller manager as a Runnable.
func (r *PodReconciler) RunSuitReconciliation(ctx context.Context) error {
	interval := r.SuitResyncInterval
	if interval <= 0 {
		interval = DefaultSuitResyncInterval
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		r.reconcileOpenSuits(ctx)

		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// reconcileOpenSuits requests closing the open suits whose pod was deleted,
// recreated (same name, new pod) or has recovered.
func (r *PodReconciler) reconcileOpenSuits(ctx context.Context) {

	if r.SuitRepo == nil || r.SuitManager == nil {
		return
	}

	logger := r.Log.WithName("suit-reconciliation")

	suits, err := r.SuitRepo.ListOpen(ctx)
	if err != nil {
		logger.Error(err, "failed to list open suits")
		return
	}

	for _, suit := range suits {

		podName, ns, expectedUID, err := incident.ParseIncidentID(suit.IncidentID)
		if err != nil {
			logger.Error(err, "invalid incident id, closing its suit",
				"incident_id", suit.IncidentID,
			)
			r.SuitManager.emitSuitCloseRequested(ctx, suit.IncidentID, "invalid_incident_id")
			continue
		}

		if ns == r.systemNamespace() {
			continue
		}

		pod, err := r.KubeClient.CoreV1().
			Pods(ns).
			Get(ctx, podName, metav1.GetOptions{})

		// Pod deleted -> close suit. Any other error (API unavailable,
		// timeout, ...) says nothing about the pod, so the suit stays open.
		if apierrors.IsNotFound(err) {
			r.SuitManager.emitSuitCloseRequested(ctx, suit.IncidentID, "pod_deleted")
			continue
		}
		if err != nil {
			logger.Error(err, "failed to get pod, keeping suit open",
				"incident_id", suit.IncidentID,
			)
			continue
		}

		containersMetadata := DetectContainersMetadata(ctx, r.KubeClient, pod)

		shouldClose, reason := EvaluateSuitClosure(
			pod,
			expectedUID,
			containersMetadata,
		)

		if !shouldClose {
			logger.V(1).Info("suit remains open", "incident_id", suit.IncidentID)
			continue
		}

		r.SuitManager.emitSuitCloseRequested(ctx, suit.IncidentID, reason)
	}
}
