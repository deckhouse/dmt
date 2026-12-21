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

import "github.com/deckhouse/dmt/internal/coverage"

// Keep only the planner's decision and a generated ID. Conditions, values,
// validation errors and Helm errors can contain secrets.
type targetKey struct {
	branch int
	then   bool
}
type targetDecision struct {
	reason string
	id     string
}

type targetTrace map[targetKey]targetDecision

func (t targetTrace) record(key targetKey, decision targetDecision) {
	if t != nil {
		t[key] = decision
	}
}

type OutcomeLocation struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Offset  int    `json:"offset"`
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
}

type MissingOutcome struct {
	OutcomeLocation
	Reason    string           `json:"reason"`
	Variant   string           `json:"variant,omitempty"`
	BlockedBy *OutcomeLocation `json:"blockedBy,omitempty"`
}

func location(b coverage.Branch, then bool) OutcomeLocation {
	side := "else"
	if then {
		side = "then"
	}

	return OutcomeLocation{File: b.File, Line: b.Line, Offset: b.Offset, Kind: b.Kind, Outcome: side}
}

func (t targetTrace) missing(report Report, conditions []coverage.Condition) []MissingOutcome {
	attempts := make(map[string]string, len(report.Attempts))
	for _, a := range report.Attempts {
		attempts[a.ID] = a.Error
	}

	var missing []MissingOutcome

	for i, b := range report.Coverage.Branches {
		for _, then := range []bool{true, false} {
			if !b.Needs(then) {
				continue
			}

			d, planned := t[targetKey{i, then}]

			gap := MissingOutcome{OutcomeLocation: location(b, then), Reason: d.reason, Variant: d.id}
			if !planned {
				gap.Reason = "No budget remained for a targeted input."
			} else if d.id != "" {
				if original, ok := report.Reused[d.id]; ok {
					gap.Variant = original
				}

				failure, ran := attempts[gap.Variant]
				switch {
				case !ran:
					gap.Reason = "The targeted input was not executed."
				case failure == "render failed":
					gap.Reason = "Rendering the targeted input failed."
				case gap.Variant != d.id:
					gap.Reason = "The targeted input duplicated an earlier input that missed this outcome."
				default:
					gap.Reason = "The targeted input did not exercise this outcome."
				}
			}
			// Point to the outermost missed guard so a single scenario can
			// unblock several nested conditions.
			for c := conditions[i]; c.Parent >= 0; c = conditions[c.Parent] {
				parent := report.Coverage.Branches[c.Parent]
				if (c.ParentThen && parent.Then) || (!c.ParentThen && parent.Else) {
					break
				}

				guard := location(parent, c.ParentThen)
				gap.BlockedBy = &guard
			}

			missing = append(missing, gap)
		}
	}

	return missing
}
