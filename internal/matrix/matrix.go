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

// Package matrix expands a module's openapi value schema into many concrete
// value combinations ("variants"). A single default render only exercises one
// branch of a chart's templates; matrix mode renders every combination so that
// conditionally-rendered resources (guarded by feature flags, modes, enums,
// etc.) are produced and linted too.
//
// Axes of variation are discovered from the module's own openapi schema:
//
//   - a node carrying x-examples contributes one variant per example;
//   - an enum contributes one variant per allowed value;
//   - a boolean contributes true and false.
//
// Combinations are the cartesian product of all axes, capped by a limit. When
// the product exceeds the limit, an all-pairs (pairwise) set is produced
// instead so that every pair of axis values still co-occurs in some variant —
// enough to reach bugs that need two conditions at once (e.g. "feature enabled"
// AND "mode = Static").
package matrix

import (
	"fmt"
	"iter"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/go-openapi/spec"
	"github.com/mohae/deepcopy"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/values"
	"github.com/deckhouse/dmt/internal/modules/values/schema/defaults"
)

// xExamples is the openapi extension holding example values for a node.
const xExamples = "x-examples"

// defaultLimit caps the number of combinations when the caller passes a
// non-positive limit (e.g. tests that don't parse CLI flags).
const defaultLimit = 100

// Axis is one dimension of variation: the value at Path may take any of Values.
type Axis struct {
	Path   []string
	Values []any
}

// Variant is a set of value overrides to render, structured as the chart's
// .Values tree (i.e. keyed by the camel-cased module name). A nil/empty Variant
// means "render with the default generated values".
type Variant struct {
	// Overrides is the .Values override tree ({camelName: {...}}); nil for the
	// default variant.
	Overrides chartutil.Values
	// Label is a short human-readable description of what this variant sets.
	Label string
}

// Generate returns a lazy sequence of value variants to render for the module
// at modulePath, using valuesFile (e.g. "values.yaml") as the openapi values
// schema, along with the total number of variants the sequence will yield. The
// first variant is always the default (no overrides), so matrix output is a
// superset of a normal lint. At most limit combinations are produced.
//
// The sequence is lazy on purpose: a module whose schema expands to millions of
// combinations would exhaust memory if every override tree were materialized up
// front, so each variant's overrides are built only as it is consumed. The
// returned count is computed without materializing anything (a cheap product
// for the cartesian case, the pairwise set size otherwise), so callers can log
// it before iterating.
func Generate(modulePath, valuesFile string, limit int) (iter.Seq[Variant], int, error) {
	camelName, err := moduleCamelName(modulePath)
	if err != nil {
		return nil, 0, err
	}

	schema, err := values.GetModuleValuesForValuesFile(modulePath, valuesFile)
	if err != nil {
		return nil, 0, fmt.Errorf("load module values schema: %w", err)
	}

	// Preserve the historical lint behavior of trying at least one override.
	if limit == 1 {
		limit = 2
	}

	seq, count, _ := FromSchema(schema, camelName, limit)

	return seq, count, nil
}

// FromSchema is Generate for callers that already know the module's
// .Values key and schema. The strategy describes the sweep, not Helm coverage.
func FromSchema(schema *spec.Schema, camelName string, limit int) (iter.Seq[Variant], int, string) {
	if limit <= 0 {
		limit = defaultLimit
	}

	axes := discoverAxes(schema)

	defaultVariant := Variant{Label: "default"}
	if len(axes) == 0 {
		return sliceSeq([]Variant{defaultVariant}), 1, "default"
	}

	if limit == 1 {
		return sliceSeq([]Variant{defaultVariant}), 1, "limited"
	}

	strategy := "cartesian"
	if _, fits := cartesianSize(axes, limit-1); !fits {
		strategy = "pairwise"
	}

	comboSeq, comboCount := combinationsSeq(axes, limit-1)

	seq := func(yield func(Variant) bool) {
		if !yield(defaultVariant) {
			return
		}

		for combo := range comboSeq {
			if !yield(Variant{
				Overrides: buildOverride(camelName, axes, combo),
				Label:     comboLabel(axes, combo),
			}) {
				return
			}
		}
	}

	return seq, comboCount + 1, strategy
}

// discoverAxes walks a module values schema and collects one Axis per node that
// offers a finite, meaningful set of alternative values.
func discoverAxes(schema *spec.Schema) []Axis {
	var axes []Axis

	walkSchema(schema, nil, &axes)

	return axes
}

func walkSchema(s *spec.Schema, path []string, axes *[]Axis) {
	if s == nil {
		return
	}

	// A node's own alternatives come from its x-examples and its oneOf branches;
	// each becomes a candidate value for the whole subtree. We still recurse into
	// the node's properties afterwards so nested enums/booleans are varied too —
	// every combination is exercised even when the author provided examples.
	nodeValues := collectNodeValues(s)
	switch {
	case len(nodeValues) > 1:
		// Examples can describe only a subset of the allowed values.
		alternatives := s.Enum
		if len(alternatives) == 0 && s.Type.Contains("boolean") {
			alternatives = []any{true, false}
		}

		for _, value := range alternatives {
			if !slices.ContainsFunc(nodeValues, func(v any) bool { return reflect.DeepEqual(v, value) }) {
				nodeValues = append(nodeValues, value)
			}
		}

		addAxis(axes, path, nodeValues)
	case len(s.Enum) > 1:
		addAxis(axes, path, append([]any{}, s.Enum...))
		return // scalar leaf: nothing to recurse into
	case s.Type.Contains("boolean"):
		addAxis(axes, path, []any{true, false})
		return // scalar leaf
	}

	for _, key := range sortedKeys(s.Properties) {
		child := s.Properties[key]
		walkSchema(&child, append(path, key), axes)
	}
}

// collectNodeValues gathers whole-subtree candidate values for a node: its
// x-examples plus one generated value per oneOf branch. Expanding oneOf lets the
// matrix reach each alternative shape a field can take (e.g. mode: VPA vs mode:
// Static), not just the one the default generator happens to pick.
func collectNodeValues(s *spec.Schema) []any {
	var vals []any

	for _, example := range schemaExamples(s) {
		if obj, ok := example.(map[string]any); ok {
			copied := deepcopy.Copy(obj).(map[string]any)
			applyExampleDefaults(s, copied)
			example = copied
		}

		vals = append(vals, example)
	}

	for i := range s.OneOf {
		if v, ok := branchValue(s, &s.OneOf[i]); ok {
			vals = append(vals, v)
		}
	}

	return vals
}

// A partial object example can replace a scalar default (e.g. false).
// Populate its nested defaults before rendering, without changing the schema.
func applyExampleDefaults(s *spec.Schema, obj map[string]any) {
	if obj == nil {
		return
	}

	for key, prop := range s.Properties {
		if _, exists := obj[key]; !exists && prop.Default != nil {
			obj[key] = deepcopy.Copy(prop.Default)
		}

		if child, ok := obj[key].(map[string]any); ok {
			applyExampleDefaults(&prop, child)
		}
	}

	// Only select a branch when the object type identifies it unambiguously.
	var branch *spec.Schema

	for i := range s.OneOf {
		candidate := &s.OneOf[i]
		if len(candidate.Type) != 0 && !candidate.Type.Contains("object") {
			continue
		}

		if branch != nil {
			return
		}

		branch = candidate
	}

	if branch != nil {
		applyExampleDefaults(branch, obj)
	}
}

// branchValue generates a representative value for a single oneOf branch by
// overlaying the branch's properties on the parent's and running the shared
// openapi value generator. Returns false when nothing could be generated.
func branchValue(parent, branch *spec.Schema) (any, bool) {
	merged := spec.Schema{}
	merged.Properties = make(map[string]spec.Schema, len(parent.Properties)+len(branch.Properties))

	for k := range parent.Properties {
		merged.Properties[k] = parent.Properties[k]
	}

	for k := range branch.Properties {
		merged.Properties[k] = branch.Properties[k]
	}

	if len(merged.Properties) == 0 {
		return nil, false
	}

	generated, err := defaults.GenerateStable(&merged)
	if err != nil || len(generated) == 0 {
		return nil, false
	}

	return generated, true
}

// addAxis appends an axis at path. If an axis already exists there (branches and
// properties can reference the same location), the values are merged rather than
// dropped, so no variant is lost.
func addAxis(axes *[]Axis, path []string, valuesList []any) {
	for i := range *axes {
		if slices.Equal((*axes)[i].Path, path) {
			(*axes)[i].Values = append((*axes)[i].Values, valuesList...)
			return
		}
	}

	*axes = append(*axes, Axis{Path: clonePath(path), Values: valuesList})
}

// schemaExamples extracts the x-examples of a node, normalized to []any.
func schemaExamples(s *spec.Schema) []any {
	raw, ok := s.Extensions[xExamples]
	if !ok {
		return nil
	}

	switch v := raw.(type) {
	case []any:
		return v
	case []map[string]any:
		out := make([]any, 0, len(v))
		for i := range v {
			out = append(out, v[i])
		}

		return out
	default:
		return nil
	}
}

// buildOverride turns one combination (an index per axis) into a .Values
// override tree keyed by the module's camel name.
func buildOverride(camelName string, axes []Axis, combo []int) chartutil.Values {
	moduleValues := map[string]any{}

	// walkSchema visits each subtree contiguously. Skip descendants of an
	// explicitly selected non-object, but allow nested axes to override
	// fields inherited from an ancestor's example.
	var blocked []string

	for i, index := range combo {
		path := axes[i].Path
		if blocked != nil && len(path) > len(blocked) && slices.Equal(path[:len(blocked)], blocked) {
			continue
		}

		blocked = nil

		value := deepCopyValue(axes[i].Values[index])
		if len(path) == 0 {
			if root, ok := value.(map[string]any); ok {
				moduleValues = root
			}

			continue
		}

		setPath(moduleValues, path, value)

		if _, ok := value.(map[string]any); !ok {
			blocked = path
		}
	}

	return chartutil.Values{camelName: moduleValues}
}

func comboLabel(axes []Axis, combo []int) string {
	parts := make([]string, len(combo))
	for i, valueIdx := range combo {
		parts[i] = fmt.Sprintf("%s=%v", pathString(axes[i].Path), axes[i].Values[valueIdx])
	}

	return strings.Join(parts, ", ")
}

// setPath assigns value at the nested key path within root, creating
// intermediate maps as needed.
func setPath(root map[string]any, path []string, value any) {
	node := root

	for i, key := range path {
		if i == len(path)-1 {
			node[key] = value
			return
		}

		next, ok := node[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			node[key] = next
		}

		node = next
	}
}

func moduleCamelName(modulePath string) (string, error) {
	moduleYaml, err := modules.ParseModuleConfigFile(modulePath)
	if err != nil {
		return "", fmt.Errorf("parse module.yaml: %w", err)
	}

	chartYaml, err := modules.ParseChartFile(modulePath)
	if err != nil {
		return "", fmt.Errorf("parse Chart.yaml: %w", err)
	}

	name := modules.GetModuleName(moduleYaml, chartYaml)
	if name == "" {
		return "", fmt.Errorf("module at %q has no name", modulePath)
	}

	return modules.ToLowerCamel(name), nil
}

func deepCopyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = deepCopyValue(val)
		}

		return out
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = deepCopyValue(t[i])
		}

		return out
	default:
		return v
	}
}

func clonePath(path []string) []string {
	out := make([]string, len(path))
	copy(out, path)

	return out
}

func pathString(path []string) string {
	return strings.Join(path, ".")
}

func sortedKeys(m map[string]spec.Schema) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// Override builds an independent values tree only when the caller needs it.
type Override func() chartutil.Values

// OrderedSweep preserves the sampled combinations, including object examples.
// The caller supplies the remaining budget after branch-directed attempts.
// Only reorder within that prefix so prioritizing flags cannot evict other
// combinations. Return the original count including the default for budgeting.
func OrderedSweep(schema *spec.Schema, key string, limit int) (func(int) iter.Seq2[int, Override], int, string) {
	sweep, count, strategy, _ := OrderedSweepFiltered(schema, key, limit, 1, nil)
	return sweep, count, strategy
}

// OrderedSweepFiltered fixes unused independent axes at their first value.
// The last result reports whether the original pairwise sample filled the
// budget, so branch-directed attempts keep their original priority.
func OrderedSweepFiltered(schema *spec.Schema, key string, limit, profiles int, unused func([][]string) [][]string) (func(int) iter.Seq2[int, Override], int, string, bool) {
	original := discoverAxes(schema)
	if len(original) == 0 || limit <= 1 {
		strategy := "default"
		if len(original) != 0 {
			strategy = "limited"
		}

		return func(int) iter.Seq2[int, Override] { return func(func(int, Override) bool) {} }, 1, strategy, false
	}

	axes, filtered := fixedAxes(original, unused)
	count, fits := cartesianSize(axes, limit-1)
	strategy := "cartesian"
	saturated := false

	var (
		combos     [][]int
		originalID func(int, []int) int
	)

	if _, ok := cartesianSize(original, limit-1); ok {
		if filtered {
			originalID = cartesianIDs(original)
		}
	} else {
		size, pairID := pairwiseIDs(original)

		saturated = size >= limit-1
		if saturated || !fits || count > (limit-1)/max(1, profiles) {
			strategy = "pairwise"
			combos = pairwise(axes, limit-1)
			count = len(combos)
		}

		if filtered && size <= math.MaxInt-count {
			originalID = pairID
		}
	}
	// Keep original indices as public IDs, independent of execution order.
	ranks := make([]int, len(axes))

	order := make([]int, len(axes))
	for i, a := range axes {
		ranks[i] = axisRank(a)
		order[i] = i
	}

	sort.SliceStable(order, func(i, j int) bool { return ranks[order[i]] > ranks[order[j]] })

	return func(remaining int) iter.Seq2[int, Override] {
		return func(yield func(int, Override) bool) {
			if remaining <= 0 || count == 0 {
				return
			}

			if strategy == "cartesian" {
				for id, combo := range orderedCartesian(axes, order, remaining) {
					if originalID != nil {
						id = originalID(id, combo)
					}

					if !yield(id, func() chartutil.Values { return buildOverride(key, axes, combo) }) {
						return
					}
				}

				return
			}
			// Stable buckets over the selected prefix preserve its membership
			// even when earlier targets consumed part of the limit.
			type candidate struct {
				index int
				combo []int
			}

			var buckets [4][]candidate

			for i, combo := range combos[:min(remaining, count)] {
				id := i + 1
				if originalID != nil {
					id = originalID(id, combo)
				}

				rank := comboRank(ranks, combo) + 1
				buckets[rank] = append(buckets[rank], candidate{id, combo})
			}

			for _, bucket := range buckets {
				for _, c := range bucket {
					if !yield(c.index, func() chartutil.Values { return buildOverride(key, axes, c.combo) }) {
						return
					}
				}
			}
		}
	}, count + 1, strategy, saturated
}

func axisRank(a Axis) int {
	rank := 0

	for _, v := range a.Values {
		switch v.(type) {
		case bool:
		case map[string]any, []any, nil:
			return 2
		default:
			rank = 1
		}
	}

	return rank
}

func comboRank(ranks []int, indices []int) int {
	rank := -1

	for i, idx := range indices {
		if idx != 0 {
			rank = max(rank, ranks[i])
		}
	}

	return rank
}
