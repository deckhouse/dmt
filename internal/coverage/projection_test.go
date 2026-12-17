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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func matrixTracker(t *testing.T, body string) *Tracker {
	t.Helper()
	return matrixTrackerFiles(t, map[string]string{"app.yaml": body})
}

func matrixTrackerFiles(t *testing.T, files map[string]string) *Tracker {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", name), []byte(body), 0600))
	}

	snapshot, err := render.Prepare(t.Context(), dir, false)
	require.NoError(t, err)
	tracker, err := NewForMatrix(t.Context(), dir, snapshot.NewFileCache())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tracker.Close()) })

	return tracker
}

func observeInput(t *testing.T, tr *Tracker, vals map[string]any) Observation {
	t.Helper()

	prepared, err := render.PrepareValues(vals)
	require.NoError(t, err)
	o := tr.ProbeVariant(t.Context(), "default", "demo", prepared, nil, vals)
	require.NoError(t, o.err)

	return o
}

func TestProbeProjection(t *testing.T) {
	tr := matrixTracker(t, `{{ if .Values.flag }}{{end}}{{ if .Values.new }}{{end}}`)
	require.True(t, tr.allowReuse)

	values := map[string]any{"flag": false, "new": false}
	first := observeInput(t, tr, values)
	require.NoError(t, tr.Record(first, "first"))
	require.NotNil(t, tr.projection)
	next := observeInput(t, tr, values)
	require.NotEmpty(t, next.hits)

	values["flag"] = true
	change := observeInput(t, tr, values)
	require.NoError(t, tr.Record(change, "changed"))
	require.NoError(t, tr.Record(next, "stale"))
	require.Empty(t, tr.projection.seen, "do not commit keys from an old batch")
	warm := observeInput(t, tr, values)
	require.NotEmpty(t, warm.hits)
	require.NoError(t, tr.Record(warm, "warm"))

	values["flag"] = false
	require.Empty(t, observeInput(t, tr, values).hits, "only the saturated flag changed")
	values["new"] = true
	added := observeInput(t, tr, values)
	require.NotEmpty(t, added.hits)
	require.NoError(t, tr.Record(added, "last"))
	require.Equal(t, "changed", tr.Report().Branches[0].ThenVariant)
	require.Equal(t, "last", tr.Report().Branches[1].ThenVariant)
	require.True(t, tr.Complete())
}

func TestProbeProjectionTracksEnclosingScopes(t *testing.T) {
	tr := matrixTracker(t, `{{if .Values.gate}}{{with .Values.settings}}{{range .items}}{{if .flag}}{{end}}{{end}}{{end}}{{else}}{{if $.Values.other}}{{end}}{{end}}`)
	item := map[string]any{"flag": false}
	values := map[string]any{"gate": true, "other": false, "settings": map[string]any{"items": []any{item}}}
	check := func(id string) {
		o := observeInput(t, tr, values)
		require.NotEmpty(t, o.hits, id)
		require.NoError(t, tr.Record(o, id))
	}
	check("initial")

	values["gate"] = false

	check("other")
	check("warm")
	require.Empty(t, observeInput(t, tr, values).hits)
	values["gate"] = true

	check("parent changed")
	require.Empty(t, observeInput(t, tr, values).hits)

	item["flag"] = true

	check("item changed")
	require.Equal(t, "item changed", tr.Report().Branches[3].ThenVariant)
}

func TestProbeProjectionFallback(t *testing.T) {
	for _, body := range []string{
		`{{ if .Values.flag }}{{end}}{{ $_ := set .Values "flag" true }}`,
		`{{ if .Values.flag }}{{end}}{{ tpl .Values.src . }}`,
		`{{ if .Values.flag }}{{end}}{{ randAlphaNum 5 }}`,
		`{{ if .Values.flag }}{{end}}{{define "alt"}}{{end}}{{ include "alt" .Values.alt }}`,
		`{{ if .Values.flag }}{{end}}{{with .Values.alt}}{{ include "check" . }}{{end}}{{define "check"}}{{end}}`,
		`{{ if .Values.flag }}{{end}}{{ $context := .Values.alt }}`,
	} {
		require.False(t, matrixTracker(t, body).allowReuse, body)
	}

	for _, body := range []string{
		`{{define "test"}}{{if .Values.flag}}{{end}}{{end}}{{ include "test" . }}`,
		`{{$v := .Values.flag}}{{if $v}}{{end}}`,
		`{{ if .Capabilities.APIVersions.Has "test" }}{{end}}`,
	} {
		tr := matrixTracker(t, body)
		for _, id := range []string{"a", "b", "c"} {
			o := observeInput(t, tr, map[string]any{"flag": true})
			require.NotEmpty(t, o.hits, body)
			require.NoError(t, tr.Record(o, id))
		}

		require.Nil(t, tr.projection)
	}
}

func TestProbeProjectionRejectsFailedEvidence(t *testing.T) {
	tr := matrixTracker(t, `{{ if .Values.flag }}{{end}}`)
	vals := map[string]any{"flag": false}
	require.NoError(t, tr.Record(observeInput(t, tr, vals), "initial"))
	failed := observeInput(t, tr, vals)
	failed.hits = "2"
	require.Error(t, tr.Record(failed, "failed"))
	require.Empty(t, tr.projection.seen)
	require.NotEmpty(t, observeInput(t, tr, vals).hits)
	require.Equal(t, "unknown", tr.Report().Status)
}

func TestProbeProjectionPartialCaller(t *testing.T) {
	tr := matrixTrackerFiles(t, map[string]string{
		"app.yaml":  `{{if .Values.gate}}{{include (print $.Template.BasePath "/_part.tpl") .}}{{end}}`,
		"_part.tpl": `{{if .Values.flag}}yes{{else}}no{{end}}`,
	})
	require.True(t, tr.allowReuse)

	check := func(id string, gate, flag bool) {
		o := observeInput(t, tr, map[string]any{"gate": gate, "flag": flag})
		require.NoError(t, tr.Record(o, id))
	}
	check("closed", false, true)
	check("open", true, true)
	require.Nil(t, tr.projection)
	check("warm", false, false)
	check("last", true, false)
	require.True(t, tr.Complete())
	require.Equal(t, "last", tr.Report().Branches[0].ElseVariant)
}

func TestProbeProjectionUnconditionalHelper(t *testing.T) {
	const (
		definition = `{{define "test"}}{{$context := index . 0}}{{if $context.Values.flag}}{{end}}{{end}}`
		call       = `{{include "test" (list . "unused")}}`
	)

	tr := matrixTrackerFiles(t, map[string]string{
		"_helper.tpl": definition,
		"app.yaml":    call + call,
	})
	in := map[string]any{"flag": false}

	for _, id := range []string{"initial", "warm"} {
		o := observeInput(t, tr, in)
		require.NotEmpty(t, o.hits)
		require.NoError(t, tr.Record(o, id))
	}

	require.Empty(t, observeInput(t, tr, in).hits)
	in["flag"] = true
	require.NoError(t, tr.Record(observeInput(t, tr, in), "changed"))
	require.True(t, tr.Complete())
	require.Equal(t, "changed", tr.Report().Branches[0].ThenVariant)

	for _, body := range []string{
		definition + `{{if .Values.gate}}` + call + `{{end}}`,
		definition + call + `{{if .Values.gate}}` + call + `{{end}}`,
		definition + `{{if .Values.gate}}` + call + `{{end}}` + call,
		definition + `{{and .Values.gate (include "test" (list . "unused"))}}`,
		definition + `{{define "nested"}}` + call + `{{end}}{{include "nested" .}}`,
		`{{define "test"}}{{if index . 1}}{{end}}{{end}}` + call,
	} {
		tr := matrixTracker(t, body)
		v := map[string]any{"flag": false, "gate": true}
		require.NoError(t, tr.Record(observeInput(t, tr, v), "first"))
		require.Nil(t, tr.projection, body)
	}
}

func TestProbeProjectionIndependentRoots(t *testing.T) {
	tr := matrixTracker(t, `{{if eq .Values.a "hit"}}{{end}}{{if eq .Values.b "hit"}}{{end}}`)
	probe := func(a, b string) Observation {
		return observeInput(t, tr, map[string]any{"a": a, "b": b})
	}
	require.NoError(t, tr.Record(probe("1", "1"), "initial"))
	require.NoError(t, tr.Record(probe("1", "2"), "one"))
	require.NoError(t, tr.Record(probe("2", "1"), "two"))
	require.Empty(t, probe("2", "2").hits)
	require.NotEmpty(t, probe("3", "2").hits)
	require.NoError(t, tr.Record(probe("hit", "2"), "first-hit"))
	require.NoError(t, tr.Record(probe("1", "hit"), "second-hit"))
	require.True(t, tr.Complete())
	require.Equal(t, "first-hit", tr.Report().Branches[0].ThenVariant)
	require.Equal(t, "second-hit", tr.Report().Branches[1].ThenVariant)
}

func TestProbeProjectionNestedGuardsShareKey(t *testing.T) {
	tr := matrixTracker(t, `{{if .Values.gate}}{{if .Values.flag}}{{end}}{{end}}`)
	check := func(id string, gate, flag bool) {
		o := observeInput(t, tr, map[string]any{"gate": gate, "flag": flag})
		require.NotEmpty(t, o.hits)
		require.NoError(t, tr.Record(o, id))
	}
	check("open", true, true)
	check("closed", false, false)
	check("warm-open", true, true)
	check("warm-closed", false, false)
	check("last", true, false)
	require.True(t, tr.Complete())
	require.Equal(t, "last", tr.Report().Branches[1].ElseVariant)
}
