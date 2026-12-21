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
	stderrors "errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
	"github.com/deckhouse/dmt/pkg/linters/rbac/rules/rbacyaml"
)

const (
	CoverageRuleName = "coverage"

	// FixCommand is what closes a coverage or sync finding that carries an autofix.
	FixCommand = "dmt lint --linter rbac --fix"
)

// CoverageRule requires a decision on the user access to every CRD the module ships: an entry
// in rbac.yaml that grants levels or denies access with a reason. It runs only when the module
// has an rbac.yaml (spec 005 R22); without one, sync reports the file missing and writes it.
//
// Its autofix appends an undecided stub (noAccess: "TODO") for each CRD without an entry and
// succeeds; the stub is not a decision, and the lint that follows --fix reports it (R33): the tool
// never takes the decision for the author (R10).
type CoverageRule struct {
	pkg.RuleMeta
	pkg.StringRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

var _ pkg.Rule = (*CoverageRule)(nil)

// NewCoverageRule builds the rule. excludeRules lists "group/resource" keys of CRDs the module
// deliberately keeps out of the declaration.
func NewCoverageRule(excludeRules []pkg.StringRuleExclude, m pkg.Module, errorList *errors.LintRuleErrorsList) *CoverageRule {
	return &CoverageRule{
		RuleMeta:   pkg.RuleMeta{Name: CoverageRuleName},
		StringRule: pkg.StringRule{ExcludeRules: excludeRules},
		module:     m,
		errorList:  errorList.WithRule(CoverageRuleName),
	}
}

func (r *CoverageRule) Check(ctx context.Context) {
	modulePath := r.module.GetPath()
	errorList := r.errorList.WithFilePath(rbacyaml.Filename)

	decl, err := rbacyaml.Load(modulePath)
	if err != nil || decl.APIVersion != rbacyaml.APIVersionV1Alpha1 || editionOverlay(modulePath) != "" {
		// No declaration: nothing to cover (R22). A declaration that does not parse, of another
		// version or none (an empty document, a file of the earlier shape), or one that lies in an
		// edition overlay (D7), is the sync rule's finding; reporting it twice would only double the
		// noise, and the stub fix has no declaration to add to.
		return
	}

	// A CRD document that does not parse is the openapi linter's finding; its resource is judged as
	// external until it parses.
	crds := sourceCRDs(ctx, modulePath)

	// The stub is written into the file; a symbolic link would be replaced by a file of its own.
	info, err := os.Lstat(rbacyaml.Path(modulePath))
	linked := err == nil && info.Mode()&os.ModeSymlink != 0

	entries := make(map[string]rbacyaml.Resource, len(decl.Resources))
	for _, res := range decl.Resources {
		entries[res.Key()] = res
	}

	groups := make(map[string]struct{}, len(crds))
	known := make(map[string]struct{}, len(crds))

	for _, crd := range crds {
		groups[crd.Group] = struct{}{}
		known[crd.Key()] = struct{}{}

		if !r.Enabled(crd.Key()) {
			continue
		}

		if _, ok := entries[crd.Key()]; !ok {
			missing := errorList.WithObjectID("CustomResourceDefinition/" + crd.Key())
			if linked {
				missing.Errorf("CRD %s (%s) has no entry in %s: decide the user access to it -- namespace, system or legacy levels, or noAccess with the reason; %s is a symbolic link, so the autofix adds no stub",
					crd.Key(), crd.File, rbacyaml.Filename, rbacyaml.Filename)

				continue
			}

			missing.WithFix(appendStubFix(modulePath, crd)).
				Errorf("CRD %s (%s) has no entry in %s: decide the user access to it -- namespace, system or legacy levels, or noAccess with the reason; `%s` adds an undecided stub",
					crd.Key(), crd.File, rbacyaml.Filename, FixCommand)
		}
	}

	// Any value that starts with TODO is a decision nobody has made yet: the stub the coverage
	// autofix writes, and the scope, reason and noAccess values bootstrap leaves. Each is a lint
	// finding with nothing to fix.
	for _, res := range decl.Resources {
		if !r.Enabled(res.Key()) {
			continue
		}

		var open []string

		// An undecided scope is reported by the validation of sync, which stops on it.
		for _, field := range []struct{ key, value string }{{"noAccess", res.NoAccess}, {"reason", res.Reason}} {
			if strings.HasPrefix(field.value, rbacyaml.NoAccessTODO) {
				open = append(open, fmt.Sprintf("%s: %q", field.key, field.value))
			}
		}

		if len(open) == 0 {
			continue
		}

		id := "rbac.yaml/" + res.Key()
		if _, isCRD := known[res.Key()]; isCRD {
			id = "CustomResourceDefinition/" + res.Key()
		}

		errorList.WithObjectID(id).
			Errorf("%s is still undecided in %s (%s): a decision is needed", res.Key(), rbacyaml.Filename, strings.Join(open, ", "))
	}

	// A resource of a group the module ships CRDs for, but not one of them, is most likely a
	// misspelling (R11). Whole-group and subresource entries are exempt: CRDs describe neither.
	for _, res := range decl.Resources {
		if res.IsWildcard() || res.IsSubresource() || !r.Enabled(res.Key()) {
			continue
		}

		if _, groupKnown := groups[res.Group]; !groupKnown {
			// A denied resource of a group the module ships no CRD for: either an external resource
			// nobody grants, or a CRD that was removed while its entry stayed. Only a scope tells
			// the two apart (an external resource is declared with one), so ask for it.
			if res.NoAccess != "" && res.Scope == "" {
				errorList.
					WithObjectID("rbac.yaml/"+res.Key()).
					Warnf("%s is denied access but the module ships no CRD for it and the entry names no scope; if the resource is external, add scope: Namespaced|Cluster to say so, if its CRD was removed, drop the entry",
						res.Key())
			}

			continue
		}

		if _, resourceKnown := known[res.Key()]; resourceKnown {
			continue
		}

		// Several modules share a group (deckhouse.io): a resource of another module's CRD is
		// external, not a misspelling. Only a name close to one of this module's is flagged.
		if near := nearestResource(res, known); near != "" {
			errorList.
				WithObjectID("rbac.yaml/"+res.Key()).
				Warnf("%s names a resource the module's CRDs of group %s do not have, and %s is one letter or two away; check the spelling, or drop the entry if the resource is gone",
					res.Key(), res.Group, near)
		}
	}
}

// appendStubFix returns the autofix for a CRD without an entry: append an undecided stub to
// rbac.yaml. The closure reads the file when it runs, so several stubs written in one run land
// in the same file; it leaves an already present entry alone, so the fix is idempotent. The stub
// is not a decision: the lint after --fix reports its TODO.
func appendStubFix(modulePath string, crd crdInfo) errors.AutofixFunc {
	path := rbacyaml.Path(modulePath)

	return func() error {
		// One stub per CRD per run, however many render variants reported it (R36).
		return fixOnce(path+"#"+crd.Key(), func() error {
			if err := appendStub(path, crd.Group, crd.Plural); err != nil {
				return fmt.Errorf("add a stub for %s to %s: %w", crd.Key(), rbacyaml.Filename, err)
			}

			return nil
		})
	}
}

// appendStub adds `- group: <group>\n  resource: <resource>\n  noAccess: "TODO"` to the
// resources of the declaration. The file is written back through yaml.v3: its content and comments
// stay, its layout -- blank lines, indentation, quoting, a leading ---, CRLF -- is the encoder's. An
// entry already present is left alone.
func appendStub(path, group, resource string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read RBAC declaration: %w", err)
	}

	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}

	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return stderrors.New("the file is not a YAML mapping")
	}

	doc := root.Content[0]
	resources := mappingValue(doc, "resources")

	if resources == nil {
		doc.Content = append(doc.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "resources"},
			&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"})
		resources = doc.Content[len(doc.Content)-1]
	}

	if resources.Kind != yaml.SequenceNode {
		// `resources: null` or a scalar: replace with a sequence so the stub has somewhere to go.
		*resources = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	}

	for _, item := range resources.Content {
		if scalarValue(mappingValue(item, "group")) == group && scalarValue(mappingValue(item, "resource")) == resource {
			return nil
		}
	}

	resources.Content = append(resources.Content, &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "group"}, {Kind: yaml.ScalarNode, Value: group},
			{Kind: yaml.ScalarNode, Value: "resource"}, {Kind: yaml.ScalarNode, Value: resource},
			{Kind: yaml.ScalarNode, Value: "noAccess"}, {Kind: yaml.ScalarNode, Value: rbacyaml.NoAccessTODO, Style: yaml.DoubleQuotedStyle},
		},
	})

	var buf bytes.Buffer

	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)

	if err := encoder.Encode(&root); err != nil {
		return fmt.Errorf("encode RBAC declaration: %w", err)
	}

	if err := encoder.Close(); err != nil {
		return fmt.Errorf("finish RBAC declaration: %w", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("inspect RBAC declaration: %w", err)
	}

	return writeFileAtomic(path, buf.Bytes(), info.Mode().Perm())
}

// mappingValue returns the value node of key in a mapping node, or nil.
func mappingValue(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}

	return nil
}

func scalarValue(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}

	return node.Value
}

// nearestResource returns the module CRD of the entry's group whose plural is at most two edits
// away from the entry's resource, or "" when none is.
func nearestResource(res rbacyaml.Resource, known map[string]struct{}) string {
	best, bestDistance := "", 3

	for _, key := range slices.Sorted(maps.Keys(known)) {
		group, plural, _ := strings.Cut(key, "/")
		if group != res.Group {
			continue
		}

		if d := editDistance(res.Resource, plural); d < bestDistance {
			best, bestDistance = key, d
		}
	}

	return best
}

// editDistance is the Levenshtein distance of two ASCII names.
func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}

	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i

		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}

			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}

		prev = cur
	}

	return prev[len(b)]
}
