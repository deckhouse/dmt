package renderpipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
)

func TestLoadGlobalProfiles(t *testing.T) {
	root := t.TempDir()
	profiles, err := LoadGlobalProfiles(root)
	require.NoError(t, err)
	require.Empty(t, profiles)

	dir := filepath.Join(root, ".dmt", "global-values")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "nested"), 0700))

	for name, body := range map[string]string{
		"nested/bad.yaml": "invalid",
		"README.md":       "ignored",
		"second.yml":      "global: {test: true}",
		"first.yaml":      "global: {nested: {enabled: false, count: 0, name: ''}, items: []}",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}

	profiles, err = LoadGlobalProfiles(root)
	require.NoError(t, err)
	require.Len(t, profiles, 2)
	require.Equal(t, "first", profiles[0].Name)
	require.Equal(t, "second", profiles[1].Name)

	base := chartutil.Values{"global": map[string]any{"nested": map[string]any{"enabled": true, "count": 3, "name": "old", "keep": true}, "items": []any{"original"}}}
	first := profiles[0].ApplyValues(base)["global"].(map[string]any)
	require.Empty(t, first["items"])
	require.Equal(t, map[string]any{"enabled": false, "count": 0, "name": "", "keep": true}, first["nested"])

	second := profiles[1].ApplyValues(base)["global"].(map[string]any)
	require.Equal(t, []any{"original"}, second["items"])
	require.NotContains(t, base["global"], "test")
}

func TestInvalidGlobalProfiles(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"empty":              {},
		"reserved":           {"default.yaml": "global: {}"},
		"duplicate":          {"a.yml": "global: {}", "a.yaml": "global: {}"},
		"missing":            {"a.yaml": "{}"},
		"wrong type":         {"a.yaml": "global: []"},
		"extra":              {"a.yaml": "global: {}\nmodule: {}"},
		"multiple documents": {"a.yaml": "global: {}\n---\nglobal: {}"},
		"syntax":             {"a.yaml": "global: ["},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, ".dmt", "global-values")
			require.NoError(t, os.MkdirAll(dir, 0700))

			for file, data := range files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(data), 0600))
			}

			_, err := LoadGlobalProfiles(root)
			require.ErrorContains(t, err, dir)
		})
	}
}
