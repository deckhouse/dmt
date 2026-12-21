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
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/deckhouse/dmt/internal/modules/render"
)

// Only named profiles and the default are shared between modules. An
// automatically generated variant number is local to the module and edition.
type scenarioKey struct{ edition, variant, module string }
type roleIndex map[scenarioKey][]*clusterRole

// A role is immutable after parsing. Intern the whole resource, including
// selector labels that are not exposed in the public RBAC rows. Keep the
// source file in the key because it participates in aggregate provenance.
type roleFingerprint struct {
	file   string
	digest [sha256.Size]byte
}

type clusterRole struct {
	name, module, file, level string
	labels                    labels.Set
	aggregate, annotated      bool
	selectors                 []labels.Selector
	rules                     any
}

func (c *Collector) resolveRBAC(variant string, objects []render.Object) error {
	if c.entries["rbac"] == nil {
		return nil
	}

	if c.rbacRoles == nil {
		c.rbacRoles = make(roleIndex)
		c.roleCache = make(map[roleFingerprint]*clusterRole)
	}

	key := scenarioKey{edition: c.edition, variant: variant}
	if strings.HasPrefix(variant, "matrix-") || strings.HasPrefix(variant, "target-") || strings.HasPrefix(variant, "projected-") {
		key.module = c.module
	}

	var roles []*clusterRole

	for _, o := range objects {
		if o.GetKind() != "ClusterRole" || o.GroupVersionKind().Group != "rbac.authorization.k8s.io" || o.GetName() == "" {
			continue
		}

		data, marshalErr := json.Marshal(o.Object)

		fingerprint := roleFingerprint{o.FilePath, sha256.Sum256(data)}
		if prior := c.roleCache[fingerprint]; marshalErr == nil && prior != nil {
			roles = append(roles, prior)
			continue
		}

		row := role(o, nil, nil)
		level, _ := row["accessLevel"].(string)

		r := &clusterRole{name: o.GetName(), module: c.module, file: o.FilePath, level: level, labels: o.GetLabels(), rules: row["rules"]}
		r.annotated = o.GetAnnotations()["user-authz.deckhouse.io/access-level"] != ""

		if agg := row["aggregationRule"]; agg != nil {
			r.aggregate = true
			// An aggregation controller replaces any pre-existing rules.
			r.rules = nil

			raw := list(object(agg)["clusterRoleSelectors"])
			if len(raw) == 0 {
				return fmt.Errorf("missing clusterRoleSelectors for %s", r.name)
			}

			for _, item := range raw {
				data, _ := json.Marshal(item)

				var spec metav1.LabelSelector

				decoder := json.NewDecoder(bytes.NewReader(data))
				decoder.DisallowUnknownFields()

				if item == nil || decoder.Decode(&spec) != nil {
					return fmt.Errorf("invalid selector for %s", r.name)
				}

				sel, err := metav1.LabelSelectorAsSelector(&spec)
				if err != nil {
					return fmt.Errorf("invalid selector for %s", r.name)
				}

				r.selectors = append(r.selectors, sel)
			}
		}

		if marshalErr == nil && len(c.roleCache) < 256 {
			c.roleCache[fingerprint] = r
		}

		roles = append(roles, r)
	}

	if len(roles) > 0 {
		c.rbacRoles[key] = roles
	}

	return nil
}

// Summary resolves the shared access levels. Resolution must happen after
// discovery is complete because selectors may match roles from later modules.
type Summary struct{ index roleIndex }

func NewSummary() *Summary { return &Summary{index: make(roleIndex)} }

func (s *Summary) Add(c *Collector) {
	for key, roles := range c.rbacRoles {
		s.index[key] = append(s.index[key], roles...)
	}
}

type ModuleEdition struct {
	Module  string
	Edition string
}

func (s *Summary) Resolve() map[ModuleEdition]UserAuthz {
	u := make(UserAuthz)
	if roles := s.index.resolveInto(u); len(roles) > 0 {
		u["aggregatedRoles"] = roles
	}

	result := make(map[ModuleEdition]UserAuthz)

	for level, rows := range u {
		for _, row := range rows {
			key := ModuleEdition{Module: row["module"].(string), Edition: row["edition"].(string)}
			if result[key] == nil {
				result[key] = make(UserAuthz)
			}

			if level != "aggregatedRoles" {
				delete(row, "variants")
			}

			result[key][level] = append(result[key][level], row)
		}
	}

	return result
}

// Apply keeps aggregate roles alongside the raw RBAC section and groups
// only access-level contributions under userAuthz.
func (u UserAuthz) Apply(doc fields) {
	if roles := u["aggregatedRoles"]; len(roles) > 0 {
		doc["aggregatedRoles"] = roles
	}

	levels := maps.Clone(u)
	delete(levels, "aggregatedRoles")

	if len(levels) > 0 {
		doc["userAuthz"] = levels
	}
}

func (index roleIndex) resolveInto(u UserAuthz) []fields {
	aggregated := []fields{}
	seen := map[string]fields{}

	keys := slices.SortedFunc(maps.Keys(index), func(a, b scenarioKey) int {
		if a.edition != b.edition {
			return strings.Compare(a.edition, b.edition)
		}

		if a.variant != b.variant {
			return strings.Compare(a.variant, b.variant)
		}

		return strings.Compare(a.module, b.module)
	})
	for _, key := range keys {
		roles := index[key]
		// Duplicate names across modules make a cluster state ambiguous. Never
		// grant either role's rules through an aggregate in this case.
		counts := map[string]int{}
		for _, r := range roles {
			counts[r.name]++
		}

		edges := map[*clusterRole][]*clusterRole{}
		resolved := map[*clusterRole]grants{}

		for _, r := range roles {
			if !r.aggregate {
				continue
			}

			for _, candidate := range roles {
				if candidate == r {
					continue
				}

				if slices.ContainsFunc(r.selectors, func(sel labels.Selector) bool { return sel.Matches(candidate.labels) }) {
					edges[r] = append(edges[r], candidate)
				}
			}
		}

		for _, r := range roles {
			if !r.aggregate {
				if u != nil && slices.Contains(levels, r.level) {
					resolved[r] = permissions(r.rules)
				}

				continue
			}

			row := r.ref(key)
			g := resolveGraph(r, edges, counts, row)
			resolved[r] = g

			row["rules"] = g.additional(nil)
			if coalesce(row, key.variant, seen) {
				aggregated = append(aggregated, row)
			}
		}

		if u == nil {
			continue
		}

		// Annotated module roles contribute to every senior level. The
		// platform's base roles, however, only contribute to their own level.
		// In particular ClusterEditor includes annotated Admin permissions
		// without inheriting the base user-authz:admin role.
		contributions := map[string][]*clusterRole{}

		for _, r := range roles {
			i := slices.Index(levels, r.level)
			if i < 0 || counts[r.name] > 1 {
				continue
			}

			targets := levels[i : i+1]
			if r.annotated {
				targets = levels[i:]
			}

			for _, level := range targets {
				contributions[level] = append(contributions[level], r)
			}
		}

		for _, level := range levels {
			parents := inherited(level)

			var excludes []grants

			for _, parent := range parents {
				for _, other := range contributions[parent] {
					excludes = append(excludes, resolved[other])
				}
			}

			for _, r := range contributions[level] {
				// Inherited contributions are represented by their original
				// row and its variants. Only emit additional grants here.
				if slices.Contains(parents, r.level) {
					continue
				}

				row := r.ref(key)

				row["accessLevel"] = level
				if level != r.level {
					row["sourceAccessLevel"] = r.level
				}

				row["inherits"] = parents

				row["rules"] = resolved[r].additional(excludes)
				if coalesce(row, key.variant, seen) {
					u[level] = append(u[level], row)
				}
			}
		}
	}

	return aggregated
}

func (r *clusterRole) ref(key scenarioKey) fields {
	return fields{"name": r.name, "module": r.module, "edition": key.edition, "file": r.file, "kind": "ClusterRole", "namespace": ""}
}

func coalesce(row fields, variant string, seen map[string]fields) bool {
	data, _ := json.Marshal(row)
	if existing := seen[string(data)]; existing != nil {
		existing["variants"] = append(existing["variants"].([]string), variant)
		return false
	}

	seen[string(data)] = row
	row["variants"] = []string{variant}

	return true
}

// Traverse from each aggregate independently. Cycles with no reachable
// non-aggregated roles have no grants, even if a stale rules field was set.
func resolveGraph(root *clusterRole, edges map[*clusterRole][]*clusterRole, counts map[string]int, row fields) grants {
	out := grants{}
	visited, active := map[*clusterRole]bool{}, map[*clusterRole]bool{}
	matched, conflicts := map[string]bool{}, map[string]bool{}

	var walk func(*clusterRole)

	walk = func(r *clusterRole) {
		if counts[r.name] > 1 {
			conflicts[r.name] = true
			return
		}

		if active[r] {
			row["cycle"] = true
			return
		}

		if visited[r] {
			return
		}

		visited[r] = true
		if r != root {
			matched[r.module+"/"+r.name] = true
		}

		if !r.aggregate {
			for target, verbs := range permissions(r.rules) {
				out.add(target, slices.Collect(maps.Keys(verbs)))
			}

			return
		}

		active[r] = true
		for _, next := range edges[r] {
			walk(next)
		}

		delete(active, r)
	}
	walk(root)

	row["matchedRoles"] = slices.AppendSeq([]string{}, maps.Keys(matched))
	slices.Sort(row["matchedRoles"].([]string))

	if len(conflicts) > 0 {
		row["ambiguousRoles"] = slices.Sorted(maps.Keys(conflicts))
	}

	return out
}
