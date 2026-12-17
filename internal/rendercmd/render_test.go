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
