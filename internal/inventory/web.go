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
	"maps"
	"slices"
	"strings"

	"github.com/deckhouse/dmt/internal/modules/render"
)

// SetDomainTemplate records the domain pattern for the current variant.
func (c *Collector) SetDomainTemplate(vals fields) {
	modules := object(object(vals["global"])["modules"])
	c.domainTemplate, _ = modules["publicDomainTemplate"].(string)
}

// SetWebInterfaces supplies explicit endpoint classifications for the current variant.
func (c *Collector) SetWebInterfaces(mapping map[string]string) {
	c.webInterfaces = mapping
}

// Classification follows the documented purpose of known Deckhouse domain
// substitutions in docs/documentation/_data/reference/public-domains.yml.
// A literal hostname, a mixed-purpose endpoint or an unrecognized name alone
// cannot establish the presence of a user interface.
func classifyHost(row fields, mappings map[string]string) {
	host, _ := row["host"].(string)
	prefix, _ := row["publicDomainName"].(string)
	row["classification"] = "unknown"

	for _, key := range []string{host, prefix} {
		if value, ok := mappings[key]; ok && key != "" {
			row["classification"] = value
			row["classificationSource"] = "scenario"

			return
		}
	}

	switch prefix {
	case "argocd", "console", "dashboard", "ddp", "documentation", "grafana", "hubble", "istio", "kubeconfig", "neuvector", "openvpn-admin", "prometheus", "status", "stronghold", "tools", "upmeter":
		row["classification"] = "ui"
	case "api", "istio-api-proxy", "neuvector-api", "observability", "registry", "registry-packages-proxy", "code-registry":
		row["classification"] = "api"
	default:
		return
	}

	row["classificationSource"] = "deckhouse"
}

func collectWeb(o render.Object, emit func(string, fields), mappings map[string]string, domain string) {
	spec := object(o.Object["spec"])
	add := func(host any, row fields) {
		h, _ := host.(string)

		row["host"] = h
		if prefix, ok := strings.CutSuffix(h, ".dmt.invalid"); ok {
			row["publicDomainName"] = prefix
		} else if prefix, suffix, ok := strings.Cut(domain, "%s"); ok && len(h) > len(prefix)+len(suffix) && strings.HasPrefix(h, prefix) && strings.HasSuffix(h, suffix) {
			row["publicDomainName"] = h[len(prefix) : len(h)-len(suffix)]
		}

		classifyHost(row, mappings)
		emit("webInterfaces", row)
	}

	if o.GetKind() == "HTTPRoute" {
		hosts := list(spec["hostnames"])
		if len(hosts) == 0 {
			hosts = []any{""}
		}

		for _, host := range hosts {
			for _, r := range list(spec["rules"]) {
				rule := object(r)
				row := pick(rule, "backendRefs")

				var paths []any

				for _, m := range list(rule["matches"]) {
					if p, ok := object(m)["path"]; ok {
						paths = append(paths, p)
					}
				}

				if len(paths) > 0 {
					row["paths"] = paths
				}

				add(host, row)
			}
		}

		return
	}

	tls := map[string]bool{}

	for _, entry := range list(spec["tls"]) {
		for _, h := range list(object(entry)["hosts"]) {
			if host, ok := h.(string); ok {
				tls[host] = true
			}
		}
	}

	for _, r := range list(spec["rules"]) {
		rule := object(r)

		host, _ := rule["host"].(string)
		for _, path := range list(object(rule["http"])["paths"]) {
			row := pick(object(path), "path", "pathType", "backend")
			if tls[host] {
				row["tls"] = true
			}

			add(host, row)
		}
	}

	if backend, ok := spec["defaultBackend"]; ok {
		add("", fields{"backend": backend})
	}
}

// Merge the default DMT domain stub only when the web profile corroborates
// the same resource, path and backend. Keep simultaneous hosts distinct.
func mergeWebPlaceholders(rows []fields) []fields {
	paired := map[string]fields{}

	for _, row := range rows {
		if prefix, ok := row["publicDomainName"].(string); ok && row["classificationSource"] != "scenario" && row["host"] == prefix+".dmt.invalid" {
			paired[endpointKey(row, prefix)] = row
		}
	}

	result := make([]fields, 0, len(rows))
	for _, row := range rows {
		host, _ := row["host"].(string)

		prefix, ok := row["publicDomainName"].(string)
		if !ok {
			prefix, ok = strings.CutSuffix(host, ".example.com")
		}

		if ok && row["classificationSource"] != "scenario" {
			if target := paired[endpointKey(row, prefix)]; target != nil && !overlap(target, row) {
				sources := slices.Clone(target["sources"].([]fields))

				for _, src := range row["sources"].([]fields) {
					src["host"] = host
					sources = append(sources, src)
				}

				target["sources"] = sources

				continue
			}
		}

		result = append(result, row)
	}

	return result
}

func endpointKey(row fields, prefix string) string {
	key := maps.Clone(row)
	for _, k := range []string{"host", "sources", "classificationSource", "classification"} {
		delete(key, k)
	}

	key["publicDomainName"] = prefix
	encoded, _ := json.Marshal(key)

	return string(encoded)
}

func overlap(first, second fields) bool {
	seen := map[string]bool{}

	for _, source := range first["sources"].([]fields) {
		for _, variant := range source["variants"].([]string) {
			seen[variant] = true
		}
	}

	for _, source := range second["sources"].([]fields) {
		for _, variant := range source["variants"].([]string) {
			if seen[variant] {
				return true
			}
		}
	}

	return false
}
