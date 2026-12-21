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
	"fmt"
	"slices"
	"text/template/parse"

	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/validate"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/modules/values"
)

// Negative checks deliberately violate a single field constraint. They run
// after normal lint inputs and never publish objects to the resource linters.
func (r matrixRenderer) negativeLint(ctx context.Context, plan *adaptivePlan, base chartutil.Values, report *Report) {
	t := r.tracker
	conditions := t.Conditions()
	key := values.ModuleCamelName(r.name)
	tried := 0

	for i, c := range conditions {
		for _, then := range []bool{true, false} {
			if ctx.Err() != nil || tried >= 100 {
				return
			}

			if !t.Needs(i, then) {
				continue
			}

			v := Scenario{}.apply(base, nil, "")

			p := predicateInput{v.Values, key, plan.schema, &v, plan.samples, true}
			for parent := c; parent.Parent >= 0; parent = conditions[parent.Parent] {
				p.apply(conditions[parent.Parent].Pipe, parent.ParentThen)
			}

			if !p.negative(c, then) {
				continue
			}

			tried++
			id := fmt.Sprintf("negative-%04d", tried)

			input, err := render.PrepareValues(v.Values)
			if err != nil {
				continue
			}

			apis := v.apiVersions()
			_, err = render.Render(ctx, r.namespace, r.name, render.Options{Snapshot: r.snapshot, Path: r.chart, Prepared: input, ExtraAPIVersions: apis, Strict: true})
			attempt := Attempt{ID: id}
			attempt.Error = t.CheckNegative(ctx, r.namespace, r.name, input, apis, i, then, id, err)
			report.Attempts = append(report.Attempts, attempt)
		}
	}
}

func (p predicateInput) negative(c coverage.Condition, then bool) bool {
	pipe := c.Pipe
	if len(pipe.Cmds) != 1 {
		return false
	}

	args := pipe.Cmds[0].Args

	var path []string

	missing := false

	switch {
	case c.ExhaustiveEnum && !then:
		path = valuePath(args[1])
	case len(args) == 3 && args[0].String() == "hasKey" && !then:
		name, ok := args[2].(*parse.StringNode)
		if !ok {
			return false
		}

		path = append(slices.Clone(valuePath(args[1])), name.Text)
		missing = true
	case len(args) == 1 && !then:
		path = valuePath(args[0])
	case len(args) == 2 && then && (args[0].String() == "empty" || args[0].String() == "not"):
		path = valuePath(args[1])
	default:
		return false
	}

	node, parent := p.parent(path)
	if node == nil {
		return false
	}

	leaf := path[len(path)-1]

	field, ok := parent.Properties[leaf]
	if !ok {
		return false
	}

	required := slices.Contains(parent.Required, leaf)
	if missing {
		if !required {
			return false
		}

		delete(node, leaf)

		return true
	}

	var empty any

	switch {
	case c.ExhaustiveEnum:
		name := "dmt-invalid"
		for slices.Contains(field.Enum, any(name)) {
			name += "-x"
		}

		node[leaf] = name

		return true
	case field.Type.Contains("string"):
		empty = ""
	case field.Type.Contains("array"):
		empty = []any{}
	case field.Type.Contains("object"):
		empty = map[string]any{}
	}

	if empty != nil && validate.AgainstSchema(&field, empty, strfmt.Default) != nil {
		node[leaf] = empty
		return true
	}

	if required {
		delete(node, leaf)
		return true
	}

	return false
}
