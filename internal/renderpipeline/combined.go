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
	"errors"
	"iter"
	"reflect"

	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/modules/values"
)

// A nil manifest report asks the caller to discard speculative YAML and
// run the ordinary manifest renderer. The inventory report is independent.
func (m Module) RunCombined(ctx context.Context, ed Edition, opts Options, collect Consume, write func(string, map[string]string) error) (Report, *Report, error) {
	stream := &manifestStream{write: write}
	opts.TrackImages = true

	inv, err := m.run(ctx, ed, opts, inventoryObjects, stream, func(v Result, _ *render.FilePlan) error { return collect(v) })
	if !stream.ready || err != nil && !errors.Is(err, ErrIncompleteCoverage) {
		return inv, nil, err
	}

	for _, b := range inv.Coverage.Branches {
		if b.Then && !stream.kept[b.ThenVariant] || b.Else && !stream.kept[b.ElseVariant] {
			return inv, nil, err
		}
	}

	stream.report.Coverage = inv.Coverage
	stream.report.Complete = inv.Complete

	return inv, &stream.report, err
}

type manifestStream struct {
	report  Report
	cache   *render.FileCache
	encoder modules.ManifestEncoder
	kept    map[string]bool
	write   func(string, map[string]string) error
	next    func() (Variant, bool)
	pending Variant
	ready   bool
}

// Follow the ordinary YAML plan as an ordered subsequence. Inventory has
// extra axes and web combinations. A different prefix, target or witness
// invalidates sharing instead of silently dropping a manifest.
func (s *manifestStream) start(ctx context.Context, m Module, ed Edition, opts Options, base chartutil.Values, chart string, tracker *coverage.Tracker, cache *render.FileCache) func() {
	if !cache.CanReuseProbes() || tracker == nil {
		return func() {}
	}

	plain, err := render.Prepare(ctx, chart, false)
	if err != nil {
		return func() {}
	}

	s.report.Reused = map[string]string{}
	hooks := planHooks{globals: m.GlobalProfiles, reused: s.report.Reused, reuseWeb: plain.CanReuseWebProfile(), unused: func(paths [][]string) [][]string {
		s.report.ExcludedAxes = plain.UnusedAxes(values.ModuleCamelName(m.Name), paths)
		return s.report.ExcludedAxes
	}}

	seq, strategy, err := plan(m.Path, m.Name, ed.Name, ed.ValuesFile, base, opts.Limit, opts.Scenarios, tracker, hooks)
	if err != nil {
		return func() {}
	}

	s.report.Strategy = strategy

	s.cache = cache.ShareManifests(plain)
	if s.cache == nil {
		return func() {}
	}

	s.kept = map[string]bool{}
	next, stop := iter.Pull(seq)
	s.next = next
	s.ready = true

	return stop
}

func (s *manifestStream) match(v Variant) {
	if !s.ready {
		return
	}

	if s.pending.ID == "" {
		candidate, ok := s.next()
		if !ok {
			return
		}

		s.pending = candidate
	}

	if s.pending.ID != v.ID {
		return
	}

	if !reflect.DeepEqual(s.pending, v) {
		s.ready = false
		return
	}

	s.kept[v.ID] = true
	s.report.Attempts = append(s.report.Attempts, Attempt{ID: v.ID})
	s.pending = Variant{}
}

func (s *manifestStream) finish() {
	if !s.ready {
		return
	}

	_, more := s.next()
	s.ready = !more && s.pending.ID == ""
}

func (s *manifestStream) emit(v Result) {
	if !s.ready || !s.kept[v.ID] {
		return
	}

	_, p := s.cache.Select(v.Values, v.APIVersions)

	files, err := s.encoder.Files(p.ForEncoding(v.Objects, v.Images))
	if err == nil {
		p.Merge(files)
		err = s.write(v.ID, files)
	}

	if err != nil {
		s.ready = false
	}
}
