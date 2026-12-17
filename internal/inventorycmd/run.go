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
	Coverage  string           `json:"coverage,omitempty"`
}
type index struct {
	SchemaVersion int          `json:"schemaVersion"`
	Entries       []indexEntry `json:"entries"`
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

	idx := index{SchemaVersion: 1, Entries: []indexEntry{}}

	var (
		docs    inventory.AlertDocs
		summary *inventory.Summary
	)
	if root != "" {
		summary = inventory.NewSummary()
	}

	opts.TrackImages = len(only) == 0 || slices.Contains(only, "images")

	walkErr := renderpipeline.Walk(dir, root != "", func(m renderpipeline.Module) error {
		if opts.ProjectInventory && len(m.Editions) != 1 {
			return errors.New("--projected requires one edition")
		}

		base := root
		if base == "" {
			base = filepath.Join(m.Path, "inventory")
			idx.Entries = []indexEntry{}
		}

		var target string
		if combined {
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
			err := publish(ctx, m, ed, base, rel, opts, only, &entry, summary, &docs, target)

			if opts.ProjectInventory && err != nil && !errors.Is(err, renderpipeline.ErrIncompleteCoverage) {
				return err
			}

			idx.Entries = append(idx.Entries, entry)
			if err != nil {
				failures = append(failures, fmt.Errorf("edition %s: %w", ed.Name, err))
			}
		}

		if root == "" {
			failures = append(failures, renderpipeline.WriteJSON(filepath.Join(base, "index.json"), idx))
		}

		return errors.Join(failures...)
	})
	if opts.ProjectInventory && len(idx.Entries) == 0 {
		return errors.Join(walkErr, errors.New("no projected inventory published"))
	}

	if root == "" {
		if walkErr != nil {
			return fmt.Errorf("inventory: %w", walkErr)
		}

		return nil
	}

	var summaryErr error

	summaryPath := filepath.Join(root, "user-authz.json")
	if len(only) == 0 || slices.Contains(only, "rbac") {
		summaryErr = renderpipeline.WriteJSON(summaryPath, summary)
	} else if err := os.Remove(summaryPath); err != nil && !os.IsNotExist(err) {
		summaryErr = err
	}

	alertPath := filepath.Join(root, "deckhouse-alerts.json")

	var alertErr error
	if len(docs) > 0 {
		alertErr = renderpipeline.WriteJSON(alertPath, docs.Report())
	} else if err := os.Remove(alertPath); err != nil && !os.IsNotExist(err) {
		alertErr = err
	}

	return errors.Join(walkErr, summaryErr, alertErr, renderpipeline.WriteJSON(filepath.Join(root, "index.json"), idx))
}

func publish(ctx context.Context, m renderpipeline.Module, ed renderpipeline.Edition, base, rel string, opts renderpipeline.Options, only []string, entry *indexEntry, summary *inventory.Summary, docs *inventory.AlertDocs, target string) error {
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
		return publish(ctx, m, ed, base, rel, opts, only, entry, summary, docs, target)
	}

	if opts.ProjectInventory && runErr != nil && !errors.Is(runErr, renderpipeline.ErrIncompleteCoverage) {
		return fmt.Errorf("collect projected inventory: %w", runErr)
	}

	inv := filepath.Join(rel, "inventory.json")

	cov := filepath.Join(rel, "coverage.json")
	if err := renderpipeline.WriteJSON(filepath.Join(base, inv), c.Report()); err != nil {
		return fmt.Errorf("write inventory: %w", err)
	}

	if err := renderpipeline.WriteJSON(filepath.Join(base, cov), report); err != nil {
		return fmt.Errorf("write coverage: %w", err)
	}

	entry.Branches = report.Coverage.Summary
	entry.Inventory = filepath.ToSlash(inv)
	entry.Coverage = filepath.ToSlash(cov)

	entry.Status = "ok"
	if runErr != nil && !errors.Is(runErr, renderpipeline.ErrIncompleteCoverage) {
		entry.Status = "partial"
	}

	if summary != nil {
		summary.Add(c)

		if m.DeckhouseRoot == "" {
			docs.AddStandalone(c)
		} else if ed.Name == "default" {
			rel, err := filepath.Rel(m.DeckhouseRoot, m.Path)
			if err != nil {
				return fmt.Errorf("locate alert source: %w", err)
			}

			docs.Add(c, filepath.ToSlash(rel))
		}
	}

	if runErr != nil {
		return errors.Join(fmt.Errorf("collect inventory: %w", runErr), manifestErr)
	}

	if manifestErr != nil {
		return fmt.Errorf("publish manifests: %w", manifestErr)
	}

	return nil
}
