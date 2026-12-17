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
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"text/template/parse"

	"github.com/werf/nelm/v2/pkg/common"
	"sigs.k8s.io/yaml"
)

// Keep the inlined data bounded. For small inputs the extra work of
// hashing and parsing an expanded template can outweigh YAML decoding.
const (
	minStaticYAML  = 4 << 10
	maxInlineBytes = 1 << 20
)

// A source is decoded at most once per snapshot. Once data is cleared,
// an empty replacement means the source was invalid or over budget.
type staticYAMLSource struct {
	data        []byte
	replacement string
}

// prepareStaticYAML precomputes literal file reads for immutable matrix
// snapshots. Helm still decodes a fresh map on every execution so set/unset
// cannot leak to another call or worker. Source files stay untouched.
func prepareStaticYAML(files []*common.BufferedFile) {
	sources := make(map[string]*staticYAMLSource)

	for _, f := range files {
		if len(f.Data) >= minStaticYAML && len(f.Data) <= maxInlineBytes && !strings.HasPrefix(f.Name, "templates/") {
			sources[f.Name] = &staticYAMLSource{data: f.Data}
		}
	}

	if len(sources) == 0 {
		return
	}

	budget := maxInlineBytes
	for _, f := range files {
		if budget < minStaticYAML {
			break
		}

		if !strings.HasPrefix(f.Name, "templates/") || !bytes.Contains(f.Data, []byte("fromYaml")) {
			continue
		}

		src := string(f.Data)
		tree := parse.New(f.Name)
		tree.Mode = parse.SkipFuncCheck

		trees := map[string]*parse.Tree{}
		if _, err := tree.Parse(src, "{{", "}}", trees); err != nil {
			continue
		}

		// Collect only direct actions in file and named-template bodies.
		// Never search and replace inside literal strings, comments or tpl.
		var commands []*parse.CommandNode

		for _, t := range trees {
			for _, node := range t.Root.Nodes {
				if action, ok := node.(*parse.ActionNode); ok {
					commands = append(commands, action.Pipe.Cmds[0])
				}
			}
		}

		slices.SortFunc(commands, func(a, b *parse.CommandNode) int { return int(a.Position()) - int(b.Position()) })

		var out bytes.Buffer

		pos := 0

		for _, cmd := range commands {
			at := int(cmd.Position())

			if !strings.HasPrefix(src[at:], "fromYaml (") {
				continue
			}

			original := cmd.String()
			if !strings.HasPrefix(src[at:], original) {
				continue
			}

			replacement := staticYAMLCommand(cmd, sources, budget)
			if replacement == "" || len(replacement) > budget {
				continue
			}

			out.WriteString(src[pos:at])
			out.WriteString(replacement)
			budget -= len(replacement)
			pos = at + len(original)
		}

		if pos != 0 {
			out.WriteString(src[pos:])
			f.Data = out.Bytes()
		}
	}
}

// Recognize only fromYaml ($.Files.Get "literal"). Keep the original call
// for dynamic paths, malformed data and every other expression.
func staticYAMLCommand(cmd *parse.CommandNode, sources map[string]*staticYAMLSource, budget int) string {
	if len(cmd.Args) != 2 || cmd.Args[0].String() != "fromYaml" {
		return ""
	}

	get, ok := cmd.Args[1].(*parse.PipeNode)
	if !ok || len(get.Cmds) != 1 || len(get.Decl) != 0 {
		return ""
	}

	args := get.Cmds[0].Args
	if len(args) != 2 || args[0].String() != "$.Files.Get" {
		return ""
	}

	name, ok := args[1].(*parse.StringNode)
	if !ok {
		return ""
	}

	source := sources[name.Text]
	if source == nil {
		return ""
	}

	if source.data == nil {
		return source.replacement
	}

	data := source.data
	source.data = nil

	// Match nelm's fromYaml map type and preserve the original error path.
	var value map[string]any
	if err := yaml.Unmarshal(data, &value); err != nil || len(value) == 0 {
		return ""
	}

	raw, err := json.Marshal(value)
	if err != nil || len(raw) > budget {
		return ""
	}

	// An include may supply different Files. Only take the fast path for
	// identical bytes. Template and/or short-circuit and return their operand.
	// Escape backticks so file contents stay inside the raw string literal.
	literal := "`" + strings.ReplaceAll(string(raw), "`", `\u0060`) + "`"

	replacement := fmt.Sprintf(`or (and (eq (sha256sum (%s)) "%x") (fromJson %s)) (%s)`, get.String(), sha256.Sum256(data), literal, cmd.String())
	// Only retain replacements that will be inlined. The remaining budget
	// can only shrink, so an oversized result never needs another attempt.
	if len(replacement) <= budget {
		source.replacement = replacement
	}

	return source.replacement
}
