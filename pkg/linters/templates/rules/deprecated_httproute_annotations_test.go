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
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

// writeTemplatesModule builds a temporary module directory containing the given
// template files (keyed by path relative to the module root) and returns the
// module path.
func writeTemplatesModule(t *testing.T, templateFiles map[string]string) string {
	t.Helper()

	modulePath := filepath.Join(t.TempDir(), "module")
	require.NoError(t, os.MkdirAll(modulePath, 0o755))

	for relPath, content := range templateFiles {
		fullPath := filepath.Join(modulePath, relPath)
		require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o755))
		require.NoError(t, os.WriteFile(fullPath, []byte(content), 0o600))
	}

	return modulePath
}

// templatesMockModule provides raw templates and independent rendered evidence.
func templatesMockModule(t *testing.T, files map[string]string, storageKinds ...string) *mocks.ModuleMock {
	t.Helper()

	rendered := make([]storage.StoreObject, 0, len(storageKinds))
	for i, kind := range storageKinds {
		u := unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       kind,
			"metadata":   map[string]any{"name": fmt.Sprintf("obj-%d", i)},
		}}

		rendered = append(rendered, storage.StoreObject{Unstructured: u})
	}

	return templateTextModule(t, files, rendered...)
}

func TestDeprecatedHTTPRouteAnnotationsRule_Check(t *testing.T) {
	const httprouteWithAnnotation = `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: x
  annotations:
    alb.network.deckhouse.io/response-headers-to-add: '{"Strict-Transport-Security":"max-age=31536000"}'
`

	tests := []struct {
		name          string
		templateFiles map[string]string
		storageKinds  []string
		exclude       []pkg.StringRuleExclude
		wantCount     int
		wantLine      int
	}{
		{
			name: "flags the deprecated response-headers-to-add annotation",
			templateFiles: map[string]string{
				"templates/httproute.yaml": httprouteWithAnnotation,
			},
			storageKinds: []string{"HTTPRoute"},
			wantCount:    1,
			wantLine:     6,
		},
		{
			name: "flags multiple occurrences across files",
			templateFiles: map[string]string{
				"templates/a.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  annotations:
    alb.network.deckhouse.io/response-headers-to-add: '{}'
`,
				"templates/b.yaml": `metadata:
  annotations:
    alb.network.deckhouse.io/response-headers-to-add: '{}'
`,
			},
			storageKinds: []string{"HTTPRoute"},
			wantCount:    2,
		},
		{
			name: "ignores files that never use the annotation",
			templateFiles: map[string]string{
				"templates/httproute.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: x
  annotations:
    alb.network.deckhouse.io/backend-tls-settings: '{"mode": "SIMPLE"}'
`,
			},
			storageKinds: []string{"HTTPRoute"},
			wantCount:    0,
		},

		{
			name: "an excluded file is skipped even though the module ships HTTPRoute",
			templateFiles: map[string]string{
				"templates/httproute.yaml": httprouteWithAnnotation,
			},
			storageKinds: []string{"HTTPRoute"},
			exclude:      []pkg.StringRuleExclude{"templates/httproute.yaml"},
			wantCount:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			module := templatesMockModule(t, tt.templateFiles, tt.storageKinds...)

			errorList := errors.NewLintRuleErrorsList()
			NewDeprecatedHTTPRouteAnnotationsRule(tt.exclude, nil, module, errorList).Check(t.Context())

			errs := errorList.GetErrors()
			require.Len(t, errs, tt.wantCount)

			if tt.wantLine != 0 {
				require.Equal(t, tt.wantLine, errs[0].LineNumber)
				require.Equal(t, "alb.network.deckhouse.io/response-headers-to-add", errs[0].ObjectValue)
				require.Contains(t, errs[0].Text, "ResponseHeaderModifier")
			}
		})
	}
}

func TestDeprecatedHTTPRouteAnnotationsRule_RenderedResourceEnablesModuleSourceScan(t *testing.T) {
	const (
		file   = "templates/legacy-route.yaml"
		legacy = `{{ if .Values.legacy }}
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: legacy
  annotations:
    alb.network.deckhouse.io/response-headers-to-add: '{}'
{{ end }}
`
	)

	parent := map[string]string{
		file:                      legacy,
		"templates/listener.yaml": "{{ if .Values.gateway }}\n" + webListenerSetHeader + webHTTPListener + "{{ end }}\n",
	}
	child := map[string]string{file: legacy}

	for _, tc := range []struct {
		name      string
		listeners int
	}{
		{"no networking objects render", 0},
		{"ListenerSet renders", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := renderModuleWithDependency(t, parent, child, "dependency", "application", map[string]any{"gateway": tc.listeners > 0})
			require.Len(t, collectStoreObjectsByKind(m, ListenerSetKind), tc.listeners)
			require.Empty(t, collectStoreObjectsByKind(m, HTTPRouteKind))

			errs := errors.NewLintRuleErrorsList()
			NewDeprecatedHTTPRouteAnnotationsRule(nil, nil, m, errs).Check(t.Context())
			found := errs.GetErrors()

			if tc.listeners == 0 {
				require.Empty(t, found, "a hidden HTTPRoute does not enable the rule")
				return
			}

			require.Len(t, found, 1, "only the module's own template is checked as source")
			require.Equal(t, file, found[0].FilePath)
			require.Equal(t, 7, found[0].LineNumber)
		})
	}
}

func TestDeprecatedHTTPRouteAnnotationsRule_RenderedAnnotations(t *testing.T) {
	const (
		key     = "alb.network.deckhouse.io/response-headers-to-add"
		file    = "templates/routes/route.yaml"
		head    = "apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: web\n"
		dynamic = "  annotations: {{ toYaml .Values.routeAnnotations | nindent 4 }}\n"
		literal = "  annotations:\n    " + key + ": '{}'\n"
	)
	for _, tc := range []struct {
		name, annotations string
		exclude           []pkg.StringRuleExclude
		excludeDirs       []pkg.DirectoryRuleExclude
		wantCount, line   int
	}{
		{name: "annotation supplied by chart values", annotations: dynamic, wantCount: 1},
		{name: "file exclusion applies to rendered annotation", annotations: dynamic, exclude: []pkg.StringRuleExclude{file}},
		{name: "directory exclusion applies to rendered annotation", annotations: dynamic, excludeDirs: []pkg.DirectoryRuleExclude{"templates/routes/"}},
		{name: "raw finding retains its line without a rendered duplicate", annotations: literal, wantCount: 1, line: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := templateTextModule(t, map[string]string{file: head + tc.annotations})
			m.GetChart().Values = map[string]any{"routeAnnotations": map[string]any{key: "{}"}}
			renderTemplateTextModule(t, m, nil)
			routes := collectStoreObjectsByKind(m, HTTPRouteKind)
			require.Len(t, routes, 1)
			require.Contains(t, routes[0].Unstructured.GetAnnotations(), key)

			errs := errors.NewLintRuleErrorsList()
			NewDeprecatedHTTPRouteAnnotationsRule(tc.exclude, tc.excludeDirs, m, errs).Check(t.Context())
			findings := errs.GetErrors()
			require.Len(t, findings, tc.wantCount)

			if tc.wantCount != 0 {
				require.Equal(t, file, findings[0].FilePath)
				require.Equal(t, key, findings[0].ObjectValue)
				require.Equal(t, tc.line, findings[0].LineNumber)
			}
		})
	}
}

func TestDeprecatedHTTPRouteAnnotationsRule_DirectoryExclusion(t *testing.T) {
	module := templatesMockModule(t, map[string]string{
		"templates/vendor/httproute.yaml": `metadata:
  annotations:
    alb.network.deckhouse.io/response-headers-to-add: '{}'
`,
	}, "HTTPRoute")

	errorList := errors.NewLintRuleErrorsList()
	NewDeprecatedHTTPRouteAnnotationsRule(
		nil,
		[]pkg.DirectoryRuleExclude{"templates/vendor/"},
		module,
		errorList,
	).Check(t.Context())

	require.Empty(t, errorList.GetErrors())
}
