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

package render

import (
	"path"
	"slices"
	"strings"
	"text/template/parse"
)

// TemplateAxes returns the module-relative inputs of each manifest, including
// its reachable helpers and checksum includes. Chart, release, globals, APIs
// and all inputs outside paths must stay fixed. A missing entry means unknown.
// The caller must handle interactions between overlapping override paths.
func (s *Snapshot) TemplateAxes(module string, paths [][]string) map[string][][]string {
	return s.templateAxes(module, paths, false)
}

func (s *Snapshot) templateAxes(module string, paths [][]string, inventory bool) map[string][][]string {
	u := axisUsage{key: module, memoize: true, perTemplate: true}
	if module == "" || module == "global" || !s.checkUsage(&u) {
		return nil
	}

	for _, p := range paths {
		if len(p) == 0 {
			return nil
		}
	}

	// checkUsage has already rejected mutations, ambiguous definitions and
	// unknown helpers. Keep each definition separate, even in a manifest file.
	roots := map[string]*parse.ListNode{}
	sources := map[string]string{}

	var manifests []string

	for _, f := range s.files {
		if !strings.HasPrefix(f.Name, "templates/") || f.Name == "templates/"+imageStubFile {
			continue
		}

		t := parse.New(f.Name)
		t.Mode = parse.SkipFuncCheck

		trees := map[string]*parse.Tree{}
		if _, err := t.Parse(string(f.Data), "{{", "}}", trees); err != nil {
			return nil
		}

		for name, tree := range trees {
			roots[name] = tree.Root
			if inventory {
				sources[name] = string(f.Data)
			}
		}

		if !strings.HasPrefix(path.Base(f.Name), "_") && (strings.HasSuffix(f.Name, ".yaml") || strings.HasSuffix(f.Name, ".yml")) {
			manifests = append(manifests, f.Name)
		}
	}

	if inventory {
		blocked := opaqueConsumers(roots, sources)
		for name, root := range roots {
			if blocked[name] || yamlReference.MatchString(sources[name]) {
				continue
			}

			tree := inventoryTree{sources[name], paths}
			tree.narrow(root)
		}
	}

	result := make(map[string][][]string, len(manifests))
	for _, name := range manifests {
		u.unused = slices.Clone(paths)
		if u.library {
			// The reviewed library can read these through an indirect module name.
			for _, key := range []string{"highAvailability", "nodeSelector", "tolerations"} {
				u.read([]string{key}, "")
			}
		}

		seen := map[string]bool{}

		pending := []string{name}
		for len(pending) > 0 {
			target := pending[0]
			pending = pending[1:]

			if seen[target] {
				continue
			}

			seen[target] = true

			root := roots[target]
			if root == nil || !u.walk(root, false) {
				return nil
			}

			templateCalls(root, func(call string) {
				if u.local[call] || strings.HasPrefix(call, "templates/") {
					pending = append(pending, call)
				}
			})
		}
		// axisUsage removes reads without reordering the remaining paths.
		var used [][]string

		for _, p := range paths {
			if len(u.unused) > 0 && slices.Equal(u.unused[0], p) {
				u.unused = u.unused[1:]
				continue
			}

			used = append(used, p)
		}

		result[name] = used
	}

	return result
}

// Follow both include forms admitted by axisUsage, including calls nested
// in arguments. A checksum path is relative to the chart template root.
func templateCalls(node parse.Node, visit func(string)) {
	visitCalls(node, func(name string, _ *parse.CommandNode) { visit(name) })
}

func visitCalls(node parse.Node, visit func(string, *parse.CommandNode)) {
	walk := func(n parse.Node) { visitCalls(n, visit) }
	switch n := node.(type) {
	case *parse.ListNode:
		if n != nil {
			for _, child := range n.Nodes {
				walk(child)
			}
		}
	case *parse.IfNode:
		walk(n.Pipe)
		walk(n.List)
		walk(n.ElseList)
	case *parse.WithNode:
		walk(n.Pipe)
		walk(n.List)
		walk(n.ElseList)
	case *parse.RangeNode:
		walk(n.Pipe)
		walk(n.List)
		walk(n.ElseList)
	case *parse.ActionNode:
		walk(n.Pipe)
	case *parse.PipeNode:
		for _, cmd := range n.Cmds {
			walk(cmd)
		}
	case *parse.CommandNode:
		if fn, ok := n.Args[0].(*parse.IdentifierNode); ok && fn.Ident == "include" {
			if name, ok := n.Args[1].(*parse.StringNode); ok {
				visit(name.Text, n)
			} else {
				parts := commandArgs(n.Args[1])
				visit("templates"+parts[2].(*parse.StringNode).Text, n)
			}
		}

		for _, arg := range n.Args {
			walk(arg)
		}
	}
}
