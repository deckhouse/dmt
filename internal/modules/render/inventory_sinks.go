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
	"maps"
	"regexp"
	"strconv"
	"strings"
	"text/template/parse"
)

// Analyze a private parse tree. No branch or action is removed from the
// chart that Helm executes. A template used as a string by another caller
// must retain its dependencies unless the caller discards the same fields.
type inventoryTree struct {
	text  string
	paths [][]string
}

func (t inventoryTree) prefix(n parse.Node) string {
	return t.text[:int(n.Position())]
}

func document(prefix string) string {
	if _, rest, ok := strings.Cut(prefix[max(0, strings.LastIndex(prefix, "\n---\n")):], "\n---\n"); ok {
		return rest
	}

	return prefix
}

func lastLine(text string) string { return text[strings.LastIndexByte(text, '\n')+1:] }

var (
	rootKey       = regexp.MustCompile(`(?m)^([a-zA-Z0-9_-]+):[ ]*$`)
	yamlReference = regexp.MustCompile(`(?:^|[[:space:]])[&*][a-zA-Z0-9_-]`)
	annotation    = regexp.MustCompile(`\n      annotations: *\n(?:        [^\n]*\n)*        [\w./-]+: *\{\{-? *$`)
	simpleBlock   = regexp.MustCompile(`(?m)^ +(value|content): \|[-+]? *\n`)
	scalarKey     = regexp.MustCompile(`^ +[\w.-]+: +\{\{-? *$`)
	header        = regexp.MustCompile(`(?m)^apiVersion: ([\w./-]+)\nkind: ([\w]+) *$`)
	assignment    = regexp.MustCompile(`^\{\{-? *(\$\w+) *:= *$`)
	argument      = regexp.MustCompile(`\{\{-? *(\$\w+) *:= *index \. 1 *\}\}`)
)

func resource(prefix string) string {
	matches := header.FindAllStringSubmatch(prefix, -1)
	if len(matches) != 1 {
		return ""
	}

	return matches[0][1] + " " + matches[0][2]
}

func workload(prefix string) bool {
	switch resource(prefix) {
	case "apps/v1 DaemonSet", "apps/v1 Deployment", "apps/v1 StatefulSet":
		return true
	}

	return false
}

// A helper can be consumed as a string, even when it emits a complete
// resource. Keep its full dependency graph in that case.
func opaqueConsumers(roots map[string]*parse.ListNode, sources map[string]string) map[string]bool {
	blocked := map[string]bool{}

	var block func(string)

	block = func(name string) {
		if blocked[name] || roots[name] == nil {
			return
		}

		blocked[name] = true
		templateCalls(roots[name], block)
	}

	for caller, root := range roots {
		src := sources[caller]

		visitCalls(root, func(name string, cmd *parse.CommandNode) {
			if roots[name] == nil {
				return
			}

			prefix := document(src[:cmd.Position()])
			rest, _, _ := strings.Cut(src[cmd.Position():], "\n")

			before := strings.TrimSpace(lastLine(prefix))
			if (before == "{{-" || before == "{{") && strings.HasSuffix(strings.TrimSpace(rest), "}}") && !strings.Contains(rest, "|") && !strings.Contains(rest, "}}{{") && strings.Count(rest, "}}") == 1 {
				return
			}

			if strings.HasSuffix(strings.TrimSpace(rest), "| sha256sum | quote }}") && (workload(prefix) && annotation.MatchString(prefix) || resource(prefix) == "deckhouse.io/v1alpha1 NodeGroupConfiguration" && blockIndent(prefix, "content") > 0 && strings.HasSuffix(before, "{{")) {
				return
			}
			// A fingerprint passed back as the second argument is safe only
			// when the callee uses that argument exclusively in a pod annotation.
			if m := assignment.FindStringSubmatch(before); m != nil && hashCall.MatchString(rest) && strings.Count(src, m[1]) == 2 {
				target := sources[name]

				arg := argument.FindStringSubmatch(target)
				if arg != nil && strings.Count(target, arg[1]) == 2 && strings.Count(target, "index . 1") == 1 && strings.Contains(src, `include "`+name+`" (list . `+m[1]+" ) }}") {
					left, right, _ := strings.Cut(target, "{{ "+arg[1]+" | quote }}")
					if right != "" && workload(document(left)) && annotation.MatchString(left+"{{ ") {
						return
					}
				}
			}

			block(name)
		})
	}

	return blocked
}

// Return the minimum indentation for a scalar body, or zero outside it.
func blockIndent(prefix, key string) int {
	matches := simpleBlock.FindAllStringSubmatchIndex(prefix, -1)
	if len(matches) == 0 {
		return 0
	}

	m := matches[len(matches)-1]
	if prefix[m[2]:m[3]] != key {
		return 0
	}

	indent := 0

	for line := range strings.SplitSeq(prefix[m[1]:], "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "{{") {
			continue
		}

		spaces := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 {
			indent = spaces
		}

		if spaces < indent || spaces <= m[2]-m[0] {
			return 0
		}
	}

	return indent
}

func (t inventoryTree) ignored(n parse.Node) int {
	prefix := document(t.prefix(n))

	keys := rootKey.FindAllStringSubmatchIndex(prefix, -1)
	if len(keys) == 0 || !strings.HasPrefix(strings.TrimSpace(lastLine(prefix)), "{{") && !scalarKey.MatchString(lastLine(prefix)) {
		return 0
	}

	last := keys[len(keys)-1]
	// A dynamic or inline root key after a known section ends that
	// section, even when it cannot be parsed as a static mapping.
	for line := range strings.SplitSeq(prefix[last[1]:], "\n") {
		if line != "" && line[0] != ' ' && line[0] != '#' && !strings.HasPrefix(line, "{{- end") && !strings.HasPrefix(line, "{{- if ") && !strings.HasPrefix(line, "{{- else") && !strings.HasPrefix(line, "{{- range ") && line != lastLine(prefix) {
			return 0
		}
	}

	field := prefix[last[2]:last[3]]
	switch field {
	case "data", "stringData", "binaryData":
		if (resource(prefix) == "v1 ConfigMap" || resource(prefix) == "v1 Secret") && !strings.Contains(t.text, "\n---\n") {
			return 1
		}
	case "spec":
		switch resource(prefix) {
		case "monitoring.coreos.com/v1 PodMonitor", "autoscaling.k8s.io/v1 VerticalPodAutoscaler":
			return 1
		}

		if workload(prefix) {
			return blockIndent(prefix, "value")
		}
	}

	return 0
}

// A controlled block must not introduce another document, escape its
// indentation, write an outer variable or suppress a render failure.
func localBlock(n *parse.ListNode, indent int, declared map[string]bool) bool {
	if n == nil {
		return true
	}

	for _, child := range n.Nodes {
		switch v := child.(type) {
		case *parse.TextNode:
			lines := strings.Split(string(v.Text), "\n")
			if strings.HasPrefix(strings.TrimSpace(lines[0]), "---") || strings.Contains(lines[0], ": ") {
				return false
			}

			for _, line := range lines[1:] {
				if strings.TrimSpace(line) != "" && len(line)-len(strings.TrimLeft(line, " ")) < indent {
					return false
				}
			}
		case *parse.ActionNode:
			for _, decl := range v.Pipe.Decl {
				if v.Pipe.IsAssign && !declared[decl.String()] {
					return false
				}

				declared[decl.String()] = true
			}

			// An arbitrary include may emit a sibling resource. The library
			// fragment below is explicitly indented inside the existing spec.
			if strings.Contains(v.String(), "include ") && (!strings.HasPrefix(v.Pipe.String(), `include "helm_lib_vpa_kube_rbac_proxy_resources" `) || !strings.HasSuffix(v.Pipe.String(), " | nindent 4") || indent != 1) {
				return false
			}
			// Single-component fields of range items are accounted for
			// by the retained range expression.
			field, _ := v.Pipe.Cmds[0].Args[0].(*parse.FieldNode)

			item := field != nil && len(field.Ident) == 1 && len(v.Pipe.Cmds) == 1
			if !item && len(v.Pipe.Decl) == 0 && !strings.HasSuffix(v.Pipe.String(), " | quote") && !strings.Contains(v.Pipe.String(), " | nindent ") && !strings.HasSuffix(v.Pipe.String(), ".Chart.Name") && !strings.HasPrefix(v.Pipe.String(), ".Values.global.") {
				return false
			}

			if strings.Contains(v.String(), "fail ") {
				return false
			}
		case *parse.IfNode:
			if !localBlock(v.List, indent, maps.Clone(declared)) || !localBlock(v.ElseList, indent, maps.Clone(declared)) {
				return false
			}
		case *parse.RangeNode:
			if !localBlock(v.List, indent, maps.Clone(declared)) || !localBlock(v.ElseList, indent, maps.Clone(declared)) {
				return false
			}
		default:
			return false
		}
	}

	return true
}

func (t inventoryTree) narrow(list *parse.ListNode) {
	if list == nil {
		return
	}

	kept := list.Nodes[:0]
	for _, node := range list.Nodes {
		switch n := node.(type) {
		case *parse.IfNode:
			t.narrow(n.List)
			t.narrow(n.ElseList)

			if indent := t.ignored(n); indent > 0 && len(n.Pipe.Decl) == 0 && !strings.Contains(n.Pipe.String(), "include ") && !strings.Contains(n.Pipe.String(), "fail ") && localBlock(n.List, indent, map[string]bool{}) && localBlock(n.ElseList, indent, map[string]bool{}) {
				// Keep nested reads and helper calls. Only the guard is local.
				n.Pipe = &parse.PipeNode{}
			}
		case *parse.ActionNode:
			if len(n.Pipe.Decl) > 0 {
				break
			}

			cmds := n.Pipe.Cmds
			if len(cmds) < 2 {
				break
			}

			last := cmds[len(cmds)-1].String()

			prefix := document(t.prefix(n))
			if last == "quote" && t.ignored(n) > 0 && !strings.Contains(n.String(), "include ") && !strings.Contains(n.String(), "fail ") && scalarKey.MatchString(lastLine(prefix)) && t.stable(n.Pipe) {
				continue
			}

			if strings.HasPrefix(cmds[0].String(), `include "helm_lib_resources_management_vpa_spec" `) && resource(prefix) == "autoscaling.k8s.io/v1 VerticalPodAutoscaler" && t.ignored(n) > 0 && last == "nindent 2" {
				continue
			}

			if strings.HasPrefix(cmds[0].String(), `include "helm_lib_resources_management_pod_resources" `) && workload(prefix) && resourceIndent(prefix, last) {
				continue
			}
		}

		kept = append(kept, node)
	}

	list.Nodes = kept
}

func resourceIndent(prefix, last string) bool {
	line := lastLine(strings.TrimRight(prefix[:strings.LastIndex(prefix, "{{")], " \n"))
	indent := len(line) - len(strings.TrimLeft(line, " "))

	return indent > 0 && line[indent:] == "resources:" && last == "nindent "+strconv.Itoa(indent+2)
}

func (t inventoryTree) stable(p *parse.PipeNode) bool {
	for _, cmd := range p.Cmds {
		for _, arg := range cmd.Args {
			switch v := arg.(type) {
			case *parse.FieldNode:
				if len(v.Ident) > 2 && v.Ident[0] == "Values" && changingParent(t.paths, v.Ident[2:]) {
					return false
				}
			case *parse.VariableNode:
				if len(v.Ident) > 3 && v.Ident[1] == "Values" && changingParent(t.paths, v.Ident[3:]) {
					return false
				}
			case *parse.PipeNode:
				if !t.stable(v) {
					return false
				}
			}
		}
	}

	return true
}
