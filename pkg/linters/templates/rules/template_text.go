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

package rules

import (
	"bytes"
	"cmp"
	"iter"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/deckhouse/dmt/pkg"
)

var (
	templateExprRe      = regexp.MustCompile(`\{\{-?\s*(.*?)\s*-?\}\}`)
	templateChartNameRe = regexp.MustCompile(`\{\{ \$?\.Chart\.Name \}\}`)
	helmCommentRe       = regexp.MustCompile(`(?s)\{\{-?\s*/\*.*?\*/\s*-?\}\}`)
)

// rootManifestTemplates yields read-only source from the loaded root chart, after Helm has applied its ignore rules.
func rootManifestTemplates(m pkg.Module) iter.Seq2[string, []byte] {
	return func(yield func(string, []byte) bool) {
		c := m.GetChart()
		if c == nil {
			return
		}

		library := c.Metadata != nil && strings.EqualFold(c.Metadata.Type, "library")
		for _, file := range c.Templates {
			if file == nil {
				continue
			}

			name := path.Clean(file.Name)
			// Helm only parses underscore-prefixed partials in library charts.
			if !strings.HasPrefix(name, "templates/") || library && !strings.HasPrefix(path.Base(name), "_") {
				continue
			}

			switch path.Ext(name) {
			case ".yaml", ".yml", ".tpl":
				if !yield(name, file.Data) {
					return
				}
			}
		}
	}
}

// rootManifestTemplatesInHelmOrder yields deepest template paths first, with ties in reverse lexical order.
func rootManifestTemplatesInHelmOrder(m pkg.Module) iter.Seq2[string, []byte] {
	return func(yield func(string, []byte) bool) {
		files := maps.Collect(rootManifestTemplates(m))
		paths := slices.SortedFunc(maps.Keys(files), func(a, b string) int {
			return cmp.Or(cmp.Compare(strings.Count(b, "/"), strings.Count(a, "/")), strings.Compare(b, a))
		})

		for _, file := range paths {
			if !yield(file, files[file]) {
				return
			}
		}
	}
}

// withoutHelmComments masks comments without shifting offsets or line endings.
// The result may share storage with source and should be treated as read-only.
func withoutHelmComments(source []byte) []byte {
	comments := helmCommentRe.FindAllIndex(source, -1)
	if len(comments) == 0 {
		return source
	}

	masked := bytes.Clone(source)

	for _, span := range comments {
		for i := span[0]; i < span[1]; i++ {
			if masked[i] != '\n' && masked[i] != '\r' {
				masked[i] = ' '
			}
		}
	}

	return masked
}

// templateBranchRe matches a line that is a Helm control directive on its own.
var templateBranchRe = regexp.MustCompile(`^\{\{-?\s*(if|with|range|define|block|else|end)\b`)

// branchFrame is one open Helm block on the way to a line: which block, and
// which of its branches (0 for `if`, 1 for the first `else`, and so on).
type branchFrame struct {
	*templateBlock
	branch int
}

type templateBlock struct {
	file string
	kind string
	id   int
}

// Track Helm control directives. Block IDs are local to a file.
func templateFileBlocks(file, content string) [][]branchFrame {
	lines := strings.Split(content, "\n")
	out := make([][]branchFrame, len(lines))

	var (
		stack  []branchFrame
		nextID int
	)

	for i, line := range lines {
		actions := helmActionRe.FindAllStringIndex(line, -1)
		if len(actions) == 0 && templateBranchRe.MatchString(strings.TrimSpace(line)) {
			actions = [][]int{{0, len(line)}} // Preserve the opening line of a multiline directive.
		}

		captured, end := false, 0

		for _, loc := range actions {
			action := strings.TrimSpace(line[loc[0]:loc[1]])

			m := templateBranchRe.FindStringSubmatch(action)
			if !captured && (m == nil || strings.TrimSpace(line[end:loc[0]]) != "") {
				// Use the scope at the first output on this line, but finish
				// processing controls before moving on to the next line.
				out[i], captured = slices.Clone(stack), true
			}

			end = loc[1]

			if m == nil {
				continue
			}

			switch m[1] {
			case "end":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			case "else":
				if len(stack) > 0 {
					stack[len(stack)-1].branch++
				}
			default:
				nextID++

				block := &templateBlock{file: file, kind: m[1], id: nextID}

				stack = append(stack, branchFrame{templateBlock: block})
			}
		}

		if !captured {
			out[i] = slices.Clone(stack)
		}
	}

	return out
}

// exclusiveBranches reports whether two lines sit in different branches of the
// same Helm block, so they never render together.
func exclusiveBranches(a, b []branchFrame) bool {
	for _, fa := range a {
		for _, fb := range b {
			if fa.file == fb.file && fa.id == fb.id && fa.branch != fb.branch {
				return true
			}
		}
	}

	return false
}

func isTemplated(v string) bool {
	return strings.Contains(v, "{{")
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// templateValue normalizes a raw YAML scalar from a template: trims it, strips
// surrounding quotes, collapses whitespace inside {{ }} and resolves
// {{ .Chart.Name }} to the module name.
func templateValue(raw, moduleName string) string {
	return templateChartNameRe.ReplaceAllString(normalizedTemplateValue(raw), moduleName)
}

func normalizedTemplateValue(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	}

	return templateExprRe.ReplaceAllStringFunc(v, func(expr string) string {
		inner := templateExprRe.FindStringSubmatch(expr)[1]
		return "{{ " + strings.Join(strings.Fields(inner), " ") + " }}"
	})
}

// A definition emits nothing where it is declared. Let the caller record its
// body and choose which definitions to mask, preserving source positions.
func maskTemplateDefinitions(content []byte, mask func(name string, body [2]int, firstLine int) bool) []byte {
	if !bytes.Contains(content, []byte("define")) {
		return content
	}

	var (
		masked             []byte
		name               string
		start, body, depth int
	)

	line, offset := 1, 0

	for _, loc := range helmActionRe.FindAllSubmatchIndex(content, -1) {
		m := templateBranchRe.FindSubmatch(content[loc[0]:loc[1]])
		if m == nil {
			continue
		}

		kind := string(m[1])
		if depth == 0 {
			if kind != "define" {
				continue
			}

			start, body = loc[0], loc[1]
			line += bytes.Count(content[offset:body], []byte{'\n'})
			offset = body
			name, _ = strconv.Unquote(strings.TrimSpace(strings.TrimPrefix(string(content[loc[2]:loc[3]]), "define")))
		}

		switch kind {
		case "define", "if", "with", "range", "block":
			depth++
		case "end":
			depth--
			if depth == 0 && mask(name, [2]int{body, loc[0]}, line) {
				if masked == nil {
					masked = bytes.Clone(content)
				}

				for i := start; i < loc[1]; i++ {
					if masked[i] != '\n' && masked[i] != '\r' {
						masked[i] = ' '
					}
				}
			}
		}
	}

	if masked == nil {
		return content
	}

	return masked
}
