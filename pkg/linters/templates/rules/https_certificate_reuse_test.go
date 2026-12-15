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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"helm.sh/helm/v3/pkg/releaseutil"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestHTTPSCertificateReuseRule_Check(t *testing.T) {
	const ingressUsingSharedSecret = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
spec:
  tls:
    - secretName: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls") }}
`

	const ingressNoSecretRef = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
`

	const httprouteLinkedToSharedSecret = `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  hostnames:
    - dashboard.example.com
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls" "my-module-httproute-tls") }}
`

	const copyShared = `{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-ingress-tls") }}
`

	const copyOverride = `{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-httproute-tls") }}
`

	tests := []struct {
		name          string
		templateFiles map[string]string
		storageKinds  []string
		exclude       []pkg.StringRuleExclude
		wantCount     int
		wantContains  []string
		wantLines     []int
	}{
		{
			name: "passes the canonical correct usage: copied once, ingress plain, gateway linked",
			templateFiles: map[string]string{
				"templates/ingress.yaml":            ingressUsingSharedSecret,
				"templates/custom-certificate.yaml": copyShared,
				"templates/httproute.yaml":          httprouteLinkedToSharedSecret,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    0,
		},
		{
			// Real-world reproduction: templates/httproute.yaml bundles the
			// HTTPRoute together with the cert-manager Certificate that
			// feeds it, separated by "---". The Certificate's own secretName
			// legitimately uses the plain form (it names a NEW target secret
			// for cert-manager, not an existing shared one) and must not be
			// classified as "the Gateway API flow's own TLS secret
			// reference" just because the file also contains a HTTPRoute.
			name: "passes a plain-form reference inside a Certificate document bundled with a HTTPRoute",
			templateFiles: map[string]string{
				"templates/ingress.yaml":            ingressUsingSharedSecret,
				"templates/custom-certificate.yaml": copyShared,
				"templates/httproute.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls" "my-module-httproute-tls") }}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: dashboard-httproute
spec:
  secretName: {{ include "helm_lib_module_https_secret_name" (list . "my-module-httproute-tls") }}
`,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    0,
		},
		{
			name: "flags the copied override even without a literal base copy",
			templateFiles: map[string]string{
				"templates/ingress.yaml":            ingressUsingSharedSecret,
				"templates/custom-certificate.yaml": copyOverride,
				"templates/httproute.yaml":          httprouteLinkedToSharedSecret,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    1,
			wantContains: []string{
				"my-module-httproute-tls", "my-module-ingress-tls",
				"helm_lib_module_https_secret_name", "Gateway-API-specific override",
			},
			wantLines: []int{1},
		},
		{
			name: "flags a secret prefix copied by two separate copy calls",
			templateFiles: map[string]string{
				"templates/ingress.yaml":       ingressUsingSharedSecret,
				"templates/custom-cert-a.yaml": copyShared,
				"templates/custom-cert-b.yaml": copyShared,
				"templates/httproute.yaml":     httprouteLinkedToSharedSecret,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    1,
			wantContains: []string{"my-module-ingress-tls", "more than one", "only one copy is needed"},
		},
		{
			name: "flags a HTTPRoute reference using the plain form instead of the two-prefix form",
			templateFiles: map[string]string{
				"templates/ingress.yaml":            ingressUsingSharedSecret,
				"templates/custom-certificate.yaml": copyShared,
				"templates/httproute.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "my-module-httproute-tls") }}
`,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    1,
			wantContains: []string{"my-module-httproute-tls", "plain form", "extended form"},
		},
		{
			name: "flags a ListenerSet reference using the plain form (real-world istio/api-proxy reproduction)",
			templateFiles: map[string]string{
				"templates/ingress.yaml": ingressNoSecretRef,
				"templates/custom-certificate.yaml": `{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "istio-ingress-tls") }}
{{ $moduleGateway := dict }}
{{ include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{ if $moduleGateway }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "istio-httproute-tls") }}
{{ if .Values.istio.multicluster.enabled }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "api-proxy-httproute-tls") }}
{{ end }}
{{ end }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "api-proxy-ingress-tls") }}
`,
				"templates/listenerset.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: istio
spec:
  listeners:
  - tls:
      certificateRefs:
      - name: {{ include "helm_lib_module_https_secret_name" (list . "istio-httproute-tls") }}
`,
				"templates/multicluster/api-proxy/listenerset.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: api-proxy
spec:
  listeners:
  - tls:
      certificateRefs:
      - name: {{ include "helm_lib_module_https_secret_name" (list . "api-proxy-httproute-tls") }}
`,
			},
			storageKinds: []string{"Ingress", "ListenerSet"},
			// Both signals fire here, at four distinct locations: the two
			// ListenerSet references using the plain form (check 3), and the
			// two "-httproute-tls" copies flagged separately by the naming
			// convention check (check 5), since it can't tell they're the
			// same underlying problem as the bad references above.
			wantCount: 4,
			wantContains: []string{
				"istio-httproute-tls", "api-proxy-httproute-tls", "plain form", "extended form",
				"naming convention",
			},
		},
		{
			name: "flags per-stem duplicate copies from the copy calls alone, with no secret_name reference anywhere",
			templateFiles: map[string]string{
				"templates/ingress.yaml": ingressNoSecretRef,
				// The Gateway API flow exists, it just references no secret name.
				"templates/httproute.yaml": "apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata:\n  name: x\n",
				"templates/custom-certificate.yaml": `{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "istio-ingress-tls") }}
{{ $moduleGateway := dict }}
{{ include "helm_lib_module_gateway" (list . $moduleGateway) }}
{{ if $moduleGateway }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "istio-httproute-tls") }}
{{ if .Values.istio.multicluster.enabled }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "api-proxy-httproute-tls") }}
{{ end }}
{{ end }}
{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-istio" "api-proxy-ingress-tls") }}
`,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    2,
			wantContains: []string{
				"istio-httproute-tls", "istio-ingress-tls", "naming convention",
				"api-proxy-httproute-tls", "api-proxy-ingress-tls",
			},
		},
		{
			// The rule used to also flag a HTTPRoute link whose base didn't
			// match any prefix an Ingress file referenced, but that produced
			// false positives when a module's Ingress and Gateway API
			// manifests for the same logical certificate live in separate
			// directories the rule doesn't otherwise correlate — removed.
			name: "passes a HTTPRoute link whose base the Ingress flow never references",
			templateFiles: map[string]string{
				"templates/ingress.yaml":            ingressUsingSharedSecret,
				"templates/custom-certificate.yaml": copyShared,
				"templates/httproute.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "some-other-secret" "some-other-secret-httproute") }}
`,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    0,
		},
		{
			name: "flags an Ingress reference using the two-prefix form",
			templateFiles: map[string]string{
				"templates/ingress.yaml": `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
spec:
  tls:
    - secretName: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls" "my-module-httproute-tls") }}
`,
				"templates/custom-certificate.yaml": copyShared,
				"templates/httproute.yaml":          httprouteLinkedToSharedSecret,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			wantCount:    1,
			wantContains: []string{"my-module-ingress-tls", "plain form", "no Gateway-API-specific override"},
		},
		{
			name: "passes two unrelated certificates, each copied once and correctly linked, for two different services",
			templateFiles: map[string]string{
				"templates/dex/ingress.yaml": `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dex
spec:
  tls:
    - secretName: {{ include "helm_lib_module_https_secret_name" (list . "ingress-tls") }}
`,
				"templates/kubeconfig-generator/ingress.yaml": `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: kubeconfig
spec:
  tls:
    - secretName: {{ include "helm_lib_module_https_secret_name" (list . "kubeconfig-ingress-tls") }}
`,
				"templates/custom-certificate.yaml": `{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-user-authn" "ingress-tls") }}
`,
				"templates/kubeconfig-generator/custom-certificate.yaml": `{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-user-authn" "kubeconfig-ingress-tls") }}
`,
				"templates/listenerset.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: user-authn
spec:
  listeners:
  - tls:
      certificateRefs:
      - name: {{ include "helm_lib_module_https_secret_name" (list . "ingress-tls" "httproute-tls") }}
  - tls:
      certificateRefs:
      - name: {{ include "helm_lib_module_https_secret_name" (list . "kubeconfig-ingress-tls" "kubeconfig-httproute-tls") }}
`,
			},
			storageKinds: []string{"Ingress", "ListenerSet"},
			wantCount:    0,
		},

		{
			name: "an excluded file is skipped even though it copies the duplicate certificate",
			templateFiles: map[string]string{
				"templates/ingress.yaml":            ingressUsingSharedSecret,
				"templates/custom-certificate.yaml": copyShared + copyOverride,
				"templates/httproute.yaml":          httprouteLinkedToSharedSecret,
			},
			storageKinds: []string{"Ingress", "HTTPRoute"},
			exclude:      []pkg.StringRuleExclude{"templates/custom-certificate.yaml"},
			wantCount:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			module := templatesMockModule(t, tt.templateFiles, tt.storageKinds...)

			errorList := errors.NewLintRuleErrorsList()
			NewHTTPSCertificateReuseRule(tt.exclude, nil, module, errorList).Check(t.Context())

			errs := errorList.GetErrors()
			require.Len(t, errs, tt.wantCount)

			for _, want := range tt.wantContains {
				found := false

				for i := range errs {
					if containsStr(errs[i].Text, want) {
						found = true
						break
					}
				}

				require.Truef(t, found, "expected a finding containing %q, got %+v", want, errs)
			}

			for i, wantLine := range tt.wantLines {
				if i < len(errs) {
					require.Equalf(t, wantLine, errs[i].LineNumber, "unexpected line for finding %d: %s", i, errs[i].Text)
				}
			}
		})
	}
}

func TestHTTPSCertificateReuseRule_RequiresBothRenderedFlows(t *testing.T) {
	const (
		path       = "templates/custom-certificate.yaml"
		copyShared = `{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-ingress-tls") }}` + "\n"
	)

	manifest := func(kind string) string {
		apiVersion := map[string]string{IngressKind: "networking.k8s.io/v1", HTTPRouteKind: "gateway.networking.k8s.io/v1", ListenerSetKind: "gateway.networking.k8s.io/v1", "Deployment": "apps/v1"}[kind]
		return fmt.Sprintf("apiVersion: %s\nkind: %q # optional\nmetadata: {name: web}\n", apiVersion, kind)
	}

	for _, tc := range []struct {
		name                       string
		sourceKinds, renderedKinds []string
	}{
		{"both flows rendered", nil, []string{IngressKind, HTTPRouteKind}},
		{"rendered Ingress and hidden ListenerSet", []string{ListenerSetKind}, []string{IngressKind}},
		{"hidden Ingress and rendered HTTPRoute", []string{IngressKind}, []string{HTTPRouteKind}},
		{"both flows hidden with unrelated rendered object", []string{IngressKind, HTTPRouteKind}, []string{"Deployment"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				path:                     copyShared + copyShared,
				"templates/_helpers.tpl": `{{ define "helm_lib_module_https_copy_custom_certificate" }}{{ end }}`,
				"templates/extra.yaml":   `{{ .Values.extraManifests }}`,
			}
			for _, kind := range tc.sourceKinds {
				files["templates/"+kind+".yaml"] = "{{ if .Values.publish }}\n" + manifest(kind) + "{{ end }}\n"
			}

			var extra []string
			for _, kind := range tc.renderedKinds {
				extra = append(extra, manifest(kind))
			}

			m := renderedTemplateTextModule(t, files, map[string]any{"publish": false, "extraManifests": strings.Join(extra, "---\n")})

			storage := m.GetStorage()
			renderedKinds := make([]string, 0, len(storage))

			for idx := range storage {
				renderedKinds = append(renderedKinds, idx.Kind)
			}

			require.ElementsMatch(t, tc.renderedKinds, renderedKinds)

			errs := errors.NewLintRuleErrorsList()
			NewHTTPSCertificateReuseRule(nil, nil, m, errs).Check(t.Context())
			found := errs.GetErrors()

			if len(tc.renderedKinds) == 1 {
				require.Empty(t, found, "a source-only kind cannot activate the rule")
				return
			}

			require.Len(t, found, 1)
			require.Equal(t, "my-module-ingress-tls", found[0].ObjectValue)
			require.Equal(t, path, found[0].FilePath)
			require.Equal(t, 2, found[0].LineNumber)
			require.Contains(t, found[0].Text, "also at "+path+":1")
		})
	}
}

func TestHTTPSCertificateReuseRule_OnlyDirectComparableCopies(t *testing.T) {
	const (
		copyCall = `{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "shared") }}` + "\n"
		otherNS  = `{{ include "helm_lib_module_https_copy_custom_certificate" (list . "other" "shared") }}` + "\n"
		checksum = `{{ include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "shared") | sha256sum }}` + "\n"
	)

	for _, tc := range []struct{ name, source string }{
		{"distinct namespaces", copyCall + otherNS},
		{"checksum is not a copy", copyCall + checksum},
		{"comment and unused definition are not copies", copyCall + "{{/*\n" + copyCall + "*/}}\n{{ define \"unused\" }}\n" + copyCall + "{{ end }}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := templatesMockModule(t, map[string]string{"templates/copies.yaml": tc.source}, IngressKind, ListenerSetKind)
			errs := errors.NewLintRuleErrorsList()
			NewHTTPSCertificateReuseRule(nil, nil, m, errs).Check(t.Context())
			require.Empty(t, errs.GetErrors())
		})
	}
}

// Model the public lib_helm naming and copy contract, not its runtime lookup.
const certificateReuseTLSHelpers = `{{ define "helm_lib_module_https_secret_name" -}}
{{- if eq (index . 0).Values.mode "CustomCertificate" -}}
{{- printf "%s-customcertificate" (index . 1) -}}
{{- else if eq (len .) 3 -}}
{{- index . 2 -}}
{{- else -}}
{{- index . 1 -}}
{{- end -}}
{{- end }}
{{ define "helm_lib_module_https_copy_custom_certificate" -}}
{{- if eq (index . 0).Values.mode "CustomCertificate" }}
---
apiVersion: v1
kind: Secret
metadata: {name: {{ printf "%s-customcertificate" (index . 2) }}, namespace: {{ index . 1 }}}
{{ end }}
{{- end }}`

func TestHTTPSCertificateReuseRule_ReportsCopiesThatCanRenderTogether(t *testing.T) {
	const (
		path             = "templates/copies.yaml"
		copyCall         = `{{- include "helm_lib_module_https_copy_custom_certificate" (list $ "d8-my-module" "shared") }}` + "\n"
		copyAtColumnZero = `{{ if .Values.first }}
  {{ include "helm_lib_module_https_copy_custom_certificate" (list $ "d8-my-module" "shared") | nindent 0 }}
{{ end }}
`
	)

	arms := func(condition string) string {
		return "{{ if " + condition + " }}\n" + copyCall + "{{ else }}\n" + copyCall + "{{ end }}\n"
	}

	for _, tc := range []struct {
		name, source string
		first, later int
	}{
		{name: "opposite arms outside a loop", source: arms(".Values.first")},
		{name: "range body and its own else are exclusive", source: "{{ range .Values.flags }}\n{{ if . }}\n" + copyCall + "{{ end }}\n{{ else }}\n" + copyCall + "{{ end }}\n"},
		{"opposite arms on separate iterations", "{{ range .Values.flags }}\n" + arms(".") + "{{ end }}\n", 3, 5},
		{"second call strips its indentation", copyCall + "  " + copyCall, 1, 2},
		{"indented call uses nindent zero", copyCall + copyAtColumnZero, 1, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"templates/_helpers.tpl":  certificateReuseTLSHelpers,
				"templates/ingress.yaml":  contextDashboardIngress,
				"templates/listener.yaml": webListenerSetHeader + webHTTPSListener,
				path:                      tc.source,
			}
			// Use the render without copies for the linter's store: the store rejects duplicate identities.
			values := map[string]any{"mode": "CertManager", "first": true, "flags": []bool{true, false}}
			m := renderedTemplateTextModule(t, files, values)
			require.Len(t, collectStoreObjectsByKind(m, IngressKind), 1)
			require.Len(t, collectStoreObjectsByKind(m, ListenerSetKind), 1)

			values["mode"] = "CustomCertificate"
			chart := m.GetChart()
			rv, err := chartutil.ToRenderValues(chart, values, chartutil.ReleaseOptions{}, chartutil.DefaultCapabilities)
			require.NoError(t, err)
			manifests, err := engine.Render(chart, rv)
			require.NoError(t, err)

			copies := releaseutil.SplitManifests(manifests[chart.Name()+"/"+path])

			wantCopies := 1
			if tc.later > 0 {
				wantCopies = 2
			}

			require.Len(t, copies, wantCopies)

			for _, manifest := range copies {
				require.YAMLEq(t, "apiVersion: v1\nkind: Secret\nmetadata: {name: shared-customcertificate, namespace: d8-my-module}", manifest)
			}

			errs := errors.NewLintRuleErrorsList()
			NewHTTPSCertificateReuseRule(nil, nil, m, errs).Check(t.Context())

			findings := errs.GetErrors()
			if tc.later == 0 {
				require.Empty(t, findings)
				return
			}

			require.Len(t, findings, 1, "both copy calls can emit the same Secret")
			require.Equal(t, path, findings[0].FilePath)
			require.Equal(t, tc.later, findings[0].LineNumber)
			require.Equal(t, "shared", findings[0].ObjectValue)
			require.Contains(t, findings[0].Text, fmt.Sprintf("also at %s:%d", path, tc.first))
		})
	}
}

func TestHTTPSCertificateReuseRule_ReportsPlainGatewayReferenceAcrossYAMLLayouts(t *testing.T) {
	const (
		path   = "templates/listener.yaml"
		plain  = `{{ include "helm_lib_module_https_secret_name" (list . "shared") }}`
		linked = `{{ include "helm_lib_module_https_secret_name" (list . "shared" "gateway") }}`
		header = webListenerSetHeader + `    - name: https
      protocol: HTTPS
      port: 443
      tls:
`
		nameField = "        certificateRefs:\n        - name: "
	)

	// A non-TLS name using the exact same helper is not another TLS reference.
	listener := strings.Replace(header, "parentRef: {name: default,", "parentRef: {name: "+plain+",", 1)

	for _, tc := range []struct {
		name, source, renderedSecret string
		line                         int
	}{
		{"inline block value", listener + nameField + plain + "\n", "shared", 13},
		{"flow mapping", listener + "        certificateRefs: [{name: " + plain + "}]\n", "shared", 12},
		{"value on next line", listener + "        certificateRefs:\n        - name:\n            " + plain + "\n", "shared", 14},
		{"conditional TLS value", listener + nameField + "{{ if .Values.usePlain }}" + plain + "{{ else }}" + linked + "{{ end }}\n", "gateway", 13},
		{"alternative ListenerSet bodies", "{{ if .Values.usePlain }}\n" + listener + nameField + plain + "\n{{ else }}\n" + listener + nameField + linked + "\n{{ end }}\n", "gateway", 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := renderedTemplateTextModule(t, map[string]string{
				"templates/_helpers.tpl": certificateReuseTLSHelpers,
				"templates/ingress.yaml": contextDashboardIngress,
				path:                     tc.source,
			}, map[string]any{"mode": "CertManager", "usePlain": false})
			sets := collectStoreObjectsByKind(m, ListenerSetKind)
			require.Len(t, sets, 1)
			require.Len(t, collectStoreObjectsByKind(m, IngressKind), 1)

			listeners, ok, err := unstructured.NestedSlice(sets[0].Unstructured.Object, "spec", "listeners")
			require.NoError(t, err)
			require.True(t, ok)
			require.Len(t, listeners, 1)
			refs, ok, err := unstructured.NestedSlice(listeners[0].(map[string]any), "tls", "certificateRefs")
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, []any{map[string]any{"name": tc.renderedSecret}}, refs)

			errs := errors.NewLintRuleErrorsList()
			NewHTTPSCertificateReuseRule(nil, nil, m, errs).Check(t.Context())
			findings := errs.GetErrors()
			require.Len(t, findings, 1, "report the plain TLS helper call even when Helm renders the linked alternative")
			require.Equal(t, path, findings[0].FilePath)
			require.Equal(t, tc.line, findings[0].LineNumber)
			require.Equal(t, "shared", findings[0].ObjectValue)
			require.Contains(t, findings[0].Text, "plain form")
		})
	}
}

func TestHTTPSCertificateReuseRule_DirectoryExclusion(t *testing.T) {
	module := templatesMockModule(t, map[string]string{
		"templates/ingress.yaml": `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
spec:
  tls:
    - secretName: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls") }}
`,
		"templates/vendor/custom-certificate.yaml": `{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-ingress-tls") }}
{{- include "helm_lib_module_https_copy_custom_certificate" (list . "d8-my-module" "my-module-httproute-tls") }}
`,
		"templates/httproute.yaml": `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: dashboard
spec:
  tls:
    secretRef:
      name: {{ include "helm_lib_module_https_secret_name" (list . "my-module-ingress-tls" "my-module-httproute-tls") }}
`,
	}, "Ingress", "HTTPRoute")

	errorList := errors.NewLintRuleErrorsList()
	NewHTTPSCertificateReuseRule(
		nil,
		[]pkg.DirectoryRuleExclude{"templates/vendor/"},
		module,
		errorList,
	).Check(t.Context())

	require.Empty(t, errorList.GetErrors())
}
