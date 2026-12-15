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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestIngressEnablementRule_Check(t *testing.T) {
	const ungatedIngress = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  rules:
  - host: dashboard.example.com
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
			name: "flags an Ingress with no enablement check at all",
			templateFiles: map[string]string{
				"templates/ingress.yaml": ungatedIngress,
			},
			storageKinds: []string{"Ingress"},
			wantCount:    1,
			wantContains: []string{ingressEnabledHelper, "global.modules.ingress.enabled", "myModule.ingress.enabled"},
			wantLine:     2,
		},
		{
			name: "passes an Ingress guarded by helm_lib_module_ingress_enabled in the same file",
			templateFiles: map[string]string{
				"templates/ingress.yaml": `{{- if eq (include "helm_lib_module_ingress_enabled" .) "true" }}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  namespace: d8-my-module
spec:
  rules:
  - host: dashboard.example.com
{{- end }}
`,
			},
			storageKinds: []string{"Ingress"},
			wantCount:    0,
		},

		{
			name: "flags an ungated Ingress with a trailing Helm comment on its kind",
			templateFiles: map[string]string{
				"templates/ingress.yaml": strings.Replace(ungatedIngress, "kind: Ingress", "kind: Ingress {{/* managed */}}", 1),
			},
			storageKinds: []string{IngressKind},
			wantCount:    1,
			wantLine:     2,
		},

		{

			name: "an excluded file is skipped even though the module ships an Ingress",
			templateFiles: map[string]string{
				"templates/ingress.yaml": ungatedIngress,
			},
			storageKinds: []string{"Ingress"},
			exclude:      []pkg.StringRuleExclude{"templates/ingress.yaml"},
			wantCount:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			module := templatesMockModule(t, tt.templateFiles, tt.storageKinds...)

			errorList := errors.NewLintRuleErrorsList()
			NewIngressEnablementRule(tt.exclude, nil, module, errorList).Check(t.Context())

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

func TestIngressEnablementRule_DirectoryExclusion(t *testing.T) {
	module := templatesMockModule(t, map[string]string{
		"templates/vendor/ingress.yaml": `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
`,
	}, "Ingress")

	errorList := errors.NewLintRuleErrorsList()
	NewIngressEnablementRule(
		nil,
		[]pkg.DirectoryRuleExclude{"templates/vendor/"},
		module,
		errorList,
	).Check(t.Context())

	require.Empty(t, errorList.GetErrors())
}
