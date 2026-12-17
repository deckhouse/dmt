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
	"fmt"
	"math"
	"testing"

	"github.com/go-openapi/spec"
	"github.com/stretchr/testify/require"
)

func flagSchema(n int) *spec.Schema {
	s := &spec.Schema{}

	s.Properties = spec.SchemaProperties{}
	for i := range n {
		s.Properties[fmt.Sprintf("flag%02d", i)] = *spec.BoolProperty()
	}

	return s
}

func TestFilteredCartesianKeepsShapeAndIDs(t *testing.T) {
	s := flagSchema(3)
	sweep, count, strategy, saturated := OrderedSweepFiltered(s, "demo", 9, 1, func(paths [][]string) [][]string {
		require.Equal(t, [][]string{{"flag00"}, {"flag01"}, {"flag02"}}, paths)
		return paths[1:2]
	})
	require.False(t, saturated)
	require.Equal(t, 5, count)
	require.Equal(t, "cartesian", strategy)

	var ids []int
	for id, build := range sweep(20) {
		ids = append(ids, id)

		require.Equal(t, true, build()["demo"].(map[string]any)["flag01"])
	}

	require.Equal(t, []int{1, 2, 5, 6}, ids)

	for _, n := range []int{0, 1} {
		sweep, count, _, _ := OrderedSweepFiltered(flagSchema(n), "demo", 1, 1, func([][]string) [][]string {
			t.Fatal("no axes to exclude")
			return nil
		})
		require.Equal(t, 1, count)

		for range sweep(100) {
			t.Fatal("expected only the default")
		}
	}
}

func TestFilteredAxesProtectOverlappingPaths(t *testing.T) {
	s := flagSchema(1)
	parent := flagSchema(1)
	parent.Extensions = spec.Extensions{xExamples: []any{false, map[string]any{"flag00": true}}}
	s.Properties["config"] = *parent
	_, count, strategy, _ := OrderedSweepFiltered(s, "demo", 10, 1, func(paths [][]string) [][]string {
		require.Equal(t, [][]string{{"flag00"}}, paths)
		return append(paths, []string{"config"}, []string{"config", "flag00"})
	})
	require.Equal(t, 5, count)
	require.Equal(t, "cartesian", strategy)
}

func TestFilteredPairwisePrefixes(t *testing.T) {
	s := flagSchema(5)
	sweep, count, strategy, saturated := OrderedSweepFiltered(s, "demo", 8, 1, func(paths [][]string) [][]string {
		return paths[:2]
	})
	require.True(t, saturated)
	require.Equal(t, "pairwise", strategy)
	require.Equal(t, 8, count)

	want := []int{6, 3, 4, 5, 14, 15, 16}
	for n := 1; n <= len(want); n++ {
		var got []int
		for id := range sweep(n) {
			got = append(got, id)
		}

		require.Equal(t, want[:n], got)
	}
}

func TestFilteredPairwisePromotion(t *testing.T) {
	s := flagSchema(5)

	filter := func(paths [][]string) [][]string { return paths[:2] }
	for _, tc := range []struct {
		limit, profiles, count int
		strategy               string
		saturated              bool
	}{
		{17, 1, 8, "pairwise", true},
		{18, 3, 8, "pairwise", false},
		{18, 2, 9, "cartesian", false},
	} {
		sweep, count, strategy, saturated := OrderedSweepFiltered(s, "demo", tc.limit, tc.profiles, filter)
		require.Equal(t, tc.saturated, saturated)
		require.Equal(t, tc.strategy, strategy)
		require.Equal(t, tc.count, count)
		original, _, _ := OrderedSweep(s, "demo", tc.limit)

		prev := map[int]any{}
		for id, build := range original(tc.limit) {
			prev[id] = build()
		}

		found := map[int]bool{}
		for id, build := range sweep(tc.limit) {
			require.False(t, found[id])

			found[id] = true
			if id <= 16 {
				require.Equal(t, prev[id], build())
			} else {
				require.Equal(t, "cartesian", strategy)
			}
		}

		require.Len(t, found, tc.count-1)
	}
}

func TestFilteredAllAxesAndOverflow(t *testing.T) {
	for _, tc := range []struct{ axes, limit, baseID int }{
		{1, 2, 1},
		{3, math.MaxInt, 1},
		{70, math.MaxInt, 71}, // Original product overflows. Pairwise base follows 70 singles.
	} {
		n, limit := tc.axes, tc.limit
		sweep, count, _, _ := OrderedSweepFiltered(flagSchema(n), "demo", limit, 1, func(paths [][]string) [][]string {
			return paths
		})
		require.Equal(t, 2, count)

		var ids []int
		for id, build := range sweep(limit) {
			ids = append(ids, id)
			values := build()["demo"].(map[string]any)
			require.Len(t, values, n)

			for _, value := range values {
				require.Equal(t, true, value)
			}
		}

		require.Equal(t, []int{tc.baseID}, ids)
	}
}

func TestPairwiseIDsMatchEnumeration(t *testing.T) {
	axes := axesOfSize(3, 4, 2, 5)
	combos := pairwise(axes, 1000)
	count, id := pairwiseIDs(axes)
	require.Len(t, combos, count)

	for i, combo := range combos {
		require.Equal(t, i+1, id(0, combo))
	}
}
