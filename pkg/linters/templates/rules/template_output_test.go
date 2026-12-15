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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/storage"
)

const testIngressAnnotationsVersionHelper = `{{ define "helm_lib_module_ingress_nginx_annotations_version_ge" }}{{ if semverCompare (printf ">=%s" (index . 1)) (index . 0).Values.global.discovery.ingressNginxAnnotationsVersion }}true{{ end }}{{ end }}`

func TestIngressRuleLegacySnippetReplacedUnderVersionGuard(t *testing.T) {
	const annotations = `{{ if include "helm_lib_module_ingress_nginx_annotations_version_ge" (list $ "1.3.0") }}
    example.com/supported: "enabled"
{{ else }}
    nginx.ingress.kubernetes.io/configuration-snippet: "value"
{{ end }}
`

	for _, tc := range []struct{ version, key, value string }{
		{"1.2.9", configurationSnippetAnnotation, "value"},
		{"1.3.0", "example.com/supported", "enabled"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			m := renderedTemplateTextModule(t, map[string]string{
				"templates/_helpers.tpl": testIngressAnnotationsVersionHelper,
				ingressTemplatePath:      ingressTemplate(annotations),
			}, ingressAnnotationsVersionValues(tc.version))
			obj, ok := m.GetStorage()[storage.ResourceIndex{Kind: IngressKind, Name: "test"}]
			require.True(t, ok)
			require.Equal(t, map[string]string{tc.key: tc.value}, obj.Unstructured.GetAnnotations())
			require.Empty(t, checkIngressSnippets(t, m))
		})
	}
}

func TestIngressRuleConditionalRedirectVersionFallback(t *testing.T) {
	const annotations = `{{ if include "helm_lib_module_ingress_nginx_annotations_version_ge" (list $ "1.3.1") }}
    nginx.ingress.kubernetes.io/conditional-redirect: |
      301 path /login https://grafana.example.com query
      301 host prometheus.example.com https://grafana.example.com request-uri
{{ else }}
    nginx.ingress.kubernetes.io/configuration-snippet: |
      if ($host = 'prometheus.example.com') { return 301 https://grafana.example.com$request_uri; }
    nginx.ingress.kubernetes.io/server-snippet: |
      location = /login { return 301 https://grafana.example.com$is_args$args; }
{{ end }}
`

	for _, tc := range []struct {
		version string
		want    map[string]string
	}{
		{"v1.3.0", map[string]string{
			configurationSnippetAnnotation:           "if ($host = 'prometheus.example.com') { return 301 https://grafana.example.com$request_uri; }\n",
			nginxAnnotationPrefix + "server-snippet": "location = /login { return 301 https://grafana.example.com$is_args$args; }\n",
		}},
		{"v1.3.1", map[string]string{
			nginxAnnotationPrefix + "conditional-redirect": "301 path /login https://grafana.example.com query\n301 host prometheus.example.com https://grafana.example.com request-uri\n",
		}},
	} {
		t.Run(tc.version, func(t *testing.T) {
			m := renderedTemplateTextModule(t, map[string]string{
				"templates/_helpers.tpl": testIngressAnnotationsVersionHelper,
				ingressTemplatePath:      ingressTemplate(annotations),
			}, ingressAnnotationsVersionValues(tc.version))
			obj, ok := m.GetStorage()[storage.ResourceIndex{Kind: IngressKind, Name: "test"}]
			require.True(t, ok)
			require.Equal(t, tc.want, obj.Unstructured.GetAnnotations())
			require.Empty(t, checkIngressSnippets(t, m))
		})
	}
}

func ingressAnnotationsVersionValues(version string) map[string]any {
	return map[string]any{"global": map[string]any{"discovery": map[string]any{"ingressNginxAnnotationsVersion": version}}}
}

func TestIngressRuleUnusedIngressDefinitionBeforeConfigMap(t *testing.T) {
	const source = `{{ define "app.unusedIngress" }}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: unused}
{{ end }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: config
  annotations:
    nginx.ingress.kubernetes.io/configuration-snippet: "value"
`

	m := renderedTemplateTextModule(t, map[string]string{
		"templates/config.yaml": source,
	}, nil)
	require.Len(t, m.GetStorage(), 1)
	obj, ok := m.GetStorage()[storage.ResourceIndex{Kind: "ConfigMap", Name: "config"}]
	require.True(t, ok)
	require.Equal(t, "value", obj.Unstructured.GetAnnotations()[configurationSnippetAnnotation])
	require.Empty(t, checkIngressSnippets(t, m))
}
