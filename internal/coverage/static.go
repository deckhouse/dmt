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

package coverage

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/template/parse"

	"github.com/go-openapi/spec"

	"github.com/deckhouse/dmt/internal/modules/render"
)

// PrepareLint distinguishes structurally impossible outcomes from outcomes
// reachable with invalid values. Only the former leave the denominator.
func (t *Tracker) PrepareLint(key string, schema *spec.Schema) {
	guards := make([]*guard, len(t.conditions))
	for i, c := range t.conditions {
		if c.helper != "" {
			continue
		}

		var parent *guard

		if c.Parent >= 0 {
			outer := t.conditions[c.Parent]
			if c.guardIntact {
				parent = &guard{outer.Kind, outer.Pipe, c.ParentThen, guards[c.Parent], schema}
			}

			b := t.branches[c.Parent]
			if (c.ParentThen && b.ThenUnreachable != "") || (!c.ParentThen && b.ElseUnreachable != "") {
				t.exclude(i, true, "enclosing outcome is unreachable")
				t.exclude(i, false, "enclosing outcome is unreachable")

				continue
			}

			if outer.scoped {
				continue
			}
		}

		guards[i] = parent
		if c.Kind == "range" && guardedRange(c.Pipe, parent, key) {
			outer := t.branches[c.Parent]
			t.exclude(i, false, fmt.Sprintf("%s on line %d skips empty collections", outer.Kind, outer.Line))
		}

		if c.Kind == "if" && !c.scoped {
			t.conditions[i].ExhaustiveEnum = exhaustedEnum(c.Pipe, parent, key, schema)
		}
	}
}

func (t *Tracker) exclude(i int, then bool, reason string) {
	if !t.Needs(i, then) {
		return
	}

	if then {
		t.branches[i].ThenUnreachable = reason
	} else {
		t.branches[i].ElseUnreachable = reason
	}

	t.excluded++
}

// Match only a direct fail at the start of the selected arm. An error in
// another action, including a different fail on the same line, is not proof.
func tagFail(body *parse.ListNode) string {
	if body == nil {
		return ""
	}

	for _, node := range body.Nodes {
		if text, ok := node.(*parse.TextNode); ok && strings.TrimSpace(string(text.Text)) == "" {
			continue
		}

		action, ok := node.(*parse.ActionNode)
		if !ok {
			return ""
		}

		args := commandArgs(action.Pipe)
		if len(args) != 2 || args[0].String() != "fail" {
			return ""
		}
		// Keep evaluating the original argument. If it fails before the
		// outer fail call, the marker never reaches Helm's error.
		marker := "dmt-negative-" + rand.Text()
		prefix := &parse.StringNode{NodeType: parse.NodeString, Text: marker, Quoted: strconv.Quote(marker)}
		args[1] = &parse.PipeNode{NodeType: parse.NodePipe, Cmds: []*parse.CommandNode{{
			NodeType: parse.NodeCommand, Args: []parse.Node{parse.NewIdentifier("print"), prefix, args[1]},
		}}}

		return marker
	}

	return ""
}

type guard struct {
	kind   string
	pipe   *parse.PipeNode
	then   bool
	parent *guard
	schema *spec.Schema
}

func commandArgs(p *parse.PipeNode) []parse.Node {
	if p == nil || len(p.Cmds) != 1 {
		return nil
	}

	return p.Cmds[0].Args
}

func guardedRange(pipe *parse.PipeNode, g *guard, key string) bool {
	if g == nil || !g.then {
		return false
	}

	a := commandArgs(pipe)
	if len(a) != 1 {
		return false
	}

	outer := commandArgs(g.pipe)
	if len(outer) != 1 {
		return false
	}

	field, ok := outer[0].(*parse.FieldNode)
	if !ok {
		return false
	}
	// A negative integer is truthy but range over it is empty. Limit the
	// implication to known collections.
	prop, _ := moduleField(field, key, g.schema)
	if prop == nil || (!prop.Type.Contains("array") && !prop.Type.Contains("object")) {
		return false
	}

	switch g.kind {
	case "with":
		_, dot := a[0].(*parse.DotNode)
		return dot
	case "if":
		f, ok := a[0].(*parse.FieldNode)
		return ok && slices.Equal(f.Ident, field.Ident)
	}

	return false
}

func moduleField(field *parse.FieldNode, key string, schema *spec.Schema) (*spec.Schema, bool) {
	if schema == nil || len(field.Ident) < 3 || field.Ident[0] != "Values" || field.Ident[1] != key {
		return nil, false
	}

	prop := schema

	var required bool
	for _, part := range field.Ident[2:] {
		required = slices.Contains(prop.Required, part)

		child, found := prop.Properties[part]
		if !found {
			return nil, false
		}

		prop = &child
	}

	return prop, required
}

// Match direct comparisons only. Do not interpret helper arguments, computed
// keys, or the dot of a range/with as the module's root values.
func exhaustedEnum(pipe *parse.PipeNode, g *guard, key string, schema *spec.Schema) bool {
	args := commandArgs(pipe)
	if len(args) != 3 || args[0].String() != "eq" {
		return false
	}

	field, ok := args[1].(*parse.FieldNode)

	literal, str := args[2].(*parse.StringNode)
	if !ok || !str {
		return false
	}

	prop, required := moduleField(field, key, schema)
	if prop == nil || !prop.Type.Contains("string") || len(prop.Enum) == 0 || prop.Nullable {
		return false
	}

	covered := map[string]bool{literal.Text: true}
	present := required || prop.Default != nil

	for ; g != nil && g.kind == "if"; g = g.parent {
		a := commandArgs(g.pipe)
		if len(a) == 0 {
			break
		}

		if !g.then {
			if !markComparison(a, "eq", field, covered) {
				break
			}

			continue
		}

		if a[0].String() == "and" {
			for _, arg := range a[1:] {
				p, ok := arg.(*parse.PipeNode)
				if !ok {
					return false
				}

				part := commandArgs(p)
				if len(part) == 1 && part[0].String() == field.String() {
					present = true
					continue
				}

				if len(part) == 1 {
					if _, ok := part[0].(*parse.FieldNode); ok {
						continue
					}
				}

				if !markComparison(part, "ne", field, covered) {
					return false
				}
			}
		} else if !markComparison(a, "ne", field, covered) {
			break
		}
	}

	for _, v := range prop.Enum {
		value, ok := v.(string)
		if !ok || !covered[value] {
			return false
		}
	}

	return present
}

func markComparison(args []parse.Node, op string, field *parse.FieldNode, covered map[string]bool) bool {
	if len(args) != 3 || args[0].String() != op || args[1].String() != field.String() {
		return false
	}

	value, ok := args[2].(*parse.StringNode)
	if ok {
		covered[value.Text] = true
	}

	return ok
}

// CheckNegative credits only the requested outcome. Invalid data should
// never incidentally close other gaps in the positive sweep. Helm reports
// the outer include location for nested failures, so replay the input on
// the tagged chart and require the specific fail marker.
func (t *Tracker) CheckNegative(ctx context.Context, namespace, name string, input *render.PreparedValues, apis []string, index int, then bool, id string, renderErr error) string {
	c := t.conditions[index]
	marker := c.elseFail
	hit := 2*index + 1

	if then {
		marker = c.thenFail
		hit--
	}

	if renderErr != nil && (marker == "" || !strings.Contains(renderErr.Error(), "execution error at (")) {
		return "unexpected negative render failure"
	}

	token := strconv.Itoa(hit)

	o := t.probe(ctx, namespace, name, input, apis, marker)
	if renderErr != nil {
		if !o.expectedFail {
			return "unexpected negative render failure"
		}
	} else {
		if !o.Valid() || o.expectedFail {
			return "negative coverage unavailable"
		}

		if !slices.Contains(strings.Split(o.hits, ","), token) {
			return ""
		}
	}

	if t.Needs(index, then) && t.observed && !t.failed {
		t.recordHits(token, id)
	}

	return ""
}
