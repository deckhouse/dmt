package static

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/flags"
	"github.com/deckhouse/dmt/internal/manager"
	"github.com/deckhouse/dmt/pkg/config"
	"github.com/deckhouse/dmt/pkg/errors"
)

// TestTargetsFailsWhenGlobalValuesAreUnreadable reproduces deckhouse linted outside
// /deckhouse: the $ref in global-hooks/openapi/values.yaml points at a file that is
// not there, no module can be built, and the run must fail instead of passing empty.
func TestTargetsFailsWhenGlobalValuesAreUnreadable(t *testing.T) {
	root := t.TempDir()
	openapi := filepath.Join(root, "global-hooks", "openapi")
	require.NoError(t, os.MkdirAll(openapi, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "modules"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(openapi, "config-values.yaml"), []byte("type: object\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(openapi, "values.yaml"), []byte(`type: object
properties:
  clusterConfiguration:
    $ref: '/nonexistent/candi/openapi/cluster_configuration.yaml#/apiVersions/0/openAPISpec'
`), 0o644))

	err := NewSource(root).Targets(t.Context(), nil, errors.NewLintRuleErrorsList(), func(manager.Target) bool {
		t.Fatal("no module may be linted without global values")

		return false
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "get global values")
	assert.Contains(t, err.Error(), "cluster_configuration.yaml")
}

// TestMergeValuesLeavesBaseAlone is the guard for the invariant every matrix render
// depends on: the --values-file tree is shared by all of them, so a variant that
// wrote into it would hand its own overrides to every variant rendered afterwards
// and each one would be linted under the union of the combinations before it.
func TestMergeValuesLeavesBaseAlone(t *testing.T) {
	base := chartutil.Values{
		"mod": map[string]any{
			"enabled": false,
			"nested":  map[string]any{"mode": "Direct"},
			"list":    []any{"a"},
		},
	}

	first := mergeValues(base, chartutil.Values{"mod": map[string]any{"enabled": true}})
	assert.Equal(t, true, first["mod"].(map[string]any)["enabled"])

	second := mergeValues(base, chartutil.Values{
		"mod": map[string]any{"nested": map[string]any{"mode": "Proxy"}},
	})

	assert.Equal(t, false, base["mod"].(map[string]any)["enabled"],
		"the first variant's override must not have reached the shared base")
	assert.Equal(t, "Direct", base["mod"].(map[string]any)["nested"].(map[string]any)["mode"],
		"the second variant's override must not have reached the shared base")
	assert.Equal(t, false, second["mod"].(map[string]any)["enabled"],
		"a variant must render with its own overrides only, not those of earlier ones")
}

// TestMergeValuesWithoutOverridesSharesTheBase pins the plain (non-matrix) path: the
// single render of a module is handed the values tree as it is, with no copying.
func TestMergeValuesWithoutOverridesSharesTheBase(t *testing.T) {
	base := chartutil.Values{"mod": map[string]any{"enabled": true}}

	assert.Equal(t, base, mergeValues(base, nil))
	assert.Nil(t, mergeValues(nil, nil))
}

func TestLocalGlobalProfiles(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"module.yaml":                "name: demo\nnamespace: demo\n",
		"openapi/config-values.yaml": "type: object\n",
		"openapi/values.yaml":        "type: object\nproperties:\n  enabled: {type: boolean, default: false}\n",
		"templates/item.yaml": `{{ if .Values.global.broken }}{{ fail "broken" }}{{ end }}
apiVersion: v1
kind: ConfigMap
metadata: {name: demo}
data:
  enabled: "{{ .Values.demo.enabled }}"
`,
		".dmt/global-values/bad.yaml":   "global: {broken: true}",
		".dmt/global-values/empty.yaml": "global: {enabledModules: []}",
		".dmt/global-values/other.yml":  "global: {test: true}",
		"override.yaml":                 "global: {enabledModules: [foo]}",
	} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}

	cfg, err := config.NewDefaultRootConfig(dir)
	require.NoError(t, err)

	old := flags.ValuesFile

	t.Cleanup(func() { flags.ValuesFile = old })

	flags.ValuesFile = filepath.Join(dir, "override.yaml")

	for _, matrix := range []bool{false, true} {
		list := errors.NewLintRuleErrorsList()
		seen := map[string]int{}
		err := NewSource(dir, WithMatrix(matrix, 3)).Targets(t.Context(), cfg, list, func(target manager.Target) bool {
			defer target.Module.Release()

			seen[target.GlobalProfile]++

			global := target.Module.GetValues()["global"].(map[string]any)
			if target.GlobalProfile == "empty" {
				require.Empty(t, global["enabledModules"])
			} else {
				require.Equal(t, []any{"foo"}, global["enabledModules"])
			}

			return true
		})
		require.NoError(t, err)
		require.NotEmpty(t, list.GetErrors())
		require.Equal(t, []string{"bad"}, list.GetErrors()[0].GlobalProfiles)
		require.Equal(t, 1, seen["default"])
		require.Equal(t, seen["empty"], seen["other"])

		if matrix {
			require.Greater(t, seen["empty"], 1)
		} else {
			require.Equal(t, 1, seen["empty"])
		}
	}
}
