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

package matrix

import (
	"math/big"
	"slices"
	"testing"

	"github.com/go-openapi/spec"
	"github.com/stretchr/testify/require"
)

func TestCartesianProjection(t *testing.T) {
	full := NewCartesian(flagSchema(30))
	paths := full.Paths()
	projected := full.Project(paths[:5])
	require.Equal(t, paths[:5], projected.Paths())
	paths[0][0] = "changed"

	require.Equal(t, "flag00", full.Paths()[0][0])
	require.Equal(t, big.NewInt(1<<30), full.Size())
	require.Equal(t, big.NewInt(32), projected.Size())
	builds := slices.Collect(projected.Sweep("demo"))
	require.Len(t, builds, 32)

	for i, build := range builds {
		vals := build()["demo"].(map[string]any)
		require.Len(t, vals, 30)
		require.Equal(t, i%2 == 0, vals["flag04"])
		require.Equal(t, true, vals["flag05"])
		vals["flag05"] = false

		require.Equal(t, true, build()["demo"].(map[string]any)["flag05"])
	}
}

func TestCartesianObjectProjection(t *testing.T) {
	schema := flagSchema(1)
	parent := flagSchema(2)
	parent.Extensions = spec.Extensions{xExamples: []any{false, map[string]any{"flag00": true}}}
	schema.Properties["config"] = *parent

	full := NewCartesian(schema)
	for _, path := range [][]string{{"config"}, {"config", "flag00"}, {"config", "other"}} {
		projected := full.Project([][]string{path})
		require.Equal(t, big.NewInt(8), projected.Size())
		builds := slices.Collect(projected.Sweep("demo"))
		require.Len(t, builds, 8)
		require.Equal(t, false, builds[0]()["demo"].(map[string]any)["config"])
		require.Equal(t, map[string]any{"flag00": false, "flag01": false}, builds[7]()["demo"].(map[string]any)["config"])
	}

	require.Equal(t, big.NewInt(2), full.Project([][]string{{"flag00"}}).Size())
	require.Equal(t, full.Size(), full.Project([][]string{{}}).Size())

	for _, c := range []Cartesian{full.Project(nil), NewCartesian(nil)} {
		require.Empty(t, c.Paths())
		require.Equal(t, big.NewInt(1), c.Size())
		require.Len(t, slices.Collect(c.Sweep("demo")), 1)
	}
}

func TestCartesianBeyondMachineSize(t *testing.T) {
	product := NewCartesian(flagSchema(128))
	require.Equal(t, new(big.Int).Lsh(big.NewInt(1), 128), product.Size())

	count := 0
	for range product.Sweep("demo") {
		count++
		if count == 2 {
			break
		}
	}

	require.Equal(t, 2, count)
}

func TestSweepSizeMatchesPlanner(t *testing.T) {
	for _, n := range []int{0, 1, 3, 7, 128} {
		schema := flagSchema(n)

		product := NewCartesian(schema)
		for _, limit := range []int{1, 2, 7, 100, 150} {
			_, count, _ := OrderedSweep(schema, "demo", limit)
			require.Equal(t, count-1, product.SweepSize(limit))
		}
	}
}

func TestProjectedRepresentatives(t *testing.T) {
	full := NewCartesian(flagSchema(30))
	projected := full.Project(full.Paths()[:5])
	seen := map[[5]int]bool{}
	rotated := map[any]bool{}

	for indices, build := range full.Representatives(projected, "demo", 0) {
		require.Len(t, indices, 5)
		tuple := [5]int(indices)
		require.False(t, seen[tuple])
		seen[tuple] = true

		vals := build()["demo"].(map[string]any)
		for i, path := range projected.Paths() {
			require.Equal(t, indices[i] == 0, vals[path[0]])
		}

		rotated[vals["flag05"]] = true
	}

	require.Len(t, seen, 32)
	require.Len(t, rotated, 2)
}
