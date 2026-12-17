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

package inventorycmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/inventory"
	"github.com/deckhouse/dmt/internal/renderpipeline"
)

// The reference lives in a separate repository. CI fixtures remain standalone.
func TestDeckhouseAlerts(t *testing.T) {
	root := os.Getenv("DMT_DECKHOUSE_ROOT")
	if root == "" {
		t.Skip("set DMT_DECKHOUSE_ROOT to a Deckhouse checkout")
	}

	type reference struct {
		Alerts []inventory.AlertDoc `json:"alerts"`
	}

	data, err := os.ReadFile(filepath.Join(root, "docs/documentation/_data/deckhouse-alerts.yml"))
	require.NoError(t, err)

	var expected, actual reference
	require.NoError(t, yaml.Unmarshal(data, &expected))

	var fromModules []inventory.AlertDoc

	for _, row := range expected.Alerts {
		if strings.HasPrefix(row.Source, "modules/") {
			fromModules = append(fromModules, row)
		}
	}

	require.NotEmpty(t, fromModules)
	out := t.TempDir()
	require.NoError(t, Run(t.Context(), filepath.Join(root, "modules"), out, renderpipeline.Options{Limit: 1}, []string{"alerts"}))
	report, err := os.ReadFile(filepath.Join(out, "inventory/deckhouse-alerts.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(report, &actual))
	require.Len(t, actual.Alerts, len(fromModules))

	for i, expectedAlert := range fromModules {
		require.Equal(t, expectedAlert, actual.Alerts[i], "alert %d", i)
	}
}

// Compare section data and source filenames independently of witness IDs.
// The reference is the ordinary matrix of the same reviewed checkout.
func TestCiliumProjectedInventory(t *testing.T) {
	root := os.Getenv("DMT_DECKHOUSE_ROOT")
	if root == "" {
		t.Skip("set DMT_DECKHOUSE_ROOT to the reviewed Deckhouse checkout")
	}

	module := filepath.Join(root, "modules/021-cni-cilium")
	out := t.TempDir()
	opts := renderpipeline.Options{Limit: 100}
	require.NoError(t, Run(t.Context(), module, out, opts, nil))

	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(out, "inventory", name))
		require.NoError(t, err)

		return data
	}

	const prefix = "cni-cilium/default/"

	var projected renderpipeline.Report
	require.NoError(t, json.Unmarshal(read(prefix+"coverage.json"), &projected))
	require.NotNil(t, projected.Projection)
	require.Len(t, projected.Projection.Inputs, 36)
	require.Equal(t, "20384317440", projected.Projection.Full)
	require.Equal(t, "6", projected.Projection.Inventory.Count)
	require.Equal(t, "26542080", projected.Projection.Templates["templates/agent/daemonset.yaml"].Count)

	normalized := func(name string) any {
		var doc map[string]any
		require.NoError(t, json.Unmarshal(read(name), &doc))

		for _, section := range doc {
			rows, _ := section.([]any)
			for _, raw := range rows {
				row := raw.(map[string]any)
				delete(row, "variants")

				sources, _ := row["sources"].([]any)
				for _, src := range sources {
					delete(src.(map[string]any), "variants")
				}
			}
		}

		return doc
	}
	data := normalized(prefix + "inventory.json")
	roles := normalized("user-authz.json")
	alerts := read("deckhouse-alerts.json")
	index := read("index.json")
	opts.ProjectInventory = true
	opts.Limit = 37
	require.ErrorContains(t, Run(t.Context(), module, out, opts, nil), "matrix-limit")
	require.Equal(t, index, read("index.json"))
	require.Equal(t, data, normalized(prefix+"inventory.json"))

	// Exercise the automatic retry after the first sweep consumes the
	// budget. The fresh ordinary collector must have no projected IDs.
	opts.ProjectInventory = false
	require.NoError(t, Run(t.Context(), module, out, opts, nil))
	require.NotContains(t, string(read(prefix+"coverage.json")), "projected-")
	require.NotContains(t, string(read(prefix+"inventory.json")), "projected-")

	// Use the ordinary planner as an independent reference.
	opts = renderpipeline.Options{Limit: 100000}
	require.NoError(t, run(t.Context(), module, out, opts, nil, false))
	require.Equal(t, index, read("index.json"))
	require.Equal(t, alerts, read("deckhouse-alerts.json"))
	require.Equal(t, data, normalized(prefix+"inventory.json"))
	require.Equal(t, roles, normalized("user-authz.json"))
}
