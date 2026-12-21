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
func targetedVariants(t *coverage.Tracker, schema *spec.Schema, key string, base chartutil.Values, hooks planHooks) iter.Seq[Variant] {
	return func(yield func(Variant) bool) {
		conditions := t.Conditions()
		for i, c := range conditions {
			emitted := false

			for _, then := range []bool{true, false} {
				if !t.Needs(i, then) {
					continue
				}

				id := fmt.Sprintf("target-%04d", i+1)
				if emitted {
					id += "-else"
				}

				variant := Scenario{}.apply(base, nil, id)
				p := predicateInput{variant.Values, key, schema, &variant, hooks.samples, false}
				// Reach nested branches by also satisfying their lexical guards.
				for parent := c; parent.Parent >= 0; parent = conditions[parent.Parent] {
					p.apply(conditions[parent.Parent].Pipe, parent.ParentThen)
				}

				target := targetKey{i, then}
				if !p.apply(c.Pipe, then) {
					hooks.targets.record(target, targetDecision{reason: "The planner could not construct an input for this condition."})
					continue
				}

				if reflect.DeepEqual(base, variant.Values) && len(variant.ExtraAPIVersions) == 0 && !variant.OmitDefaultAPIs {
					hooks.targets.record(target, targetDecision{reason: "The targeted input was identical to the default input."})
					continue
				}

				if !reflect.DeepEqual(base[key], variant.Values[key]) && validate.AgainstSchema(schema, values.SchemaInput(schema, variant.Values[key]), strfmt.Default) != nil {
					hooks.targets.record(target, targetDecision{reason: "The module schema rejected the targeted input."})
					continue
				}

				hooks.targets.record(target, targetDecision{id: id})

				if !yield(variant) {
					return
				}

				emitted = true
			}
		}
	}
}

type predicateInput struct {
	values   chartutil.Values
	key      string
	schema   *spec.Schema
	variant  *Variant
	samples  map[string]any
	adaptive bool
}

// Recognize .Values and $.Values only. A local variable may name any object.
func valuePath(node parse.Node) []string {
	var path []string

	switch n := node.(type) {
	case *parse.PipeNode:
		if len(n.Cmds) == 1 {
			args := n.Cmds[0].Args
			if len(args) == 1 {
				return valuePath(args[0])
			}

			if len(args) > 1 {
				return lookupPath(args[0].String(), args[1:])
			}
		}
	case *parse.ChainNode:
		if base := valuePath(n.Node); len(base) > 0 {
			return append(slices.Clone(base), n.Field...)
		}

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

	if p.adaptive {
		switch op.Ident {
		case "has":
			if len(args) == 3 && p.enumMembership(args[1], args[2], want) {
				return true
			}
		case "empty":
			return len(args) == 2 && p.apply(args[1], !want)
		case "get", "index", "dig":
			return p.set(lookupPath(op.Ident, args[1:]), want, nil, false)
		case "default":
			return len(args) == 3 && p.apply(args[2], want)
		case "lt", "le", "gt", "ge", "eq", "ne":
			if len(args) == 3 && p.threshold(op.Ident, args[1:], want) {
				return true
			}
		}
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
		prop = prop.Properties[part]
		if p.adaptive && node != nil && node[part] == nil && prop.Type.Contains("object") {
			node[part] = map[string]any{}
		}

		node, _ = node[part].(map[string]any)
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

	field, ok := prop.Properties[leaf]
	if !ok && p.adaptive && path[1] == "internal" && prop.AdditionalProperties != nil && prop.AdditionalProperties.Allows {
		// Hooks expose dynamic flags through dictionaries. Only toggle
		// existing booleans or keys in a declared boolean map.
		_, flag := node[leaf].(bool)
		if flag || (prop.AdditionalProperties.Schema != nil && prop.AdditionalProperties.Schema.Type.Contains("boolean")) {
			node[leaf] = want
			return true
		}
	}

	prop = field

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
	case p.adaptive && prop.Type.Contains("object"):
		if want {
			return populate(node, leaf, prop)
		}

		node[leaf] = map[string]any{}
	case prop.Type.Contains("array"):
		if !want {
			node[leaf] = []any{}
			return true
		}

		if list, ok := node[leaf].([]any); ok && len(list) > 0 {
			return true
		}

		if len(path) == 3 && path[1] == "internal" && p.samples[leaf] != nil {
			node[leaf] = []any{cloneValue(p.samples[leaf])}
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

// Resolve only literal map lookups. A dynamic key or a variable bound to an
// arbitrary template context cannot be mapped back to a module value.
func lookupPath(fn string, args []parse.Node) []string {
	var (
		path []string
		keys []parse.Node
	)

	switch fn {
	case "get", "index":
		if len(args) < 2 {
			return nil
		}

		path = valuePath(args[0])
		keys = args[1:]
	case "dig":
		if len(args) < 3 {
			return nil
		}

		path = valuePath(args[len(args)-1])
		keys = args[:len(args)-2]
	default:
		return nil
	}

	if len(path) == 0 {
		return nil
	}

	path = slices.Clone(path)

	for _, arg := range keys {
		name, ok := arg.(*parse.StringNode)
		if !ok {
			return nil
		}

		path = append(path, name.Text)
	}

	return path
}

// Probe the two sides of an integral threshold. The complete candidate is
// subsequently checked against the module schema and the actual template.
func (p predicateInput) threshold(op string, args []parse.Node, want bool) bool {
	n, ok := args[1].(*parse.NumberNode)
	if !ok || !n.IsInt {
		return false
	}

	field := args[0]
	if pipe, ok := field.(*parse.PipeNode); ok && len(pipe.Cmds) == 1 {
		cmd := pipe.Cmds[0].Args
		if len(cmd) == 2 && (cmd[0].String() == "int" || cmd[0].String() == "int64") {
			field = cmd[1]
		}
	}

	path := valuePath(field)

	node, parent := p.parent(path)
	if node == nil {
		return false
	}

	leaf := path[len(path)-1]

	prop := parent.Properties[leaf]
	if !prop.Type.Contains("integer") && !prop.Type.Contains("number") {
		return false
	}

	value := n.Int64

	switch op {
	case "gt", "le":
		if want == (op == "gt") {
			value++
		}
	case "lt", "ge":
		if want == (op == "lt") {
			value--
		}
	case "eq", "ne":
		if want == (op == "ne") {
			value++
		}
	default:
		return false
	}

	node[leaf] = value

	return true
}

// A membership check can place the variable on either side. For a fixed
// list, choose an enum member inside or outside that list.
func (p predicateInput) enumMembership(field, collection parse.Node, want bool) bool {
	pipe, ok := collection.(*parse.PipeNode)
	if !ok || len(pipe.Cmds) != 1 {
		return false
	}

	args := pipe.Cmds[0].Args
	if len(args) < 2 || args[0].String() != "list" {
		return false
	}

	names := map[string]bool{}

	for _, arg := range args[1:] {
		s, ok := arg.(*parse.StringNode)
		if !ok {
			return false
		}

		names[s.Text] = true
	}

	path := valuePath(field)

	node, parent := p.parent(path)
	if node == nil {
		return false
	}

	leaf := path[len(path)-1]
	for _, entry := range parent.Properties[leaf].Enum {
		if name, ok := entry.(string); ok && names[name] == want {
			node[leaf] = name
			return true
		}
	}

	return false
}

// A direct field inside a range refers to the current element. Work on
// the candidate's copy and validate the resulting array before rendering.
func (p predicateInput) rangeField(loop, condition *parse.PipeNode, want bool) bool {
	if len(condition.Cmds) != 1 || len(condition.Cmds[0].Args) != 1 {
		return false
	}

	field, ok := condition.Cmds[0].Args[0].(*parse.FieldNode)
	if !ok || len(field.Ident) != 1 {
		return false
	}

	path := valuePath(loop)

	node, parent := p.parent(path)
	if node == nil {
		return false
	}

	leaf := path[len(path)-1]
	items := parent.Properties[leaf].Items

	list, ok := node[leaf].([]any)
	if !ok || len(list) == 0 || items == nil || items.Schema == nil {
		return false
	}

	first, ok := list[0].(map[string]any)
	if !ok {
		return false
	}

	q := predicateInput{values: chartutil.Values{p.key: first}, key: p.key, schema: items.Schema, adaptive: true}

	return q.set([]string{p.key, field.Ident[0]}, want, nil, false)
}
