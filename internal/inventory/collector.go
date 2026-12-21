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

// Package inventory collects versioned reports from rendered manifests.
// Only selected fields are retained, never the full rendered objects.
package inventory

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/render"
)

type fields = map[string]any

var sections = []string{"resources", "alerts", "rbac", "webInterfaces", "networkPolicies", "securityPolicyExceptions", "persistentVolumes", "images"}

func Validate(only []string) error {
	for _, name := range only {
		if !slices.Contains(sections, name) {
			return fmt.Errorf("unknown inventory section %q (choose from %s)", name, strings.Join(sections, ", "))
		}
	}

	return nil
}

// Collector covers one module and edition. A fresh conflict check runs for
// each variant while identical observations across variants share sources.
type Collector struct {
	aliases                    map[string][]string
	domainTemplate             string
	images                     render.ImageIndex
	webInterfaces              map[string]string
	rbacRoles                  roleIndex
	roleCache                  map[roleFingerprint]*clusterRole
	module, edition, namespace string
	scopes                     map[string]string
	ruleNames                  map[string]bool
	diagnostics                map[string]bool
	entries                    map[string]map[string]*entry
}

type entry struct {
	data     fields
	variants map[string][]string
}

func New(modulePath, moduleName, edition string, only []string) (*Collector, error) {
	if err := Validate(only); err != nil {
		return nil, err
	}

	ns, err := modules.ModuleNamespace(modulePath)
	if err != nil {
		return nil, fmt.Errorf("resolve module namespace: %w", err)
	}

	c := &Collector{module: moduleName, edition: edition, namespace: ns, scopes: map[string]string{}, diagnostics: map[string]bool{}, entries: map[string]map[string]*entry{}}

	if len(only) == 0 {
		only = sections
	}

	for _, name := range only {
		c.entries[name] = map[string]*entry{}
	}

	c.readScopes(modulePath)

	return c, nil
}

func (c *Collector) Add(variant string, objects []render.Object) error {
	// Rendered CRDs affect only this variant. Static CRDs apply to every variant.
	staticScopes := c.scopes

	c.scopes = maps.Clone(staticScopes)
	defer func() { c.scopes = staticScopes }()

	seen := map[string]bool{}

	c.ruleNames = map[string]bool{}

	for _, o := range objects {
		if o.GetKind() == "CustomResourceDefinition" && o.GroupVersionKind().Group == "apiextensions.k8s.io" {
			c.registerScope(o.Object)
		}
	}

	for _, o := range objects {
		if o.GetName() == "" {
			continue
		}

		key := objectKey(o.GroupVersionKind().Group, o.GetKind(), c.namespaceFor(o), o.GetName())
		if seen[key] {
			return fmt.Errorf("duplicate %s %q in variant %q", o.GetKind(), o.GetName(), variant)
		}

		seen[key] = true
	}

	for _, o := range objects {
		ref := c.reference(o)
		emit := func(section string, data fields) {
			entries, ok := c.entries[section]
			if !ok {
				return
			}

			for k, v := range ref {
				data[k] = v
			}

			record(entries, o.FilePath, variant, data)
		}
		emit("resources", fields{})

		kind := o.GroupVersionKind().Group + "/" + o.GetKind()
		spec := object(o.Object["spec"])

		pod := podSpec(kind, spec)
		if c.entries["images"] != nil {
			collectImages(pod, c.images, emit)
		}

		if c.entries["persistentVolumes"] != nil {
			collectPersistentVolumes(kind, spec, pod, emit)
		}

		switch kind {
		case "monitoring.coreos.com/PrometheusRule":
			c.ruleNames[o.GetName()] = true

			for _, g := range list(spec["groups"]) {
				collectAlerts(object(g), emit)
			}
		case "observability.deckhouse.io/ClusterObservabilityMetricsRulesGroup", "observability.deckhouse.io/ClusterObservabilityPropagatedMetricsRulesGroup":
			name := o.GetName()
			if i := strings.LastIndexByte(name, '-'); i > 0 {
				c.ruleNames[name[:i]] = true
			}

			collectAlerts(spec, emit)
		case "rbac.authorization.k8s.io/ClusterRole", "rbac.authorization.k8s.io/Role", "rbac.authorization.k8s.io/RoleBinding", "rbac.authorization.k8s.io/ClusterRoleBinding":
			emit("rbac", role(o, ref, seen))
		case "networking.k8s.io/Ingress", "extensions/Ingress", "gateway.networking.k8s.io/HTTPRoute":
			collectWeb(o, emit, c.webInterfaces, c.domainTemplate)
		case "networking.k8s.io/NetworkPolicy", "cilium.io/CiliumNetworkPolicy", "cilium.io/CiliumClusterwideNetworkPolicy":
			emit("networkPolicies", pick(o.Object, "spec", "specs"))
		case "deckhouse.io/SecurityPolicyException":
			emit("securityPolicyExceptions", pick(o.Object, "spec"))
		}
	}

	return c.resolveRBAC(variant, objects)
}

func objectKey(group, kind string, ns any, name string) string {
	return fmt.Sprintf("%s/%s/%v/%s", group, kind, ns, name)
}

// ReuseMatrix attributes an already collected matrix input to another ID.
// Share immutable roles, but keep a separate scenario for RBAC resolution.
// Expand source lists only at report time, without retaining any manifests.
func (c *Collector) ReuseMatrix(id, source string) {
	if c.aliases == nil {
		c.aliases = make(map[string][]string)
	}

	c.aliases[source] = append(c.aliases[source], id)

	key := scenarioKey{module: c.module, edition: c.edition, variant: source}
	if roles := c.rbacRoles[key]; len(roles) > 0 {
		key.variant = id
		c.rbacRoles[key] = roles
	}
}

func (c *Collector) rows(section string) []fields {
	entries := c.entries[section]

	rows := make([]fields, 0, len(entries))
	alerts := map[string]fields{}

	for _, key := range slices.Sorted(maps.Keys(entries)) {
		e := entries[key]
		row := maps.Clone(e.data)

		var sources []fields

		for _, file := range slices.Sorted(maps.Keys(e.variants)) {
			variants := slices.Clone(e.variants[file])
			if c.aliases != nil {
				for _, id := range e.variants[file] {
					variants = append(variants, c.aliases[id]...)
				}
			}

			slices.Sort(variants)
			sources = append(sources, fields{"file": file, "variants": slices.Compact(variants)})
		}

		// Both monitoring APIs can emit the same alert. Keep its resource
		// identity and group on each source, not in the alert identity.
		if section == "alerts" {
			if description, ok := row["description"].(string); ok {
				row["description"] = documentationLinks.Replace(description)
			}

			id := alertKey(row)
			for _, src := range sources {
				maps.Copy(src, pick(row, "apiVersion", "kind", "name", "namespace", "group", "referenceOnly"))
			}

			if previous := alerts[id]; previous != nil {
				previous["sources"] = append(previous["sources"].([]fields), sources...)
				if row["referenceOnly"] != true {
					delete(previous, "referenceOnly")
				}

				continue
			}

			row = pick(row, "alert", "expr", "labels", "severity", "for", "markupFormat", "summary", "description", "referenceOnly")
			alerts[id] = row
		}

		row["sources"] = sources
		rows = append(rows, row)
	}

	if section == "webInterfaces" {
		return mergeWebPlaceholders(rows)
	}

	return rows
}

func (c *Collector) Report() any {
	result := c.ReportForModule("")
	summary := NewSummary()
	summary.Add(c)
	summary.Resolve()[ModuleEdition{Module: c.module, Edition: c.edition}].Apply(result)

	return result
}

// ReportForModule takes a Deckhouse-relative module directory, or an empty
// string for a standalone module.
func (c *Collector) ReportForModule(dir string) fields {
	result := fields{"module": c.module, "edition": c.edition, "schemaVersion": 1}
	if len(c.diagnostics) > 0 {
		result["diagnostics"] = slices.Sorted(maps.Keys(c.diagnostics))
	}

	for name := range c.entries {
		rows := c.rows(name)
		for _, row := range rows {
			if name == "alerts" {
				c.documentAlert(row, dir)
			}

			delete(row, "sources")
		}

		if len(rows) > 0 {
			result[name] = rows
		}
	}

	return result
}

func record(entries map[string]*entry, file, variant string, data fields) {
	// JSON encoding sorts map keys, including nested selectors and labels.
	key, _ := json.Marshal(data)

	e := entries[string(key)]
	if e == nil {
		e = &entry{data: data, variants: make(map[string][]string)}
		entries[string(key)] = e
	}

	vs := e.variants[file]
	if len(vs) == 0 || vs[len(vs)-1] != variant {
		e.variants[file] = append(vs, variant)
	}
}
