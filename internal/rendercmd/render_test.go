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

package rendercmd

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/renderpipeline"
)

func TestMatrixWriteFailure(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"module.yaml":         "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": "type: object\nproperties: {}\n",
		"templates/item.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: demo}\n",
	} {
		file := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
	}

	m := renderpipeline.Module{Path: dir, Name: "demo"}
	ed := renderpipeline.Edition{Name: "default", ValuesFile: "values.yaml"}

	var ids []string

	failure := errors.New("write failure")
	report, err := renderMatrix(t.Context(), m, ed, renderpipeline.Options{Limit: 1}, func(id string, _ map[string]string) error {
		ids = append(ids, id)
		if id == "default" || id == "minimal" {
			return failure
		}

		return nil
	})
	require.ErrorIs(t, err, failure)
	require.False(t, report.Complete)
	require.Len(t, ids, len(report.Attempts))
	require.Contains(t, ids, "minimal")

	for i, a := range report.Attempts {
		require.Equal(t, ids[i], a.ID)

		if a.ID == "default" || a.ID == "minimal" {
			require.Equal(t, "processing failed", a.Error)
		} else {
			require.Empty(t, a.Error)
		}
	}
}

func TestModuleGlobalProfiles(t *testing.T) {
	root := t.TempDir()

	write := func(name, body string) {
		file := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
	}
	for _, name := range []string{"demo", "other"} {
		write(name+"/module.yaml", "name: "+name+"\nnamespace: demo\n")
		write(name+"/openapi/values.yaml", "type: object\nproperties:\n  enabled: {type: boolean, default: false}\n")
	}

	write("demo/templates/item.yaml", `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ default "base" .Values.global.testName }}
data:
  enabled: "{{ .Values.demo.enabled | default false }}"
`)
	write("demo/.dmt/global-values/a.yaml", "global: {testName: first}")
	write("demo/.dmt/global-values/b.yml", "global: {testName: second}")
	write("other/templates/item.yaml", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: other}")

	check := func(path, name string) {
		data, err := os.ReadFile(filepath.Join(root, path, "templates/item.yaml"))
		require.NoError(t, err)
		require.Contains(t, string(data), "name: "+name)
	}

	require.NoError(t, Render(root, ""))
	check("demo/rendered/default/default", "base")
	check("demo/rendered/default/a", "first")
	check("demo/rendered/default/b", "second")
	check("other/rendered", "other")
	require.NoError(t, Run(t.Context(), root, "", &renderpipeline.Options{Limit: 3}))
	check("demo/rendered/default/default-global-a", "first")
	check("demo/rendered/default/default-global-b", "second")
	check("demo/rendered/default/matrix-0001-global-a", "first")
	check("demo/rendered/default/matrix-0001-global-b", "second")
}
