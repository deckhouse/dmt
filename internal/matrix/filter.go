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
	"math"
	"slices"
)

// Only independent axes can be fixed in isolation. An object example
// can change the shape of the subtree containing another axis.
func fixedAxes(axes []Axis, unused func([][]string) [][]string) ([]Axis, bool) {
	if unused == nil {
		return axes, false
	}

	var (
		paths   [][]string
		indices []int
	)

	for i, axis := range axes {
		if len(axis.Path) == 0 {
			continue
		}

		overlaps := false

		for j, other := range axes {
			n := min(len(axis.Path), len(other.Path))
			if i != j && slices.Equal(axis.Path[:n], other.Path[:n]) {
				overlaps = true
				break
			}
		}

		if !overlaps {
			paths = append(paths, slices.Clone(axis.Path))
			indices = append(indices, i)
		}
	}

	if len(paths) == 0 {
		return axes, false
	}

	var filtered []Axis

	for _, path := range unused(paths) {
		for _, i := range indices {
			if slices.Equal(axes[i].Path, path) {
				if filtered == nil {
					filtered = slices.Clone(axes)
				}

				filtered[i].Values = axes[i].Values[:1]

				break
			}
		}
	}

	if filtered == nil {
		return axes, false
	}

	return filtered, true
}

// The original Cartesian product fits the budget, so every partial index fits.
func cartesianIDs(axes []Axis) func(int, []int) int {
	return func(_ int, combo []int) int {
		id := 0
		for i, digit := range combo {
			id = id*len(axes[i].Values) + digit
		}

		return id + 1
	}
}

// pairwiseIDs indexes the original singles, base and pairs without building
// discarded tuples. Extra Cartesian tuples use a disjoint range after them.
// When the original range overflows, the caller uses dense IDs throughout.
func pairwiseIDs(axes []Axis) (int, func(int, []int) int) {
	// A single overflowing axis historically starts at digit one and
	// omits base. Its fixed projection represents the first such tuple.
	if len(axes) == 1 {
		return len(axes[0].Values) - 1, func(int, []int) int { return 1 }
	}

	singles := make([]int, len(axes))

	base := 1
	for i, axis := range axes {
		singles[i] = base - 1

		width := len(axis.Values) - 1
		if width > math.MaxInt-base {
			return math.MaxInt, nil
		}

		base += width
	}

	pairs := make([]int, len(axes))

	size := base
	for i, axis := range axes {
		pairs[i] = size
		width := len(axis.Values) - 1

		later := base - 1 - singles[i] - width
		if width > 0 && later > (math.MaxInt-size)/width {
			return math.MaxInt, nil
		}

		size += width * later
	}

	return size, func(index int, combo []int) int {
		first, second := -1, -1

		for i, digit := range combo {
			if digit == 0 {
				continue
			}

			switch {
			case first < 0:
				first = i
			case second < 0:
				second = i
			default:
				return size + index
			}
		}

		if first < 0 {
			return base
		}

		if second < 0 {
			return singles[first] + combo[first]
		}

		width := len(axes[first].Values) - 1
		between := singles[second] - singles[first] - width

		return pairs[first] + width*between + (combo[first]-1)*(len(axes[second].Values)-1) + combo[second]
	}
}
