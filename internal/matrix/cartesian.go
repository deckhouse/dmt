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
	"iter"
	"math/big"
	"slices"

	"github.com/go-openapi/spec"
	"helm.sh/helm/v3/pkg/chartutil"
)

// Cartesian is the schema product for one profile, excluding the separate
// default render. Fixed axes remain in the overrides to preserve their shape.
type Cartesian struct {
	axes []Axis
}

// NewCartesian discovers axes once for use by multiple template projections.
func NewCartesian(schema *spec.Schema) Cartesian {
	return Cartesian{axes: discoverAxes(schema)}
}

// Paths returns the module-relative paths that still vary, in schema order.
func (c Cartesian) Paths() [][]string {
	var paths [][]string

	for _, axis := range c.axes {
		if len(axis.Values) > 1 {
			paths = append(paths, slices.Clone(axis.Path))
		}
	}

	return paths
}

// Size counts tuples before deduplication, including one tuple for an empty product.
func (c Cartesian) Size() *big.Int {
	size := big.NewInt(1)
	for _, axis := range c.axes {
		size.Mul(size, big.NewInt(int64(len(axis.Values))))
	}

	return size
}

// Project keeps axes overlapping used fields and fixes other groups at their
// first choice. Pass an empty list only for proven constant templates. For
// unknown dependencies, retain the original product.
func (c Cartesian) Project(used [][]string) Cartesian {
	axes := slices.Clone(c.axes)
	// The schema walk emits each object axis before its contiguous descendants.
	// A scalar choice can suppress every nested assignment, so keep the entire
	// group whenever its root overlaps a read, even a read of one leaf.
	for i := 0; i < len(axes); {
		root := axes[i].Path

		end := i + 1
		for end < len(axes) && len(axes[end].Path) > len(root) && slices.Equal(axes[end].Path[:len(root)], root) {
			end++
		}

		if !slices.ContainsFunc(used, func(path []string) bool {
			n := min(len(path), len(root))
			return slices.Equal(path[:n], root[:n])
		}) {
			for j := i; j < end; j++ {
				axes[j].Values = axes[j].Values[:1]
			}
		}

		i = end
	}

	return Cartesian{axes: axes}
}

// Sweep streams builders in schema order without materializing the product.
// Builders can be retained and called repeatedly, producing independent trees.
func (c Cartesian) Sweep(key string) iter.Seq[Override] {
	return func(yield func(Override) bool) {
		for combo := range cartesianSeq(c.axes) {
			if !yield(func() chartutil.Values { return buildOverride(key, c.axes, combo) }) {
				return
			}
		}
	}
}

// SweepSize counts ordinary automatic tuples for a single profile, excluding
// the default. Do not allocate the pairwise matrix just to compare plans.
func (c Cartesian) SweepSize(limit int) int {
	if limit <= 1 || len(c.axes) == 0 {
		return 0
	}

	if n, ok := cartesianSize(c.axes, limit-1); ok {
		return n
	}

	n, _ := pairwiseIDs(c.axes)

	return min(n, limit-1)
}

// Representatives enumerates the projected product exactly once. Rotate
// independent, unobserved choices to exercise more branches in the same
// renders. Report schema indices only, never raw values.
func (c Cartesian) Representatives(projected Cartesian, key string, offset int) iter.Seq2[[]int, Override] {
	return func(yield func([]int, Override) bool) {
		for combo := range cartesianSeq(projected.axes) {
			var indices []int

			for i, a := range c.axes {
				if len(projected.axes[i].Values) > 1 {
					indices = append(indices, combo[i])
					continue
				}
				// Use different periods for adjacent axes so nested guards can
				// observe both equal and different settings.
				combo[i] = (offset / (1 << (i % 3))) % len(a.Values)
			}

			if !yield(indices, func() chartutil.Values { return buildOverride(key, c.axes, combo) }) {
				return
			}

			offset++
		}
	}
}
