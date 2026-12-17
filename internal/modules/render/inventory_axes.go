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
	"bytes"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template/parse"

	"gopkg.in/yaml.v3"

	"github.com/deckhouse/dmt/internal/fsutils"
)

func (s *Snapshot) hasRuleTemplates() bool {
	for _, name := range fsutils.GetFiles(filepath.Join(s.dir, "monitoring", "prometheus-rules"), true) {
		if filepath.Ext(name) == ".tpl" {
			return true
		}
	}

	return false
}

// InventoryAxes keeps inputs that affect any collected manifest or the
// collector itself. An unclassified output must never look like a constant.
func (s *Snapshot) InventoryAxes(module string, deps map[string][][]string) ([][]string, bool) {
	// CollectRules also reads assets outside Helm's file selection.
	if s.hasRuleTemplates() {
		return nil, false
	}

	var paths [][]string

	for _, axes := range deps {
		for _, p := range axes {
			if !slices.ContainsFunc(paths, func(v []string) bool { return slices.Equal(v, p) }) {
				paths = append(paths, p)
			}
		}
	}

	narrowed := s.templateAxes(module, paths, true)
	used := [][]string{{"internal", "effectiveKubernetesVersion"}}

	for _, f := range s.files {
		if !strings.HasPrefix(f.Name, "templates/") || strings.HasPrefix(path.Base(f.Name), "_") || f.Name == "templates/"+imageStubFile {
			continue
		}

		axes, ok := narrowed[f.Name]
		if !ok {
			return nil, false
		}

		if len(axes) > 0 {
			if reads, ok := payloadReads(f.Data, module, axes); ok {
				axes = reads
			}

			used = append(used, axes...)
		}
	}

	return used, true
}

// Only the reviewed label helper with literal keys and values can be
// represented by a fixed mapping in a static resource skeleton.
var literalLabels = regexp.MustCompile(`^include "helm_lib_module_labels" \(list \. \(dict( "[a-zA-Z0-9._/-]+" "[a-zA-Z0-9._/-]+")+\)\) \| nindent 2$`)

// Only narrow dependencies for a single static resource with simple,
// quoted scalar substitutions. Keep all reads for control flow, unknown helpers,
// aliases, dynamic keys and multi-document YAML. A caller that includes
// this file still keeps its own transitive dependencies.
func payloadReads(data []byte, module string, axes [][]string) ([][]string, bool) {
	const mark = "dmtProjectionScalar"
	if bytes.Contains(data, []byte(mark)) {
		return nil, false
	}

	t := parse.New("inventory")
	t.Mode = parse.SkipFuncCheck

	trees := map[string]*parse.Tree{}
	if _, err := t.Parse(string(data), "{{", "}}", trees); err != nil || len(trees) != 1 {
		return nil, false
	}

	var buf bytes.Buffer

	fields := map[string][]string{}

	for _, node := range t.Root.Nodes {
		switch n := node.(type) {
		case *parse.TextNode:
			buf.Write(n.Text)
		case *parse.ActionNode:
			if len(n.Pipe.Decl) != 0 {
				return nil, false
			}
			// TemplateAxes already checked the helper library and rejected
			// local redefinitions. Neither action can read module values.
			if n.Pipe.String() == ".Chart.Name" {
				buf.WriteString("chart")
				continue
			}

			if literalLabels.MatchString(n.Pipe.String()) {
				buf.WriteString("\n  labels: {}")
				continue
			}

			commands := n.Pipe.Cmds
			if len(commands) < 2 || commands[len(commands)-1].String() != "quote" {
				return nil, false
			}

			var read []string

			switch {
			case len(commands) == 2 && len(commands[0].Args) == 1:
				field, ok := commands[0].Args[0].(*parse.FieldNode)
				if !ok || len(field.Ident) < 3 || field.Ident[0] != "Values" || field.Ident[1] != module {
					return nil, false
				}

				read = field.Ident[2:]
				// A changing parent can make an otherwise harmless field
				// access fail, even if its output would not be collected.
				if changingParent(axes, read) {
					return nil, false
				}
			case len(commands) == 3 && len(commands[0].Args) == 4 && commands[0].Args[0].String() == "set" && commands[1].String() == "toJson":
				// axisUsage accepted only a set on a private map. Its
				// multiple reads must all be kept outside payload fields.
				field, ok := commands[0].Args[3].(*parse.FieldNode)
				if !ok || len(field.Ident) < 3 || field.Ident[0] != "Values" || field.Ident[1] != module || changingParent(axes, field.Ident[2:]) {
					return nil, false
				}
				// Refuse to drop a choice that can replace the map itself.
				if !copiedMap(commands[0].Args[1]) {
					return nil, false
				}

				pipe, ok := commandArgs(commands[0].Args[1])[1].(*parse.PipeNode)
				if !ok {
					return nil, false
				}

				parent, ok := pipe.Cmds[0].Args[0].(*parse.FieldNode)
				if !ok || len(parent.Ident) < 3 || parent.Ident[1] != module || changingParent(axes, append(slices.Clone(parent.Ident[2:]), "")) {
					return nil, false
				}
			default:
				return nil, false
			}

			token := fmt.Sprintf("%s%d", mark, len(fields))
			fields[token] = read
			fmt.Fprintf(&buf, "%q", token)
		default:
			return nil, false
		}
	}

	if len(fields) == 0 {
		return nil, false
	}

	var doc yaml.Node

	dec := yaml.NewDecoder(&buf)
	if dec.Decode(&doc) != nil || dec.Decode(new(yaml.Node)) != io.EOF || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, false
	}

	var (
		reads [][]string
		visit func(*yaml.Node, []string) bool
	)

	visit = func(n *yaml.Node, keys []string) bool {
		if n.Anchor != "" {
			return false
		}

		switch n.Kind {
		case yaml.MappingNode:
			for i := 0; i < len(n.Content); i += 2 {
				k := n.Content[i]
				if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || k.Anchor != "" || strings.Contains(k.Value, mark) || !visit(n.Content[i+1], append(keys, k.Value)) {
					return false
				}
			}
		case yaml.SequenceNode:
			for _, child := range n.Content {
				if !visit(child, append(keys, "[]")) {
					return false
				}
			}
		case yaml.ScalarNode:
			if p, ok := fields[n.Value]; ok && n.Style == yaml.DoubleQuotedStyle {
				delete(fields, n.Value)
				// Inventory does not inspect top-level data or stringData.
				// Keep metadata, spec, role rules and all other fields.
				if len(keys) != 2 || !slices.Contains([]string{"data", "stringData", "binaryData"}, keys[0]) {
					if p == nil {
						return false
					}

					reads = append(reads, p)
				}
			}
		default:
			return false
		}

		return true
	}
	if !visit(doc.Content[0], nil) || len(fields) != 0 {
		return nil, false
	}

	return reads, true
}

func changingParent(axes [][]string, field []string) bool {
	return slices.ContainsFunc(axes, func(axis []string) bool {
		return len(axis) < len(field) && slices.Equal(axis, field[:len(axis)])
	})
}
