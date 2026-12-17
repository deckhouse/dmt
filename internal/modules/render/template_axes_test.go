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

package render

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/werf/nelm/v2/pkg/common"
)

func TestTemplateAxes(t *testing.T) {
	s := axisSnapshot(`{{if .Values.demo.enabled}}{{ include "mid" (list . (include "arg" .)) }}{{ end }}`)
	s.files = append(s.files,
		&common.BufferedFile{Name: "templates/_defs.tpl", Data: []byte(`
 {{define "mid"}}{{$context := index . 0}}{{ include (print $context.Template.BasePath "/config.yaml") $context }}{{end}}
 {{define "arg"}}{{.Values.demo.arg}}{{end}}
 {{define "unused"}}{{.Values.demo.other}}{{end}}`)},
		&common.BufferedFile{Name: "templates/config.yaml", Data: []byte(`{{ dig "nested" "x" false .Values.demo }}`)},
		&common.BufferedFile{Name: "templates/static.yaml", Data: []byte("static")},
	)

	paths := [][]string{{"enabled"}, {"other"}, {"nested"}, {"nested", "x"}, {"nested", "y"}, {"arg"}}
	for range 2 {
		require.Equal(t, map[string][][]string{
			"templates/app.yaml":    {{"enabled"}, {"nested"}, {"nested", "x"}, {"arg"}},
			"templates/config.yaml": {{"nested"}, {"nested", "x"}},
			"templates/static.yaml": nil,
		}, s.TemplateAxes("demo", paths))
	}
}

func TestTemplateAxesFallback(t *testing.T) {
	for _, src := range []string{
		`{{include .Values.demo.name .}}`,
		`{{include (print $.Template.BasePath "/missing.yaml") .}}`,
		`{{set .Values.demo "x" 1}}`,
		`{{tpl .Values.demo.code .}}`,
		`{{now}}`,
	} {
		require.Nil(t, axisSnapshot(src).TemplateAxes("demo", [][]string{{"name"}}), src)
	}
}

func TestInventoryAxes(t *testing.T) {
	paths := [][]string{{"payload"}, {"name"}, {"spec"}, {"spec", "image"}}

	for _, tc := range []struct {
		body string
		keep bool
	}{
		{"data:\n  key: {{ .Values.demo.payload | quote }}", false},
		{"data:\n  key: {{ .Values.demo.payload }}", true},
		{"data:\n  key: &x {{ .Values.demo.payload | quote }}\nspec: {image: *x}", true},
		{"data:\n  key: {{ .Values.demo.payload | quote }}\n---\nkind: Secret", true},
		{"spec:\n  image: {{ .Values.demo.payload | quote }}", true},
		{"{{ if .Values.demo.payload }}data: {}{{ end }}", true},
	} {
		s := axisSnapshot("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Values.demo.name | quote }}\n" + tc.body + "\n")
		deps := s.TemplateAxes("demo", paths)
		require.NotEmpty(t, deps)
		used, ok := s.InventoryAxes("demo", deps)
		require.True(t, ok)
		require.Contains(t, used, []string{"name"})
		require.Contains(t, used, []string{"internal", "effectiveKubernetesVersion"})

		if tc.keep {
			require.Contains(t, used, []string{"payload"}, tc.body)
		} else {
			require.NotContains(t, used, []string{"payload"})
		}
	}

	s := axisSnapshot("data:\n  value: {{ .Values.demo.spec.image | quote }}")
	used, ok := s.InventoryAxes("demo", s.TemplateAxes("demo", paths))
	require.True(t, ok)
	require.Contains(t, used, []string{"spec"})

	s.files = append(s.files, &common.BufferedFile{Name: "templates/unclassified.txt", Data: []byte("{{ .Values.demo.payload }}")})
	_, ok = s.InventoryAxes("demo", s.TemplateAxes("demo", paths))
	require.False(t, ok)
}

func TestInventoryGuardConsumers(t *testing.T) {
	const (
		payload  = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: demo}\ndata:\n  {{- if .Values.demo.toggle }}\n  enabled: yes\n  {{- end }}\n"
		hash     = `{{ include (print $.Template.BasePath "/config.yaml") . | sha256sum | quote }}`
		workload = "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n"
	)
	for _, tc := range []struct {
		caller string
		keep   bool
	}{
		{"", false},
		{workload + "  name: " + hash, true},
		{workload + "  name: demo\nspec:\n  template:\n    metadata:\n      annotations:\n        checksum: " + hash, false},
	} {
		s := axisSnapshot(tc.caller + "\n")
		s.files = append(s.files, &common.BufferedFile{Name: "templates/config.yaml", Data: []byte(payload)})
		deps := s.TemplateAxes("demo", [][]string{{"toggle"}})
		require.NotEmpty(t, deps)
		used, ok := s.InventoryAxes("demo", deps)
		require.True(t, ok)

		if tc.keep {
			require.Contains(t, used, []string{"toggle"})
		} else {
			require.NotContains(t, used, []string{"toggle"})
		}
	}
}

func TestInventoryGuardEscape(t *testing.T) {
	for _, body := range []string{
		"apiVersion: v1\nkind: ConfigMap\ndata:\n  {{- if .Values.demo.toggle }}\n---\nkind: Role\n{{- end }}",
		"apiVersion: apps/v1\nkind: Deployment\nspec:\n  value: |\n    a\n  {{- if .Values.demo.toggle }}\n  image: b\n  {{- end }}",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Values.demo.toggle | quote }}\ndata:\n  {{- if .Values.demo.toggle }}\n  x: yes\n  {{- end }}",
	} {
		s := axisSnapshot(body)
		used, ok := s.InventoryAxes("demo", s.TemplateAxes("demo", [][]string{{"toggle"}}))
		require.True(t, ok)
		require.Contains(t, used, []string{"toggle"}, body)
	}
}
