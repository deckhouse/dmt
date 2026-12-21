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
	"errors"
	"fmt"
	"iter"

	"github.com/go-openapi/spec"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/matrix"
)

const projectedStrategy = "projected-cartesian"

// ProjectionReport separates the YAML dependencies from the observations
// visible to inventory. All tuple counts are per profile, before deduplication.
type ProjectionReport struct {
	truncated bool
	Inputs    map[string][]int      `json:"inputs,omitempty"`
	Full      string                `json:"fullTuplesPerProfile"`
	Inventory Projection            `json:"inventory"`
	Templates map[string]Projection `json:"templates"`
}

type Projection struct {
	Paths [][]string `json:"axes"`
	Count string     `json:"tuplesPerProfile"`
}

func projection(c matrix.Cartesian) Projection {
	return Projection{Paths: c.Paths(), Count: c.Size().String()}
}

func (h planHooks) projectedPlan(schema *spec.Schema, key string, base chartutil.Values, profiles []Scenario, limit int, tracker *coverage.Tracker) (iter.Seq[Variant], string, error) {
	full := matrix.NewCartesian(schema)

	paths := full.Paths()
	if len(paths) == 0 || limit <= len(profiles) {
		return nil, "", errors.New("no smaller inventory sweep fits --matrix-limit")
	}

	deps := h.source.TemplateAxes(key, paths)
	if len(deps) == 0 {
		return nil, "", errors.New("cannot establish template dependencies")
	}

	report := h.projection
	report.Inputs = make(map[string][]int)
	report.Full = full.Size().String()

	report.Templates = make(map[string]Projection, len(deps))
	for name, paths := range deps {
		report.Templates[name] = projection(full.Project(paths))
	}
	// Keep the union across manifests: scope, RBAC, name conflicts and
	// rule resolution are evaluated against the whole chart at once.
	used, ok := h.source.InventoryAxes(key, deps)
	if !ok {
		return nil, "", errors.New("cannot establish inventory dependencies")
	}

	inputs := full.Project(used)
	report.Inventory = projection(inputs)

	size := inputs.Size()
	if size.Cmp(full.Size()) >= 0 || !size.IsInt64() || size.Int64() > int64((limit-1)/len(profiles)) {
		return nil, "", errors.New("inventory projection does not reduce the matrix or exceeds --matrix-limit")
	}

	required := 1 + int(size.Int64())*len(profiles)
	if int(size.Int64()) >= full.SweepSize(limit) {
		return nil, "", errors.New("ordinary sweep costs less")
	}

	return func(yield func(Variant) bool) {
		for _, p := range profiles {
			if !yield(p.apply(base, nil, p.Name)) {
				return
			}
		}

		h.flush()

		for i, p := range profiles {
			n := 0
			for indices, build := range full.Representatives(inputs, key, i*int(size.Int64())) {
				n++
				id := fmt.Sprintf("projected-%04d-%s", n, p.Name)

				v := p.apply(base, build(), id)
				report.Inputs[id] = indices

				if !yield(v) {
					return
				}
			}

			h.flush()
			// Some global guards have no schema axis. Probe them after the
			// default sweep, preserving the ordinary planner's feedback loop.
			if i == 0 {
				budget := limit - required
				for v := range targetedVariants(tracker, schema, key, base, h) {
					if budget == 0 {
						report.truncated = true
						return
					}

					if !yield(v) {
						return
					}

					h.flush()

					budget--
				}
			}
		}
	}, projectedStrategy, nil
}
