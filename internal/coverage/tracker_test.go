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

package coverage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func chart(t *testing.T, body string) *Tracker {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))
	file := filepath.Join(dir, "templates", "probe.yaml")
	require.NoError(t, os.WriteFile(file, []byte(body), 0600))

	tracker, err := New(dir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, tracker.Close())

		got, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, body, string(got))
	})

	return tracker
}

func TestOutcomes(t *testing.T) {
	tracker := chart(t, `{{- define "example" }}{{ if .Values.flag }}yes{{else}}no{{end}}{{end -}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: probe
data:
  value: '{{ include "example" . }}{{with .Values.name}}{{ . }}{{end}}{{ range .Values.names }}{{ . }}{{else}}none{{end}}'
`)
	require.Len(t, tracker.branches, 3)
	require.Equal(t, 6, tracker.Report().Total)
	require.False(t, tracker.Complete())
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", map[string]any{}, nil))

	for _, b := range tracker.branches {
		require.True(t, b.Else, "%+v", tracker.Report())
		require.False(t, b.Then)
	}

	require.False(t, tracker.Complete())
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", map[string]any{"flag": true, "name": "abc", "names": []string{"a", "b"}}, nil))
	require.True(t, tracker.Complete(), "%+v", tracker.Report())
	require.Equal(t, 6, tracker.Report().Hit)
}

func TestDynamic(t *testing.T) {
	tracker := chart(t, `{{ tpl .Values.expr . }}`)
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", map[string]any{"expr": ""}, nil))
	require.False(t, tracker.Complete())
}

func TestNestedBranches(t *testing.T) {
	tracker := chart(t, `{{ if .Values.a }}{{else if .Values.b }}{{end}}`)
	require.Len(t, tracker.branches, 2)

	for _, vals := range []map[string]any{{"a": true}, {"b": true}} {
		require.NoError(t, tracker.Observe(t.Context(), "default", "demo", vals, nil))
	}

	require.False(t, tracker.Complete())
	cond := tracker.Conditions()[1]
	require.Equal(t, ".Values.b", cond.Pipe.String())
	require.True(t, tracker.Hit(cond.File, cond.Offset, true))
	require.False(t, tracker.Hit(cond.File, cond.Offset, false))
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.True(t, tracker.Complete())
}

func TestFailedProbe(t *testing.T) {
	tracker := chart(t, `{{ if .Values.fail }}{{ fail "private" }}{{end}}`)
	err := tracker.Observe(t.Context(), "default", "demo", map[string]any{"fail": true}, nil)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private")
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.False(t, tracker.Complete())
	require.False(t, tracker.branches[0].Then)
}

func TestHelperWithListContext(t *testing.T) {
	tracker := chart(t, `{{ define "helper" }}{{ if index . 1 }}{{ end }}{{ end }}{{ include "helper" (list . true) }}{{ include "helper" (list . false) }}`)
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.True(t, tracker.Complete())
}

func TestScalarHelperContext(t *testing.T) {
	tracker := chart(t, `{{ define "inner" }}{{ if eq . $ }}{{ if . }}on{{else}}off{{end}}{{else}}{{fail "lost root"}}{{end}}{{end}}
{{define "outer"}}{{include "inner" .}}{{end}}
{{if ne (include "outer" false) "off"}}{{fail "lost false"}}{{end}}
{{$_ := include "outer" true}}`)
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.True(t, tracker.branches[1].Then)
	require.True(t, tracker.branches[1].Else)
}

func TestForwardHelperWithoutBranches(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

	for name, src := range map[string]string{
		"a.yaml":       `{{if ne (include "plain" "test") "test"}}{{ fail "bad context" }}{{end}}`,
		"_helpers.tpl": `{{define "plain"}}{{.}}{{end}}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", name), []byte(src), 0600))
	}

	tracker, err := New(dir)
	require.NoError(t, err)

	defer tracker.Close()

	for _, file := range []string{"a.yaml", "_helpers.tpl"} {
		data, err := os.ReadFile(filepath.Join(tracker.dir, "templates", file))
		require.NoError(t, err)
		require.NotContains(t, string(data), traceName("plain"))
	}

	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.True(t, tracker.branches[0].Else)
}

func TestTrimmedLiteralBrace(t *testing.T) {
	tracker := chart(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: config
data:
  example: |
    hosts {
    {{- if .Values.flag }}something{{ end }}
    }
`)
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.True(t, tracker.branches[0].Else)
}

func TestFirstVariantPerOutcome(t *testing.T) {
	tracker := chart(t, `{{ if eq .Values.flag "secret-literal" }}{{end}}`)
	probe := func(id, value string) {
		t.Helper()
		require.NoError(t, tracker.ObserveVariant(t.Context(), "default", "demo", map[string]any{"flag": value}, nil, id))
	}

	require.False(t, tracker.recordHits("0,bad", "failed"))
	require.Zero(t, tracker.Report().Hit)
	probe("default", "secret-value")
	probe("later", "secret-value")

	report, err := json.Marshal(tracker.Report())
	require.NoError(t, err)
	require.NotContains(t, string(report), "thenVariant")
	require.Contains(t, string(report), `"elseVariant":"default"`)
	require.NotContains(t, string(report), "secret")

	probe("matrix-0001", "secret-literal")
	probe("matrix-0002", "secret-literal")
	require.True(t, tracker.Complete())
	b := tracker.Report().Branches[0]
	require.Equal(t, "matrix-0001", b.ThenVariant)
	require.Equal(t, "default", b.ElseVariant)
}

func TestNoProbeAfterFinalOutcome(t *testing.T) {
	tracker := chart(t, `{{ if .Values.flag }}{{end}}{{ required "must be present" .Values.required | quote | trunc 0 }}`)
	for _, flag := range []bool{false, true} {
		require.NoError(t, tracker.Observe(t.Context(), "default", "demo", map[string]any{"flag": flag, "required": "ok"}, nil))
	}

	require.True(t, tracker.Complete())
	// A further instrumented render would fail without the required field.
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", nil, nil))
	require.True(t, tracker.Complete())
}

func TestMatrixProbeDiscardsOnlyTopLevelOutput(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "templates/sub"), 0700))

	for name, body := range map[string]string{
		"sub/config.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: sample}
`,
		"app.yaml": `{{ if not (contains "sample" (include (print $.Template.BasePath "/sub/config.yaml") .)) }}{{ fail "lost included manifest" }}{{ end }}
apiVersion: v1
kind: ServiceAccount
metadata: {name: app}
{{ if .Values.flag }}{{ fail "private" }}{{ end }}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", name), []byte(body), 0600))
	}

	tracker, err := NewForMatrix(t.Context(), dir, nil)
	require.NoError(t, err)

	defer tracker.Close()

	objects, err := render.Render(t.Context(), "default", "demo", render.Options{Path: tracker.dir, Strict: true})
	require.NoError(t, err)
	require.Len(t, objects, 1)
	require.Equal(t, output, objects[0].FilePath)

	require.NoError(t, tracker.ObserveVariant(t.Context(), "default", "demo", nil, nil, "first"))
	require.Equal(t, 2, tracker.Report().Hit)
	err = tracker.ObserveVariant(t.Context(), "default", "demo", map[string]any{"flag": true}, nil, "second")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private")
	require.Equal(t, 2, tracker.Report().Hit)
}

func TestRecordIgnoresSpeculativeFailureAfterSaturation(t *testing.T) {
	tracker := chart(t, `{{ if .Values.flag }}{{end}}`)
	require.NoError(t, tracker.Record(Observation{hits: "0"}, "first"))
	require.NoError(t, tracker.Record(Observation{hits: "1,0"}, "second"))
	require.NoError(t, tracker.Record(Observation{err: os.ErrInvalid}, "later"))
	require.True(t, tracker.Complete())
	require.Equal(t, "first", tracker.branches[0].ThenVariant)
	require.Equal(t, "second", tracker.branches[0].ElseVariant)
}

func TestMatrixProbeSkipsOnlyIndependentBranchlessFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

	for name, body := range map[string]string{
		"leaf.yaml":        "ignored",
		"conditional.yaml": "{{if .Values.enabled}}enabled{{end}}",
		"source.yaml":      "payload",
		"caller.yaml":      `{{if eq (include (print $.Template.BasePath "/source.yaml") .) "payload"}}ok{{end}}`,
		"_helper.tpl":      `{{define "helper"}}{{if .Values.enabled}}yes{{end}}{{end}}`,
		"uses-helper.yaml": `{{include "helper" .}}`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", name), []byte(body), 0600))
	}

	snapshot, err := render.Prepare(t.Context(), dir, false)
	require.NoError(t, err)
	tracker, err := NewForMatrix(t.Context(), dir, snapshot.NewFileCache())
	require.NoError(t, err)

	defer tracker.Close()

	data, err := os.ReadFile(filepath.Join(tracker.dir, "templates", "leaf.yaml"))
	require.NoError(t, err)
	require.Empty(t, data)
	require.NoError(t, tracker.ObserveVariant(t.Context(), "default", "demo", map[string]any{"enabled": true}, nil, "first"))
	report := tracker.Report()
	require.Equal(t, 3, report.Hit)

	for _, branch := range report.Branches {
		require.True(t, branch.Then, branch.File)
	}
}

func TestUnreachableOutcomes(t *testing.T) {
	tracker := chart(t, `{{ if false }}{{if .Values.flag}}{{end}}{{end}}
{{range splitList "," .Values.text}}{{end}}
{{range splitList "" .Values.text}}{{end}}`)
	require.NoError(t, tracker.Observe(t.Context(), "default", "demo", map[string]any{"text": ""}, nil))
	report := tracker.Report()
	require.Equal(t, 4, report.Unreachable)
	require.Equal(t, 4, report.Total)
	require.Equal(t, 3, report.Hit)
	require.False(t, tracker.branches[0].Then)
	require.False(t, tracker.Needs(1, true))
	require.False(t, tracker.Needs(1, false))
	require.False(t, tracker.Needs(2, false))
	require.True(t, tracker.Needs(3, true))
	require.False(t, tracker.Complete())
	require.NoError(t, tracker.Observe(t.Context(), "second", "demo", map[string]any{"text": "a"}, nil))
	require.True(t, tracker.Complete())
}
