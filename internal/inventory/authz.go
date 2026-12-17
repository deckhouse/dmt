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

package inventory

import (
	"encoding/json"
	"slices"
	"strings"

	rbac "k8s.io/api/rbac/v1"
)

// UserAuthz groups each module's additional permissions by access level.
// Inheritance only applies within the same variant. Variants from different
// modules have independent axes and cannot be joined by their IDs.
type UserAuthz map[string][]map[string]any

// Same hierarchy as Deckhouse tools/helm_generate/runners/authz_generate_rules_for_roles.
var levels = []string{"User", "PrivilegedUser", "Editor", "Admin", "ClusterEditor", "ClusterAdmin"}

func inherited(level string) []string {
	if level == "ClusterEditor" {
		return levels[:3]
	}

	return levels[:slices.Index(levels, level)]
}

type permission struct {
	Group, Resource, Names, URL string
}

type grants map[permission]map[string]bool

func (g grants) add(target permission, verbs []string) {
	if g[target] == nil {
		g[target] = map[string]bool{}
	}

	for _, v := range verbs {
		g[target][v] = true
	}
}

func permissions(raw any) grants {
	out := grants{}
	// The input is the JSON representation of a Kubernetes PolicyRule list.
	data, _ := json.Marshal(raw)

	var rules []rbac.PolicyRule
	if json.Unmarshal(data, &rules) != nil {
		return out
	}

	for _, rule := range rules {
		for _, url := range rule.NonResourceURLs {
			out.add(permission{URL: url}, rule.Verbs)
		}

		if len(rule.APIGroups) == 0 {
			rule.APIGroups = []string{""}
		}

		slices.Sort(rule.ResourceNames)

		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				out.add(permission{Group: group, Resource: resource, Names: strings.Join(rule.ResourceNames, "\x00")}, rule.Verbs)
			}
		}
	}

	return out
}

func (g grants) additional(excluded []grants) []rbac.PolicyRule {
	rules := []rbac.PolicyRule{}

	for target, verbs := range g {
		var extra []string

		for verb := range verbs {
			if !slices.ContainsFunc(excluded, func(e grants) bool { return e[target]["*"] || e[target][verb] }) {
				extra = append(extra, verb)
			}
		}

		if len(extra) == 0 {
			continue
		}

		slices.Sort(extra)

		rule := rbac.PolicyRule{Verbs: extra}
		if target.URL != "" {
			rule.NonResourceURLs = []string{target.URL}
		} else {
			rule.APIGroups = []string{target.Group}

			rule.Resources = []string{target.Resource}
			if target.Names != "" {
				rule.ResourceNames = strings.Split(target.Names, "\x00")
			}
		}

		rules = append(rules, rule)
	}

	slices.SortFunc(rules, func(a, b rbac.PolicyRule) int { return strings.Compare(a.String(), b.String()) })

	return rules
}

func (u UserAuthz) Add(c *Collector) {
	c.rbacRoles.resolveInto(u)
}
