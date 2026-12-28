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

// Package inventorycmd publishes per-edition inventories and their index.
package inventorycmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/internal/inventory"
	"github.com/deckhouse/dmt/internal/rendercmd"
	"github.com/deckhouse/dmt/internal/renderpipeline"
)

type indexEntry struct {
	Branches  coverage.Summary `json:"branchCoverage"`
	Module    string           `json:"module"`
	Edition   string           `json:"edition"`
	Status    string           `json:"status"`
	Inventory string           `json:"inventory,omitempty"`
}
type index struct {
	SchemaVersion int          `json:"schemaVersion"`
	Entries       []indexEntry `json:"entries"`
}

type incompleteReport struct {
	SchemaVersion int               `json:"schemaVersion"`
	Entries       []incompleteEntry `json:"entries"`
}

type incompleteEntry struct {
	Module       string                          `json:"module"`
	Edition      string                          `json:"edition"`
	Strategy     string                          `json:"strategy"`
	MatrixLimit  int                             `json:"matrixLimit"`
	ReasonCounts map[string]int                  `json:"reasonCounts"`
	Missing      []renderpipeline.MissingOutcome `json:"missingOutcomes"`
}

func (r *incompleteReport) add(module, edition string, limit int, report renderpipeline.Report) {
	counts := make(map[string]int)
	for _, gap := range report.Missing {
		counts[gap.Reason]++
	}

	r.Entries = append(r.Entries, incompleteEntry{
		Module:       module,
		Edition:      edition,
		Strategy:     report.Strategy,
		MatrixLimit:  limit,
		ReasonCounts: counts,
		Missing:      report.Missing,
	})
}

type reports struct {
	incomplete incompleteReport
	index      index
	summary    *inventory.Summary
	documents  map[string]map[string]any
}

func newReports() *reports {
	return &reports{
		incomplete: incompleteReport{SchemaVersion: 1, Entries: []incompleteEntry{}},
		index:      index{SchemaVersion: 1, Entries: []indexEntry{}},
		summary:    inventory.NewSummary(),
		documents:  make(map[string]map[string]any),
	}
}

func removeLegacyReport(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove stale report: %w", err)
	}

	return nil
}

// Resolve access levels after collecting all modules. A selector may match
// a role discovered later, even when the owner has already been rendered.
func (r *reports) write(root string) error {
	var failures []error

	access := r.summary.Resolve()
	for i := range r.index.Entries {
		entry := &r.index.Entries[i]
		if entry.Inventory == "" {
			continue
		}

		doc := r.documents[entry.Inventory]
		access[inventory.ModuleEdition{Module: entry.Module, Edition: entry.Edition}].Apply(doc)

		file := filepath.Join(root, entry.Inventory)
		if err := renderpipeline.WriteJSON(file, doc); err != nil {
			failures = append(failures, fmt.Errorf("write inventory %s: %w", file, err))
			entry.Status = "failed"
			entry.Inventory = ""

			continue
		}

		failures = append(failures, removeLegacyReport(filepath.Join(filepath.Dir(file), "coverage.json")))
	}

	failures = append(failures,
		removeLegacyReport(filepath.Join(root, "user-authz.json")),
		removeLegacyReport(filepath.Join(root, "deckhouse-alerts.json")),
		renderpipeline.WriteJSON(filepath.Join(root, "incomplete.json"), r.incomplete),
		renderpipeline.WriteJSON(filepath.Join(root, "index.json"), r.index),
	)

	return errors.Join(failures...)
}

func Run(ctx context.Context, dir, output string, opts renderpipeline.Options, only []string) error {
	opts.AutoProject = !opts.ProjectInventory
	return run(ctx, dir, output, opts, only, false)
}

func RunCombined(ctx context.Context, dir, output string, opts renderpipeline.Options) error {
	return run(ctx, dir, output, opts, nil, true)
}

func run(ctx context.Context, dir, output string, opts renderpipeline.Options, only []string, combined bool) error {
	if err := inventory.Validate(only); err != nil {
		return fmt.Errorf("validate sections: %w", err)
	}

	if opts.ProjectInventory {
		path, err := fsutils.ExpandDir(dir)
		if err != nil {
			return fmt.Errorf("resolve module directory: %w", err)
		}

		if !fsutils.IsDir(filepath.Join(path, "templates")) || combined || len(opts.Scenarios) > 0 {
			return errors.New("--projected requires a single module and built-in profiles")
		}
	}

	root, err := renderpipeline.OutputRoot(output, "inventory")
	if err != nil {
		return fmt.Errorf("prepare inventory output: %w", err)
	}

	var rendered string
	if combined {
		rendered, err = renderpipeline.OutputRoot(output, rendercmd.RenderedDirName)
		if err != nil {
			return fmt.Errorf("prepare manifest output: %w", err)
		}
	}

	reports := newReports()

	opts.TrackImages = len(only) == 0 || slices.Contains(only, "images")

	walkErr := renderpipeline.Walk(dir, root != "", func(m renderpipeline.Module) error {
		if opts.ProjectInventory && len(m.Editions) != 1 {
			return errors.New("--projected requires one edition")
		}

		base := root
		if base == "" {
			base = filepath.Join(m.Path, "inventory")
			reports = newReports()
		}

		var target string

		if combined {
			profiles, err := renderpipeline.LoadGlobalProfiles(m.Path)
			if err != nil {
				return fmt.Errorf("load global profiles: %w", err)
			}

			m.GlobalProfiles = profiles

			target = filepath.Join(m.Path, rendercmd.RenderedDirName)
			if rendered != "" {
				target = filepath.Join(rendered, m.Name)
			}

			if err := os.RemoveAll(target); err != nil {
				return fmt.Errorf("clear previous manifests: %w", err)
			}
		}

		var failures []error

		for _, ed := range m.Editions {
			rel := ed.Name
			if root != "" {
				rel = filepath.Join(m.Name, rel)
			}

			entry := indexEntry{Branches: coverage.Summary{Status: "unknown"}, Module: m.Name, Edition: ed.Name, Status: "failed"}
			err := collectEdition(ctx, m, ed, rel, opts, only, &entry, reports, target)

			if opts.ProjectInventory && err != nil && !errors.Is(err, renderpipeline.ErrIncompleteCoverage) {
				return err
			}

			reports.index.Entries = append(reports.index.Entries, entry)
			if err != nil {
				failures = append(failures, fmt.Errorf("edition %s: %w", ed.Name, err))
			}
		}

		if root == "" {
			failures = append(failures, reports.write(base))
		}

		return errors.Join(failures...)
	})
	if opts.ProjectInventory && len(reports.index.Entries) == 0 {
		return errors.Join(walkErr, errors.New("no projected inventory published"))
	}

	if root == "" {
		if walkErr != nil {
			return fmt.Errorf("inventory: %w", walkErr)
		}

		return nil
	}

	return errors.Join(walkErr, reports.write(root))
}

func collectEdition(ctx context.Context, m renderpipeline.Module, ed renderpipeline.Edition, rel string, opts renderpipeline.Options, only []string, entry *indexEntry, reports *reports, target string) error {
	c, err := inventory.New(m.Path, m.Name, ed.Name, only)
	if err != nil {
		return fmt.Errorf("initialize collector: %w", err)
	}

	opts.ReuseInventory = c.ReuseMatrix

	collect := func(v renderpipeline.Result) error {
		c.SetImageIndex(v.Images)
		c.SetWebInterfaces(v.WebInterfaces)
		c.SetDomainTemplate(v.Values)

		if err := c.Add(v.ID, v.Objects); err != nil {
			return fmt.Errorf("collect objects: %w", err)
		}

		if len(only) == 0 || slices.Contains(only, "alerts") {
			if err := c.CollectRules(ctx, v.ID, v.ChartPath, v.Values, v.APIVersions); err != nil {
				return fmt.Errorf("collect rules: %w", err)
			}

			if v.ID == "default" && m.DeckhouseRoot != "" {
				source := filepath.Join(m.DeckhouseRoot, "tools/helm_generate/runners/alert_templates/template_values", filepath.Base(m.Path)+".yaml")
				if err := c.CollectReference(ctx, source, v.ChartPath, v.Values, v.APIVersions); err != nil {
					return fmt.Errorf("collect reference rules: %w", err)
				}
			}
		}

		return nil
	}

	var (
		report              renderpipeline.Report
		runErr, manifestErr error
	)
	if target != "" {
		report, runErr, manifestErr = rendercmd.CombinedEdition(ctx, m, ed, opts, filepath.Join(target, ed.Name), collect)
	} else {
		report, runErr = m.RunInventory(ctx, ed, opts, collect)
	}

	// A probe or target can fail after consuming some witnesses. Start
	// over with an empty collector so IDs and RBAC never mix between plans.
	if opts.AutoProject && report.Projection != nil && runErr != nil && ctx.Err() == nil {
		opts.AutoProject = false
		return collectEdition(ctx, m, ed, rel, opts, only, entry, reports, target)
	}

	if opts.ProjectInventory && runErr != nil && !errors.Is(runErr, renderpipeline.ErrIncompleteCoverage) {
		return fmt.Errorf("collect projected inventory: %w", runErr)
	}

	var moduleDir string

	if m.DeckhouseRoot != "" {
		dir, err := filepath.Rel(m.DeckhouseRoot, m.Path)
		if err != nil {
			return fmt.Errorf("locate alert source: %w", err)
		}

		moduleDir = filepath.ToSlash(dir)
	}

	entry.Branches = report.Coverage.Summary
	if entry.Branches.Status == "incomplete" {
		reports.incomplete.add(m.Name, ed.Name, opts.Limit, report)
	}

	entry.Inventory = filepath.ToSlash(filepath.Join(rel, "inventory.json"))
	doc := c.ReportForModule(moduleDir)
	doc["coverage"] = report
	reports.documents[entry.Inventory] = doc
	reports.summary.Add(c)

	entry.Status = "ok"
	if runErr != nil && !errors.Is(runErr, renderpipeline.ErrIncompleteCoverage) {
		entry.Status = "partial"
	}

	if runErr != nil {
		return errors.Join(fmt.Errorf("collect inventory: %w", runErr), manifestErr)
	}

	if manifestErr != nil {
		return fmt.Errorf("publish manifests: %w", manifestErr)
	}

	return nil
}
