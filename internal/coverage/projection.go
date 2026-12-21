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
	"crypto/sha256"
	"encoding/json"
	"strings"
	"text/template/parse"

	"github.com/deckhouse/dmt/internal/modules/render"
)

// A successful probe is sufficient for another input when all predicates
// that could add evidence, including their enclosing guards, have exactly
// the same inputs. Do not predict branch outcomes or assign synthetic hits.
const maxProbeKeys = 256

// One top-level predicate and all nested predicates that can still add evidence.
type predicateGroup [][]string

type probeProjection struct {
	groups []predicateGroup
	seen   map[[sha256.Size]byte]bool
}

// The projection pointer identifies the set of outstanding outcomes when
// the worker started. A preceding job in its batch may have changed it.
type probeTicket struct {
	projection *probeProjection
	keys       [][sha256.Size]byte
}

func (p *probeProjection) remember(ticket *probeTicket) {
	if ticket == nil || ticket.projection != p {
		return
	}

	for _, key := range ticket.keys {
		if len(p.seen) >= maxProbeKeys {
			return
		}

		p.seen[key] = true
	}
}

// ProbeVariant is for matrix workers after strict rendering. Values must be
// the unchanged input used to construct prepared. Record runs after all workers.
func (t *Tracker) ProbeVariant(ctx context.Context, namespace, releaseName string, prepared *render.PreparedValues, apis []string, values map[string]any) Observation {
	p := t.projection
	if p == nil || t.failed || ctx.Err() != nil {
		return t.Probe(ctx, namespace, releaseName, prepared, apis)
	}

	// A single successful probe evaluates every independent root. Any
	// combination of already-observed roots contributes no new evidence.
	var missing [][sha256.Size]byte

	for i, paths := range p.groups {
		key, ok := paths.key(i, namespace, releaseName, apis, values)
		if !ok {
			return t.Probe(ctx, namespace, releaseName, prepared, apis)
		}

		if !p.seen[key] {
			missing = append(missing, key)
		}
	}

	if len(missing) == 0 {
		return Observation{}
	}

	o := t.Probe(ctx, namespace, releaseName, prepared, apis)
	o.ticket = &probeTicket{projection: p, keys: missing}

	return o
}

// Never retain values or error messages. Distinguish an absent key at
// each level from an explicit null, and decline non-map intermediates.
func (paths predicateGroup) key(group int, namespace, releaseName string, apis []string, values map[string]any) ([sha256.Size]byte, bool) {
	args := make([]any, 0, 4+2*len(paths))
	args = append(args, group, namespace, releaseName, apis)

	for _, path := range paths {
		var v any = values

		depth := 0

		for _, field := range path {
			m, ok := v.(map[string]any)
			if !ok || m == nil {
				return [sha256.Size]byte{}, false
			}

			v, ok = m[field]
			if !ok {
				break
			}

			depth++
		}

		args = append(args, depth, v)
	}

	raw, err := json.Marshal(args)

	return sha256.Sum256(raw), err == nil
}

func (t *Tracker) remainingInputs() *probeProjection {
	if t.saturated() {
		return nil
	}

	p := &probeProjection{seen: make(map[[sha256.Size]byte]bool)}
	needed := make([]bool, len(t.conditions))
	fields := map[string][]string{}

	for i := len(t.conditions) - 1; i >= 0; i-- {
		b := t.branches[i]
		if !b.Needs(true) && !b.Needs(false) && !needed[i] {
			continue
		}

		c := t.conditions[i]
		if c.helper != "" && !t.directHelpers[c.helper] {
			return nil
		}

		if c.Parent >= 0 {
			needed[c.Parent] = true
		}

		if !c.predicateFields(c.Pipe, fields) {
			return nil
		}

		// Preorder puts a root immediately before all of its descendants.
		// Keep every nested guard and its enclosing scopes in one key.
		if c.Parent < 0 && len(fields) > 0 {
			paths := make(predicateGroup, 0, len(fields))
			for _, path := range fields {
				paths = append(paths, path)
			}

			p.groups = append(p.groups, paths)

			clear(fields)
		}
	}

	if len(p.groups) == 0 || len(p.groups) > maxProbeKeys {
		return nil
	}

	return p
}

// Within range and with, dot is derived from the enclosing expression.
// Its complete collection is part of the key, including every item.
func (c Condition) predicateFields(pipe *parse.PipeNode, fields map[string][]string) bool {
	for _, cmd := range pipe.Cmds {
		for _, node := range cmd.Args {
			var path []string

			switch n := node.(type) {
			case *parse.FieldNode:
				if c.scoped {
					continue
				}

				if c.helper != "" {
					return false
				}

				path = n.Ident
			case *parse.VariableNode:
				if (c.helper == "" && n.Ident[0] != "$") || (c.helper != "" && n.Ident[0] != "$context") {
					return false
				}

				path = n.Ident[1:]
			case *parse.DotNode:
				if !c.scoped {
					return false
				}

				continue
			case *parse.PipeNode:
				if !c.predicateFields(n, fields) {
					return false
				}

				continue
			case *parse.IdentifierNode:
				switch n.Ident {
				case "eq", "ne", "and", "or", "not", "has", "list", "len", "lt", "gt", "le", "ge", "default", "empty":
					continue
				default:
					return false
				}
			case *parse.StringNode, *parse.NumberNode, *parse.BoolNode, *parse.NilNode:
				continue
			default:
				return false
			}

			if len(path) < 2 || path[0] != "Values" {
				return false
			}

			fields[strings.Join(path[1:], ".")] = path[1:]
		}
	}

	return true
}

// A named helper is an unconditional source of evidence only if every
// call starts a top-level action with include "name" (list . ...).
// CanReuseProbes excludes dynamic helper names, duplicate definitions
// and any binding of $context other than $context := index . 0.
func rootList(arg parse.Node) bool {
	p, ok := arg.(*parse.PipeNode)
	if !ok || len(p.Cmds) != 1 || len(p.Cmds[0].Args) < 2 {
		return false
	}

	args := p.Cmds[0].Args
	_, dot := args[1].(*parse.DotNode)

	return dot && args[0].String() == "list"
}
