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

package renderpipeline

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/mohae/deepcopy"
	"gopkg.in/yaml.v3"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/matrix"
	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/modules/values"
)

// Scenario supplies overrides relative to .Values. Empty filters match every edition or module.
type Scenario struct {
	OmitDefaultAPIs bool              `yaml:"omitDefaultAPIs"`
	WebInterfaces   map[string]string `yaml:"webInterfaces"`
	Name            string            `yaml:"name"`
	Module          string            `yaml:"module"`
	Edition         string            `yaml:"edition"`
	Values          map[string]any    `yaml:"values"`
	Delete          []string          `yaml:"delete"`
	APIVersions     []string          `yaml:"apiVersions"`
}

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$`)

// LoadScenarios reads one strict YAML document. Names become path components.
func LoadScenarios(path string) ([]Scenario, error) {
	if path == "" {
		return nil, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open scenarios: %w", err)
	}
	defer f.Close()

	var doc struct {
		Scenarios []Scenario `yaml:"scenarios"`
	}

	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)

	if err := decoder.Decode(&doc); err != nil || len(doc.Scenarios) == 0 {
		return nil, errors.New("expected a non-empty scenarios list with name, module, edition, values, delete, webInterfaces or apiVersions fields")
	}

	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected a single scenarios document")
	}

	for i, s := range doc.Scenarios {
		if !validName.MatchString(s.Name) {
			return nil, fmt.Errorf("scenario %d: invalid name", i+1)
		}

		for host, kind := range s.WebInterfaces {
			if strings.TrimSpace(host) == "" || (kind != "ui" && kind != "api" && kind != "unknown") {
				return nil, fmt.Errorf("scenario %s: webInterfaces requires host names mapped to ui, api or unknown", s.Name)
			}
		}

		for _, key := range s.Delete {
			if slices.Contains(strings.Split(key, "."), "") {
				return nil, fmt.Errorf("scenario %s: invalid delete path", s.Name)
			}
		}
	}

	return doc.Scenarios, nil
}

// Variant is an independent render input. IDs never contain override values.
type Variant struct {
	GlobalProfile    string
	OmitDefaultAPIs  bool
	WebInterfaces    map[string]string
	ID               string
	Values           chartutil.Values
	ExtraAPIVersions []string
}

// Compare exactly the API sequence Helm receives. An explicit list may
// already contain the defaults. Preserve order and repeated entries.
func (v Variant) apiVersions() []string {
	if v.OmitDefaultAPIs {
		return v.ExtraAPIVersions
	}

	return append(render.ExtraAPIVersions(), v.ExtraAPIVersions...)
}

// Plan schedules the default and required scenarios first. The limit covers
// the default and automatic combinations, never explicit or built-in scenarios.
func Plan(modulePath, moduleName, edition, valuesFile string, base chartutil.Values, limit int, scenarios []Scenario, tracker *coverage.Tracker) (iter.Seq[Variant], string, error) {
	return plan(modulePath, moduleName, edition, valuesFile, base, limit, scenarios, tracker, planHooks{})
}

// An ordinary inventory sweep keeps the original schema. The separate
// projected inventory planner publishes its own witness IDs.
type planHooks struct {
	globals      []Scenario
	lint         bool
	targets      targetTrace
	adaptive     *adaptivePlan
	samples      map[string]any
	strict       bool
	projection   *ProjectionReport
	source       *render.Snapshot
	startProfile func(string, [][]string)
	profile      func(Variant)
	reused       map[string]string
	flush        func()
	unused       func([][]string) [][]string
	warmProfile  bool
	reuseWeb     bool
}

func plan(modulePath, moduleName, edition, valuesFile string, base chartutil.Values, limit int, scenarios []Scenario, tracker *coverage.Tracker, hooks planHooks) (iter.Seq[Variant], string, error) {
	if limit <= 0 {
		return nil, "", errors.New("matrix limit must be positive")
	}

	profiles := deckhouseProfiles(base)
	seen := map[string]bool{}

	for _, s := range scenarios {
		if (s.Module != "" && s.Module != moduleName) || (s.Edition != "" && s.Edition != edition) {
			continue
		}

		if !validName.MatchString(s.Name) || seen[s.Name] {
			return nil, "", fmt.Errorf("invalid or duplicate scenario name for %s/%s", moduleName, edition)
		}

		seen[s.Name] = true
		s.Name = "scenario-" + s.Name
		profiles = append(profiles, s)
	}

	schema, err := values.GetModuleValuesForValuesFile(modulePath, valuesFile)
	if err != nil {
		return nil, "", fmt.Errorf("load module values schema: %w", err)
	}

	key := values.ModuleCamelName(moduleName)

	hooks.samples = hookSamples(modulePath, schema)
	if hooks.adaptive != nil {
		hooks.adaptive.schema = schema
		hooks.adaptive.samples = hooks.samples
	}

	if hooks.lint {
		if tracker != nil {
			tracker.PrepareLint(key, schema)
		}

		seq, _, strategy := matrix.FromSchema(schema, key, limit)

		return func(yield func(Variant) bool) {
			i := 0

			for input := range seq {
				id := "default"
				if i > 0 {
					id = fmt.Sprintf("matrix-%04d", i)
				}

				i++

				if !yield(Scenario{}.apply(base, input.Overrides, id)) {
					return
				}

				for _, p := range hooks.globals {
					if !yield(p.globalVariant(base, input.Overrides, id)) {
						return
					}
				}
			}

			if hooks.adaptive == nil || tracker == nil {
				return
			}

			hooks.flush()

			for _, profile := range profiles[1:] {
				if tracker.Complete() || !yield(profile.apply(base, nil, profile.Name)) {
					return
				}
			}

			hooks.flush()

			extra := 0

			for candidate := range targetedVariants(tracker, schema, key, base, hooks) {
				if !yield(candidate) {
					return
				}

				hooks.flush()

				extra++
				if extra >= 100 {
					return
				}
			}
		}, strategy, nil
	}

	if hooks.projection != nil {
		seq, strategy, err := hooks.projectedPlan(schema, key, base, profiles, limit, tracker)
		if err == nil || hooks.strict {
			return seq, strategy, err
		}
	}

	var axes [][]string
	if hooks.startProfile != nil {
		axes = matrix.NewCartesian(schema).Paths()
	}

	sweep, count, strategy, saturatedPairwise := matrix.OrderedSweepFiltered(schema, key, limit, len(profiles), hooks.unused)
	if count-1 > (limit-1)/len(profiles) {
		strategy += "-limited"
	}
	// Even a capped schema sweep can consume every slot without touching
	// global guards. Reserve up to half that budget for uncovered branches,
	// then continue the same matrix sequence with any unused slots.
	return func(yield func(Variant) bool) {
		reused, flush := hooks.reused, hooks.flush
		// A sweep varies only the module subtree. Partition inputs by all
		// other values and settings so repeated tuples never need a full copy.
		contexts := make(map[[sha256.Size]byte]moduleInputs)
		index := func(v Variant) moduleInputs {
			common := maps.Clone(v.Values)
			delete(common, key)

			data, err := json.Marshal([]any{common, v.apiVersions(), v.WebInterfaces})
			if err != nil {
				return nil
			}

			digest := sha256.Sum256(data)
			if contexts[digest] == nil {
				contexts[digest] = make(moduleInputs)
			}

			return contexts[digest]
		}

		for _, profile := range profiles {
			v := profile.apply(base, nil, profile.Name)
			// Named profiles always retain their own output and inventory sources.
			index(v).remember(key, v, nil)

			if !yield(v) {
				return
			}

			if hooks.warmProfile && flush != nil {
				flush()
			}
		}

		// User profiles get their own schema sweep outside the automatic budget.
		// Run them before enabling caches that assume fixed global values.
		for _, p := range hooks.globals {
			if !yield(p.globalVariant(base, nil, "default")) {
				return
			}

			for n, overrides := range sweep(limit - 1) {
				if !yield(p.globalVariant(base, overrides(), fmt.Sprintf("matrix-%04d", n))) {
					return
				}
			}
		}

		remaining := limit - 1

		targetAt, targetBudget := 1, remaining-count+1
		// When every profile fits, only the excess budget is available for
		// targets. The division check above ensures this product cannot overflow.
		if strategy == "cartesian" {
			targetBudget = remaining - (count-1)*len(profiles)
		}

		if saturatedPairwise {
			targetAt, targetBudget = 0, limit/2
		}

		// Web must only replace the leaf. Creating a missing parent map
		// could turn an error reading a sibling field into a successful render.
		global, _ := base["global"].(map[string]any)
		modules, _ := global["modules"].(map[string]any)
		reuseWeb := hooks.reuseWeb && reused != nil && modules != nil && key != "global"

		moduleBase := moduleOnly(base, key)

		for i, profile := range profiles {
			if i == targetAt && tracker != nil && targetBudget > 0 {
				// Targets depend on all preceding observations, including
				// earlier targets. Ordinary schema tuples are independent.
				if flush != nil {
					flush()
				}

				if hooks.startProfile != nil {
					hooks.startProfile(key, nil)
				}

				for candidate := range targetedVariants(tracker, schema, key, base, hooks) {
					if index(candidate).remember(key, candidate, reused) {
						continue
					}

					if !yield(candidate) {
						return
					}

					if flush != nil {
						flush()
					}

					remaining--

					targetBudget--
					if targetBudget == 0 {
						break
					}
				}
			}

			if remaining == 0 || count == 1 {
				continue
			}

			if reuseWeb && profile.Name == "web" {
				// Every web tuple has already run in the default sweep.
				// Keep the same prefix and point directly at real attempts.
				for n := range sweep(remaining) {
					id := fmt.Sprintf("matrix-%04d", n)
					reused[id+"-web"] = cmp.Or(reused[id], id)
					remaining--
				}

				continue
			}

			if hooks.startProfile != nil {
				flush()
				hooks.startProfile(key, axes)
			}

			shared := profile.apply(base, nil, profile.Name)
			inputs := index(shared)
			delete(shared.Values, key)

			if hooks.profile != nil {
				hooks.profile(shared)
			}

			local := Scenario{Values: moduleOnly(profile.Values, key), Delete: profile.Delete}

			// Equal inputs from the default sweep remain equal after applying
			// the same profile overrides and deletions. Resolve each group once
			// per profile, even when a capped prefix visits a different member first.
			var groups map[string]string
			if i > 0 && len(reused) > 0 {
				groups = make(map[string]string)
			}
			// Render the first distinct input alone on a profile change.
			// Otherwise a whole batch builds the same large uncached
			// dashboards before the first result can populate the cache.
			cold := hooks.warmProfile && flush != nil
			if cold {
				flush()
			}

			for n, overrides := range sweep(remaining) {
				// A duplicate saves work without expanding the selected prefix.
				remaining--
				id := fmt.Sprintf("matrix-%04d", n)

				group := id
				if i > 0 {
					group = cmp.Or(reused[id], id)

					id += "-" + profile.Name
					if prior, ok := groups[group]; ok {
						reused[id] = prior
						continue
					}
				}

				candidate := local.apply(moduleBase, overrides(), id)
				if !inputs.remember(key, candidate, reused) {
					// IndexImages and Helm consumers may mutate nested values.
					merge(candidate.Values, shared.Values)
					candidate.ExtraAPIVersions = slices.Clone(profile.APIVersions)
					candidate.OmitDefaultAPIs = profile.OmitDefaultAPIs

					candidate.WebInterfaces = maps.Clone(profile.WebInterfaces)
					if !yield(candidate) {
						return
					}

					if cold {
						flush()

						cold = false
					}
				}

				if groups != nil {
					groups[group] = cmp.Or(reused[id], id)
				}
			}
		}
	}, strategy, nil
}

func moduleOnly(values map[string]any, key string) chartutil.Values {
	if v, ok := values[key]; ok {
		return chartutil.Values{key: v}
	}

	return nil
}

type moduleInputs map[[sha256.Size]byte]string

// remember distinguishes an absent key from an explicit null. If either
// part cannot be serialized, fall back to evaluating the input independently.
func (seen moduleInputs) remember(key string, v Variant, reused map[string]string) bool {
	if seen == nil {
		return false
	}

	value, present := v.Values[key]

	data, err := json.Marshal([]any{present, value})
	if err != nil {
		return false
	}

	digest := sha256.Sum256(data)
	if prior, ok := seen[digest]; ok {
		if reused != nil {
			reused[v.ID] = prior
		}

		return true
	}

	seen[digest] = v.ID

	return false
}

func (s Scenario) apply(base, overrides chartutil.Values, id string) Variant {
	vals := make(chartutil.Values, len(base))
	merge(vals, base)

	merge(vals, overrides)
	merge(vals, s.Values)

	for _, key := range s.Delete {
		path := strings.Split(key, ".")

		node := map[string]any(vals)
		for _, part := range path[:len(path)-1] {
			node, _ = node[part].(map[string]any)
		}

		delete(node, path[len(path)-1])
	}

	return Variant{OmitDefaultAPIs: s.OmitDefaultAPIs, WebInterfaces: maps.Clone(s.WebInterfaces), ID: id, Values: vals, ExtraAPIVersions: slices.Clone(s.APIVersions)}
}

// Replace lists and scalars even when the new value is empty, zero or false.
func merge(dst, src map[string]any) {
	for key, value := range src {
		if child, ok := value.(map[string]any); ok {
			if target, ok := dst[key].(map[string]any); ok && target != nil {
				merge(target, child)
				continue
			}
		}

		dst[key] = cloneValue(value)
	}
}

// Keep mutable values private to each worker. The common YAML types
// avoid reflection, while custom types retain the original copy semantics.
func cloneValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if v == nil {
			return v
		}

		out := make(map[string]any, len(v))
		merge(out, v)

		return out
	case []any:
		if v == nil {
			return v
		}

		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = cloneValue(elem)
		}

		return out
	case []string:
		return slices.Clone(v)
	case nil, string, bool, int, int64, uint64, float64:
		return v
	default:
		return deepcopy.Copy(value)
	}
}

func deckhouseProfiles(base chartutil.Values) []Scenario {
	const api = "observability.deckhouse.io/v1alpha1/ClusterObservabilityMetricsRulesGroup"

	global, _ := base["global"].(map[string]any)
	discovery, _ := global["discovery"].(map[string]any)
	enabled := withString(global["enabledModules"], "operator-prometheus-crd")

	extra := []string{"monitoring.coreos.com/v1/PodMonitor", "monitoring.coreos.com/v1/ServiceMonitor", "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy", "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicyBinding"}
	expanded := withString(enabled, "cert-manager")
	expanded = withString(expanded, "vertical-pod-autoscaler")

	discovered := discovery["apiVersions"]
	for _, api := range extra {
		discovered = withString(discovered, api)
	}

	return []Scenario{
		{Name: "default"},
		{Name: "web", Values: chartutil.Values{"global": map[string]any{"modules": map[string]any{"publicDomainTemplate": "%s.dmt.invalid"}}}},
		{Name: "prometheus", Values: chartutil.Values{"global": map[string]any{"enabledModules": enabled}}},
		{Name: "observability", APIVersions: []string{api}, Values: chartutil.Values{"global": map[string]any{
			"enabledModules": withString(enabled, "observability"),
			"discovery":      map[string]any{"apiVersions": withString(discovery["apiVersions"], api)},
		}}},
		{Name: "cluster", APIVersions: extra, Values: map[string]any{"global": map[string]any{
			"clusterIsBootstrapped": true, "moduleV2Enabled": true, "enabledModules": expanded,
			"discovery": map[string]any{"apiVersions": discovered, "ingressNginxAnnotationsVersion": "1.3.0"},
			"modules":   map[string]any{"publicDomainTemplate": "%s.dmt.invalid", "https": map[string]any{"mode": "CertManager", "certManager": map[string]any{"clusterIssuerName": "letsencrypt"}}},
		}}},
		{Name: "minimal", OmitDefaultAPIs: true, Values: map[string]any{"global": map[string]any{
			"clusterIsBootstrapped": false, "moduleV2Enabled": false, "discovery": map[string]any{"apiVersions": []any{}, "ingressNginxAnnotationsVersion": ""},
			"modules": map[string]any{"https": map[string]any{"mode": "Disabled"}},
		}}},
	}
}

func withString(raw any, value string) []any {
	var entries []any

	switch list := raw.(type) {
	case []any:
		entries = slices.Clone(list)
	case []string:
		for _, s := range list {
			entries = append(entries, s)
		}
	}

	if !slices.Contains(entries, any(value)) {
		entries = append(entries, value)
	}

	return entries
}
