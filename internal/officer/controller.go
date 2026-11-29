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
	"github.com/go-logr/logr"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// DefaultSystemNamespace is the namespace Court runs in when
// PodReconciler.SystemNamespace is not set. Its pods are never reported.
const DefaultSystemNamespace = "court"

// DefaultSuitResyncInterval is how often open suits are checked against the
// cluster when PodReconciler.SuitResyncInterval is not set.
const DefaultSuitResyncInterval = 30 * time.Second

// PodReconciler watches pods and reports their failures as incidents.
//
// Closing suits is done separately, by RunSuitReconciliation, so the work of
// a pod event doesn't grow with the number of open suits.
type PodReconciler struct {
	client.Client

	KubeClient kubernetes.Interface
	Log        logr.Logger

	Service  IncidentService
	SuitRepo SuitRepository

	SuitManager *SuitLifecycleManager

	// Cluster is the name shown in the issues.
	Cluster string

	// SystemNamespace is where Court itself runs; its pods are ignored.
	SystemNamespace string

	// SuitResyncInterval is how often RunSuitReconciliation runs.
	SuitResyncInterval time.Duration
}

// systemNamespace returns SystemNamespace, or DefaultSystemNamespace.
func (r *PodReconciler) systemNamespace() string {
	if r.SystemNamespace == "" {
		return DefaultSystemNamespace
	}
	return r.SystemNamespace
}

// Reconcile turns a failing pod into an incident.
func (r *PodReconciler) Reconcile(
	ctx context.Context,
	req ctrl.Request,
) (ctrl.Result, error) {

	logger := r.Log.WithValues("ns", req.Namespace, "name", req.Name)

	// Ignore system namespace
	if req.Namespace == r.systemNamespace() {
		return ctrl.Result{}, nil
	}

	var pod v1.Pod
	if err := r.Get(ctx, req.NamespacedName, &pod); err != nil {
		// A deleted pod's suit is closed by RunSuitReconciliation
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Skip early startup noise
	if shouldIgnorePod(&pod) {
		return ctrl.Result{}, nil
	}

	// Fast detection (no log inspection)
	containersMetadata := DetectContainersMetadata(ctx, r.KubeClient, &pod)

	if len(containersMetadata) == 0 && !isPodFailing(&pod, containersMetadata) {
		return ctrl.Result{}, nil
	}

	repoURL := resolveRepositoryURL(&pod)
	if repoURL == "" {
		logger.V(1).Info("failing pod has no repository annotation, ignoring it",
			"annotation", RepositoryAnnotation,
		)
		return ctrl.Result{}, nil
	}

	// Ensure minimal evidence base
	if len(containersMetadata) == 0 {
		containersMetadata = []incident.ContainerMetadata{
			{
				Container: firstContainer(&pod),
				ImageName: firstImage(&pod),
				Reason:    "non_k8s_signal",
			},
		}
	}

	events, err := r.fetchPodEvents(ctx, pod.Namespace, &pod)
	if err != nil {
		return ctrl.Result{}, err
	}

	containersMetadata = EnrichContainersMetadataWithLogs(
		ctx,
		r.KubeClient,
		&pod,
		containersMetadata,
	)

	report, err := incident.BuildFromPod(
		&pod,
		r.Cluster,
		repoURL,
		events,
		containersMetadata,
	)
	if err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, r.Service.HandleIncident(ctx, &report)
}

// firstContainer returns the name of the first container in the Pod spec.
//
// If the Pod has no containers defined, it returns "unknown" as a safe fallback.
func firstContainer(pod *v1.Pod) string {
	if len(pod.Spec.Containers) == 0 {
		return "unknown"
	}
	return pod.Spec.Containers[0].Name
}

// firstImage returns the image reference of the first container in the Pod spec.
//
// If the Pod has no containers defined, it returns "unknown" as a safe fallback.
func firstImage(pod *v1.Pod) string {
	if len(pod.Spec.Containers) == 0 {
		return "unknown"
	}
	return pod.Spec.Containers[0].Image
}
