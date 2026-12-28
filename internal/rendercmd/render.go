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

// Package rendercmd writes rendered Helm manifests grouped by source path.
package rendercmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/renderpipeline"
)

const RenderedDirName = "rendered"

func Render(dir, outputDir string) error {
	return Run(context.Background(), dir, outputDir, nil)
}

// Run preserves the original, flat single-edition layout without matrix options.
func Run(ctx context.Context, dir, outputDir string, opts *renderpipeline.Options) error {
	root, err := renderpipeline.OutputRoot(outputDir, RenderedDirName)
	if err != nil {
		return fmt.Errorf("prepare render output: %w", err)
	}

	err = renderpipeline.Walk(dir, root != "", func(m renderpipeline.Module) error {
		profiles, err := renderpipeline.LoadGlobalProfiles(m.Path)
		if err != nil {
			return fmt.Errorf("load global profiles: %w", err)
		}

		m.GlobalProfiles = profiles

		target := filepath.Join(m.Path, RenderedDirName)
		if root != "" {
			target = filepath.Join(root, m.Name)
		}

		if err := os.RemoveAll(target); err != nil {
			return fmt.Errorf("remove previous render: %w", err)
		}

		var failures []error

		for _, ed := range m.Editions {
			out := target
			if root != "" || len(m.Editions) > 1 || len(m.GlobalProfiles) > 0 || opts != nil {
				out = filepath.Join(target, ed.Name)
			}

			if opts == nil {
				failures = append(failures, renderProfiles(ctx, m, ed, out))
				continue
			}

			report, err := renderMatrix(ctx, m, ed, *opts, func(id string, files map[string]string) error {
				return writeFiles(filepath.Join(out, id), files)
			})
			failures = append(failures, err, renderpipeline.WriteJSON(filepath.Join(out, "coverage.json"), report))
		}

		return errors.Join(failures...)
	})
	if err != nil {
		return fmt.Errorf("render modules: %w", err)
	}

	return nil
}

func renderProfiles(ctx context.Context, m renderpipeline.Module, ed renderpipeline.Edition, out string) error {
	mod, err := modules.PrepareRender(m.Path, m.Global, ed.ValuesFile)
	if err != nil {
		return fmt.Errorf("edition %s: %w", ed.Name, err)
	}

	var failures []error

	for _, profile := range append([]renderpipeline.Scenario{{Name: "default"}}, m.GlobalProfiles...) {
		dir := out
		vals := mod.GetValues()

		if len(m.GlobalProfiles) > 0 {
			dir = filepath.Join(dir, profile.Name)
			vals = profile.ApplyValues(vals)
		}

		files, err := mod.RenderFiles(ctx, vals, profile.Values != nil)
		if err == nil {
			err = writeFiles(dir, files)
		}

		if err != nil {
			failures = append(failures, fmt.Errorf("edition %s profile %s: %w", ed.Name, profile.Name, err))
		}
	}

	return errors.Join(failures...)
}

// Overlap filesystem writes with Helm work. A single writer preserves
// publication order and backpressure bounds the number of live variants.
// Wait for the final write before publishing coverage, even on cancellation.
func renderMatrix(ctx context.Context, m renderpipeline.Module, ed renderpipeline.Edition, opts renderpipeline.Options, write func(string, map[string]string) error) (renderpipeline.Report, error) {
	return publishMatrix(ed, func(send func(string, map[string]string) error) (renderpipeline.Report, error) {
		return m.RunManifests(ctx, ed, opts, send)
	}, write)
}

// CombinedEdition shares the inventory workers and the bounded YAML writer.
// A fallback starts only after all speculative writes have finished.
func CombinedEdition(ctx context.Context, m renderpipeline.Module, ed renderpipeline.Edition, opts renderpipeline.Options, out string, collect renderpipeline.Consume) (renderpipeline.Report, error, error) {
	var (
		inv    renderpipeline.Report
		invErr error
		shared *renderpipeline.Report
	)

	write := func(id string, files map[string]string) error { return writeFiles(filepath.Join(out, id), files) }
	report, err := publishMatrix(ed, func(send func(string, map[string]string) error) (renderpipeline.Report, error) {
		inv, shared, invErr = m.RunCombined(ctx, ed, opts, collect, send)
		if shared == nil {
			return renderpipeline.Report{}, nil
		}

		// The inventory caller reports the shared coverage error once.
		return *shared, nil
	}, write)

	if invErr != nil {
		invErr = fmt.Errorf("combined edition %s: %w", ed.Name, invErr)
	}

	if shared == nil {
		if cleanupErr := os.RemoveAll(out); cleanupErr != nil {
			return inv, invErr, fmt.Errorf("clear incomplete manifests: %w", cleanupErr)
		}

		if ctx.Err() != nil {
			return inv, invErr, ctx.Err()
		}

		opts.TrackImages = false
		report, err = renderMatrix(ctx, m, ed, opts, write)
	}

	return inv, invErr, errors.Join(err, renderpipeline.WriteJSON(filepath.Join(out, "coverage.json"), report))
}

func publishMatrix(ed renderpipeline.Edition, run func(func(string, map[string]string) error) (renderpipeline.Report, error), write func(string, map[string]string) error) (renderpipeline.Report, error) {
	type output struct {
		id    string
		files map[string]string
	}

	queue := make(chan output, 1)
	done := make(chan struct{})
	failed := map[string]error{}

	go func() {
		defer close(done)

		for job := range queue {
			if err := write(job.id, job.files); err != nil {
				failed[job.id] = err
			}
		}
	}()

	report, err := run(func(id string, files map[string]string) error {
		queue <- output{id, files}
		return nil
	})

	close(queue)
	<-done

	if len(failed) > 0 {
		report.Complete = false
	}

	var failures []error
	if err != nil && (len(failed) == 0 || !errors.Is(err, renderpipeline.ErrIncompleteCoverage)) {
		failures = append(failures, err)
	}

	for i, a := range report.Attempts {
		if failure := failed[a.ID]; failure != nil {
			report.Attempts[i].Error = "processing failed"

			failures = append(failures, fmt.Errorf("%s/%s: %w", ed.Name, a.ID, failure))
		}
	}

	return report, errors.Join(failures...)
}

func writeFiles(targetDir string, files map[string]string) error {
	dirs := make(map[string]bool)

	for path, content := range files {
		if strings.TrimSpace(content) == "" {
			continue
		}

		if !filepath.IsLocal(path) {
			return fmt.Errorf("invalid manifest path %q", path)
		}

		target := filepath.Join(targetDir, path)

		dir := filepath.Dir(target)
		if !dirs[dir] {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return fmt.Errorf("create manifest directory: %w", err)
			}

			dirs[dir] = true
		}

		// WriteString avoids copying a large cached manifest into a byte
		// slice on every variant.
		file, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
		if err != nil {
			return fmt.Errorf("open manifest: %w", err)
		}

		_, err = file.WriteString(content)
		if err := errors.Join(err, file.Close()); err != nil {
			return fmt.Errorf("write manifest: %w", err)
		}
	}

	return nil
}
