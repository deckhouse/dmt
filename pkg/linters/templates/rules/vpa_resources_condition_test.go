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

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

// The inputs mirror the shapes found in deckhouse modules and lib-helm.
func TestVPAConditionsInResources(t *testing.T) {
	tests := []struct {
		name string
		tpl  string
		want []int
	}{
		{
			name: "enabledModules check at column 0 inside requests",
			tpl: `      containers:
      - name: webhook
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_only_logs" . | nindent 12 }}
{{- if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
            {{- include "webhook_resources" . | nindent 12 }}
{{- end }}
      volumes:
      - name: certs`,
			want: []int{6},
		},
		{
			name: "lib-helm and/-crd check indented inside requests",
			tpl: `        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_only_logs" $context | nindent 12 }}
          {{- if not (and $vpaEnabled ($context.Values.global.enabledModules | has "vertical-pod-autoscaler-crd")) }}
            {{- toYaml $resources | nindent 12 }}
          {{- end }}`,
			want: []int{4},
		},
		{
			name: "capabilities check before requests and else if inside limits",
			tpl: `        resources:
        {{- if not (.Capabilities.APIVersions.Has "autoscaling.k8s.io/v1/VerticalPodAutoscaler") }}
          requests:
            cpu: 10m
        {{- end }}
          limits:
        {{- if .Values.x.limits }}
            memory: 1Gi
        {{- else if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
            memory: 2Gi
        {{- end }}`,
			want: []int{2, 9},
		},
		{
			name: "inline condition on a single parameter",
			tpl: `    resources:
      requests:
        cpu: {{ if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}10m{{ else }}0{{ end }}`,
			want: []int{3},
		},
		{
			name: "list item resources key",
			tpl: `  - resources:
{{- if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
      requests:
        cpu: 10m
{{- end }}
    name: app`,
			want: []int{2},
		},
		{
			name: "VPA object guarded outside of resources is fine",
			tpl: `{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
spec:
  resourcePolicy:
    containerPolicies:
    - containerName: app
      minAllowed:
        {{- include "app_resources" . | nindent 8 }}
{{- end }}`,
		},
		{
			name: "VPA object guarded right after the container's resources",
			tpl: `          resources:
            requests:
              memory: 10Mi
{{- if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
              cpu: 10m
{{- end }}
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
{{- end }}`,
			want: []int{4},
		},
		{
			name: "VPA object included after the resources at column 0",
			tpl: `        resources:
          requests:
            cpu: 10m
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
{{ include "app_vpa" . }}
{{- end }}`,
		},
		{
			name: "nested if between the VPA guard and the VPA object",
			tpl: `        resources:
          requests:
            cpu: 10m
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
{{- if .Values.app.vpa.enabled }}
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
{{- end }}
{{- end }}`,
		},
		{
			name: "VPA guard on an include at the container's column",
			tpl: `      - name: app
        resources:
          {{- include "app_resources" . | nindent 10 }}
        {{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
        {{- include "app_vpa_env" . | nindent 8 }}
        {{- end }}
        image: x`,
		},
		{
			name: "resources of another define",
			tpl: `{{- define "a" }}
resources:
  requests:
    cpu: 10m
{{- end }}
{{- define "vpa_policy" }}
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
  minAllowed:
    cpu: 10m
{{- end }}
{{- end }}`,
		},
		{
			name: "condition after the resources block has closed",
			tpl: `        resources:
          requests:
            cpu: 10m
      volumes:
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
      - name: x
{{- end }}`,
		},
		{
			name: "non-VPA condition inside resources",
			tpl: `        resources:
          requests:
{{- if .Values.app.resources }}
            {{- toYaml .Values.app.resources | nindent 12 }}
{{- end }}`,
		},
		{
			name: "RBAC resources list at the key's column",
			tpl: `- apiGroups:
  - autoscaling.k8s.io
  resources:
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
  - verticalpodautoscalers
{{- end }}
  verbs: ["get"]`,
		},
		{
			name: "RBAC resources list rendered by an include",
			tpl: `- apiGroups:
  - autoscaling.k8s.io
  resources:
{{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
  {{- include "vpa_rbac_resources" . | nindent 2 }}
{{- end }}
  verbs: ["get"]`,
		},
		{
			name: "RBAC resources list indented under the key",
			tpl: `  resources:
  {{- if (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
    - verticalpodautoscalers
  {{- end }}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, vpaConditionsInResources(strings.Split(tt.tpl, "\n")))
		})
	}
}

func TestVPAResourcesConditionRule_Check(t *testing.T) {
	const deployment = `spec:
  template:
    spec:
      containers:
      - name: app
        resources:
          requests:
{{- if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}
            cpu: 10m
{{- end }}
`

	modulePath := writeTemplatesModule(t, map[string]string{
		"templates/deployment.yaml":        deployment,
		"templates/legacy/deployment.yaml": deployment,
		"templates/excluded.yaml":          deployment,
	})

	// The rule reads sources only, so the module needs no rendered storage.
	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetPathMock.Return(modulePath)

	errorList := errors.NewLintRuleErrorsList()
	NewVPAResourcesConditionRule(
		[]pkg.StringRuleExclude{"templates/excluded.yaml"},
		[]pkg.DirectoryRuleExclude{"templates/legacy/"},
		m,
		errorList,
	).Check(t.Context())

	errs := errorList.GetErrors()
	require.Len(t, errs, 1)
	require.Equal(t, "templates/deployment.yaml", errs[0].FilePath)
	require.Equal(t, 8, errs[0].LineNumber)
	require.Equal(t, `{{- if not (.Values.global.enabledModules | has "vertical-pod-autoscaler") }}`, errs[0].ObjectValue)
	require.Contains(t, errs[0].Text, "must not depend on VPA")
}
