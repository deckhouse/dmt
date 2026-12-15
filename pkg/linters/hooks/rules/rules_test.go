/*
Copyright 2026 Flant JSC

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

package rules_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
	"github.com/deckhouse/dmt/pkg/linters/hooks/rules"
)

func TestHookRule_RenderedNetworkResources(t *testing.T) {
	const (
		path   = "templates/web.yaml"
		source = `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata: {name: web}
{{ if .Values.publish }}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  defaultBackend: {service: {name: web, port: {number: 80}}}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: web}
spec:
  parentRefs: [{kind: ListenerSet, name: web}]
{{ end }}
`
	)

	modulePath := t.TempDir()
	manifestPath := filepath.Join(modulePath, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(manifestPath), 0o755))
	require.NoError(t, os.WriteFile(manifestPath, []byte(source), 0o600))

	for _, tc := range []struct {
		name    string
		publish bool
		objects int
	}{
		{"only the ListenerSet renders", false, 1},
		{"Ingress and HTTPRoute render", true, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects, err := render.Render(t.Context(), "d8-my-module", "my-module", render.Options{
				Path: modulePath, Values: map[string]any{"publish": tc.publish},
			})
			require.NoError(t, err)
			require.Len(t, objects, tc.objects)

			store := storage.NewUnstructuredObjectStore()
			for _, obj := range objects {
				require.NoError(t, store.Put(manifestPath, obj.FilePath, obj.Object, nil))
			}

			m := mocks.NewModuleMock(minimock.NewController(t))

			m.GetPathMock.Optional().Return(modulePath)
			m.GetStorageMock.Return(store.Storage)

			check := func() *errors.LintRuleErrorsList {
				errs := errors.NewLintRuleErrorsList()
				rules.NewHookRule(&pkg.HooksLinterConfig{}, m, errs).Check(t.Context())

				return errs
			}
			found := check().GetErrors()

			if !tc.publish {
				require.Equal(t, "ListenerSet", objects[0].GetKind())
				require.Empty(t, found, "a ListenerSet alone does not require the hook")

				return
			}

			require.Len(t, found, 2)

			for _, finding := range found {
				require.Equal(t, path, finding.FilePath)
			}

			require.ElementsMatch(t, []string{
				"Ingress resource exists but module does not have copy_custom_certificate hook",
				"HTTPRoute resource exists but module does not have copy_custom_certificate hook",
			}, []string{found[0].Text, found[1].Text})

			hook := filepath.Join(modulePath, "hooks", "web.go")
			require.NoError(t, os.MkdirAll(filepath.Dir(hook), 0o755))
			require.NoError(t, os.WriteFile(hook, []byte(`package hooks
import "github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate"
`), 0o600))
			require.Empty(t, check().GetErrors(), "the non-test Go hook's import satisfies both resources")
		})
	}
}
