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
	v1 "k8s.io/api/core/v1"
)

// RepositoryAnnotation is the pod annotation that names the repository
// where Court opens the issue for the pod's failures.
const RepositoryAnnotation = "court.dev/repository"

// resolveRepositoryURL returns the repository of a pod, from its
// RepositoryAnnotation, or an empty string when it has none.
func resolveRepositoryURL(pod *v1.Pod) string {
	if pod == nil {
		return ""
	}

	return pod.Annotations[RepositoryAnnotation]
}
