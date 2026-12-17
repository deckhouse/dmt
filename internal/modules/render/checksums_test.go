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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChecksumMemoization(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))

	for name, source := range map[string]string{
		"_helper.tpl": `{{define "payload"}}{{$context := index . 0}}{{$context.Values.message}}:{{index . 1}}{{end}}`,
		"one.yaml": `{{$v := include "payload" (list . "id" ) | sha256sum}}
apiVersion: v1
kind: ConfigMap
metadata: {name: one}
data:
  value: {{$v | quote}}
  different: {{include "payload" (list . "other") | sha256sum | quote}}
`,
		"two.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: two}
data:
  value: {{include "payload" (list . "id") | sha256sum | quote}}
`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", name), []byte(source), 0600))
	}

	s, err := Prepare(t.Context(), dir, false)
	require.NoError(t, err)

	c := s.NewFileCache()
	require.NotSame(t, s, c.snapshot)

	for i, f := range s.files {
		require.NotContains(t, string(f.Data), "__dmtChecksum")

		if filepath.Ext(f.Name) == ".yaml" {
			require.Contains(t, string(c.snapshot.files[i].Data), "__dmtChecksum")
		}
	}

	for _, message := range []string{"first", "second"} {
		opts := Options{Snapshot: s, Path: dir, Strict: true, Values: map[string]any{"message": message}}
		expected, err := Render(t.Context(), "default", "demo", opts)
		require.NoError(t, err)

		opts.Snapshot = c.snapshot
		actual, err := Render(t.Context(), "default", "demo", opts)
		require.NoError(t, err)
		require.ElementsMatch(t, expected, actual)
	}
}

func TestChecksumFallback(t *testing.T) {
	const call = `{{include "helper" (list . "id") | sha256sum}}`
	for _, body := range []string{`{{now}}`, `{{randAlphaNum 8}}`, `{{$context := index . 0}}{{$context.Release | toJson}}`, `{{$context := index . 0}}{{$context.Template.Name}}`} {
		s := cacheFixture(map[string]string{"_helper.tpl": `{{define "helper"}}` + body + `{{end}}`, "a.yaml": call, "b.yaml": call})
		require.Same(t, s, s.NewFileCache().snapshot, body)
	}
}
