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

package static

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/manager"
	"github.com/deckhouse/dmt/internal/renderpipeline"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/config"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestMatrixWarnings(t *testing.T) {
	r := renderpipeline.Report{Coverage: coverage.Report{Summary: coverage.Summary{Status: "incomplete", Total: 6, Hit: 3}}}
	for _, line := range []int{20, 5, 20} {
		r.Coverage.Branches = append(r.Coverage.Branches, coverage.Branch{File: "templates/a.yaml", Line: line, Kind: "range", Then: true})
	}

	r.Attempts = []renderpipeline.Attempt{{ID: "matrix-0002", Error: "render failed"}, {ID: "matrix-0002", Error: "render failed"}}
	text := matrixWarning(r)
	require.Equal(t, 1, strings.Count(text, "matrix-0002"))
	require.Contains(t, text, "templates/a.yaml:5, 20")
	require.NotContains(t, text, "unreachable")

	r.Coverage.Status = "unknown"
	require.NotContains(t, matrixWarning(r), "Not reached")
	require.Empty(t, matrixWarning(renderpipeline.Report{}))
}

func TestMatrixLintGroupsByModule(t *testing.T) {
	dir := t.TempDir()

	for _, mod := range []string{"first", "second"} {
		for name, body := range map[string]string{
			"module.yaml":                "name: " + mod + "\nnamespace: test\n",
			"openapi/config-values.yaml": "type: object\n",
			"openapi/values.yaml":        "type: object\nproperties:\n  enabled: {type: boolean, default: false}\n",
			"templates/item.yaml": `{{ if .Values.` + mod + `.enabled }}{{ fail "secret-text" }}{{ end }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if false }}never{{ else }}demo{{ end }}
`,
		} {
			path := filepath.Join(dir, mod, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
			require.NoError(t, os.WriteFile(path, []byte(body), 0600))
		}
	}

	cfg, err := config.NewDefaultRootConfig(dir)
	require.NoError(t, err)

	for _, enabled := range []bool{false, true} {
		list := errors.NewLintRuleErrorsList()
		err := NewSource(dir, WithMatrix(enabled, 3)).Targets(t.Context(), cfg, list, func(target manager.Target) bool {
			target.Module.Release()
			return true
		})
		require.NoError(t, err)

		var names []string

		for _, e := range list.GetErrors() {
			if e.RuleID != manager.MatrixWarningRule {
				continue
			}

			require.Equal(t, pkg.Warn, e.Level)
			require.Contains(t, e.Text, "render failed")
			require.Contains(t, e.Text, "Unreachable if (then) — constant false")
			require.Contains(t, e.Text, "Not reached")
			require.NotContains(t, e.Text, "secret-text")
			names = append(names, e.ModuleID)
		}

		if enabled {
			require.ElementsMatch(t, []string{"first", "second"}, names)
		} else {
			require.Empty(t, names)
		}
	}
}

func TestCompleteMatrixWarnsAboutExcludedOutcomes(t *testing.T) {
	b := coverage.Branch{File: "templates/a.yaml", Line: 8, Kind: "range", Then: true, ElseUnreachable: "if on line 6 skips empty collections"}
	r := renderpipeline.Report{Coverage: coverage.Report{
		Summary:  coverage.Summary{Status: "complete", Hit: 1, Total: 1, Unreachable: 1},
		Branches: []coverage.Branch{b, b},
	}}
	msg := matrixWarning(r)
	require.Equal(t, 1, strings.Count(msg, "templates/a.yaml:8"))
	require.Contains(t, msg, "Unreachable range (empty)")
	require.Contains(t, msg, "if on line 6")
	require.Contains(t, msg, "No change needed")
	require.NotContains(t, msg, "Not reached")

	b.HasElse = true
	r.Coverage.Branches = []coverage.Branch{b}
	require.Contains(t, matrixWarning(r), "Remove the dead else block")
}
