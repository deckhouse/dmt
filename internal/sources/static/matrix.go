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

package static

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/deckhouse/deckhouse/pkg/log"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/flags"
	"github.com/deckhouse/dmt/internal/manager"
	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/renderpipeline"
	"github.com/deckhouse/dmt/pkg/errors"
	"github.com/deckhouse/dmt/pkg/scopes"
)

// Include source paths in the key: Object embeds a JSON marshaler that
// otherwise only serializes the Kubernetes object.
func renderKey(objects []render.Object) ([sha256.Size]byte, bool) {
	hash := sha256.New()

	encoder := json.NewEncoder(hash)
	for _, obj := range objects {
		if encoder.Encode(obj.FilePath) != nil || encoder.Encode(obj.Object) != nil {
			return [sha256.Size]byte{}, false
		}
	}

	var key [sha256.Size]byte
	hash.Sum(key[:0])

	return key, true
}

func (s *Source) lintMatrix(ctx context.Context, base *modules.Module, profiles []renderpipeline.Scenario, list *errors.LintRuleErrorsList, yield func(manager.Target) bool) bool {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	m := renderpipeline.Module{Path: base.GetPath(), Name: base.GetName(), GlobalProfiles: profiles}

	opts := renderpipeline.Options{Limit: s.matrixLimit, Adaptive: !s.fixedLimit, LintBase: base.GetValues()}
	if opts.Limit <= 0 {
		opts.Limit = flags.DefaultMatrixLimit
	}

	type renderIdentity struct {
		profile string
		hash    [sha256.Size]byte
	}

	seen := map[renderIdentity]bool{}

	report, err := m.Run(ctx, renderpipeline.Edition{Name: "default", ValuesFile: "values.yaml"}, opts, func(result renderpipeline.Result) error {
		hash, ok := renderKey(result.Objects)

		key := renderIdentity{result.GlobalProfile, hash}
		if ok {
			if seen[key] {
				return nil
			}

			seen[key] = true
		}

		if result.ID == "default" {
			return nil
		}

		mdl, e := base.RenderedVariant(result.Values, result.Objects, list.WithGlobalProfile(result.GlobalProfile))
		if e != nil {
			return fmt.Errorf("build lint variant %s: %w", result.ID, e)
		}

		if !yield(manager.Target{Module: mdl, Scope: scopes.Static, ModuleID: m.Path, Variant: true, StrictVariant: true, GlobalProfile: result.GlobalProfile}) {
			cancel()
		}

		return nil
	})
	if ctx.Err() != nil {
		return false
	}

	if err != nil && len(report.Attempts) == 0 {
		list.WithModule(m.Name).Error("cannot prepare the lint matrix")
		return true
	}

	negative := 0

	for _, a := range report.Attempts {
		if a.GlobalProfile != "" && a.Error != "" {
			list.WithModule(m.Name).WithGlobalProfile(a.GlobalProfile).Errorf("%s: %s", a.ID, a.Error)
		}

		if strings.HasPrefix(a.ID, "negative-") {
			negative++
		}
	}

	log.Info("Lint matrix coverage", slog.String("module", m.Name),
		slog.String("status", report.Coverage.Status), slog.Int("observed", report.Coverage.Hit),
		slog.Int("total", report.Coverage.Total), slog.Int("excluded", report.Coverage.Unreachable),
		slog.Int("negative_attempts", negative))

	if warning := matrixWarning(report); warning != "" {
		list.WithModule(m.Name).WithRule(manager.MatrixWarningRule).Warn(warning)
	}

	return true
}

func matrixWarning(report renderpipeline.Report) string {
	// Group equal reasons, retaining every distinct source location. Numeric
	// line order makes repeated outcomes in long templates easy to locate.
	var lines []string

	failures := map[string][]string{}

	for _, a := range report.Attempts {
		if a.Error != "" {
			failures[a.Error] = append(failures[a.Error], a.ID)
		}
	}

	for _, reason := range slices.Sorted(maps.Keys(failures)) {
		ids := failures[reason]
		slices.Sort(ids)
		lines = append(lines, reason+": "+strings.Join(slices.Compact(ids), ", "))
	}

	if stats := report.Adaptive; stats != nil && stats.Rejected > 0 {
		lines = append(lines, fmt.Sprintf("Additional inputs that failed to render or probe: %d", stats.Rejected))
	}

	c := report.Coverage
	if c.Status == "unknown" {
		lines = append(lines, "Branch coverage could not be established")
	}

	groups := map[string]map[string][]int{}
	hints := map[string]bool{}

	for _, b := range c.Branches {
		// When both arms are impossible, report the enclosing cause only.
		if b.ThenUnreachable != "" && b.ElseUnreachable != "" {
			continue
		}

		for _, then := range []bool{true, false} {
			reason, hint := outcomeWarning(b, then, c.Status == "unknown")
			if reason == "" {
				continue
			}

			if hint != "" {
				hints[hint] = true
			}

			if groups[reason] == nil {
				groups[reason] = map[string][]int{}
			}

			groups[reason][b.File] = append(groups[reason][b.File], b.Line)
		}
	}

	for _, reason := range slices.Sorted(maps.Keys(groups)) {
		files := groups[reason]
		for _, file := range slices.Sorted(maps.Keys(files)) {
			numbers := files[file]
			slices.Sort(numbers)

			var positions []string
			for _, n := range slices.Compact(numbers) {
				positions = append(positions, strconv.Itoa(n))
			}

			lines = append(lines, fmt.Sprintf("%s:%s — %s", file, strings.Join(positions, ", "), reason))
		}
	}

	lines = append(lines, slices.Sorted(maps.Keys(hints))...)
	if len(lines) > 0 && c.Status != "unknown" {
		lines = append([]string{fmt.Sprintf("Observed %d of %d reachable branch outcomes.", c.Hit, c.Total)}, lines...)
	}

	return strings.Join(lines, "\n")
}

func outcomeWarning(b coverage.Branch, then, unknown bool) (string, string) {
	side, cause := "else", b.ElseUnreachable
	if then {
		side, cause = "then", b.ThenUnreachable
	}

	if cause == "" {
		if unknown || !b.Needs(then) {
			return "", ""
		}

		return "Not reached: " + b.Kind + " (" + side + ")", ""
	}

	hint := "Review the condition or remove the dead branch."
	if !then && !b.HasElse {
		hint = "No else block to remove. Check whether the condition is intentional."
	}

	if b.Kind == "range" && !then {
		side = "empty"

		hint = "Remove the dead else block or handle empty input before the loop."
		if !b.HasElse {
			hint = "Empty range without else: No change needed if skipping empty input is intentional."
		}
	}

	return fmt.Sprintf("Unreachable %s (%s) — %s.", b.Kind, side, cause), hint
}
