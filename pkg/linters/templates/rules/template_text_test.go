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

package rules

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/releaseutil"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/storage"
)

func chartWithTemplates(files map[string]string) *chart.Chart {
	c := &chart.Chart{Metadata: &chart.Metadata{Name: "my-module"}}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		c.Templates = append(c.Templates, &chart.File{Name: name, Data: []byte(files[name])})
	}

	return c
}

func templateTextModule(t *testing.T, files map[string]string, rendered ...storage.StoreObject) *mocks.ModuleMock {
	t.Helper()

	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetChartMock.Optional().Return(chartWithTemplates(files))
	m.GetPathMock.Optional().Return(t.TempDir())
	m.GetNameMock.Optional().Return("my-module")
	m.GetNamespaceMock.Optional().Return("d8-my-module")
	m.GetStorageMock.Optional().Return(storeFrom(rendered...))

	return m
}

func renderedTemplateTextModule(t *testing.T, files map[string]string, values map[string]any) *mocks.ModuleMock {
	t.Helper()
	mod := templateTextModule(t, files)
	renderTemplateTextModule(t, mod, values)

	return mod
}

// Render the fixtures rather than guessing which objects (and source files) Helm
// would give the rule for a particular set of values.
func renderTemplateTextModule(t *testing.T, mod *mocks.ModuleMock, values map[string]any) {
	t.Helper()

	c := mod.GetChart()
	rv, err := chartutil.ToRenderValues(c, values, chartutil.ReleaseOptions{Name: c.Name(), Namespace: mod.GetNamespace()}, chartutil.DefaultCapabilities)
	require.NoError(t, err)
	rendered, err := engine.Render(c, rv)
	require.NoError(t, err)

	store := storage.NewUnstructuredObjectStore()

	for path, manifest := range rendered {
		rel := strings.TrimPrefix(path, c.Name()+"/")

		for _, doc := range releaseutil.SplitManifests(manifest) {
			var obj map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(doc), &obj), "%s", rel)

			if len(obj) > 0 {
				require.NotEmpty(t, obj["kind"], rel)
				require.NoError(t, store.Put(filepath.Join(mod.GetPath(), rel), rel, obj, []byte(doc)))
			}
		}
	}

	mod.GetStorageMock.Return(store.Storage)
}

const webListenerSetHeader = `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: web
spec:
  parentRef: {name: default, namespace: d8-alb}
  listeners:
`

const webHTTPSListener = `    - name: web-https
      hostname: web.example.com
      protocol: HTTPS
      port: 443
      tls: {certificateRefs: [{name: web-tls}]}
`

const webHTTPListener = `    - name: web-http
      hostname: web.example.com
      protocol: HTTP
      port: 80
`
