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
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestResolveRepositoryURL verifies the repository comes from the pod
// annotation, and is empty without it.
func TestResolveRepositoryURL(t *testing.T) {
	tests := []struct {
		name string
		pod  *v1.Pod
		want string
	}{
		{
			name: "annotation",
			pod: &v1.Pod{ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{RepositoryAnnotation: "https://github.com/example/repo"},
			}},
			want: "https://github.com/example/repo",
		},
		{
			name: "no annotation",
			pod:  &v1.Pod{},
			want: "",
		},
		{
			name: "nil pod",
			pod:  nil,
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveRepositoryURL(tt.pod); got != tt.want {
				t.Errorf("resolveRepositoryURL() = %q; want %q", got, tt.want)
			}
		})
	}
}
