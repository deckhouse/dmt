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

package modules

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/loader/archive"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func TestChartGitIgnore(t *testing.T) {
	for _, key := range []string{"CI", "GITLAB_CI", "GITHUB_ACTIONS", "CI_JOB", "CI_JOB_ID"} {
		t.Setenv(key, "")
	}

	t.Setenv("CI", "false")

	for _, mode := range []string{"worktree", "standalone"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "module")
			write := func(name, data string) {
				path := filepath.Join(dir, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
				require.NoError(t, os.WriteFile(path, []byte(data), 0600))
			}
			write(".gitignore", "local/\n*.tmp\n!keep.tmp\n")
			write(".helmignore", "helm-only/\n")
			write("templates/cm.yaml", `apiVersion: v1
kind: ConfigMap
metadata:
  name: example
  annotations:
    ignored: '{{ len (.Files.GetBytes "local/ref_full.txt.zst") }}'
    visible: '{{ len (.Files.GetBytes "visible.zst") }}'
`)
			write("drop.tmp", "")
			write("keep.tmp", "ok")
			write("helm-only/drop", "")
			write("local/ref_full.txt.zst", "")

			large := filepath.Join(dir, "local/ref_full.txt.zst")
			require.NoError(t, os.Truncate(large, archive.MaxDecompressedFileSize+1))

			if mode == "worktree" {
				require.NoError(t, exec.Command("git", "init", "-q", root).Run())
				write("tracked.tmp", "tracked")
				require.NoError(t, exec.Command("git", "-C", dir, "add", "-f", "tracked.tmp").Run())
				write("nested/.gitignore", "scratch\n")
				write("nested/scratch", "")
			}

			chart, err := LoadModuleAsChart("example", dir)
			require.NoError(t, err)

			names := make([]string, 0, len(chart.Files))
			for _, file := range chart.Files {
				names = append(names, file.Name)
			}

			require.NotContains(t, names, "local/ref_full.txt.zst")
			require.Contains(t, names, "keep.tmp")
			require.NotContains(t, names, "drop.tmp")
			require.NotContains(t, names, "helm-only/drop")

			if mode == "worktree" {
				require.Contains(t, names, "tracked.tmp")
				require.NotContains(t, names, "nested/scratch")
			}

			opts := render.Options{Path: dir}
			objects, err := render.Render(t.Context(), "default", "example", opts)
			require.NoError(t, err)
			require.Len(t, objects, 1)
			require.Equal(t, "0", objects[0].GetAnnotations()["ignored"])

			for _, key := range []string{"CI", "CI_JOB", "CI_JOB_ID", "GITLAB_CI", "GITHUB_ACTIONS"} {
				t.Run(key, func(t *testing.T) {
					t.Setenv(key, "1")

					ciChart, err := LoadModuleAsChart("example", dir)
					require.NoError(t, err)

					ciNames := make([]string, 0, len(ciChart.Files))
					for _, file := range ciChart.Files {
						ciNames = append(ciNames, file.Name)
					}

					require.Contains(t, ciNames, "local/ref_full.txt.zst")
					require.NotContains(t, ciNames, "helm-only/drop")
					rendered, err := render.Render(t.Context(), "default", "example", opts)
					require.NoError(t, err)
					require.Len(t, rendered, 1)
					require.Equal(t, strconv.FormatInt(archive.MaxDecompressedFileSize+1, 10), rendered[0].GetAnnotations()["ignored"])
				})
			}

			require.NoError(t, os.Rename(large, filepath.Join(dir, "visible.zst")))
			objects, err = render.Render(t.Context(), "default", "example", opts)
			require.NoError(t, err)
			require.Len(t, objects, 1)
			require.Equal(t, strconv.FormatInt(archive.MaxDecompressedFileSize+1, 10), objects[0].GetAnnotations()["visible"])
		})
	}
}
