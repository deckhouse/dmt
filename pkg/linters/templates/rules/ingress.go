/*
Copyright 2025 Flant JSC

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
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Masterminds/semver/v3"
	"gopkg.in/yaml.v3"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	IngressRuleName       = "ingress-rules"
	nginxAnnotationPrefix = "nginx.ingress.kubernetes.io/"

	// ingressNginxAnnotationsVersionHelper checks whether the controller supports
	// a given generation of additional annotations. The minimum accepted guard
	// is 1.3.0; replacements introduced later need their own version.
	ingressNginxAnnotationsVersionHelper = "helm_lib_module_ingress_nginx_annotations_version_ge"
	minIngressNginxAnnotationsVersion    = "1.3.0"
	// ingressNginxAnnotationsVersionLibHelm is the first lib_helm release that ships the helper.
	ingressNginxAnnotationsVersionLibHelm = "v1.72.30"
	snippetAnnotationsDocsURL             = "https://deckhouse.io/modules/ingress-nginx/alpha/faq.html#additional-ingress-annotations"
)

var (
	// snippetAnnotationRe matches any nginx.ingress.kubernetes.io/*-snippet
	// annotation key, including configuration, server, auth, modsecurity and
	// stream snippets.
	snippetAnnotationRe = regexp.MustCompile(regexp.QuoteMeta(nginxAnnotationPrefix) + `[A-Za-z0-9._-]+-snippet`)

	// helmActionRe matches a whole {{ ... }} Helm action, including actions
	// spread over multiple lines and both whitespace-trimming variants.
	helmActionRe = regexp.MustCompile(`(?s)\{\{-?\s*(.*?)\s*-?\}\}`)

	// annotationsVersionGuardRe matches the version-check helper call in a Helm
	// condition. The first list argument is the template context, which may be
	// $, ., or a variable such as $context.
	annotationsVersionGuardRe = regexp.MustCompile(
		`include\s+"` + regexp.QuoteMeta(ingressNginxAnnotationsVersionHelper) + `"\s+\(list\s+\S+\s+"([^"]+)"\s*\)`,
	)

	// A render observes only one arm of a choice written inside a name scalar.
	nameChoiceRe = regexp.MustCompile(`(?:\{\{-?|[|(])\s*(?:if|else|end|with|range|ternary|default|coalesce|and|or)\b`)

	snippetManifestCallRe = regexp.MustCompile(`^\{\{-?\s*(?:include|template)\s+("(?:[^"\\]|\\.)*")\s+\.\s*-?\}\}$`)

	minAnnotationsVersion = semver.MustParse(minIngressNginxAnnotationsVersion)
)

type IngressRule struct {
	pkg.RuleMeta
	pkg.KindRule

	pathRule  pkg.PathRule
	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewIngressRule(excludeRules []pkg.KindRuleExclude,
	excludeFileRules []pkg.StringRuleExclude,
	excludeDirectoryRules []pkg.DirectoryRuleExclude,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *IngressRule {
	return &IngressRule{
		RuleMeta: pkg.RuleMeta{
			Name: IngressRuleName,
		},
		KindRule: pkg.KindRule{
			ExcludeRules: excludeRules,
		},
		pathRule: pkg.PathRule{
			ExcludeStringRules:    excludeFileRules,
			ExcludeDirectoryRules: excludeDirectoryRules,
		},
		module:    m,
		errorList: errorList.WithRule(IngressRuleName),
	}
}

var _ pkg.Rule = (*IngressRule)(nil)

func (r *IngressRule) Check(_ context.Context) {
	// Scan the raw templates, not the rendered objects: the values dmt renders
	// with may evaluate a whole Ingress or an annotation conditional to false,
	// which would otherwise hide the snippet from the check.
	m := r.module
	hasSnippet := false

	for file, content := range rootManifestTemplates(m) {
		if bytes.Contains(content, []byte("-snippet")) && r.pathRule.Enabled(file) {
			hasSnippet = true
			break
		}
	}

	if !hasSnippet {
		return
	}

	ingressKindRe := kindLineRe(IngressKind)

	var (
		chartName      string
		renderedByPath map[string][]string
	)

	if len(r.ExcludeRules) != 0 {
		if c := m.GetChart(); c != nil && c.Metadata != nil {
			chartName = c.Name()
		} else {
			chartName = m.GetName()
		}

		renderedByPath = make(map[string][]string)

		for _, obj := range m.GetStorage() {
			if obj.Unstructured.GetKind() != IngressKind || obj.AbsPath == "" {
				continue
			}

			rel, err := filepath.Rel(m.GetPath(), obj.AbsPath)
			if err == nil {
				path := filepath.ToSlash(rel)
				renderedByPath[path] = append(renderedByPath[path], obj.Unstructured.GetName())
			}
		}
	}

	// Index definitions only to resolve a file whose sole output is a direct
	// whole-manifest call. Do not infer the result of helper expressions.
	definitions := make(map[string]snippetFragment)

	var roots []*snippetFile

	for relPath, source := range rootManifestTemplatesInHelmOrder(m) {
		content := withoutHelmComments(source)
		file := &snippetFile{path: relPath, source: string(content)}
		file.root = maskTemplateDefinitions(content, func(name string, body [2]int, _ int) bool {
			if name != "" && len(bytes.TrimSpace(content[body[0]:body[1]])) != 0 {
				definitions[name] = snippetFragment{file, body}
			}

			return true
		})

		if r.pathRule.Enabled(relPath) && !strings.HasPrefix(filepath.Base(relPath), "_") {
			roots = append(roots, file)
		}
	}

	for _, file := range roots {
		r.checkSnippetFile(file, ingressKindRe, definitions, chartName, renderedByPath[file.path])
	}
}

func (r *IngressRule) checkSnippetFile(file *snippetFile, ingressKindRe *regexp.Regexp, definitions map[string]snippetFragment, chartName string, rendered []string) {
	body := string(file.root)
	if call := snippetManifestCallRe.FindStringSubmatch(strings.TrimSpace(body)); call != nil {
		name, _ := strconv.Unquote(call[1])

		definition, ok := definitions[name]
		if !ok || !r.pathRule.Enabled(definition.file.path) {
			return
		}

		body = definition.file.source[definition.span[0]:definition.span[1]]
		if kinds := ingressKindRe.FindAllStringIndex(body, 2); len(rendered) != 1 || len(kinds) != 1 ||
			len(splitYAMLDocuments([]byte(body))) != 1 || helmActionRe.MatchString(body[:kinds[0][0]]) {
			rendered = nil
		}

		r.checkLiteralSnippets(definition.file, body, definition.span[0], ingressKindRe, chartName, rendered)

		return
	}

	r.checkLiteralSnippets(file, body, 0, ingressKindRe, chartName, rendered)
}

type snippetDocument struct {
	scan bool
	// For mixed fixed names, skip text and calls in arms that can emit only excluded names.
	skip []bool
}

// Rendered objects have a source path but no document index. A fixed source
// name can exclude its own document, never a sibling. For an unresolved name,
// use the render only if it cannot be explained by another Ingress document.
func (r *IngressRule) snippetDocuments(content []byte, spans [][2]int, ingressRe *regexp.Regexp, chartName string, renderedNames []string) []snippetDocument {
	docs := make([]snippetDocument, len(spans))
	known := make(map[string]bool)
	unknownSources := 0
	dynamicDoc, dynamicKind := -1, -1
	choiceVars := snippetScopes{make(map[string]bool)}

	var chartScope []helmBlock

	for i, span := range spans {
		doc := content[span[0]:span[1]]

		var rootActions []bool
		if chartName != "" {
			rootActions = snippetChartRootActions(doc, &chartScope)
		}

		var choiceOutputs map[string]bool
		if len(renderedNames) != 0 {
			choiceOutputs = choiceVars.outputs(string(doc))
			// A root helper can emit a whole Ingress, even when the other arm
			// of an if in the same YAML document has a literal kind line.
			if hasRootTemplateOutput(doc) {
				unknownSources++
			}
		}

		kind := ingressRe.FindIndex(doc)
		if kind == nil {
			continue
		}

		docs[i].scan = true

		if len(r.ExcludeRules) == 0 {
			continue
		}

		names, dynamic := snippetIngressNames(string(doc), chartName, rootActions, choiceOutputs)
		if len(names) == 0 {
			unknownSources++
			continue
		}

		docs[i].scan = false
		hasUnknown, hasExcluded := false, false

		for j := range names {
			name := &names[j]
			if isTemplated(name.value) {
				hasUnknown, name.enabled = true, true
			} else {
				known[name.value] = true
				name.enabled = r.Enabled(IngressKind, name.value)
			}

			docs[i].scan = docs[i].scan || name.enabled
			hasExcluded = hasExcluded || !name.enabled
		}

		if hasUnknown {
			unknownSources++

			if dynamic {
				dynamicDoc, dynamicKind = i, span[0]+kind[0]
			}
		}

		if docs[i].scan && hasExcluded {
			docs[i].skip = excludedSnippetArms(string(doc), names)
		}
	}

	if unknownSources == 1 && dynamicDoc >= 0 {
		unmatched, enabledSibling := false, false

		for _, name := range renderedNames {
			if known[name] {
				enabledSibling = enabledSibling || r.Enabled(IngressKind, name)
				continue
			}

			if r.Enabled(IngressKind, name) {
				return docs
			}

			unmatched = true
		}
		// An unmatched render proves the dynamic document rendered. Without
		// repetition, a render matching an enabled sibling can't also be its
		// second instance. With repetition we can't distinguish those cases.
		if unmatched && (!enabledSibling || !snippetKindMayRepeat(content[:dynamicKind])) {
			docs[dynamicDoc].scan = false
		}
	}

	return docs
}

// A document separator does not reset Helm's dot. Track the lexical scope at
// each action so .Chart.Name is only substituted when dot is the chart root.
func snippetChartRootActions(doc []byte, stack *[]helmBlock) []bool {
	actions := helmActionRe.FindAllSubmatchIndex(doc, -1)
	root := make([]bool, len(actions))

	for i, loc := range actions {
		action := string(doc[loc[2]:loc[3]])
		root[i] = !slices.ContainsFunc(*stack, func(block helmBlock) bool { return block.rebindsDot }) ||
			strings.TrimSpace(action) == "$.Chart.Name"
		updateHelmStack(stack, action, nil)
	}

	return root
}

// Inspect the blocks enclosing the kind line, including blocks opened before
// the document separator. A range over child fields doesn't repeat the object.
func snippetKindMayRepeat(beforeKind []byte) bool {
	var stack []helmBlock
	for _, action := range helmActionRe.FindAllSubmatch(beforeKind, -1) {
		updateHelmStack(&stack, string(action[1]), nil)
	}

	for _, block := range stack {
		switch block.kind {
		case "range", "define", "block":
			return true
		}
	}

	return false
}

// A standalone action can supply a whole resource or its root fields. Its
// output column, not necessarily the column of the action, determines scope.
func hasRootTemplateOutput(doc []byte) bool {
	for _, loc := range helmActionRe.FindAllIndex(doc, -1) {
		action := doc[loc[0]:loc[1]]
		start := bytes.LastIndexByte(doc[:loc[0]], '\n') + 1

		prefix := doc[start:loc[0]]
		if len(bytes.TrimSpace(prefix)) != 0 || nonOutputActionRe.Match(action) {
			continue
		}

		atRoot := len(prefix) == 0
		if indent := snippetOutputIndent(string(action)); indent != "" {
			atRoot = strings.Trim(indent, "0") == ""
		}

		if atRoot {
			return true
		}
	}

	return false
}

// Keep declarations local to their Helm block. An assignment to an outer
// variable is a choice: the block may not execute, leaving the old value.
// The scope stack spans YAML documents just as Helm's variables do.
type snippetScopes []map[string]bool

func (s snippetScopes) binding(variable string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if _, ok := s[i][variable]; ok {
			return i
		}
	}

	return len(s) - 1
}

func (s *snippetScopes) outputs(doc string) map[string]bool {
	outputs := make(map[string]bool)

	for _, action := range helmActionRe.FindAllStringSubmatch(doc, -1) {
		expr := strings.Join(strings.Fields(action[1]), " ")
		switch firstToken(expr) {
		case "if", "with", "range", "define", "block":
			*s = append(*s, make(map[string]bool))
		case "else":
			if len(*s) > 1 {
				(*s)[len(*s)-1] = make(map[string]bool)
			}
		case "end":
			if len(*s) > 1 {
				*s = (*s)[:len(*s)-1]
			}
		}

		assignment := assignRe.FindStringSubmatch(expr)
		if assignment != nil {
			expr = assignment[3]
		}

		choice := false
		for _, variable := range templateVariableRe.FindAllString(expr, -1) {
			choice = choice || (*s)[s.binding(variable)][variable]
		}

		if assignment != nil {
			scope := len(*s) - 1
			if assignment[2] == "=" {
				scope = s.binding(assignment[1])
			}

			(*s)[scope][assignment[1]] = scope < len(*s)-1 || choice || nameChoiceRe.MatchString("{{ "+expr)
		} else if choice {
			outputs[action[0]] = true
		}
	}

	return outputs
}

type snippetName struct {
	value   string
	line    int // in the action-masked YAML
	enabled bool
}

// Only a single dynamic name, with no known choice in its expression, may use
// render evidence. Otherwise an unresolved name keeps its own arm enabled.
func snippetIngressNames(doc, chartName string, rootActions []bool, choiceOutputs map[string]bool) ([]snippetName, bool) {
	mappings, ok := readIngressMetadataMappings(doc, rootActions)
	if !ok {
		return nil, false
	}

	var (
		names  []snippetName
		choice bool
	)

	for _, m := range mappings {
		if m.fields.Kind != yaml.MappingNode {
			return nil, false
		}

		start := len(names)

		var (
			outputs   []snippetName
			nameLines []int
		)

		for i := 0; i < len(m.fields.Content); i += 2 {
			key, value := m.fields.Content[i], m.fields.Content[i+1]
			if action := m.actions[key.Value]; action != "" {
				outputs = append(outputs, snippetName{value: action, line: key.Line})
			}

			if key.Value != "name" {
				continue
			}

			if value.Kind != yaml.ScalarNode || value.ShortTag() == "!!null" || value.Value == "" {
				return nil, false
			}

			name := value.Value
			for token, action := range m.actions {
				if strings.Contains(name, token) {
					choice = choice || choiceOutputs[action]
					if m.rootActions[token] {
						action = templateValue(action, chartName)
					}

					name = strings.ReplaceAll(name, token, action)
				}
			}

			names = append(names, snippetName{value: name, line: key.Line})
			nameLines = append(nameLines, key.Line)
		}
		// A metadata fragment can supply a name unless an explicit name is
		// guaranteed to render alongside it. Keep that possibility in its arm.
		for _, output := range outputs {
			if hasUncoveredMetadataOutput([]byte(doc), []int{output.line}, nameLines) {
				names = append(names, output)
				choice = true
			}
		}

		if len(names) == start {
			return nil, false
		}
	}

	return names, len(names) == 1 && isTemplated(names[0].value) && !choice && !nameChoiceRe.MatchString(names[0].value)
}

// A helper can supply a name if no literal name is guaranteed to render
// alongside it. A literal in an alternative or nested arm isn't enough.
func hasUncoveredMetadataOutput(doc []byte, outputs, literals []int) bool {
	if len(outputs) == 0 {
		return false
	}

	if len(literals) == 0 {
		return true
	}
	// The metadata reader masks each action (including multiline ones) with a
	// single token. Count branch lines in those same coordinates.
	text := helmActionRe.ReplaceAllStringFunc(string(doc), func(action string) string {
		return strings.ReplaceAll(action, "\n", " ")
	})

	blocks := templateFileBlocks("", text)
	for _, line := range outputs {
		site := blocks[line-1]
		if !slices.ContainsFunc(literals, func(line int) bool {
			literal := blocks[line-1]
			return len(literal) <= len(site) && slices.Equal(literal, site[:len(literal)])
		}) {
			return true
		}
	}

	return false
}

// Index the text before, between and after actions. Give each action its own
// line in the branch tracker so inline actions nest correctly too. The YAML
// reader masks an entire action with one token, so only text contributes to
// the line numbers of name keys, even for multiline actions.
func excludedSnippetArms(doc string, names []snippetName) []bool {
	var directives strings.Builder

	actions := helmActionRe.FindAllStringIndex(doc, -1)
	actionLines := make([]int, 0, len(actions))
	last, line := 0, 1

	for _, loc := range actions {
		line += strings.Count(doc[last:loc[0]], "\n")
		actionLines = append(actionLines, line)

		directives.WriteByte('\n')
		directives.WriteString(strings.Join(strings.Fields(doc[loc[0]:loc[1]]), " "))
		last = loc[1]
	}

	blocks := templateFileBlocks("", directives.String())
	skip := make([]bool, len(blocks))

	enabled := make([]bool, len(blocks))
	for _, name := range names {
		arm := blocks[sort.SearchInts(actionLines, name.line)]
		for i, site := range blocks {
			if name.enabled {
				enabled[i] = enabled[i] || !exclusiveBranches(site, arm)
			} else if len(site) >= len(arm) && slices.Equal(site[:len(arm)], arm) {
				// The excluded name must accompany the snippet, not merely be possible.
				skip[i] = true
			}
		}
	}

	for i := range skip {
		skip[i] = skip[i] && !enabled[i]
	}

	return skip
}

// helmBlock is one open Helm control-flow block. guarded reports whether the
// block is nested inside (or is itself) an if whose condition checks the
// ingress-nginx annotations version.
type helmBlock struct {
	kind        string
	guarded     bool
	rebindsDot  bool
	entryLayout snippetYAML
}

type snippetFragment struct {
	file *snippetFile
	span [2]int
}

type snippetFile struct {
	path, source string
	root         []byte // with definitions masked, preserving offsets
	reported     map[int]bool
}

func (r *IngressRule) checkLiteralSnippets(f *snippetFile, text string, base int, ingressKindRe *regexp.Regexp, chartName string, rendered []string) {
	content := []byte(text)
	if !bytes.Contains(content, []byte("-snippet")) || !ingressKindRe.Match(content) {
		return
	}

	spans := splitYAMLDocuments(content)
	docs := r.snippetDocuments(content, spans, ingressKindRe, chartName, rendered)

	var stack []helmBlock

	for i, span := range spans {
		body, offset := text[span[0]:span[1]], base+span[0]
		doc := docs[i]
		scanAt := func(i int) bool { return doc.scan && !activeGuard(stack) && (doc.skip == nil || !doc.skip[i]) }
		layout := snippetYAML{blockIndent: -1}
		last := 0

		actions := helmActionRe.FindAllStringSubmatchIndex(body, -1)
		for j, match := range actions {
			r.checkSnippetText(f, &layout, body[last:match[0]], offset+last, scanAt(j))
			// Even an excluded document can open or close a guard for its sibling.
			updateHelmStack(&stack, body[match[2]:match[3]], &layout)
			last = match[1]
		}

		r.checkSnippetText(f, &layout, body[last:], offset+last, scanAt(len(actions)))
	}
}

// Keep the YAML line layout across non-emitting Helm actions.
type snippetYAML struct {
	line        string
	blockIndent int
}

func (y snippetYAML) inScalar() bool {
	return y.blockIndent >= 0 && indentOf(y.line) > y.blockIndent
}

var snippetScalarIndicatorRe = regexp.MustCompile(`(?:^|[ \t])[|>](?:[1-9][+-]?|[+-][1-9]?)?[ \t]*(?:#.*)?\r?$`)

func snippetBlockHeader(line string) bool {
	if blockScalarHeaderRe.MatchString(line) {
		return true
	}

	if !snippetScalarIndicatorRe.MatchString(line) {
		return false
	}
	// Let YAML handle headers such as quoted keys and explicit indentation.
	var node yaml.Node
	if yaml.Unmarshal([]byte(line), &node) != nil {
		return false
	}

	for len(node.Content) != 0 {
		node = *node.Content[len(node.Content)-1]
	}

	return node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0
}

func (y *snippetYAML) nextLine() {
	if line := strings.TrimSpace(y.line); line != "" && !strings.HasPrefix(line, "#") && !y.inScalar() {
		y.blockIndent = -1
		if snippetBlockHeader(y.line) {
			y.blockIndent = indentOf(y.line)
		}
	}

	y.line = ""
}

func (r *IngressRule) checkSnippetText(f *snippetFile, layout *snippetYAML, text string, offset int, scan bool) {
	for {
		line, rest, more := strings.Cut(text, "\n")

		layout.line += line
		if scan && !layout.inScalar() && !strings.HasPrefix(strings.TrimSpace(layout.line), "#") {
			for _, loc := range snippetAnnotationRe.FindAllStringIndex(line, -1) {
				r.reportSnippet(f, line[loc[0]:loc[1]], offset+loc[0])
			}
		}

		if !more {
			return
		}

		layout.nextLine()

		offset += len(line) + 1
		text = rest
	}
}

func activeGuard(stack []helmBlock) bool {
	if len(stack) == 0 {
		return false
	}

	return stack[len(stack)-1].guarded
}

func updateHelmStack(stack *[]helmBlock, action string, layout *snippetYAML) {
	action = strings.TrimSpace(strings.Trim(action, "-"))
	if action == "" {
		return
	}

	fields := strings.Fields(action)
	if len(fields) == 0 {
		return
	}

	keyword := fields[0]

	switch keyword {
	case "if", "with", "range", "define", "block":
		block := helmBlock{
			kind:       keyword,
			guarded:    activeGuard(*stack) || (keyword == "if" && isAnnotationsVersionGuard(action)),
			rebindsDot: keyword == "with" || keyword == "range" || keyword == "block",
		}
		if layout != nil {
			block.entryLayout = *layout
		}

		*stack = append(*stack, block)
	case "else":
		if len(*stack) == 0 {
			return
		}

		top := &(*stack)[len(*stack)-1]
		top.rebindsDot = len(fields) > 1 && fields[1] == "with"

		// The previous arm's output cannot start a scalar in this arm. A
		// scalar that was already open on entry still applies to both arms.
		if layout != nil {
			*layout = top.entryLayout
		}

		switch top.kind {
		case "range":
			top.kind = "else" // An empty range emits its else body only once.
		case "if":
			// A snippet in the else branch is the common legacy path: render the
			// snippet only when the additional annotations are not available.
			top.guarded = top.guarded || isAnnotationsVersionGuard(action)
		}
	case "end":
		if len(*stack) > 0 {
			*stack = (*stack)[:len(*stack)-1]
		}
	}
}

func isAnnotationsVersionGuard(action string) bool {
	for _, match := range annotationsVersionGuardRe.FindAllStringSubmatch(action, -1) {
		version, err := semver.NewVersion(match[1])
		if err == nil && !version.LessThan(minAnnotationsVersion) {
			return true
		}
	}

	return false
}

func (r *IngressRule) reportSnippet(f *snippetFile, annotation string, offset int) {
	if f.reported[offset] {
		return
	}

	if f.reported == nil {
		f.reported = make(map[int]bool)
	}

	f.reported[offset] = true
	line := strings.Count(f.source[:offset], "\n") + 1

	r.errorList.WithFilePath(f.path).
		WithLineNumber(line).
		WithValue(annotation).
		Errorf("Ingress annotation %q is discouraged to use in DKP modules: snippet annotations may only be "+
			"used to support legacy versions of the ingress-nginx controller or in user namespaces when the "+
			"user explicitly allows them at the controller level. Keep the snippet in a Helm fallback guarded by %q "+
			"(requires lib_helm %s+). Use the version that introduced the replacement annotation (minimum %q). "+
			"See the supported annotations: %s",
			annotation, ingressNginxAnnotationsVersionHelper, ingressNginxAnnotationsVersionLibHelm,
			minIngressNginxAnnotationsVersion, snippetAnnotationsDocsURL)
}

var (
	outputIndentRe         = regexp.MustCompile(`\|\s*n?indent\s+([0-9]+)\s*-?\}\}$`)
	functionOutputIndentRe = regexp.MustCompile(`^\{\{-?\s*n?indent\s+([0-9]+)\s+(?:\([^{}]*\)|[^|{}]+)\s*-?\}\}$`)
	nonOutputActionRe      = regexp.MustCompile(`^\{\{-?\s*(?:(?:if|else|end|range|with|block|define|break|continue)\b|/\*|\$[\w, $]*\s*:?=)`)
	ingressMetadataKeyRe   = regexp.MustCompile(`^(?:metadata|"metadata"|'metadata')[ \t]*:`)
	inlineLabelsRe         = regexp.MustCompile(`(?m)^([ \t]*(?:labels|annotations|"labels"|"annotations"|'labels'|'annotations'):[ \t]+)(\{\{[^{}\r\n]*\|[ \t]*nindent[ \t]+[0-9]+[ \t]*-?\}\}[ \t]*(?:#.*)?\r?)$`)
)

func snippetOutputIndent(action string) string {
	if match := outputIndentRe.FindStringSubmatch(action); match != nil {
		return match[1]
	}

	if match := functionOutputIndentRe.FindStringSubmatch(action); match != nil {
		return match[1]
	}

	return ""
}

// A lone nindent action after labels: or annotations: emits entries on the following lines.
// Mask its token as a YAML tag, not a scalar, so literal children still parse
// at their original positions and the mapping retains evidence of opaque output.
func tagInlineLabelOutput(text string) string {
	return inlineLabelsRe.ReplaceAllString(text, "${1}!${2}")
}

// Read only the top-level metadata mapping. Helm actions are opaque scalars
// inline, or synthetic mapping keys where they could emit fields. Keeping the
// action lets callers interpret a known helper without executing the chart.
// A YAML node (rather than a map) preserves duplicate fields in Helm branches.
type ingressTemplateMetadata struct {
	fields      *yaml.Node
	actions     map[string]string
	rootActions map[string]bool
	prefix      string
}

func readIngressMetadataMappings(doc string, rootActions []bool) ([]ingressTemplateMetadata, bool) {
	m := ingressTemplateMetadata{actions: map[string]string{}, rootActions: map[string]bool{}, prefix: "DMTAction"}
	for strings.Contains(doc, m.prefix) {
		m.prefix += "X"
	}

	masked := helmActionRe.ReplaceAllStringFunc(tagInlineLabelOutput(doc), func(action string) string {
		index := len(m.actions)
		key := m.prefix + strconv.Itoa(index) + "Z"
		m.actions[key] = action

		if index < len(rootActions) && rootActions[index] {
			m.rootActions[key] = true
		}

		return key
	})

	// Keep node positions relative to the masked document, including lines
	// outside metadata and Helm directives between alternative fields.
	lines := strings.Split(masked, "\n")
	inMetadata := false

	for i, line := range lines {
		lines[i] = ""

		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		if action, ok := m.actions[trimmed]; ok {
			if nonOutputActionRe.MatchString(action) {
				continue
			}
			// An action at column zero often emits indented YAML with nindent.
			if indent := snippetOutputIndent(action); indent != "" {
				n, err := strconv.Atoi(indent)
				if err != nil || n > len(doc) {
					return nil, false
				}

				line = strings.Repeat(" ", n) + trimmed
			}

			line += ":"
		}

		if indentOf(line) == 0 {
			inMetadata = ingressMetadataKeyRe.MatchString(line)
		}

		if inMetadata {
			lines[i] = line
		}
	}

	var root yaml.Node
	if err := yaml.Unmarshal([]byte(strings.Join(lines, "\n")), &root); err != nil {
		return nil, false
	}

	if len(root.Content) == 0 {
		return nil, true
	}

	mapping := root.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return nil, false
	}

	var mappings []ingressTemplateMetadata

	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != "metadata" {
			return nil, false
		}

		m.fields = mapping.Content[i+1]
		mappings = append(mappings, m)
	}

	return mappings, true
}
