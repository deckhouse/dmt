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

package renderpipeline

import (
	"fmt"
	"iter"
	"reflect"
	"slices"
	"text/template/parse"

	"github.com/go-openapi/spec"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/validate"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/modules/values"
	"github.com/deckhouse/dmt/internal/modules/values/schema/defaults"
)

// targetedVariants rechecks coverage between yields. Predicates only suggest
// candidate inputs. The instrumented chart decides which outcomes were hit.
func targetedVariants(t *coverage.Tracker, schema *spec.Schema, key string, base chartutil.Values) iter.Seq[Variant] {
	return func(yield func(Variant) bool) {
		conditions := t.Conditions()
		for i, c := range conditions {
			emitted := false

			for _, then := range []bool{true, false} {
				if t.HitAt(i, then) {
					continue
				}

				id := fmt.Sprintf("target-%04d", i+1)
				if emitted {
					id += "-else"
				}

				variant := Scenario{}.apply(base, nil, id)
				p := predicateInput{variant.Values, key, schema, &variant}
				// Reach nested branches by also satisfying their lexical guards.
				for parent := c; parent.Parent >= 0; parent = conditions[parent.Parent] {
					p.apply(conditions[parent.Parent].Pipe, parent.ParentThen)
				}

				if !p.apply(c.Pipe, then) || (reflect.DeepEqual(base, variant.Values) && len(variant.ExtraAPIVersions) == 0 && !variant.OmitDefaultAPIs) {
					continue
				}

				if !reflect.DeepEqual(base[key], variant.Values[key]) && validate.AgainstSchema(schema, values.SchemaInput(schema, variant.Values[key]), strfmt.Default) != nil {
					continue
				}

				if !yield(variant) {
					return
				}

				emitted = true
			}
		}
	}
}

type predicateInput struct {
	values  chartutil.Values
	key     string
	schema  *spec.Schema
	variant *Variant
}

// Recognize .Values and $.Values only. A local variable may name any object.
func valuePath(node parse.Node) []string {
	var path []string

	switch n := node.(type) {
	case *parse.FieldNode:
		path = n.Ident
	case *parse.VariableNode:
		if len(n.Ident) > 0 && n.Ident[0] == "$" {
			path = n.Ident[1:]
		}
	}

	if len(path) < 2 || path[0] != "Values" {
		return nil
	}

	return path[1:]
}

func (p predicateInput) apply(node parse.Node, want bool) bool {
	pipe, ok := node.(*parse.PipeNode)
	if !ok {
		return p.set(valuePath(node), want, nil, false)
	}

	if len(pipe.Cmds) == 0 {
		return false
	}

	args := pipe.Cmds[0].Args
	if len(pipe.Cmds) == 2 && len(args) == 1 {
		args = append(slices.Clone(pipe.Cmds[1].Args), args[0])
	} else if len(pipe.Cmds) != 1 {
		return false
	}

	if len(args) == 1 {
		return p.apply(args[0], want)
	}

	if len(args) < 2 {
		return false
	}

	if len(args) == 2 && (args[0].String() == ".Capabilities.APIVersions.Has" || args[0].String() == "$.Capabilities.APIVersions.Has") {
		api, ok := args[1].(*parse.StringNode)
		if !ok || api.Text == "" {
			return false
		}

		if want {
			p.variant.ExtraAPIVersions = append(p.variant.ExtraAPIVersions, api.Text)
		} else {
			p.variant.OmitDefaultAPIs = true
		}

		return true
	}

	op, ok := args[0].(*parse.IdentifierNode)
	if !ok {
		return false
	}

	switch op.Ident {
	case "not":
		return len(args) == 2 && p.apply(args[1], !want)
	case "and", "or":
		// Updating all understood operands can reach either arm, even if an
		// opaque helper call dictates the rest of the expression.
		changed := false
		for _, arg := range args[1:] {
			changed = p.apply(arg, want) || changed
		}

		return changed
	}

	if len(args) != 3 {
		return false
	}

	// Comparisons against zero or one often guard an entire template.
	// Generate an empty or nonempty collection only for equivalent predicates.
	if arg, ok := args[1].(*parse.PipeNode); ok && len(arg.Cmds) == 1 && len(arg.Cmds[0].Args) == 2 && arg.Cmds[0].Args[0].String() == "len" {
		n, ok := args[2].(*parse.NumberNode)
		if !ok || !n.IsInt {
			return false
		}

		switch {
		case n.Int64 == 0 && (op.Ident == "gt" || op.Ident == "ne"), n.Int64 == 1 && op.Ident == "ge":
			return p.apply(arg.Cmds[0].Args[1], want)
		case n.Int64 == 0 && (op.Ident == "eq" || op.Ident == "le"), n.Int64 == 1 && op.Ident == "lt":
			return p.apply(arg.Cmds[0].Args[1], !want)
		}
	}

	switch op.Ident {
	case "has":
		name, ok := args[1].(*parse.StringNode)
		path := valuePath(args[2])

		if !ok || name.Text == "" {
			return false
		}

		return p.membership(path, name.Text, want)
	case "hasKey":
		key, ok := args[2].(*parse.StringNode)
		if !ok {
			return false
		}

		return p.set(append(slices.Clone(valuePath(args[1])), key.Text), want, nil, true)
	case "eq", "ne":
		field, literal := args[1], args[2]
		if len(valuePath(field)) == 0 {
			field, literal = literal, field
		}

		equal := want == (op.Ident == "eq")

		switch v := literal.(type) {
		case *parse.BoolNode:
			return p.set(valuePath(field), v.True == equal, nil, false)
		case *parse.StringNode:
			return p.set(valuePath(field), equal, v.Text, false)
		}
	}

	return false
}

// membership changes only the requested item. Keep the two known global
// lists and schema-declared module arrays separate from arbitrary values.
func (p predicateInput) membership(path []string, item string, want bool) bool {
	var node map[string]any

	switch {
	case slices.Equal(path, []string{"global", "discovery", "apiVersions"}):
		global, _ := p.values["global"].(map[string]any)
		node, _ = global["discovery"].(map[string]any)
	case slices.Equal(path, []string{"global", "enabledModules"}):
		if !validName.MatchString(item) {
			return false
		}

		node, _ = p.values["global"].(map[string]any)
	default:
		parent, prop := p.parent(path)
		if parent == nil || !prop.Properties[path[len(path)-1]].Type.Contains("array") {
			return false
		}

		node = parent
	}

	if node == nil {
		return false
	}

	key := path[len(path)-1]
	switch current := node[key].(type) {
	case nil:
		if !want {
			return true
		}
	case []string:
		if slices.Contains(current, item) == want {
			return true
		}
	case []any:
		if slices.Contains(current, any(item)) == want {
			return true
		}
	default:
		return false
	}

	list := withString(node[key], item)
	if !want {
		list = slices.DeleteFunc(list, func(v any) bool { return v == item })
	}

	node[key] = list

	return true
}

func (p predicateInput) parent(path []string) (map[string]any, spec.Schema) {
	if len(path) < 2 || path[0] != p.key {
		return nil, spec.Schema{}
	}

	prop := *p.schema

	node, _ := p.values[p.key].(map[string]any)
	for _, part := range path[1 : len(path)-1] {
		node, _ = node[part].(map[string]any)
		prop = prop.Properties[part]
	}

	return node, prop
}

func (p predicateInput) set(path []string, want bool, literal any, presence bool) bool {
	node, prop := p.parent(path)
	if node == nil {
		return false
	}

	leaf := path[len(path)-1]
	if presence && !want {
		if slices.Contains(prop.Required, leaf) {
			return false
		}

		delete(node, leaf)

		return true
	}

	prop, ok := prop.Properties[leaf]
	if !ok {
		return false
	}

	if presence {
		if _, exists := node[leaf]; exists {
			return true
		}

		return populate(node, leaf, prop)
	}

	switch {
	case literal != nil:
		if !want {
			if node[leaf] != literal {
				return true
			}

			return alternativeString(node, leaf, literal, prop)
		}

		node[leaf] = literal
	case prop.Type.Contains("boolean"):
		node[leaf] = want
	case prop.Type.Contains("array"):
		if !want {
			node[leaf] = []any{}
			return true
		}

		if list, ok := node[leaf].([]any); ok && len(list) > 0 {
			return true
		}

		if prop.Items == nil || prop.Items.Schema == nil {
			return false
		}

		item := map[string]any{}
		if !populate(item, "item", *prop.Items.Schema) {
			return false
		}

		node[leaf] = []any{item["item"]}
	case prop.Type.Contains("string"):
		if !want {
			node[leaf] = ""
			return true
		}

		if v, ok := node[leaf].(string); ok && v != "" {
			return true
		}

		return populate(node, leaf, prop)
	default:
		return false
	}

	return true
}

func populate(node map[string]any, key string, prop spec.Schema) bool {
	generated, err := defaults.GenerateStable(&spec.Schema{SchemaProps: spec.SchemaProps{Properties: map[string]spec.Schema{key: prop}}})
	if err != nil || generated[key] == nil {
		return false
	}

	node[key] = generated[key]

	return true
}

// alternativeString tries a deterministic schema sample without reusing the
// default that selected the original branch. The caller also checks the
// complete module schema, including any constraints between properties.
func alternativeString(node map[string]any, key string, literal any, prop spec.Schema) bool {
	candidates := prop.Enum
	if len(candidates) == 0 && prop.Type.Contains("string") {
		sample := prop
		sample.Default = nil
		sample.Extensions = nil
		values := map[string]any{}
		populate(values, key, sample)
		candidates = []any{values[key], "dmt", "a", ""}
	}

	for _, raw := range candidates {
		candidate, ok := raw.(string)
		if ok && candidate != literal && validate.AgainstSchema(&prop, candidate, strfmt.Default) == nil {
			node[key] = candidate
			return true
		}
	}

	return false
}
