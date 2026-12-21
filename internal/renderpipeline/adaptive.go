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
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/go-openapi/spec"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/validate"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/modules/values"
)

// AdaptiveStats counts speculative inputs separately from inventory attempts.
// Only successful renders that add branch evidence become inventory inputs.
type AdaptiveStats struct {
	Tried    int `json:"tried"`
	Rejected int `json:"rejected"`
	Added    int `json:"added"`
}

type adaptivePlan struct {
	schema  *spec.Schema
	samples map[string]any
}

// Version checks often use local variables inside helpers. Derive boundary
// candidates from the chart, without evaluating any template expressions.
var versionCheck = regexp.MustCompile(`semverCompare\s+"[~^<>=! ]*v?([0-9]{1,4})\.([0-9]{1,4})(?:\.([0-9]{1,4}))?`)

func versionInputs(dir string, files []string) []Scenario {
	var variants []Scenario

	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			continue
		}

		text := string(data)
		for _, match := range versionCheck.FindAllStringSubmatch(text, -1) {
			minor, _ := strconv.Atoi(match[2])
			patch, _ := strconv.Atoi(match[3])

			versions := []string{fmt.Sprintf("%s.%d.%d", match[1], minor, patch)}
			if strings.Contains(match[0], ">") && !strings.Contains(match[0], ">=") || strings.Contains(match[0], "<=") {
				versions = append(versions, fmt.Sprintf("%s.%d.%d", match[1], minor, patch+1))
			}

			if patch > 0 {
				versions = append(versions, fmt.Sprintf("%s.%d.%d", match[1], minor, patch-1))
			} else if minor > 0 {
				versions = append(versions, fmt.Sprintf("%s.%d.0", match[1], minor-1))
			}

			for _, version := range versions {
				if strings.Contains(text, "deckhouseVersion") {
					variants = append(variants, Scenario{Values: chartutil.Values{"global": map[string]any{"deckhouseVersion": version}}})
				}

				if strings.Contains(text, "kubernetesVersion") {
					variants = append(variants, Scenario{Values: chartutil.Values{"global": map[string]any{"discovery": map[string]any{"kubernetesVersion": version}}}})
				}
			}
		}
	}

	return variants
}

func (r matrixRenderer) extend(ctx context.Context, plan *adaptivePlan, base chartutil.Values, report *Report, trace targetTrace, consume Consume) error {
	// Extra inputs may change global fields outside the current cache profile.
	r.cache = nil
	key := values.ModuleCamelName(r.name)
	t := r.tracker
	conditions := t.Conditions()
	files := map[string]bool{}

	for i, c := range conditions {
		if t.Needs(i, true) || t.Needs(i, false) {
			files[c.File] = true
		}
	}

	if len(files) == 0 {
		return nil
	}

	stats := &AdaptiveStats{}
	seen := map[[sha256.Size]byte]bool{}

	const (
		patience = 8
		maxExtra = 100
	)

	idle := 0

	var failed error

	try := func(v Variant, target *targetKey) bool {
		if ctx.Err() != nil || t.Complete() || idle >= patience || stats.Tried >= maxExtra {
			return false
		}

		miss := func(reason string) bool {
			if target != nil {
				trace.record(*target, targetDecision{reason: reason})
			}

			return true
		}
		if reflect.DeepEqual(v.Values, base) && !v.OmitDefaultAPIs && len(v.ExtraAPIVersions) == 0 {
			return miss("The targeted input was identical to the default input.")
		}

		data, err := json.Marshal([]any{v.Values, v.apiVersions()})

		digest := sha256.Sum256(data)
		if err != nil || seen[digest] {
			return miss("The adaptive input duplicated another candidate.")
		}

		seen[digest] = true

		if !reflect.DeepEqual(base[key], v.Values[key]) && validate.AgainstSchema(plan.schema, values.SchemaInput(plan.schema, v.Values[key]), strfmt.Default) != nil {
			return miss("The module schema rejected the targeted input.")
		}

		stats.Tried++
		idle++
		v.ID = fmt.Sprintf("target-adaptive-%04d", stats.Tried)

		job := r.execute(ctx, v, nil, nil)
		if job.failed || !job.evidence.Valid() {
			stats.Rejected++
			return miss("Rendering or probing the adaptive input failed.")
		}

		before := t.Hits()
		if err := t.Record(job.evidence, v.ID); err != nil {
			failed = err
			return false
		}

		if before == t.Hits() {
			return miss("The adaptive input did not exercise this outcome.")
		}

		stats.Added++
		idle = 0

		if target != nil {
			trace.record(*target, targetDecision{id: v.ID})
		}

		a := Attempt{ID: v.ID}
		if err := consume(job.result); err != nil {
			a.Error = "processing failed"
			failed = fmt.Errorf("%s: %w", v.ID, err)
		}

		report.Attempts = append(report.Attempts, a)

		return failed == nil
	}

	defer func() {
		if stats.Tried > 0 {
			report.Adaptive = stats
		}
	}()

	for _, s := range versionInputs(r.chart, slices.Sorted(maps.Keys(files))) {
		if !try(s.apply(base, nil, ""), nil) {
			return failed
		}
	}

	global, _ := base["global"].(map[string]any)
	if global != nil {
		s := Scenario{Values: chartutil.Values{"global": map[string]any{"enabledModules": withString(global["enabledModules"], r.name)}}}
		if !try(s.apply(base, nil, ""), nil) {
			return failed
		}
	}

	// Revisit untried conditions after the ordinary sweep, rechecking evidence
	// after each candidate. Previously attempted inputs need no second render.
	for i, c := range conditions {
		for _, then := range []bool{true, false} {
			target := targetKey{i, then}
			if !t.Needs(i, then) || trace[target].id != "" {
				continue
			}

			v := Scenario{}.apply(base, nil, "")

			p := predicateInput{v.Values, key, plan.schema, &v, plan.samples, true}
			for parent := c; parent.Parent >= 0; parent = conditions[parent.Parent] {
				p.apply(conditions[parent.Parent].Pipe, parent.ParentThen)
			}

			applied := p.apply(c.Pipe, then)
			if !applied && c.Parent >= 0 && c.ParentThen && conditions[c.Parent].Kind == "range" {
				applied = p.rangeField(conditions[c.Parent].Pipe, c.Pipe, then)
			}

			if !applied {
				trace.record(target, targetDecision{reason: "The planner could not construct an input for this condition."})
				continue
			}

			if !try(v, &target) {
				return failed
			}
		}
	}

	return failed
}
