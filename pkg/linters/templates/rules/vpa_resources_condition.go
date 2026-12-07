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
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	VPAResourcesConditionRuleName = "vpa-resources-condition"
)

var (
	// ifActionRe captures the condition of every if / else if action on a line.
	ifActionRe = regexp.MustCompile(`\{\{-?\s*(?:else\s+)?if\s+([^}]*?)\s*-?\}\}`)

	// resourcesKeyRe matches a YAML key whose value starts on the next line:
	// "resources:" or "- resources:", the capture ending where the key begins.
	resourcesKeyRe = regexp.MustCompile(`^(\s*(?:-\s+)?)resources:\s*(?:#.*)?$`)

	// controlActionRe matches a line opening with an action that emits no text:
	// control flow, a comment or a variable assignment.
	controlActionRe = regexp.MustCompile(`^\{\{-?\s*(?:(?:if|else|end|with|range|define|block)\b|/\*|\$)`)

	defineRe = regexp.MustCompile(`^\{\{-?\s*define\b`)
)

type VPAResourcesConditionRule struct {
	pkg.RuleMeta
	pkg.PathRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewVPAResourcesConditionRule(excludeFileRules []pkg.StringRuleExclude,
	excludeDirectoryRules []pkg.DirectoryRuleExclude,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *VPAResourcesConditionRule {
	return &VPAResourcesConditionRule{
		RuleMeta: pkg.RuleMeta{
			Name: VPAResourcesConditionRuleName,
		},
		PathRule: pkg.PathRule{
			ExcludeStringRules:    excludeFileRules,
			ExcludeDirectoryRules: excludeDirectoryRules,
		},
		module:    m,
		errorList: errorList.WithRule(VPAResourcesConditionRuleName),
	}
}

var _ pkg.Rule = (*VPAResourcesConditionRule)(nil)

// Check scans the raw template sources: after rendering the condition is gone and
// a container without requests looks the same as one that never had them.
func (r *VPAResourcesConditionRule) Check(_ context.Context) {
	m := r.module

	templatesPath := filepath.Join(m.GetPath(), "templates")
	if _, err := os.Stat(templatesPath); os.IsNotExist(err) {
		return
	}

	files := fsutils.GetFiles(templatesPath, true, fsutils.FilterFileByExtensions(".yaml", ".yml", ".tpl"))

	for _, filePath := range files {
		relPath := fsutils.Rel(m.GetPath(), filePath)

		if !r.Enabled(relPath) {
			continue
		}

		content, err := os.ReadFile(filePath)
		if err != nil {
			r.errorList.WithFilePath(relPath).Errorf("Failed to read file: %v", err)
			continue
		}

		lines := strings.Split(string(content), "\n")
		for _, n := range vpaConditionsInResources(lines) {
			r.errorList.WithFilePath(relPath).
				WithLineNumber(n).
				WithValue(strings.TrimSpace(lines[n-1])).
				Errorf("Container resources must not depend on VPA: render requests and limits unconditionally. " +
					"VPA overrides them through its admission webhook anyway, while without them " +
					"the pod starts as BestEffort until VPA has a recommendation")
		}
	}
}

// isVPACondition reports whether the condition of an if action checks VPA.
// cond is the text between "if" and "}}", e.g.
// `not (.Values.global.enabledModules | has "vertical-pod-autoscaler")`.
func isVPACondition(cond string) bool {
	// "vertical-pod-autoscaler" also covers the -crd spelling. A bare variable such
	// as $vpaEnabled is not matched: its meaning depends on the template.
	return strings.Contains(cond, "vertical-pod-autoscaler") || strings.Contains(cond, "autoscaling.k8s.io")
}

func hasVPACondition(line string) bool {
	for _, m := range ifActionRe.FindAllStringSubmatch(line, -1) {
		if isVPACondition(m[1]) {
			return true
		}
	}

	return false
}

// vpaConditionsInResources returns the 1-based numbers of the lines that hold a
// VPA condition inside a container resources: block.
//
// The block is tracked by YAML indentation only: lines holding nothing but
// template actions are skipped, since their indentation says nothing about where
// their output lands ({{- if }} at column 0 inside requests: is the common case).
// A condition on a line of its own belongs where its output lands: the next YAML
// line or indented action emitting text, such as {{- include ... }}. Control
// actions and actions at column 0 in between are passed over. So "{{- if <vpa> }}"
// right before the "---" of a VPA object, or an include at the container's column,
// is not in the block. A resources: whose first child is a list item is an RBAC
// rule's resource list, not container resources, and is dropped. A define ends
// the block: what follows belongs to another helper.
func vpaConditionsInResources(lines []string) []int {
	var found, pending, openers []int // openers: standalone conditions waiting for where their output lands

	block := -1 // column of the open resources: key, -1 when none
	childSeen := false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		templateOnly := strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}")
		indent := len(line) - len(strings.TrimLeft(line, " "))

		if templateOnly && defineRe.MatchString(trimmed) {
			found, pending, openers, block = append(found, pending...), nil, nil, -1
			continue
		}

		if len(openers) > 0 && (!templateOnly || (indent > 0 && !controlActionRe.MatchString(trimmed))) {
			if indent > block {
				pending = append(pending, openers...)
			}

			openers = nil
		}

		if block >= 0 && !templateOnly {
			switch {
			case !childSeen && strings.HasPrefix(trimmed, "-") && indent >= block:
				block, pending = -1, nil
			case indent > block:
				childSeen = true
			default:
				found, block, pending = append(found, pending...), -1, nil
			}
		}

		if block >= 0 && hasVPACondition(line) {
			if templateOnly {
				openers = append(openers, i+1)
			} else {
				pending = append(pending, i+1)
			}
		}

		if m := resourcesKeyRe.FindStringSubmatch(line); m != nil {
			found, pending = append(found, pending...), nil
			block, childSeen = len(m[1]), false
		}
	}

	return append(found, pending...)
}
