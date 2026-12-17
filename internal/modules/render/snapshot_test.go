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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2/loader"
	"sigs.k8s.io/yaml"
)

func TestStrictRenderSnapshot(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))
	path := filepath.Join(dir, "templates", "manifest.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Values.name }}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: sample}
`), 0600))

	frozen, err := Prepare(ctx, dir, false)
	require.NoError(t, err)
	require.NoFileExists(t, filepath.Join(dir, "templates", imageStubFile))
	// Only the files are frozen. Values are still evaluated on every call.
	require.NoError(t, os.WriteFile(path, []byte(`{{ fail "changed" }}`), 0600))

	opts := Options{Snapshot: frozen, Path: dir, Strict: true}
	for _, name := range []string{"first", "second"} {
		opts.Values = map[string]any{"name": name}
		objects, err := Render(ctx, "default", "sample", opts)
		require.NoError(t, err)
		require.Len(t, objects, 2)
		require.ElementsMatch(t, []string{name, "sample"}, []string{objects[0].GetName(), objects[1].GetName()})
	}

	opts.Images = ImageIndex{}
	_, err = Render(ctx, "default", "sample", opts)
	require.ErrorContains(t, err, "mismatched render snapshot")

	opts.Snapshot = nil
	_, err = Render(ctx, "default", "sample", opts)
	require.ErrorContains(t, err, "changed")
}

func TestPreparedValuesIsolation(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/check.yaml"), []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Values.item.name }}
data:
  text: {{ .Values.text | quote }}
  count: {{ .Values.count | quote }}
  flag: {{ .Values.flag | quote }}
{{ $_ := set .Values.item "name" "mutated" }}
`), 0600))

	item := map[string]any{"name": "original"}
	input, err := PrepareValues(map[string]any{"item": item, "text": "001", "count": 42, "flag": false})
	require.NoError(t, err)

	item["name"] = "changed"

	for range 2 {
		objs, err := Render(t.Context(), "default", "demo", Options{Prepared: input, Path: dir, Strict: true})
		require.NoError(t, err)
		require.Len(t, objs, 1)
		require.Equal(t, "original", objs[0].GetName())
		require.Equal(t, map[string]any{"text": "001", "count": "42", "flag": "false"}, objs[0].Object["data"])
	}

	_, err = chartReader{}.ReadChartFile(t.Context(), valuesURI)
	require.Error(t, err)
}

func TestUnbundledChartsRequireSerialRender(t *testing.T) {
	for _, prefix := range []string{"", "charts/child/", "charts/child/charts/leaf/"} {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

		for _, file := range []string{"ts/src/index.ts", "ts/dist/bundle.js"} {
			path := filepath.Join(dir, prefix, file)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
			require.NoError(t, os.WriteFile(path, []byte("export {};"), 0600))
			snapshot, err := Prepare(t.Context(), dir, false)
			require.NoError(t, err)
			require.Equal(t, file == "ts/src/index.ts", snapshot.NeedsSerialRender(), path)
		}
	}
}

func TestPreparedValuesMatchYAMLFile(t *testing.T) {
	vals := map[string]any{
		"sensitiveStrings": []any{"yes", "on", "007", "2026-01-02", "true", "null", "---\n...\n", "a\r\nb\n", "Пример <>& 😺"},
		"numbers":          []any{-5, 1.25, 1e-8, int64(9007199254740993)},
		"nested":           map[string]any{"true": false, "empty": []any{}, "null": nil, "bytes": []byte{0, 2, 255}},
	}
	data, err := yaml.Marshal(vals)
	require.NoError(t, err)
	want, err := loader.LoadValues(bytes.NewReader(data))
	require.NoError(t, err)
	input, err := PrepareValues(vals)
	require.NoError(t, err)
	got, err := loader.LoadValues(bytes.NewReader(input.data))
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestStaticYAMLMatchesRegularRender(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

	source := `{{- define "read" -}}
{{- $doc := fromYaml ($.Files.Get "rules.yaml") -}}
{{- default "absent" $doc.name -}}
{{- end -}}
{{- $doc := fromYaml ($.Files.Get "rules.yaml") -}}
{{- $_ := set $doc "name" "changed" -}}
apiVersion: v1
kind: ConfigMap
metadata: {name: sample}
data:
  first: {{ $doc.name | quote }}
  second: {{ include "read" . | quote }}
  other: {{ include "read" (dict "Files" (.Files.Glob "none/*")) | quote }}
  raw: {{ $.Files.Get "rules.yaml" | sha256sum | quote }}
  dynamic: {{ (fromYaml ($.Files.Get .Values.path)).name | quote }}
  literal: {{ "fromYaml ($.Files.Get \"rules.yaml\")" | quote }}
`
	data := "name: 'é \x60 {{ fail \"never\" }}'\n#" + strings.Repeat("x", minStaticYAML)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "rules.yaml"), []byte(data), 0600))
	file := filepath.Join(dir, "templates/app.yaml")
	require.NoError(t, os.WriteFile(file, []byte(source), 0600))

	opts := Options{Path: dir, Values: map[string]any{"path": "rules.yaml"}, Strict: true}
	want, err := Render(t.Context(), "default", "demo", opts)
	require.NoError(t, err)
	require.Len(t, want, 1)
	opts.Snapshot, err = Prepare(t.Context(), dir, false)
	require.NoError(t, err)

	for _, f := range opts.Snapshot.files {
		if f.Name == "templates/app.yaml" {
			require.Equal(t, 2, strings.Count(string(f.Data), "fromJson"))
		}
	}

	for range 2 {
		got, err := Render(t.Context(), "default", "demo", opts)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	original, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, source, string(original))
}

func TestStaticYAMLCacheIsLocalAndChargesEachUse(t *testing.T) {
	const (
		read   = `{{ fromYaml ($.Files.Get "rules.yaml") }}`
		spaced = `{{ fromYaml ($.Files.Get  "rules.yaml") }}`
	)

	for _, label := range []string{"first", "second"} {
		// Two copies fit, the third would exceed the snapshot budget.
		rules := []byte("name: " + label + strings.Repeat("x", maxInlineBytes/3))
		a := &common.BufferedFile{Name: "templates/a.yaml", Data: []byte(spaced + read)}
		b := &common.BufferedFile{Name: "templates/b.yaml", Data: []byte(read + read)}
		prepareStaticYAML([]*common.BufferedFile{{Name: "rules.yaml", Data: rules}, a, b})

		require.True(t, bytes.HasPrefix(a.Data, []byte(spaced)))
		require.Contains(t, string(a.Data), `"name":"`+label)
		require.Equal(t, 1, bytes.Count(a.Data, []byte("fromJson")))
		require.Equal(t, 1, bytes.Count(b.Data, []byte("fromJson")))
		require.True(t, bytes.HasSuffix(b.Data, []byte(read)))
	}
}

func TestSnapshotHelperArchive(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "charts"), 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

	var buf bytes.Buffer

	gz := gzip.NewWriter(&buf)

	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{
		"Chart.yaml":          "apiVersion: v2\nname: helper\ntype: library\nversion: 1.0.0\n",
		"templates/_name.tpl": `{{define "helper.name"}}{{ .Values.name }}{{end}}`,
	} {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: "helper/" + name, Mode: 0600, Size: int64(len(body))}))
		_, err := tw.Write([]byte(body))
		require.NoError(t, err)
	}

	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	const archiveName = "charts/helper-1.0.0.tgz"
	require.NoError(t, os.WriteFile(filepath.Join(dir, archiveName), buf.Bytes(), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/cm.yaml"), []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ include "helper.name" . }}
`), 0600))
	snapshot, err := Prepare(t.Context(), dir, false)
	require.NoError(t, err)

	for _, f := range snapshot.files {
		require.NotEqual(t, archiveName, f.Name)
	}

	for _, name := range []string{"alpha", "beta"} {
		opts := Options{Path: dir, Strict: true, Values: map[string]any{"name": name}}
		want, err := Render(t.Context(), "default", "demo", opts)
		require.NoError(t, err)
		require.Len(t, want, 1)
		require.Equal(t, name, want[0].GetName())

		opts.Snapshot = snapshot
		got, err := Render(t.Context(), "default", "demo", opts)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	for _, files := range [][]*common.BufferedFile{
		{{Name: archiveName, Data: []byte("invalid")}},
		{{Name: archiveName, Data: buf.Bytes()}, {Name: "charts/another/Chart.yaml"}},
	} {
		require.Equal(t, files, expandHelpers(files))
	}
}
