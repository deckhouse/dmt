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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestKindLineRe(t *testing.T) {
	re := kindLineRe("Ingress", "HTTPRoute")
	for _, source := range []string{
		"---\nkind: Ingress\nmetadata:",
		"kind: 'HTTPRoute' # optional",
		"kind: \"Ingress\"\t# comment\r\n",
		"\"kind\": HTTPRoute # comment",
		"'kind' : \"HTTPRoute\" # 'Ingress' is not emitted",
	} {
		require.True(t, re.MatchString(source), "%q", source)
	}

	for _, source := range []string{
		"# kind: Ingress",
		"spec:\n  kind: Ingress",
		"kind: IngressClass",
		"kind: HTTPRoute#not-a-comment",
		"kind: 'Ingress\"",
		"kind: \"Ingress",
		"kind: 'HTTPRoute' extra",
		"kind: 'HTTPRoute # part of a quoted scalar'",
		"kind: ConfigMap # kind: Ingress",
		"'kind\": Ingress",
		"kind:\nIngress",
		"kind:Ingress",
	} {
		require.False(t, re.MatchString(source), "%q", source)
	}
}

func TestGatewayEnablementRule_Check(t *testing.T) {
	const ungatedHTTPRoute = `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  namespace: d8-my-module
`

	const ungatedListenerSet = `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: dashboard
  namespace: d8-my-module
`

	tests := []struct {
		name          string
		templateFiles map[string]string
		storageKinds  []string
		exclude       []pkg.StringRuleExclude
		wantCount     int
		wantContains  []string
		wantLine      int
	}{
		{
			name: "flags an HTTPRoute with no enablement check at all",
			templateFiles: map[string]string{
				"templates/httproute.yaml": ungatedHTTPRoute,
			},
			storageKinds: []string{"HTTPRoute"},
			wantCount:    1,
			wantContains: []string{
				gatewayEnabledHelper, "myModule.gatewayAPI.enabled", "global.discovery.gatewayAPIDefaultGateway",
			},
			wantLine: 2,
		},
		{
			name: "flags a ListenerSet with no enablement check at all",
			templateFiles: map[string]string{
				"templates/listenerset.yaml": ungatedListenerSet,
			},
			storageKinds: []string{"ListenerSet"},
			wantCount:    1,
		},
		{
			name: "passes a ListenerSet and HTTPRoute guarded by helm_lib_module_gateway_enabled in the same file",
			templateFiles: map[string]string{
				"templates/httproute.yaml": `{{- if and (eq (include "helm_lib_module_gateway_enabled" .) "true") .Values.global.modules.publicDomainTemplate }}
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: dashboard
  namespace: d8-my-module
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
  namespace: d8-my-module
{{- end }}
`,
			},
			storageKinds: []string{"HTTPRoute", "ListenerSet"},
			wantCount:    0,
		},
		{
			name: "ignores an HTTPRoute example inside a Helm comment",
			templateFiles: map[string]string{
				"templates/example.yaml": "{{/*\n" + ungatedHTTPRoute + "*/}}\n",
			},
			storageKinds: []string{HTTPRouteKind},
		},

		{
			name: "ignores files that never create Gateway API objects",
			templateFiles: map[string]string{
				"templates/ingress.yaml": `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
`,
			},
			storageKinds: []string{"HTTPRoute"}, // module has one, just not from this file
			wantCount:    0,
		},
		{

			name: "an excluded file is skipped even though the module ships an HTTPRoute",
			templateFiles: map[string]string{
				"templates/httproute.yaml": ungatedHTTPRoute,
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
			NewGatewayEnablementRule(tt.exclude, nil, module, errorList).Check(t.Context())

			errs := errorList.GetErrors()
			require.Len(t, errs, tt.wantCount)

			if tt.wantLine != 0 {
				require.Equal(t, tt.wantLine, errs[0].LineNumber)
			}

			for _, want := range tt.wantContains {
				require.Contains(t, errs[0].Text, want)
			}
		})
	}
}

func TestEnablementRules_RenderedKindEnablesSourceScan(t *testing.T) {
	const legacyPath = "templates/legacy.yaml"

	for _, rule := range []struct {
		kind, apiVersion, helper string
		check                    func(pkg.Module, *errors.LintRuleErrorsList)
	}{
		{HTTPRouteKind, "gateway.networking.k8s.io/v1", gatewayEnabledHelper, func(m pkg.Module, errs *errors.LintRuleErrorsList) {
			NewGatewayEnablementRule(nil, nil, m, errs).Check(t.Context())
		}},
		{IngressKind, "networking.k8s.io/v1", ingressEnabledHelper, func(m pkg.Module, errs *errors.LintRuleErrorsList) {
			NewIngressEnablementRule(nil, nil, m, errs).Check(t.Context())
		}},
	} {
		t.Run(rule.kind, func(t *testing.T) {
			manifest := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: web}\n", rule.apiVersion, rule.kind)
			resource := `{{ define "app.resource" }}` + "\n" + manifest + "{{ end }}\n" + fmt.Sprintf(`{{ $resource := include "app.resource" . }}
{{ if ne (include %q .) "true" }}{{ $resource = "" }}{{ end }}
{{ $resource }}`, rule.helper)
			files := map[string]string{
				"templates/resource.yaml":   resource,
				"templates/_enablement.tpl": fmt.Sprintf("{{ define %q }}{{ .Values.enabled }}{{ end }}", rule.helper),
				legacyPath:                  "{{ if .Values.legacy }}\n" + manifest + "{{ end }}\n",
			}

			for _, tc := range []struct {
				name    string
				enabled bool
				objects int
			}{
				{"disabled", false, 0},
				{"enabled", true, 1},
			} {
				t.Run(tc.name, func(t *testing.T) {
					m := renderedTemplateTextModule(t, files, map[string]any{"enabled": tc.enabled})
					require.Len(t, collectStoreObjectsByKind(m, rule.kind), tc.objects)

					errs := errors.NewLintRuleErrorsList()
					rule.check(m, errs)
					findings := errs.GetErrors()

					if !tc.enabled {
						require.Empty(t, findings, "a hidden resource does not enable the source scan")
						return
					}

					require.Len(t, findings, 1)
					require.Equal(t, legacyPath, findings[0].FilePath)
					require.Equal(t, 3, findings[0].LineNumber)
					require.Contains(t, findings[0].Text, rule.helper)
				})
			}
		})
	}
}

func TestGatewayEnablementRule_DirectoryExclusion(t *testing.T) {
	module := templatesMockModule(t, map[string]string{
		"templates/vendor/httproute.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
`,
	}, "HTTPRoute")

	errorList := errors.NewLintRuleErrorsList()
	NewGatewayEnablementRule(
		nil,
		[]pkg.DirectoryRuleExclude{"templates/vendor/"},
		module,
		errorList,
	).Check(t.Context())

	require.Empty(t, errorList.GetErrors())
}
