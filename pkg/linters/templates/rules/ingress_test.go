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
	"path/filepath"
	"strings"
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	ingressTemplatePath            = "templates/ingress.yaml"
	configurationSnippetAnnotation = nginxAnnotationPrefix + "configuration-snippet"
	snippetValue                   = "proxy_set_header X-Test value;"
)

var snippetAnnotations = []string{
	configurationSnippetAnnotation,
	nginxAnnotationPrefix + "server-snippet",
	nginxAnnotationPrefix + "auth-snippet",
	nginxAnnotationPrefix + "modsecurity-snippet",
	nginxAnnotationPrefix + "stream-snippet",
}

func TestIngressRuleReportsUnguardedSnippetAnnotations(t *testing.T) {
	type snippetCase struct{ name, annotation, kind string }

	cases := make([]snippetCase, 0, len(snippetAnnotations)+1)
	for _, annotation := range snippetAnnotations {
		cases = append(cases, snippetCase{annotation, annotation, "kind: Ingress"})
	}

	cases = append(cases, snippetCase{"multiline kind", configurationSnippetAnnotation, "kind:\n  Ingress"})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			annotation := tc.annotation
			source := strings.Replace(ingressTemplate(annotationLine(annotation, snippetValue)), "kind: Ingress", tc.kind, 1)
			m := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, nil)
			ingresses := collectStoreObjectsByKind(m, IngressKind)
			require.Len(t, ingresses, 1)
			require.Equal(t, snippetValue, ingresses[0].Unstructured.GetAnnotations()[annotation])

			findings := checkIngressSnippets(t, m)
			require.Len(t, findings, 1)
			assert.Equal(t, ingressTemplatePath, findings[0].FilePath)
			assert.Equal(t, pkg.Error, findings[0].Level)
			assert.Equal(t, annotation, findings[0].ObjectValue)
			assert.Contains(t, findings[0].Text, snippetAnnotationsDocsURL)
		})
	}
}

func TestIngressRuleAcceptsGuardedSnippetAnnotations(t *testing.T) {
	conditions := []string{
		fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0"),
		fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, "1.4.2"),
		fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, "v1.3.0"),
		fmt.Sprintf(`{{- if include %q (list $context %q) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0"),
		fmt.Sprintf(`{{- if include %q (list .Values %q) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0"),
		fmt.Sprintf(`{{- if not (include %q (list $ %q)) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0"),
		fmt.Sprintf(`{{- if and (include %q (list $ %q)) (eq .Values.foo "bar") }}`, ingressNginxAnnotationsVersionHelper, "1.5.0"),
	}

	for _, condition := range conditions {
		t.Run(condition, func(t *testing.T) {
			findings := runIngressRule(t,
				ingressTemplate(
					condition+"\n"+
						annotationLine(configurationSnippetAnnotation, snippetValue)+
						"{{- end }}\n",
				),
				nil, nil,
			)

			assert.Empty(t, findings)
		})
	}
}

func TestIngressRuleAcceptsSnippetInGuardedElseBranch(t *testing.T) {
	condition := fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0")

	findings := runIngressRule(t,
		ingressTemplate(
			condition+"\n"+
				"    "+nginxAnnotationPrefix+"proxy-ssl-use-controller-certificate: \"true\"\n"+
				"{{- else }}\n"+
				annotationLine(configurationSnippetAnnotation, snippetValue)+
				"{{- end }}\n",
		),
		nil, nil,
	)

	assert.Empty(t, findings)
}

func TestIngressRuleAcceptsSnippetInElseBranchWithContextVariable(t *testing.T) {
	template := `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  annotations:
  {{- if include "helm_lib_module_ingress_nginx_annotations_version_ge" (list $context "1.3.0") }}
    nginx.ingress.kubernetes.io/ingress-nginx-hsts: "true"
  {{- else }}
    nginx.ingress.kubernetes.io/configuration-snippet: |-
      {{- include "helm_lib_module_ingress_configuration_snippet" $ | nindent 6 }}
  {{- end }}
  name: test
`

	findings := runIngressRule(t, template, nil, nil)

	assert.Empty(t, findings)
}

func TestIngressRuleAcceptsSnippetNestedInGuardedBlock(t *testing.T) {
	condition := fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0")

	findings := runIngressRule(t,
		ingressTemplate(
			condition+"\n"+
				"{{- with .Values.foo }}\n"+
				annotationLine(configurationSnippetAnnotation, snippetValue)+
				"{{- end }}\n"+
				"{{- end }}\n",
		),
		nil, nil,
	)

	assert.Empty(t, findings)
}

func TestIngressRuleRejectsInvalidGuardVersions(t *testing.T) {
	for _, version := range []string{"1.2.9", "1.3.0-rc.1", "not-a-version"} {
		t.Run(version, func(t *testing.T) {
			condition := fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, version)

			findings := runIngressRule(t,
				ingressTemplate(
					condition+"\n"+
						annotationLine(configurationSnippetAnnotation, snippetValue)+
						"{{- end }}\n",
				),
				nil, nil,
			)

			require.Len(t, findings, 1)
			assert.Contains(t, findings[0].Text, "discouraged to use in DKP modules")
		})
	}
}

func TestIngressRuleReportsOnlyUnguardedOccurrences(t *testing.T) {
	condition := fmt.Sprintf(`{{- if include %q (list $ %q) }}`, ingressNginxAnnotationsVersionHelper, "1.3.0")
	serverSnippet := nginxAnnotationPrefix + "server-snippet"

	findings := runIngressRule(t,
		ingressTemplate(
			condition+"\n"+
				annotationLine(configurationSnippetAnnotation, snippetValue)+
				"{{- end }}\n"+
				annotationLine(serverSnippet, "return 200;"),
		),
		nil, nil,
	)

	require.Len(t, findings, 1)
	assert.Contains(t, findings[0].Text, serverSnippet)
}

func TestIngressRuleReportsSnippetInElseAfterBlockScalar(t *testing.T) {
	source := ingressTemplate(`{{ if .Values.showNote }}
    example.com/note: |
      nginx.ingress.kubernetes.io/server-snippet: example text, not an annotation
{{ else }}
      ` + configurationSnippetAnnotation + `: "` + snippetValue + `"
{{ end }}
`)
	m := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, map[string]any{"showNote": false})
	ingresses := collectStoreObjectsByKind(m, IngressKind)
	require.Len(t, ingresses, 1)
	require.Equal(t, map[string]string{configurationSnippetAnnotation: snippetValue}, ingresses[0].Unstructured.GetAnnotations())

	findings := checkIngressSnippets(t, m)
	require.Len(t, findings, 1, "the else arm emits an unguarded snippet; text inside the other arm's scalar is not an annotation")
	assert.Equal(t, ingressTemplatePath, findings[0].FilePath)
	assert.Equal(t, 10, findings[0].LineNumber)
	assert.Equal(t, configurationSnippetAnnotation, findings[0].ObjectValue)
}

func TestIngressRuleIgnoresCommentedSnippetAnnotation(t *testing.T) {
	findings := runIngressRule(t,
		ingressTemplate("# "+configurationSnippetAnnotation+": value\n"),
		nil, nil,
	)

	assert.Empty(t, findings)
}

func TestIngressRuleSkipsExcludedFilesAndDirectories(t *testing.T) {
	content := ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue))

	tests := []struct {
		name        string
		files       []pkg.StringRuleExclude
		directories []pkg.DirectoryRuleExclude
	}{
		{
			name:  "excluded file",
			files: []pkg.StringRuleExclude{"templates/ingress.yaml"},
		},
		{
			name:        "excluded directory",
			directories: []pkg.DirectoryRuleExclude{"templates"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			findings := runIngressRule(t, content, tt.files, tt.directories)
			assert.Empty(t, findings)
		})
	}

	t.Run("unrelated exclusion does not skip the file", func(t *testing.T) {
		findings := runIngressRule(t, content,
			[]pkg.StringRuleExclude{"templates/other.yaml"},
			[]pkg.DirectoryRuleExclude{"templates/legacy"},
		)

		require.Len(t, findings, 1)
	})
}

func TestIngressRuleSkipsExcludedIngresses(t *testing.T) {
	content := ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue))

	files := map[string]string{ingressTemplatePath: "{{- if .Values.enabled }}\n" + content + "{{- end }}\n"}

	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{"with rendered Ingress", true},
		{"without rendered Ingress", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := renderedTemplateTextModule(t, files, map[string]any{"enabled": tc.enabled})
			assert.Empty(t, checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: "test"}))
			findings := checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: "other"})
			require.Len(t, findings, 1)
			require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
		})
	}
}

func TestIngressRuleSkipsNonIngressResources(t *testing.T) {
	content := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: test
  annotations:
    ` + configurationSnippetAnnotation + `: "` + snippetValue + `"
`

	assert.Empty(t, runIngressRule(t, content, nil, nil))
}

func TestIngressRuleScansIngressThatDidNotRender(t *testing.T) {
	const path = "templates/network/ingress.yaml"

	content := "{{- if .Values.enableIngress }}\n" + ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue)) + "{{- end }}\n"
	module := mocks.NewModuleMock(minimock.NewController(t))
	module.GetChartMock.Return(chartWithTemplates(map[string]string{
		path:                            content,
		"templates/legacy/ingress.yaml": content,
		"templates/NOTES.txt":           content,
	}))

	errorList := errors.NewLintRuleErrorsList()
	NewIngressRule(nil, nil, []pkg.DirectoryRuleExclude{"templates/legacy/"}, module, errorList).Check(t.Context())

	findings := errorList.GetErrors()
	require.Len(t, findings, 1)
	assert.Equal(t, path, findings[0].FilePath)
	assert.Equal(t, 7, findings[0].LineNumber)
	assert.Contains(t, findings[0].Text, configurationSnippetAnnotation)
}

func TestIngressRuleExclusionCoversIngressThatDidNotRender(t *testing.T) {
	content := ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue))
	// With no rendered object, match the chart name and the literal suffix from the template.
	chartNamed := strings.Replace(content, "name: test", "name: {{ .Chart.Name }}-web", 1)
	require.Empty(t, runIngressRuleWithoutStorage(t, chartNamed, pkg.KindRuleExclude{Kind: "Ingress", Name: "my-module-web"}))
}

func TestIngressRuleConditionalNameExclusion(t *testing.T) {
	doc := ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue))
	doc = strings.Replace(doc, "  name: test", `{{- if .Values.legacy }}
  name: legacy
{{- else }}
  name: public
{{- end }}`, 1)
	legacy := pkg.KindRuleExclude{Kind: IngressKind, Name: "legacy"}

	for _, tc := range []struct {
		name   string
		legacy bool
	}{
		{"legacy", true},
		{"public", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: doc}, map[string]any{"legacy": tc.legacy})
			objects := module.GetStorage()
			require.Len(t, objects, 1)
			require.Contains(t, objects, storage.ResourceIndex{Kind: IngressKind, Name: tc.name})

			findings := checkIngressSnippets(t, module, legacy)
			require.Len(t, findings, 1)
			require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
		})
	}
	// Without a rendering, the first branch alone cannot justify an exclusion.
	require.Len(t, runIngressRuleWithoutStorage(t, doc, legacy), 1)
	require.Empty(t, runIngressRuleWithoutStorage(t, doc, legacy, pkg.KindRuleExclude{Kind: IngressKind, Name: "public"}))

	t.Run("only the excluded branch rendered alongside a literal sibling", func(t *testing.T) {
		template := ingressTemplate("") + "---\n" + doc
		module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: template}, map[string]any{"legacy": true})
		findings := checkIngressSnippets(t, module, legacy)
		require.Len(t, findings, 1)

		prefix, _, found := strings.Cut(template, configurationSnippetAnnotation)
		require.True(t, found, "fixture must contain the snippet annotation")
		require.Equal(t, 1+strings.Count(prefix, "\n"), findings[0].LineNumber)
	})
}

func TestIngressRuleConditionalNameScalar(t *testing.T) {
	excludes := []pkg.KindRuleExclude{{Kind: IngressKind, Name: "legacy"}}

	for _, name := range []string{
		`{{ if .Values.legacy }}legacy{{ else }}public{{ end }}`,
		`{{ .Values.legacy | ternary "legacy" "public" }}`,
	} {
		t.Run(name, func(t *testing.T) {
			doc := strings.Replace(ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue)), "name: test", "name: "+name, 1)
			module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: doc}, map[string]any{"legacy": true})
			require.Len(t, checkIngressSnippets(t, module, excludes...), 1)
		})
	}
}

func TestIngressRuleDocumentExclusions(t *testing.T) {
	legacy := strings.Replace(ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue)), "name: test", "name: legacy", 1)
	server := nginxAnnotationPrefix + "server-snippet"
	public := strings.Replace(ingressTemplate(annotationLine(server, snippetValue)), "name: test", "name: public", 1)
	dynamic := strings.Replace(legacy, "name: legacy", "name: {{ .Values.name }}", 1)
	conditionalName := `{{- $name := ternary "legacy" "public" .Values.legacy }}` + "\n" + strings.Replace(dynamic, ".Values.name", "$name", 1)
	ranged := "{{- range .Values.ingresses }}\n---\n" + strings.Replace(dynamic, ".Values.name", ".", 1) + "{{- end }}\n"
	hidden := func(doc string) string { return "{{- if .Values.hidden }}\n" + doc + "{{- end }}\n" }

	const call = `{{ include "app.ingress" . }}` + "\n"

	define := func(doc string) string { return `{{ define "app.ingress" }}` + "\n" + doc + "{{ end }}\n" }
	dynamicPublic := strings.Replace(public, "name: public", "name: {{ .Values.other }}", 1)
	legacyName := map[string]any{"name": "legacy"}
	publicWithTLS := strings.Replace(public, "spec: {}", `spec:
  tls:
    - hosts:
        {{- range .Values.tlsHosts }}
        - {{ . | quote }}
        {{- end }}`, 1)
	excludes := []pkg.KindRuleExclude{{Kind: IngressKind, Name: "legacy"}}

	for _, tc := range []struct {
		name     string
		doc      string
		values   map[string]any
		rendered []string
		want     []string
	}{
		{"mixed rendered documents", legacy + "---\n" + public, nil, []string{"legacy", "public"}, []string{server}},
		{"excluded rendered sibling cannot hide an unrendered Ingress", legacy + "---\n" + hidden(public), nil, []string{"legacy"}, []string{server}},
		{"exclude only the hidden literal sibling", public + "---\n" + hidden(legacy), nil, []string{"public"}, []string{server}},
		{"mixed hidden documents", hidden(public + "---\n" + legacy), nil, nil, []string{server}},
		{"non Ingress sibling", strings.Replace(legacy, "kind: Ingress", "kind: ConfigMap", 1) + "---\n" + public, nil, []string{"public"}, []string{server}},
		{"rendered dynamic name", dynamic, legacyName, []string{"legacy"}, nil},
		{"rendered dynamic name under double-quoted metadata", strings.Replace(dynamic, "metadata:", `"metadata":`, 1), legacyName, []string{"legacy"}, nil},
		{"rendered dynamic name under single-quoted metadata", strings.Replace(dynamic, "metadata:", `'metadata':`, 1), legacyName, []string{"legacy"}, nil},
		{"rendered dynamic name in sole whole-manifest call", define(dynamic) + call, legacyName, []string{"legacy"}, nil},
		{"unexcluded name in sole whole-manifest call", define(dynamic) + call, map[string]any{"name": "public"}, []string{"public"}, []string{configurationSnippetAnnotation}},
		{"excluded call cannot hide a sibling emitted by the helper", define(dynamic+"---\n"+hidden(dynamicPublic)) + call,
			legacyName, []string{"legacy"}, []string{configurationSnippetAnnotation, server}},
		{"excluded call cannot hide other range iterations in the helper", define(ranged) + call,
			map[string]any{"ingresses": []string{"legacy"}}, []string{"legacy"}, []string{configurationSnippetAnnotation}},
		{"legacy render cannot exclude a name variable chosen by ternary", conditionalName, map[string]any{"legacy": true}, []string{"legacy"}, []string{configurationSnippetAnnotation}},
		{"mixed instances of one dynamic document", ranged, map[string]any{"ingresses": []string{"legacy", "public"}}, []string{"legacy", "public"}, []string{configurationSnippetAnnotation}},
		{"render explained by fixed sibling", hidden(dynamic) + "---\n" + strings.Replace(public, "name: public", "name: legacy", 1), nil, []string{"legacy"}, []string{configurationSnippetAnnotation}},
		{"only possible source of rendered name", dynamic + "---\n" + hidden(public), legacyName, []string{"legacy"}, []string{server}},
		{"dynamic exclusion with a rendered public sibling", dynamic + "---\n" + public, legacyName, []string{"legacy", "public"}, []string{server}},
		{"range over public sibling TLS hosts does not repeat the Ingress", dynamic + "---\n" + publicWithTLS, map[string]any{"name": "legacy", "tlsHosts": []string{"public.example.org"}}, []string{"legacy", "public"}, []string{server}},
		{"range could also have emitted the public name", ranged + "---\n" + public, map[string]any{"ingresses": []string{"legacy"}}, []string{"legacy", "public"}, []string{configurationSnippetAnnotation, server}},
		{"unknown source of rendered name", dynamic + "---\n" + hidden(strings.Replace(public, "name: public", "name: {{ .Values.other }}", 1)), legacyName, []string{"legacy"}, []string{configurationSnippetAnnotation, server}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: tc.doc}, tc.values)

			var rendered []string

			for idx := range module.GetStorage() {
				if idx.Kind == IngressKind {
					rendered = append(rendered, idx.Name)
				}
			}

			require.ElementsMatch(t, tc.rendered, rendered)

			findings := checkIngressSnippets(t, module, excludes...)
			require.Len(t, findings, len(tc.want))

			for i, annotation := range tc.want {
				require.Equal(t, ingressTemplatePath, findings[i].FilePath)
				require.Contains(t, findings[i].Text, annotation)

				prefix, _, found := strings.Cut(tc.doc, annotation)
				require.True(t, found, "fixture must contain annotation %q", annotation)
				require.Equal(t, 1+strings.Count(prefix, "\n"), findings[i].LineNumber)
			}
		})
	}
}

func TestIngressRuleExcludedIncludeDoesNotHideSiblingSnippet(t *testing.T) {
	const (
		legacyHelper = `{{- define "my-module.legacy" -}}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: legacy
spec: {}
{{- end }}
`
		publicIngress = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: {{ .Values.publicName }}
  annotations:
    nginx.ingress.kubernetes.io/configuration-snippet: "proxy_set_header X-Test value;"
spec: {}
`
	)
	for _, tc := range []struct {
		name     string
		template string
	}{
		{"separate documents", `{{ include "my-module.legacy" . }}
---
{{- if .Values.enableExtra }}
` + publicIngress + "{{- end }}\n"},
		{"opposite branches without a document separator", `{{- if .Values.legacy }}
{{ include "my-module.legacy" . }}
{{- else }}
` + publicIngress + "{{- end }}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := templateTextModule(t, map[string]string{
				"templates/_helpers.tpl": legacyHelper,
				ingressTemplatePath:      tc.template,
			})
			legacy := renderedObject(IngressKind, "legacy", "", "")
			legacy.AbsPath = filepath.Join(module.GetPath(), ingressTemplatePath)
			module.GetStorageMock.Return(storeFrom(legacy))

			errs := errors.NewLintRuleErrorsList()
			excludes := []pkg.KindRuleExclude{{Kind: IngressKind, Name: "legacy"}}
			NewIngressRule(excludes, nil, nil, module, errs).Check(t.Context())

			findings := errs.GetErrors()
			require.Len(t, findings, 1)
			require.Equal(t, ingressTemplatePath, findings[0].FilePath)
			require.Equal(t, 9, findings[0].LineNumber)
			require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
		})
	}
}

func TestIngressRuleReassignedNameDoesNotHideSharedSnippet(t *testing.T) {
	source := `{{- $name := "public" }}
{{- if .Values.legacy }}
{{- $name = "legacy" }}
{{- end }}
` + strings.Replace(ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue)), "name: test", "name: {{ $name }}", 1)
	module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, map[string]any{"legacy": true})

	findings := checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: "legacy"})
	require.Len(t, findings, 1)
	require.Equal(t, ingressTemplatePath, findings[0].FilePath)
	require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
}

func TestIngressRuleSkipsSnippetOnlyInExcludedNameArm(t *testing.T) {
	source := `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
{{- if .Values.legacy }}
  name: legacy
  annotations:
` + annotationLine(configurationSnippetAnnotation, snippetValue) + `{{- else }}
  name: public
{{- end }}
spec: {}
`
	module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, map[string]any{"legacy": false})

	require.Empty(t, checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: "legacy"}))
}

func TestIngressRuleMetadataFragmentCanSupplyAlternativeName(t *testing.T) {
	source := `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
{{- if .Values.legacy }}
  name: legacy
{{- else }}
{{- toYaml .Values.meta | nindent 2 }}
{{- end }}
  annotations:
` + annotationLine(configurationSnippetAnnotation, snippetValue) + "spec: {}\n"

	for _, name := range []string{"legacy", "public"} {
		t.Run(name, func(t *testing.T) {
			module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, map[string]any{
				"legacy": name == "legacy", "meta": map[string]any{"name": "public"},
			})
			obj, ok := module.GetStorage()[storage.ResourceIndex{Kind: IngressKind, Name: name}]
			require.True(t, ok)
			require.Equal(t, snippetValue, obj.Unstructured.GetAnnotations()[configurationSnippetAnnotation])

			findings := checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: "legacy"})
			require.Len(t, findings, 1)
			require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
		})
	}
}

func TestIngressRuleSnippetInAlternativeMetadataMappings(t *testing.T) {
	const template = `apiVersion: networking.k8s.io/v1
kind: Ingress
{{- if .Values.legacy }}
metadata:
  name: legacy
%s{{- else }}
metadata:
  name: public
%s{{- end }}
spec: {}
`

	annotations := "  annotations:\n" + annotationLine(configurationSnippetAnnotation, snippetValue)
	for _, tc := range []struct{ arm, legacy, public string }{
		{"legacy", annotations, ""},
		{"public", "", annotations},
	} {
		source := fmt.Sprintf(template, tc.legacy, tc.public)
		for _, name := range []string{"legacy", "public"} {
			t.Run(tc.arm+" snippet/render "+name, func(t *testing.T) {
				module := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, map[string]any{"legacy": name == "legacy"})
				obj, ok := module.GetStorage()[storage.ResourceIndex{Kind: IngressKind, Name: name}]
				require.True(t, ok)

				_, renderedSnippet := obj.Unstructured.GetAnnotations()[configurationSnippetAnnotation]
				require.Equal(t, tc.arm == name, renderedSnippet)

				findings := checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: "legacy"})
				if tc.arm == "legacy" {
					require.Empty(t, findings)
				} else {
					require.Len(t, findings, 1)
					require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
				}
			})
		}
	}
}

func TestIngressRuleExclusionUsesChartNameNotModuleName(t *testing.T) {
	source := strings.Replace(ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue)), "name: test", "name: {{ .Chart.Name }}", 1)
	module := renderedTemplateTextModule(t, map[string]string{
		ingressTemplatePath: "{{ if .Values.enabled }}\n" + source + "{{ end }}\n",
	}, map[string]any{"enabled": false})
	module.GetNameMock.Return("different-module")
	chartName, moduleName := module.GetChart().Name(), module.GetName()
	require.NotEqual(t, chartName, moduleName)
	require.Empty(t, module.GetStorage())

	assert.Empty(t, checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: chartName}))
	findings := checkIngressSnippets(t, module, pkg.KindRuleExclude{Kind: IngressKind, Name: moduleName})
	require.Len(t, findings, 1)
	require.Contains(t, findings[0].Text, configurationSnippetAnnotation)
}

func TestIngressRuleExclusionUsesRenderedNameWhenDotIsRebound(t *testing.T) {
	const renderedName = "public"

	source := "{{ with .Values.target }}\n" + strings.Replace(ingressTemplate(annotationLine(configurationSnippetAnnotation, snippetValue)),
		"name: test", "name: {{ .Chart.Name }}", 1) + "{{ end }}\n"
	m := renderedTemplateTextModule(t, map[string]string{ingressTemplatePath: source}, map[string]any{
		"target": map[string]any{"Chart": map[string]any{"Name": renderedName}},
	})
	ingresses := collectStoreObjectsByKind(m, IngressKind)
	require.Len(t, ingresses, 1)
	require.Equal(t, renderedName, ingresses[0].Unstructured.GetName())
	require.Equal(t, snippetValue, ingresses[0].Unstructured.GetAnnotations()[configurationSnippetAnnotation])

	chartName := m.GetChart().Name()
	require.NotEqual(t, renderedName, chartName)
	assert.Empty(t, checkIngressSnippets(t, m, pkg.KindRuleExclude{Kind: IngressKind, Name: renderedName}),
		"an exclusion for the actual Ingress name should apply")

	findings := checkIngressSnippets(t, m, pkg.KindRuleExclude{Kind: IngressKind, Name: chartName})
	require.Len(t, findings, 1, "an exclusion for the root chart name must not hide a different Ingress")
	assert.Equal(t, ingressTemplatePath, findings[0].FilePath)
	assert.Equal(t, configurationSnippetAnnotation, findings[0].ObjectValue)
}

func checkIngressSnippets(t *testing.T, module pkg.Module, excludes ...pkg.KindRuleExclude) []pkg.LinterError {
	t.Helper()

	errs := errors.NewLintRuleErrorsList()
	NewIngressRule(excludes, nil, nil, module, errs).Check(t.Context())

	return errs.GetErrors()
}

func TestIngressRuleGuardAcrossExcludedDocument(t *testing.T) {
	guard := fmt.Sprintf(`{{- if include %q (list $ "1.3.0") }}`, ingressNginxAnnotationsVersionHelper)
	doc := ingressTemplate(guard+"\n") + "---\n" + strings.Replace(ingressTemplate(
		annotationLine(configurationSnippetAnnotation, snippetValue)+"{{- end }}\n"+annotationLine(nginxAnnotationPrefix+"server-snippet", snippetValue),
	), "name: test", "name: public", 1)
	findings := runIngressRuleWithoutStorage(t, doc, pkg.KindRuleExclude{Kind: IngressKind, Name: "test"})
	require.Len(t, findings, 1)
	require.Contains(t, findings[0].Text, "server-snippet")
}

func ingressTemplate(annotationLines string) string {
	return `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: test
  annotations:
` + annotationLines + `spec: {}
`
}

func annotationLine(annotation, value string) string {
	return fmt.Sprintf("    %s: %q\n", annotation, value)
}

func runIngressRule(
	t *testing.T,
	template string,
	excludeFiles []pkg.StringRuleExclude,
	excludeDirectories []pkg.DirectoryRuleExclude,
) []pkg.LinterError {
	t.Helper()

	module := templateTextModule(t, map[string]string{ingressTemplatePath: template})
	errList := errors.NewLintRuleErrorsList()
	NewIngressRule(nil, excludeFiles, excludeDirectories, module, errList).Check(t.Context())

	return errList.GetErrors()
}

func runIngressRuleWithoutStorage(t *testing.T, template string, excludeIngresses ...pkg.KindRuleExclude) []pkg.LinterError {
	t.Helper()

	module := templateTextModule(t, map[string]string{ingressTemplatePath: template})

	errorList := errors.NewLintRuleErrorsList()
	NewIngressRule(excludeIngresses, nil, nil, module, errorList).Check(t.Context())

	return errorList.GetErrors()
}
