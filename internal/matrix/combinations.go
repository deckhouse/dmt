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
	"slices"
)

// combinationsSeq returns a lazy sequence of index-tuples (one value index per
// axis) to render, plus the total number it will yield. When the full cartesian
// product fits within limit it is streamed in full — generated one tuple at a
// time via a mixed-radix counter, so a schema that expands to millions of
// combinations never materializes them all at once. Otherwise an all-pairs set
// is built (bounded, and capped at limit) so every pair of axis values still
// co-occurs in at least one tuple.
func combinationsSeq(axes []Axis, limit int) (iter.Seq[[]int], int) {
	if len(axes) == 0 || limit <= 0 {
		return sliceSeq[[]int](nil), 0
	}

	if size, ok := cartesianSize(axes, limit); ok {
		return cartesianSeq(axes), size
	}

	combos := pairwise(axes, limit)

	return sliceSeq(combos), len(combos)
}

// combinations collects combinationsSeq into a slice. It is a convenience for
// tests; production code consumes the lazy sequence directly.
func combinations(axes []Axis, limit int) [][]int {
	seq, _ := combinationsSeq(axes, limit)
	return slices.Collect(seq)
}

// sliceSeq adapts a slice into an iter.Seq without copying its elements.
func sliceSeq[T any](s []T) iter.Seq[T] {
	return func(yield func(T) bool) {
		for i := range s {
			if !yield(s[i]) {
				return
			}
		}
	}
}

// cartesianSize returns the product of axis lengths, and false if it exceeds
// limit (short-circuiting to avoid overflow on pathological schemas).
func cartesianSize(axes []Axis, limit int) (int, bool) {
	size := 1

	for i := range axes {
		width := len(axes[i].Values)
		if width == 0 || size > limit/width {
			return 0, false
		}

		size *= width
	}

	return size, true
}

// cartesianSeq lazily yields every index-tuple of the axes' cartesian product
// via a mixed-radix counter, allocating only the single tuple it is about to
// yield. This is what lets --matrix mode enumerate an arbitrarily large product
// (e.g. a module expanding to >1M combinations) without holding it in memory.
func cartesianSeq(axes []Axis) iter.Seq[[]int] {
	return func(yield func([]int) bool) {
		idx := make([]int, len(axes))

		for {
			combo := make([]int, len(axes))
			copy(combo, idx)

			if !yield(combo) {
				return
			}

			// increment the mixed-radix counter
			pos := len(axes) - 1
			for pos >= 0 {
				idx[pos]++
				if idx[pos] < len(axes[pos].Values) {
					break
				}

				idx[pos] = 0
				pos--
			}

			if pos < 0 {
				return
			}
		}
	}
}

// pairwise returns a set of tuples covering every pair of (axis, value) across
// all axis pairs. It is a simple, deterministic all-pairs construction: for each
// pair of axes it emits a tuple pinning those two axes to each value
// combination while leaving the rest at their first value. Duplicate tuples are
// removed. Stop at the cap because even pairs can exhaust memory for large
// schemas. A truncated sweep cannot guarantee 2-way coverage.
func pairwise(axes []Axis, limit int) [][]int {
	var combos [][]int

	base := make([]int, len(axes)) // all firsts

	// Every single on a fixed axis projects to base. Keep that tuple at
	// the first such position so a capped prefix cannot lose it.
	baseAdded := false
	for i := range axes {
		if len(axes[i].Values) == 1 && !baseAdded {
			combos = append(combos, base)
			baseAdded = true

			if len(combos) == limit {
				return combos
			}
		}

		for v := 1; v < len(axes[i].Values); v++ {
			combo := append([]int(nil), base...)
			combo[i] = v
			combos = append(combos, combo)

			if len(combos) == limit {
				return combos
			}
		}
	}

	// Preserve the original first-seen order: the first pair starts at
	// (0, 0). All pairs with exactly one zero already appeared as singles.
	if !baseAdded && (len(axes) >= 2 || len(combos) == 0) {
		combos = append(combos, base)
		if len(combos) == limit {
			return combos
		}
	}

	for i := range axes {
		if len(axes[i].Values) == 1 {
			continue
		}

		for j := i + 1; j < len(axes); j++ {
			for vi := 1; vi < len(axes[i].Values); vi++ {
				for vj := 1; vj < len(axes[j].Values); vj++ {
					combo := append([]int(nil), base...)
					combo[i] = vi
					combo[j] = vj
					combos = append(combos, combo)

					if len(combos) == limit {
						return combos
					}
				}
			}
		}
	}

	return combos
}

// orderedCartesian visits a prefix in priority order without buffering it.
// Each digit contributes its original mixed-radix stride to the stable ID.
// All contributions are nonnegative, so a whole subtree can be skipped as
// soon as its smallest possible index reaches the cap. The caller has
// already checked that the complete product fits in an int.
func orderedCartesian(axes []Axis, order []int, limit int) iter.Seq2[int, []int] {
	return func(yield func(int, []int) bool) {
		strides := make([]int, len(axes))

		stride := 1
		for i := len(axes) - 1; i >= 0; i-- {
			strides[i] = stride
			stride *= len(axes[i].Values)
		}

		digits := make([]int, len(axes))

		var visit func(int, int) bool

		visit = func(depth, index int) bool {
			if depth == len(order) {
				return yield(index+1, slices.Clone(digits))
			}

			axis := order[depth]
			for digit := range axes[axis].Values {
				id := index + digit*strides[axis]
				if id >= limit {
					break
				}

				digits[axis] = digit

				if !visit(depth+1, id) {
					return false
				}
			}

			return true
		}
		visit(0, 0)
	}
}
