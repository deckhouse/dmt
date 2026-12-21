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

import "text/template/parse"

// Needs distinguishes an unobserved, feasible outcome from one excluded by
// the template's syntax. Never infer impossibility from a finite sweep.
func (b Branch) Needs(then bool) bool {
	if then {
		return !b.Then && b.ThenUnreachable == ""
	}

	return !b.Else && b.ElseUnreachable == ""
}

func (t *Tracker) classify(b *Branch, c Condition) {
	if c.Parent >= 0 {
		p := t.branches[c.Parent]
		if (c.ParentThen && p.ThenUnreachable != "") || (!c.ParentThen && p.ElseUnreachable != "") {
			b.ThenUnreachable = "enclosing outcome is unreachable"
			b.ElseUnreachable = b.ThenUnreachable

			return
		}
	}

	classifyLiteral(b, c)
}

func classifyLiteral(b *Branch, c Condition) {
	if len(c.Pipe.Cmds) != 1 {
		return
	}

	args := c.Pipe.Cmds[0].Args
	if len(args) == 1 && c.Kind != "range" {
		switch v := args[0].(type) {
		case *parse.BoolNode:
			if v.True {
				b.ElseUnreachable = "constant true"
			} else {
				b.ThenUnreachable = "constant false"
			}
		case *parse.StringNode:
			if v.Text != "" {
				b.ElseUnreachable = "nonempty string literal"
			} else {
				b.ThenUnreachable = "empty string literal"
			}
		}
	}

	fn, ok := args[0].(*parse.IdentifierNode)
	if !ok {
		return
	}

	switch fn.Ident {
	case "list", "tuple", "dict":
		if len(args) == 1 {
			b.ThenUnreachable = "empty collection literal"
		} else {
			b.ElseUnreachable = "nonempty collection literal"
		}
	case "splitList":
		if len(args) == 3 {
			if sep, ok := args[1].(*parse.StringNode); ok && sep.Text != "" {
				b.ElseUnreachable = "splitList with a nonempty separator always returns at least one item"
			}
		}
	}
}
