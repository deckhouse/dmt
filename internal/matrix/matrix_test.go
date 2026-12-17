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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-openapi/spec"
	"github.com/stretchr/testify/require"
)

const configValues = `
type: object
properties:
  debug:
    type: boolean
  internal:
    type: object
    properties:
      activated:
        type: boolean
        x-examples: [false, true]
  resourcesRequests:
    type: object
    x-examples:
      - mode: VPA
        vpa:
          mode: Auto
      - mode: Static
        static:
          cpu: "55m"
          memory: "256Ki"
`

const valuesSchema = `
x-extend:
  schema: config-values.yaml
type: object
properties: {}
`

func writeTestModule(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	openapi := filepath.Join(dir, "openapi")

	if err := os.MkdirAll(openapi, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("module.yaml", "name: test-module\nnamespace: test-module\n")
	write(filepath.Join("openapi", "config-values.yaml"), configValues)
	write(filepath.Join("openapi", "values.yaml"), valuesSchema)

	return dir
}

func TestGenerate_IncludesDefaultAndCombos(t *testing.T) {
	dir := writeTestModule(t)

	seq, count, err := Generate(dir, "values.yaml", 100)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	variants := slices.Collect(seq)

	if len(variants) != count {
		t.Fatalf("reported count %d but sequence yielded %d variants", count, len(variants))
	}

	if len(variants) < 2 {
		t.Fatalf("expected default + combinations, got %d variants", len(variants))
	}

	if variants[0].Overrides != nil {
		t.Errorf("first variant must be the default (nil overrides), got %v", variants[0].Overrides)
	}

	// There must be a variant that simultaneously activates the module and
	// selects the Static resources example — the combination that reaches the
	// conditionally-rendered resource.
	found := false

	for _, v := range variants {
		mv, ok := v.Overrides["testModule"].(map[string]any)
		if !ok {
			continue
		}

		internal, _ := mv["internal"].(map[string]any)
		activated, _ := internal["activated"].(bool)

		rr, _ := mv["resourcesRequests"].(map[string]any)
		mode, _ := rr["mode"].(string)

		if activated && mode == "Static" {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("no variant combined internal.activated=true with resourcesRequests.mode=Static; variants:\n%s", labels(variants))
	}
}

func labels(variants []Variant) string {
	var out strings.Builder

	for _, v := range variants {
		out.WriteString("  - " + v.Label + "\n")
	}

	return out.String()
}

const oneOfConfigValues = `
type: object
properties:
  resourcesMode:
    type: object
    default: {}
    oneOf:
      - properties:
          mode:
            enum: ["Balanced"]
      - properties:
          mode:
            enum: ["Static"]
    properties:
      mode:
        type: string
        enum: ["Balanced", "Static"]
        default: "Balanced"
`

func TestGenerate_ExpandsOneOf(t *testing.T) {
	dir := t.TempDir()
	openapi := filepath.Join(dir, "openapi")

	if err := os.MkdirAll(openapi, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeFile("module.yaml", "name: one-of\nnamespace: one-of\n")
	writeFile(filepath.Join("openapi", "config-values.yaml"), oneOfConfigValues)
	writeFile(filepath.Join("openapi", "values.yaml"), valuesSchema)

	seq, _, err := Generate(dir, "values.yaml", 100)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	variants := slices.Collect(seq)

	// The non-default (generated Balanced) "Static" branch must be reachable in
	// at least one variant, either via the oneOf branch value or the mode enum.
	found := false

	for _, v := range variants {
		mv, ok := v.Overrides["oneOf"].(map[string]any)
		if !ok {
			continue
		}

		rm, ok := mv["resourcesMode"].(map[string]any)
		if !ok {
			continue
		}

		if mode, _ := rm["mode"].(string); mode == "Static" {
			found = true
			break
		}
	}

	if !found {
		t.Fatalf("no variant selected the Static oneOf/enum branch; variants:\n%s", labels(variants))
	}
}

func TestSetPath_Nested(t *testing.T) {
	root := map[string]any{}
	setPath(root, []string{"internal", "activated"}, true)
	setPath(root, []string{"internal", "other"}, "x")

	internal, ok := root["internal"].(map[string]any)
	if !ok {
		t.Fatal("internal not created as map")
	}

	if internal["activated"] != true || internal["other"] != "x" {
		t.Fatalf("nested values not set correctly: %v", internal)
	}
}

func TestDottedKeyAndNestedPathVaryIndependently(t *testing.T) {
	nested := spec.Schema{}
	nested.Properties = spec.SchemaProperties{"b": *spec.BoolProperty()}
	schema := &spec.Schema{}
	schema.Properties = spec.SchemaProperties{"a": nested, "a.b": *spec.BoolProperty()}

	seq, count, strategy := FromSchema(schema, "demo", 5)
	require.Equal(t, "cartesian", strategy)
	require.Equal(t, 5, count)

	variants := slices.Collect(seq)
	for i, v := range variants[1:] {
		require.Equal(t, map[string]any{
			"a":   map[string]any{"b": i < 2},
			"a.b": i%2 == 0,
		}, v.Overrides["demo"])
	}
}

func TestExplicitScalarParentSurvivesNestedAxes(t *testing.T) {
	config := spec.Schema{}
	config.Extensions = spec.Extensions{xExamples: []any{false, nil, map[string]any{"enabled": true}}}
	config.Properties = spec.SchemaProperties{"enabled": *spec.BoolProperty()}
	schema := &spec.Schema{}
	schema.Properties = spec.SchemaProperties{"config": config, "other": *spec.BoolProperty()}

	seq, count, strategy := FromSchema(schema, "demo", 13)
	require.Equal(t, "cartesian", strategy)
	require.Equal(t, 13, count)

	variants := slices.Collect(seq)
	for i, v := range variants[1:] {
		want := []any{false, nil, map[string]any{"enabled": i%4 < 2}}[i/4]
		require.Equal(t, map[string]any{"config": want, "other": i%2 == 0}, v.Overrides["demo"])
	}
}

func TestNestedAxisCanReplaceScalarInheritedFromExample(t *testing.T) {
	axes := []Axis{
		{Path: []string{"feature"}, Values: []any{map[string]any{"config": false}}},
		{Path: []string{"feature", "config", "enabled"}, Values: []any{true, false}},
	}
	for i, enabled := range []bool{true, false} {
		got := buildOverride("demo", axes, []int{0, i})
		require.Equal(t, map[string]any{
			"feature": map[string]any{"config": map[string]any{"enabled": enabled}},
		}, got["demo"])
	}
}

func TestPartialObjectExampleDefaults(t *testing.T) {
	example := map[string]any{"max": map[string]any{"cpu": "2"}}
	limit := spec.Schema{SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"object"}, Default: map[string]any{}, Properties: spec.SchemaProperties{
		"cpu": *spec.StringProperty().WithDefault("1"),
	}}}
	schema := &spec.Schema{}
	schema.OneOf = []spec.Schema{*spec.BoolProperty(), {SchemaProps: spec.SchemaProps{Type: spec.StringOrArray{"object"}, Properties: spec.SchemaProperties{"max": limit, "min": limit}}}}
	schema.Extensions = spec.Extensions{xExamples: []any{false, example}}
	vals := collectNodeValues(schema)
	require.Equal(t, false, vals[0])
	require.Equal(t, map[string]any{"min": map[string]any{"cpu": "1"}, "max": map[string]any{"cpu": "2"}}, vals[1])
	require.NotContains(t, example, "min")
	require.Empty(t, limit.Default)
}

func TestOrderedSweepPreservesComboIDs(t *testing.T) {
	// Alphabetical discovery would put the object before the switch.
	obj := spec.Schema{}
	obj.Extensions = spec.Extensions{xExamples: []any{map[string]any{"size": 1}, map[string]any{"size": 2}}}

	schema := &spec.Schema{SchemaProps: spec.SchemaProps{Properties: spec.SchemaProperties{
		"a": obj, "b": *spec.StringProperty().WithEnum("first", "second"), "c": *spec.BoolProperty(),
	}}}
	for _, limit := range []int{1, 5, 9} {
		original, count, strategy := FromSchema(schema, "test", limit)
		sweep, total, actual := OrderedSweep(schema, "test", limit)
		require.Equal(t, count, total)
		require.Equal(t, strategy, actual)

		variants := slices.Collect(original)

		for remaining := 0; remaining < count; remaining++ {
			var ids []int

			for index, overrides := range sweep(remaining) {
				require.Equal(t, variants[index].Overrides, overrides())
				ids = append(ids, index)
			}

			if remaining == 4 && limit == 5 {
				require.Equal(t, []int{4, 3, 2, 1}, ids)
			}

			slices.Sort(ids)
			require.Len(t, ids, remaining)

			for i, id := range ids {
				require.Equal(t, i+1, id)
			}
		}
	}
}

func TestRootExamplesAndRemainingEnumValues(t *testing.T) {
	mode := spec.StringProperty().WithEnum("A", "B", "C")
	mode.Extensions = spec.Extensions{xExamples: []any{"B", "A"}}
	schema := &spec.Schema{}
	schema.Properties = spec.SchemaProperties{"mode": *mode}
	first := map[string]any{"size": 1}
	schema.Extensions = spec.Extensions{xExamples: []any{first, map[string]any{"size": 2}}}
	seq, count, strategy := FromSchema(schema, "demo", 7)
	require.Equal(t, "cartesian", strategy)
	require.Equal(t, 7, count)

	variants := slices.Collect(seq)
	for i, v := range variants[1:] {
		require.Equal(t, map[string]any{"size": 1 + i/3, "mode": []string{"B", "A", "C"}[i%3]}, v.Overrides["demo"])
	}

	require.NotContains(t, first, "mode")
}
