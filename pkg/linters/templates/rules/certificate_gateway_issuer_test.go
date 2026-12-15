/*
Copyright 2025 Flant JSC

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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestFindHardcodedLetsencryptIssuers(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		expected []issuerFinding
	}{
		{
			name: "printf letsencrypt-gateway issuer",
			content: `{{- $moduleGateway := dict "name" "main" }}
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}
    kind: ClusterIssuer
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            8,
				value:           `{{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}`,
			}},
		},
		{
			name: "hardcoded issuer under a helm conditional is still detected",
			content: `{{- $moduleGateway := dict }}
{{- include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{- if and $moduleGateway (eq (include "helm_lib_module_https_mode" .) "CertManager") }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}
    kind: ClusterIssuer
{{- end }}
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            11,
				value:           `{{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}`,
			}},
		},
		{
			name: "plain letsencrypt issuer",
			content: `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: ingress-cert
spec:
  issuerRef:
    name: letsencrypt
    kind: ClusterIssuer
`,
			expected: []issuerFinding{{certificateName: "ingress-cert", line: 7, value: "letsencrypt"}},
		},
		{
			name: "indented Certificate root after a comment",
			content: `# managed certificate
  apiVersion: cert-manager.io/v1
  kind: Certificate
  metadata:
    name: ingress-cert
  spec:
    issuerRef:
      name: letsencrypt
      kind: ClusterIssuer
`,
			expected: []issuerFinding{{certificateName: "ingress-cert", line: 8, value: "letsencrypt"}},
		},
		{
			name: "indented Certificate root with a multiline kind",
			content: `{{- if .Values.useCertificate }}
  apiVersion: cert-manager.io/v1
  kind: # cert-manager resource
    "Certificate"
  metadata:
    name: ingress-cert
  spec:
    issuerRef: {name: letsencrypt, kind: ClusterIssuer}
{{- end }}
`,
			expected: []issuerFinding{{certificateName: "ingress-cert", line: 8, value: "{name: letsencrypt, kind: ClusterIssuer}"}},
		},
		{
			name: "indented ConfigMap containing a Certificate example is not a Certificate",
			content: `# examples
  apiVersion: v1
  kind: ConfigMap
  metadata:
    name: examples
  data:
    certificate.yaml: |
      kind: Certificate
      spec:
        issuerRef: {name: letsencrypt, kind: ClusterIssuer}
`,
		},
		{
			name: "indented Certificate in an alternative to an unindented ConfigMap",
			content: `{{ if .Values.useFallback }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: fallback
{{ else }}
# TLS managed by cert-manager
  apiVersion: cert-manager.io/v1
  kind: Certificate
  metadata:
    name: web
  spec:
    secretName: web-tls
    issuerRef:
      name: letsencrypt
      kind: ClusterIssuer
{{ end }}
`,
			expected: []issuerFinding{{certificateName: "web", line: 15, value: "letsencrypt"}},
		},
		{
			name: "nested Certificate in a conditional ConfigMap stays out of scope",
			content: `{{ if .Values.examples }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: examples
data:
  certificate.yaml: |
    kind: Certificate
    spec:
      issuerRef: {name: letsencrypt, kind: ClusterIssuer}
{{ else }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: fallback
{{ end }}
`,
		},
		{
			name: "opaque root output may supply the parent of an indented kind",
			content: `{{ if .Values.examples }}
{{ include "app.configMapHeader" . }}
    kind: Certificate
    spec:
      issuerRef: {name: letsencrypt, kind: ClusterIssuer}
{{ else }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: fallback
{{ end }}
`,
		},
		{
			name: "letsencrypt-gateway prefix concatenated with a template",
			content: `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: "gateway-cert"
spec:
  issuerRef:
    kind: ClusterIssuer
    name: "letsencrypt-gateway-{{ $moduleGateway.name }}" # gateway issuer
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            8,
				value:           `"letsencrypt-gateway-{{ $moduleGateway.name }}"`,
			}},
		},
		{
			name: "inline issuerRef",
			content: `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: inline-cert
spec:
  issuerRef: {name: letsencrypt-staging, kind: ClusterIssuer}
`,
			expected: []issuerFinding{{
				certificateName: "inline-cert",
				line:            6,
				value:           "{name: letsencrypt-staging, kind: ClusterIssuer}",
			}},
		},
		{
			name: "variable assigned a letsencrypt literal",
			content: `{{- $issuerName := printf "letsencrypt-gateway-%s" $moduleGateway.name }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ $issuerName }}
    kind: ClusterIssuer
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            9,
				value:           `$issuerName := printf "letsencrypt-gateway-%s" $moduleGateway.name`,
			}},
		},
		{
			name: "letsencrypt literal reached through a chain of variables",
			content: `{{- $base := "letsencrypt" }}
{{- $issuerName := printf "%s-gateway-%s" $base $moduleGateway.name }}
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ $issuerName | quote }}
    kind: ClusterIssuer
`,
			expected: []issuerFinding{{certificateName: "gateway-cert", line: 9, value: `$base := "letsencrypt"`}},
		},
		{
			name: "every branch of a conditional issuerRef name is checked",
			content: `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
  {{- if .Values.module.gateway }}
    name: {{ printf "letsencrypt-gateway-%s" .Values.module.gateway }}
  {{- else }}
    name: {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }}
  {{- end }}
    kind: ClusterIssuer
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            8,
				value:           `{{ printf "letsencrypt-gateway-%s" .Values.module.gateway }}`,
			}},
		},
		{
			name: "a literal emitted by an inline conditional is still reported",
			content: `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ if .Values.usePin }}letsencrypt{{ else }}{{ .Values.customIssuer }}{{ end }}
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            7,
				value:           `{{ if .Values.usePin }}letsencrypt{{ else }}{{ .Values.customIssuer }}{{ end }}`,
			}},
		},
		{
			name: "only the offending Certificate of a multi-document file is reported",
			content: `{{- if (include "helm_lib_module_ingress_enabled" .) }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: ingress-cert
spec:
  issuerRef:
    name: {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }}
    kind: ClusterIssuer
{{- end }}
{{- if (include "helm_lib_module_gateway_enabled" .) }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}
    kind: ClusterIssuer
{{- end }}
`,
			expected: []issuerFinding{{
				certificateName: "gateway-cert",
				line:            20,
				value:           `{{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}`,
			}},
		},
		{
			name: "gateway api helper",
			content: `apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name_for_gateway_api" . }}
    kind: ClusterIssuer
`,
		},
		{
			name: "conditional letsencrypt gateway suffix",
			content: `{{- $moduleGateway := dict }}
{{- include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{- if and (eq (include "helm_lib_module_gateway_enabled" .) "true") (eq (include "helm_lib_module_https_mode" .) "CertManager") }}
{{- $issuerName := include "helm_lib_module_https_cert_manager_cluster_issuer_name" . }}
{{- if or (eq $issuerName "letsencrypt") (eq $issuerName "letsencrypt-staging") }}
  {{- $issuerName = printf "%s-gateway-%s" $issuerName $moduleGateway.name }}
{{- end }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ $issuerName }}
    kind: ClusterIssuer
{{- end }}
`,
		},
		{
			name: "letsencrypt outside Certificate objects",
			content: `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: test
  annotations:
    cert-manager.io/cluster-issuer: letsencrypt
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: test
data:
  issuer: {{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}
`,
		},
		{
			name: "letsencrypt only in comments",
			content: `{{- /* issuerRef.name used to be printf "letsencrypt-gateway-%s" */ -}}
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    # name: letsencrypt
    name: {{ include "helm_lib_module_https_cert_manager_cluster_issuer_name_for_gateway_api" . }} # not letsencrypt
    kind: ClusterIssuer
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, findHardcodedLetsencryptIssuers(tt.content))
		})
	}
}

func TestCertificateGatewayIssuerRule_DistinguishesPinFromResolvedIssuer(t *testing.T) {
	const (
		file          = "templates/pinned.yaml"
		defaultIssuer = "letsencrypt-gateway-main"
		template      = "apiVersion: cert-manager.io/v1\nkind: Certificate\nmetadata: {name: "
		issuerRef     = "}\nspec:\n  issuerRef:\n    kind: ClusterIssuer\n    name: "
		conditional   = `{{ $issuerName := include "issuer.base" . }}` + "\n" + template + "conditional" + issuerRef +
			`{{ if or (eq $issuerName "letsencrypt") (eq $issuerName "letsencrypt-staging") }}{{ printf "%s-gateway-main" $issuerName }}{{ else }}{{ $issuerName }}{{ end }}` + "\n"
	)

	files := map[string]string{
		file:                         template + "pinned" + issuerRef + defaultIssuer + "\n",
		"templates/configured.yaml":  template + "configured" + issuerRef + `{{ include "issuer.name" . | quote }}` + "\n",
		"templates/conditional.yaml": conditional,
		"templates/_helpers.tpl": `{{ define "issuer.name" }}{{ default "` + defaultIssuer + `" .Values.customIssuer }}{{ end }}` +
			`{{ define "issuer.base" }}{{ default "letsencrypt" .Values.customIssuer }}{{ end }}`,
	}

	for _, tc := range []struct{ name, custom, expected string }{
		{"built-in fallback", "", defaultIssuer},
		{"custom override", "company-ca", "company-ca"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := renderedTemplateTextModule(t, files, map[string]any{"customIssuer": tc.custom})
			certs := collectStoreObjectsByKind(m, "Certificate")
			require.Len(t, certs, 3)

			resolved := make(map[string]string, len(certs))
			for _, cert := range certs {
				issuer, found, err := unstructured.NestedString(cert.Unstructured.Object, "spec", "issuerRef", "name")
				require.NoError(t, err)
				require.True(t, found)

				resolved[cert.Unstructured.GetName()] = issuer
			}

			require.Equal(t, map[string]string{"pinned": defaultIssuer, "configured": tc.expected, "conditional": tc.expected}, resolved)

			errs := errors.NewLintRuleErrorsList()
			NewCertificateGatewayIssuerRule(nil, m, errs).Check(t.Context())
			found := errs.GetErrors()
			require.Len(t, found, 1, "only the pinned template ignores the configured issuer")
			require.Equal(t, file, found[0].FilePath)
			require.Equal(t, defaultIssuer, found[0].ObjectValue)
		})
	}
}

func TestCertificateGatewayIssuerRule_Check(t *testing.T) {
	const forbidden = `{{- $moduleGateway := dict }}
{{- if $moduleGateway }}
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: gateway-cert
spec:
  issuerRef:
    name: {{ printf "letsencrypt-gateway-%s" $moduleGateway.name }}
    kind: ClusterIssuer
{{- end }}
`

	tests := []struct {
		name          string
		templateFiles map[string]string
		excludeRules  []pkg.KindRuleExclude
		expectedFiles []string
	}{
		{
			name: "checks hidden module templates but not ignored files or dependencies",
			templateFiles: map[string]string{
				".helmignore":                                    "/templates/ignored.yaml\n",
				"templates/ignored.yaml":                         forbidden,
				"templates/certificate.yaml":                     forbidden,
				"charts/site/Chart.yaml":                         "apiVersion: v2\nname: site\nversion: 1.0.0\n",
				"charts/site/templates/gateway/certificate.yaml": forbidden,
			},
			expectedFiles: []string{"templates/certificate.yaml"},
		},
		{
			name: "skips excluded certificate",
			templateFiles: map[string]string{
				"templates/certificate.yaml": forbidden,
			},
			excludeRules:  []pkg.KindRuleExclude{{Kind: "Certificate", Name: "gateway-cert"}},
			expectedFiles: nil,
		},
		{
			name:          "module without templates",
			templateFiles: map[string]string{"openapi/values.yaml": forbidden},
			expectedFiles: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := modules.LoadModuleAsChart("my-module", writeTemplatesModule(t, tt.templateFiles))
			require.NoError(t, err)
			m := templateTextModule(t, nil)
			m.GetChartMock.Return(c)
			renderTemplateTextModule(t, m, nil)
			require.Empty(t, m.GetStorage())

			errorList := errors.NewLintRuleErrorsList()
			NewCertificateGatewayIssuerRule(tt.excludeRules, m, errorList).Check(t.Context())

			errs := errorList.GetErrors()
			require.Len(t, errs, len(tt.expectedFiles))

			for i, expectedFile := range tt.expectedFiles {
				assert.Equal(t, expectedFile, errs[i].FilePath)
				assert.Equal(t, CertificateGatewayIssuerRuleName, errs[i].RuleID)
				assert.Equal(t, "kind = Certificate ; name = gateway-cert", errs[i].ObjectID)
				assert.Equal(t, 9, errs[i].LineNumber)
				assert.Contains(t, errs[i].Text, "pinned to the letsencrypt ClusterIssuer")
				assert.Contains(t, errs[i].Text, gatewayAPIClusterIssuerHelper)
			}
		})
	}
}
