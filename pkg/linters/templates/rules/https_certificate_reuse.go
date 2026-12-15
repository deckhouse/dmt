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
	"context"
	"path"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	HTTPSCertificateReuseRuleName = "https-certificate-reuse"
	certificateCopyHelper         = "helm_lib_module_https_copy_custom_certificate"
	certificateNameHelper         = "helm_lib_module_https_secret_name"
	certificateString             = `"(?:[^"\\]|\\.)+"`
)

var (
	yamlDocumentSeparatorRe   = regexp.MustCompile(`(?m)^---(?:[ \t]+#[^\r\n]*|[ \t]*)\r?$`)
	certificateKindKeyRe      = regexp.MustCompile(`(?m)^(?:kind|"kind"|'kind')[ \t]*:`)
	certificateConsumerKindRe = kindLineRe(IngressKind, HTTPRouteKind, ListenerSetKind)
	certificateNameFieldRe    = regexp.MustCompile(`^[ \t]*(?:-[ \t]+)?(?:name|secretName|"name"|"secretName"|'name'|'secretName')[ \t]*:[ \t]*["']?$`)

	// Match only direct output, not assignments, conditions, or checksum inputs.
	certificateCopyCallRe = regexp.MustCompile(`^include\s+"` + certificateCopyHelper +
		`"\s*\(\s*list\s+\S+\s+(` + certificateString + `)\s+(` + certificateString + `)\s*\)(?:\s*\|\s*(?:trim|n?indent\s+0))*$`)
	certificateRootIndentRe = regexp.MustCompile(`\|\s*nindent\s+0$`)
	certificateNameCallRe   = regexp.MustCompile(`^include\s+"` + certificateNameHelper +
		`"\s*\(\s*list\s+\S+\s+(` + certificateString + `)(?:\s+(` + certificateString + `))?\s*\)(?:\s*\|\s*(?:quote|squote|trim))*$`)
)

// certFlowStem detects the conventional pair of TLS secret prefixes for a service.
func certFlowStem(prefix string) (string, string, bool) {
	for _, flow := range []string{"ingress", "httproute"} {
		suffix := flow + "-tls"
		if prefix == suffix {
			return "", flow, true
		}

		if stem, found := strings.CutSuffix(prefix, "-"+suffix); found {
			return stem, flow, true
		}
	}

	return "", "", false
}

// splitYAMLDocuments returns the [start, end) byte ranges of each YAML
// document in content, split on "---" document separators.
func splitYAMLDocuments(content []byte) [][2]int {
	seps := yamlDocumentSeparatorRe.FindAllIndex(content, -1)
	docs := make([][2]int, 0, len(seps)+1)
	start := 0

	for _, sep := range seps {
		docs = append(docs, [2]int{start, sep[0]})
		start = sep[1]
	}

	return append(docs, [2]int{start, len(content)})
}

type certificateSite struct {
	file   string
	line   int
	blocks []branchFrame
}

type httpsCertCopy struct {
	site      certificateSite
	namespace string
	prefix    string
}

type httpsSecretRef struct {
	site     certificateSite
	base     string
	override string
}

type certificateEvidence struct {
	copies      []httpsCertCopy
	ingressRefs []httpsSecretRef
	gatewayRefs []httpsSecretRef
}

// Alternative Helm arms can each declare the same kind. Keep those, but
// skip mixed or unknown kinds without guessing which fields belong together.
func certificateConsumerKind(doc []byte) string {
	matches := certificateConsumerKindRe.FindAllSubmatch(doc, -1)
	if len(matches) == 0 || len(certificateKindKeyRe.FindAllIndex(doc, len(matches)+1)) != len(matches) {
		return ""
	}

	kind := strings.Trim(string(matches[0][1]), `"'`)
	for _, match := range matches[1:] {
		if strings.Trim(string(match[1]), `"'`) != kind {
			return ""
		}
	}

	return kind
}

// A block nested inside the body of a range can take different arms on
// different iterations. The range's own else arm is still exclusive.
func certificateBranchScope(blocks []branchFrame) []branchFrame {
	for i, frame := range blocks {
		if frame.kind == "range" && frame.branch == 0 {
			return blocks[:i+1]
		}
	}

	return blocks
}

func (e *certificateEvidence) scan(file string, content []byte) {
	if !bytes.Contains(content, []byte(certificateCopyHelper)) && !bytes.Contains(content, []byte(certificateNameHelper)) {
		return
	}

	content = withoutHelmComments(content)
	content = maskTemplateDefinitions(content, func(string, [2]int, int) bool { return true })
	blocks := templateFileBlocks(file, string(content))

	for _, span := range splitYAMLDocuments(content) {
		doc := content[span[0]:span[1]]
		kind := certificateConsumerKind(doc)
		actions := helmActionRe.FindAllSubmatchIndex(doc, -1)

		var refActions []bool
		if kind != "" && bytes.Contains(doc, []byte(certificateNameHelper)) {
			refActions = certificateReferenceActions(doc, kind, actions)
		}

		for i, loc := range actions {
			start := span[0] + loc[0]
			line := bytes.Count(content[:start], []byte("\n"))
			lineStart := bytes.LastIndexByte(content[:start], '\n') + 1
			prefix := content[lineStart:start]
			suffix, _, _ := bytes.Cut(doc[loc[1]:], []byte("\n"))
			suffix = bytes.TrimSpace(suffix)
			action := strings.TrimSpace(string(doc[loc[2]:loc[3]]))
			site := certificateSite{file, line + 1, certificateBranchScope(blocks[line])}
			atRoot := len(prefix) == 0 || len(bytes.TrimSpace(prefix)) == 0 &&
				(bytes.HasPrefix(doc[loc[0]:], []byte("{{-")) || certificateRootIndentRe.MatchString(action))

			if atRoot && (len(suffix) == 0 || suffix[0] == '#') {
				if call := certificateCopyCallRe.FindStringSubmatch(action); call != nil {
					namespace, nsErr := strconv.Unquote(call[1])

					secretPrefix, prefixErr := strconv.Unquote(call[2])
					if nsErr == nil && prefixErr == nil {
						e.copies = append(e.copies, httpsCertCopy{site, namespace, secretPrefix})
					}
				}
			}

			// On opaque templates preserve the existing inline check without
			// guessing at the field paths of additional calls.
			if kind != "" && (refActions != nil && refActions[i] || refActions == nil && certificateNameFieldRe.Match(prefix)) {
				e.scanReference(kind, action, site)
			}
		}
	}
}

// Mask each output action with a unique scalar, then check only actions that
// are complete values at TLS reference paths. Nil means the template's YAML
// structure could not be read without evaluating its output.
func certificateReferenceActions(doc []byte, kind string, actions [][]int) []bool {
	marker := "DMTCertificateAction"
	for bytes.Contains(doc, []byte(marker)) {
		marker += "X"
	}

	var masked strings.Builder

	indexes := make(map[string][]int, len(actions))
	last := 0

	for i := 0; i < len(actions); i++ {
		loc := actions[i]
		masked.Write(doc[last:loc[0]])

		token := marker + strconv.Itoa(i)

		switch {
		case !nonOutputActionRe.Match(doc[loc[0]:loc[1]]):
			masked.WriteString(token)
			indexes[token] = []int{i}
		case certificateReferenceChoice(doc, actions[i:]):
			masked.WriteString(token)
			indexes[token] = []int{i + 1, i + 3}
			i += 4
		}

		last = actions[i][1]
	}

	masked.Write(doc[last:])

	var yamlDoc yaml.Node
	if err := yaml.Unmarshal([]byte(masked.String()), &yamlDoc); err != nil || len(yamlDoc.Content) != 1 || yamlDoc.Content[0].Kind != yaml.MappingNode {
		return nil
	}

	refs := make([]bool, len(actions))
	mark := func(value string) {
		for _, i := range indexes[value] {
			refs[i] = true
		}
	}

	root := yamlDoc.Content[0]

	switch kind {
	case IngressKind:
		visitCertificateFields(root, mark, "spec", "tls", "", "secretName")
	case HTTPRouteKind:
		visitCertificateFields(root, mark, "spec", "tls", "secretRef", "name")
	case ListenerSetKind:
		visitCertificateFields(root, mark, "spec", "listeners", "", "tls", "certificateRefs", "", "name")
	}

	return refs
}

// An inline if/else whose arms are direct calls is one YAML scalar, not two
// concatenated values. Only fold the simple shape with no literal text.
func certificateReferenceChoice(doc []byte, actions [][]int) bool {
	if len(actions) < 5 {
		return false
	}

	first := actions[0]

	branch := templateBranchRe.FindSubmatch(doc[first[0]:first[1]])
	if branch == nil || string(branch[1]) != "if" {
		return false
	}

	for i, loc := range actions[1:5] {
		if len(bytes.Trim(doc[actions[i][1]:loc[0]], " \t")) != 0 {
			return false
		}
	}

	text := func(i int) []byte { return bytes.TrimSpace(doc[actions[i][2]:actions[i][3]]) }

	return bytes.Equal(text(2), []byte("else")) && bytes.Equal(text(4), []byte("end")) &&
		certificateNameCallRe.Match(text(1)) && certificateNameCallRe.Match(text(3))
}

// An empty path segment is a sequence. Visit every matching key because
// alternative Helm arms can each supply the same literal YAML field.
func visitCertificateFields(node *yaml.Node, visit func(string), keys ...string) {
	switch {
	case len(keys) == 0:
		if node.Kind == yaml.ScalarNode {
			visit(node.Value)
		}
	case keys[0] == "":
		for _, item := range sequenceItems(node) {
			visitCertificateFields(item, visit, keys[1:]...)
		}
	case node.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == keys[0] {
				visitCertificateFields(node.Content[i+1], visit, keys[1:]...)
			}
		}
	}
}

func (e *certificateEvidence) scanReference(kind, action string, site certificateSite) {
	call := certificateNameCallRe.FindStringSubmatch(action)
	if call == nil {
		return
	}

	base, err := strconv.Unquote(call[1])
	if err != nil {
		return
	}

	ref := httpsSecretRef{site: site, base: base}
	if call[2] != "" {
		ref.override, err = strconv.Unquote(call[2])
		if err != nil {
			return
		}
	}

	if kind == IngressKind {
		e.ingressRefs = append(e.ingressRefs, ref)
	} else {
		e.gatewayRefs = append(e.gatewayRefs, ref)
	}
}

type HTTPSCertificateReuseRule struct {
	pkg.RuleMeta
	pkg.PathRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewHTTPSCertificateReuseRule(excludeFileRules []pkg.StringRuleExclude,
	excludeDirectoryRules []pkg.DirectoryRuleExclude,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *HTTPSCertificateReuseRule {
	return &HTTPSCertificateReuseRule{
		RuleMeta: pkg.RuleMeta{
			Name: HTTPSCertificateReuseRuleName,
		},
		PathRule: pkg.PathRule{
			ExcludeStringRules:    excludeFileRules,
			ExcludeDirectoryRules: excludeDirectoryRules,
		},
		module:    m,
		errorList: errorList.WithRule(HTTPSCertificateReuseRuleName),
	}
}

var _ pkg.Rule = (*HTTPSCertificateReuseRule)(nil)

// Check looks for the literal helper-call conventions only when both flows
// render. It does not evaluate helpers or prove that a Secret is available.
func (r *HTTPSCertificateReuseRule) Check(_ context.Context) {
	m := r.module
	if !storageHasKind(m, IngressKind) || !storageHasKind(m, HTTPRouteKind, ListenerSetKind) {
		return
	}

	var evidence certificateEvidence

	for file, content := range rootManifestTemplatesInHelmOrder(m) {
		if r.Enabled(file) && !strings.HasPrefix(path.Base(file), "_") {
			evidence.scan(file, content)
		}
	}

	type location struct {
		file string
		line int
	}

	reported := make(map[location]bool)
	report := func(site certificateSite, value, format string, args ...any) {
		key := location{site.file, site.line}
		if reported[key] {
			return
		}

		reported[key] = true

		r.errorList.WithFilePath(site.file).WithLineNumber(site.line).WithValue(value).Errorf(format, args...)
	}

	evidence.check(report)
}

func (e certificateEvidence) check(report func(certificateSite, string, string, ...any)) {
	byPrefix := make(map[string][]httpsCertCopy)

	// 1. Two copies of the same prefix in the same literal namespace.
	for _, copy := range e.copies {
		for _, prior := range byPrefix[copy.prefix] {
			if copy.namespace == prior.namespace && !exclusiveBranches(copy.site.blocks, prior.site.blocks) {
				report(copy.site, copy.prefix,
					"Secret prefix %q is copied by more than one helm_lib_module_https_copy_custom_certificate "+
						"call (also at %s:%d). When these calls render together, only one copy is needed.",
					copy.prefix, prior.site.file, prior.site.line)

				break
			}
		}

		byPrefix[copy.prefix] = append(byPrefix[copy.prefix], copy)
	}

	// 2. Ingress must use the single-prefix form.
	for _, ref := range e.ingressRefs {
		if ref.override != "" {
			report(ref.site, ref.base,
				"Ingress references its TLS secret with the two-prefix form of helm_lib_module_https_secret_name "+
					"(list . %q %q), but Ingress has no Gateway-API-specific override to apply — use the plain "+
					"form (list . %q) instead.",
				ref.base, ref.override, ref.base)
		}
	}

	for _, ref := range e.gatewayRefs {
		// 3. Gateway API must use the two-prefix form.
		if ref.override == "" {
			report(ref.site, ref.base,
				"HTTPRoute/ListenerSet references its TLS secret with the plain form of "+
					"helm_lib_module_https_secret_name (list . %[1]q). It is recommended to use the extended form "+
					"instead (list . \"<ingress-secret-prefix>\" %[1]q), which allows reusing the custom certificate "+
					"secret in case CustomCertificate mode is enabled.",
				ref.base)

			continue
		}

		// 4. A Gateway-specific override is also copied independently.
		if ref.base != ref.override {
			for _, copy := range byPrefix[ref.override] {
				if !exclusiveBranches(ref.site.blocks, copy.site.blocks) {
					report(copy.site, copy.prefix,
						"Secret prefix %q is also the Gateway-API-specific override in helm_lib_module_https_secret_name "+
							"at %s:%d. That reference uses %q in CustomCertificate mode; check whether the override copy "+
							"is needed by another consumer before removing a duplicate.",
						copy.prefix, ref.site.file, ref.site.line, ref.base)
				}
			}
		}
	}

	// 5. The naming convention suggests both copies are for one service.
	for _, copy := range e.copies {
		stem, flow, ok := certFlowStem(copy.prefix)
		if !ok || flow != "httproute" {
			continue
		}

		base := "ingress-tls"
		if stem != "" {
			base = stem + "-" + base
		}

		for _, prior := range byPrefix[base] {
			if copy.namespace == prior.namespace && !exclusiveBranches(copy.site.blocks, prior.site.blocks) {
				report(copy.site, copy.prefix,
					"Secret prefix %q is the Gateway API variant of %q by naming convention; both are copied "+
						"(Ingress copy at %s:%d). If they serve the same certificate, share %q using the two-prefix form "+
						"of helm_lib_module_https_secret_name.",
					copy.prefix, base, prior.site.file, prior.site.line, base)

				break
			}
		}
	}
}
