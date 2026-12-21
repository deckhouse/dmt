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

package renderpipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func lintNegativeFixture(t *testing.T, body string, adaptive bool) Report {
	t.Helper()

	dir := t.TempDir()
	for path, data := range map[string]string{
		"module.yaml": "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": `type: object
required: [name, items, enabled]
properties:
  mode: {type: string, default: standard, enum: [standard, custom]}
  name: {type: string, minLength: 1}
  items: {type: array, minItems: 1, items: {type: string}}
  enabled: {type: boolean}
`,
		"templates/zz.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: checksum}
data:
  checksum: {{ include (print $.Template.BasePath "/item.yaml") . | sha256sum | quote }}
`,
		"templates/item.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: demo}
` + body,
	} {
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}

	m := Module{Name: "demo", Path: dir}
	opts := Options{Limit: 12, Adaptive: adaptive, LintBase: map[string]any{"demo": map[string]any{"mode": "standard", "name": "demo", "items": []any{"one"}, "enabled": true}, "global": map[string]any{}}}
	report, err := m.Run(t.Context(), Edition{Name: "default", ValuesFile: "values.yaml"}, opts, func(r Result) error {
		require.False(t, strings.HasPrefix(r.ID, "negative-"))
		require.NotContains(t, fmt.Sprint(r.Values["demo"]), "dmt-invalid")

		return nil
	})
	require.NoError(t, err)

	return report
}

func TestNegativeLint(t *testing.T) {
	const body = `{{ if eq .Values.demo.mode "standard" }}{{ else if eq .Values.demo.mode "custom" }}{{ else }}{{ fail "private" }}{{ end }}
{{ if .Values.demo.name }}{{ else }}{{ fail "name required" }}{{ end }}
{{ if hasKey .Values.demo "enabled" }}{{ else }}{{ fail "enabled required" }}{{ end }}
{{ if .Values.demo.items }}{{ range .Values.demo.items }}{{ end }}{{ end }}
`

	r := lintNegativeFixture(t, body, true)
	require.Equal(t, 1, r.Coverage.Unreachable)
	require.Equal(t, 11, r.Coverage.Total)
	require.True(t, r.Complete, "%+v", r.Coverage)

	for _, i := range []int{1, 2, 3, 4} {
		require.True(t, strings.HasPrefix(r.Coverage.Branches[i].ElseVariant, "negative-"))
	}

	for _, a := range r.Attempts {
		require.Empty(t, a.Error)
	}

	limited := lintNegativeFixture(t, body, false)
	require.False(t, limited.Complete)

	for _, a := range limited.Attempts {
		require.NotContains(t, a.ID, "negative-")
	}
}

func TestNegativeLintAcceptsSuccessfulProbe(t *testing.T) {
	r := lintNegativeFixture(t, `{{ if and (.Values.demo.mode) (ne .Values.demo.mode "standard") }}{{ if eq .Values.demo.mode "custom" }}{{ end }}{{ end }}`, true)
	require.True(t, r.Complete, "%+v", r.Coverage)
	require.Contains(t, r.Coverage.Branches[1].ElseVariant, "negative-")
}

func TestNegativeLintRejectsUnrelatedFailure(t *testing.T) {
	r := lintNegativeFixture(t, `{{ if eq .Values.demo.mode "dmt-invalid" }}{{ fail "unrelated" }}{{ end }}{{ if eq .Values.demo.mode "standard" }}{{ else if eq .Values.demo.mode "custom" }}{{ else }}{{ fail "expected" }}{{ end }}`, true)
	require.False(t, r.Coverage.Branches[2].Else)
	require.Equal(t, "unexpected negative render failure", r.Attempts[len(r.Attempts)-1].Error)
}
