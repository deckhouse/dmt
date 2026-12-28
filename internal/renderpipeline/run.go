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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/modules/values"
)

// ErrIncompleteCoverage is returned alone when collection succeeded but
// the caller required every template outcome to be confirmed.
var ErrIncompleteCoverage = errors.New("incomplete branch coverage")

type Options struct {
	// LintBase preserves the values of the original lint target, including -f.
	LintBase         map[string]any
	Adaptive         bool
	AutoProject      bool
	ProjectInventory bool
	// ReuseInventory opts into replaying successful inventory observations
	// in place of Consume for equivalent automatic matrix inputs.
	ReuseInventory  func(id, source string)
	Limit           int
	Scenarios       []Scenario
	RequireCoverage bool
	TrackImages     bool
}

type Attempt struct {
	GlobalProfile string `json:"-"`
	ID            string `json:"id"`
	Error         string `json:"error,omitempty"`
}

type Report struct {
	Adaptive     *AdaptiveStats    `json:"adaptive,omitempty"`
	Missing      []MissingOutcome  `json:"-"`
	Projection   *ProjectionReport `json:"projection,omitempty"`
	ExcludedAxes [][]string        `json:"excludedAxes,omitempty"`
	Reused       map[string]string `json:"reused,omitempty"`
	Strategy     string            `json:"strategy"`
	Attempts     []Attempt         `json:"attempts"`
	Coverage     coverage.Report   `json:"coverage"`
	Complete     bool              `json:"complete"`
}

type Result struct {
	GlobalProfile string
	ID, ChartPath string
	Objects       []render.Object
	Images        render.ImageIndex
	WebInterfaces map[string]string
	Values        map[string]any
	APIVersions   []string
}

type Consume func(Result) error

// Run uses real, uninstrumented objects for consumers. Probe failures never
// suppress these objects or count as evidence that a branch was covered.
func (m Module) Run(ctx context.Context, ed Edition, opts Options, consume Consume) (Report, error) {
	return m.run(ctx, ed, opts, fullObjects, nil, func(v Result, _ *render.FilePlan) error { return consume(v) })
}

// RunManifests can reuse serialized files because this consumer only needs
// the final YAML. Inventory and other object consumers always see full objects.
func (m Module) RunManifests(ctx context.Context, ed Edition, opts Options, write func(string, map[string]string) error) (Report, error) {
	var encoder modules.ManifestEncoder

	return m.run(ctx, ed, opts, manifests, nil, func(v Result, plan *render.FilePlan) error {
		files, err := encoder.Files(v.Objects)
		if err != nil {
			return fmt.Errorf("serialize manifests: %w", err)
		}

		plan.Merge(files)

		return write(v.ID, files)
	})
}

type outputMode uint8

const (
	fullObjects outputMode = iota
	manifests
	inventoryObjects
)

// RunInventory keeps all input axes and variant IDs. Consumers must treat
// objects as read-only.
func (m Module) RunInventory(ctx context.Context, ed Edition, opts Options, consume Consume) (Report, error) {
	return m.run(ctx, ed, opts, inventoryObjects, nil, func(v Result, _ *render.FilePlan) error { return consume(v) })
}

func (m Module) run(ctx context.Context, ed Edition, opts Options, mode outputMode, stream *manifestStream, consume func(Result, *render.FilePlan) error) (Report, error) {
	result := Report{Coverage: coverage.Report{Summary: coverage.Summary{Status: "unknown"}}}

	ns, err := modules.ModuleNamespace(m.Path)
	if err != nil {
		return result, fmt.Errorf("resolve namespace: %w", err)
	}

	base := opts.LintBase
	if base == nil {
		base, err = values.ComposeMatrixValues(m.Path, m.Name, m.Global, ed.ValuesFile)
		if err != nil {
			return result, fmt.Errorf("compose values: %w", err)
		}
	}

	chart, err := os.MkdirTemp("", "dmt-chart-*")
	if err != nil {
		return result, fmt.Errorf("create chart directory: %w", err)
	}
	defer os.RemoveAll(chart)

	if err := render.CopyChart(ctx, m.Path, chart); err != nil {
		return result, fmt.Errorf("copy chart: %w", err)
	}

	snapshot, err := render.Prepare(ctx, chart, opts.TrackImages)
	if err != nil {
		return result, fmt.Errorf("prepare matrix chart: %w", err)
	}

	var cache *render.FileCache
	if mode == inventoryObjects {
		cache = snapshot.NewInventoryCache()
	} else if mode == manifests && !opts.TrackImages {
		cache = snapshot.NewFileCache()
	}

	var (
		tracker  *coverage.Tracker
		probeErr error
	)
	if opts.LintBase != nil {
		tracker, probeErr = coverage.NewForLint(ctx, chart)
	} else {
		tracker, probeErr = coverage.NewForMatrix(ctx, chart, cache)
	}

	if probeErr == nil {
		defer tracker.Close()
	} else {
		result.Coverage.Unknown = []string{"could not instrument chart"}
	}

	result.Reused = make(map[string]string)

	renderer := matrixRenderer{
		namespace: ns, name: m.Name, chart: chart, snapshot: snapshot,
		tracker: tracker, cache: cache, trackImages: opts.TrackImages,
	}
	if opts.TrackImages {
		renderer.versioned = values.VersionedImages(m.Path)
	}

	var failures []error

	// Bound the number of live object sets even on large machines.
	width := min(4, runtime.GOMAXPROCS(0))
	// More workers pay off when most probes and static templates can
	// be skipped. Keep the smaller batch for opaque, memory-heavy charts.
	switch {
	case cache.InventorySource() != nil && opts.ReuseInventory != nil && cache.CanReuseProbes():
		width = min(runtime.GOMAXPROCS(0), 8)
	case cache.CanReuseProbes():
		width = min(runtime.GOMAXPROCS(0), 6)
	case mode == manifests:
		width = min(width, 3)
	}

	if snapshot.NeedsSerialRender() {
		width = 1
	}

	const maxPending = 64

	var replay *inventoryReplay

	pending := make([]pendingVariant, 0, width)
	active := 0
	flush := func() {
		// Consumers can mutate their chart copy. Wait for every worker,
		// then publish objects and coverage in the original plan order.
		for i, j := range renderer.batch(ctx, pending) {
			if ctx.Err() != nil {
				break
			}

			candidate := pending[i]
			id := candidate.ID

			a := Attempt{ID: id, GlobalProfile: candidate.GlobalProfile}

			if candidate.source != "" {
				opts.ReuseInventory(id, candidate.source)

				result.Attempts = append(result.Attempts, a)

				continue
			}

			if !j.failed && !j.plan.Resolve() {
				j = renderer.execute(ctx, candidate.Variant, nil, nil)
			}
			// Avoid persisting raw Helm errors which can contain Secret values.
			if j.failed {
				a.Error = "render failed"

				failures = append(failures, fmt.Errorf("%s/%s: render failed", ed.Name, id))
			} else {
				if mode == inventoryObjects {
					j.result.Objects = j.plan.MergeObjects(j.result.Objects, ns)
				}

				if err := consume(j.result, j.plan); err != nil {
					a.Error = "processing failed"

					failures = append(failures, fmt.Errorf("%s/%s: %w", ed.Name, id, err))
				}

				if stream != nil {
					stream.emit(j.result)
				}

				if tracker != nil {
					if err := tracker.Record(j.evidence, id); err != nil {
						probeErr = err

						if a.Error == "" {
							a.Error = "coverage unavailable"
						}
					}
				}
			}

			// The collector may interpret hosts using the profile domain
			// even when Helm emitted identical manifests.
			if a.Error == "" && candidate.reusable && !hasWebObjects(j.result.Objects) {
				replay.seen[candidate.key] = id
			}

			result.Attempts = append(result.Attempts, a)
		}

		clear(pending)
		pending = pending[:0]
		active = 0
	}

	hooks := planHooks{globals: m.GlobalProfiles, reused: result.Reused, flush: flush, lint: opts.LintBase != nil}
	if mode == inventoryObjects || hooks.lint {
		hooks.targets = make(targetTrace)
		if opts.Adaptive {
			hooks.adaptive = &adaptivePlan{}
		}
	}

	if cache != nil {
		hooks.warmProfile = cache.HasMonitoring()
	}

	if opts.AutoProject || opts.ProjectInventory {
		if mode == inventoryObjects && stream == nil && tracker != nil && !snapshot.NeedsSerialRender() && len(opts.Scenarios) == 0 && !opts.RequireCoverage {
			hooks.source = snapshot.ProjectionSource()
			hooks.projection = &ProjectionReport{}
			hooks.strict = opts.ProjectInventory
		} else if opts.ProjectInventory {
			return result, errors.New("projected inventory requires a deterministic chart with branch instrumentation and built-in profiles")
		}
	}

	if source := cache.InventorySource(); mode == inventoryObjects && source != nil && opts.ReuseInventory != nil && tracker != nil && len(opts.Scenarios) == 0 && len(m.GlobalProfiles) == 0 {
		replay = newInventoryReplay(source, values.ModuleCamelName(m.Name), stream)
		hooks.unused = replay.observeAxes
		hooks.profile = replay.profile
		hooks.source = source

		var axes map[string][][]string

		hooks.startProfile = func(key string, paths [][]string) {
			if paths == nil {
				cache.StartProfile(key, nil)
				return
			}

			if axes == nil {
				axes = source.TemplateAxes(key, paths)
			}

			cache.StartProfile(key, axes)
		}
	}

	if cache != nil && mode == manifests {
		if cache.CanReuseProbes() {
			hooks.startProfile = cache.StartManifestProfile
		}

		hooks.reuseWeb = snapshot.CanReuseWebProfile()
		hooks.unused = func(paths [][]string) [][]string {
			result.ExcludedAxes = snapshot.UnusedAxes(values.ModuleCamelName(m.Name), paths)
			return result.ExcludedAxes
		}
	}

	seq, strategy, err := plan(m.Path, m.Name, ed.Name, ed.ValuesFile, base, opts.Limit, opts.Scenarios, tracker, hooks)
	if err != nil {
		return result, err
	}

	result.Strategy = strategy
	if strategy == projectedStrategy {
		result.Projection = hooks.projection
	}

	if stream != nil {
		stop := stream.start(ctx, m, ed, opts, base, chart, tracker, cache)
		defer stop()
	}

	for v := range seq {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}

		if !safeSegment(v.ID) {
			return result, fmt.Errorf("invalid variant id %q", v.ID)
		}

		if stream != nil {
			stream.match(v)
		}

		candidate := replay.lookup(v)
		if candidate.source == "" {
			active++
		} else {
			// A replay needs only its ID and source. Keep all Helm workers
			// available for actual renders, and bound long runs of aliases.
			v = Variant{ID: v.ID}
		}

		pending = append(pending, pendingVariant{v, candidate})
		if active == width || len(pending) == maxPending {
			flush()
		}
	}

	flush()

	if ctx.Err() != nil {
		return result, ctx.Err()
	}

	if result.Projection != nil {
		if result.Projection.truncated {
			return result, errors.New("increase --matrix-limit to include all projected inventory targets")
		}

		if probeErr != nil {
			return result, errors.New("projected inventory coverage probe failed")
		}
	}

	if hooks.adaptive != nil && tracker != nil && probeErr == nil && !tracker.Complete() {
		err := renderer.extend(ctx, hooks.adaptive, base, &result, hooks.targets, func(v Result) error { return consume(v, nil) })
		if err != nil {
			failures = append(failures, fmt.Errorf("adaptive inventory: %w", err))
		}

		if ctx.Err() != nil {
			return result, ctx.Err()
		}
	}

	if hooks.lint && hooks.adaptive != nil && tracker != nil && probeErr == nil && !tracker.Complete() {
		renderer.negativeLint(ctx, hooks.adaptive, base, &result)

		if ctx.Err() != nil {
			return result, ctx.Err()
		}
	}

	if tracker != nil {
		result.Coverage = tracker.Report()
		if hooks.targets != nil && result.Coverage.Status == "incomplete" {
			result.Missing = hooks.targets.missing(result, tracker.Conditions())
		}

		if result.Projection != nil && result.Coverage.Status == "unknown" {
			return result, errors.New("cannot establish projected inventory coverage")
		}
	}

	if stream != nil {
		stream.finish()
	}

	result.Complete = probeErr == nil && len(failures) == 0 && tracker.Complete()
	if opts.RequireCoverage && len(failures) == 0 && !result.Complete {
		return result, fmt.Errorf("%s: %w", ed.Name, ErrIncompleteCoverage)
	}

	return result, errors.Join(failures...)
}

type matrixRenderer struct {
	namespace, name, chart string
	snapshot               *render.Snapshot
	cache                  *render.FileCache
	tracker                *coverage.Tracker
	trackImages            bool
	versioned              []string
}

type pendingVariant struct {
	Variant
	replayCandidate
}

type renderedVariant struct {
	result   Result
	plan     *render.FilePlan
	evidence coverage.Observation
	failed   bool
}

func (r matrixRenderer) batch(ctx context.Context, variants []pendingVariant) []renderedVariant {
	jobs := make([]renderedVariant, len(variants))

	var wg sync.WaitGroup

	batch := r.cache.ManifestBatch()

	for i, v := range variants {
		if v.source == "" {
			var (
				selected *render.Snapshot
				plan     *render.FilePlan
			)
			if batch != nil {
				selected, plan = batch.Select(v.Values, v.apiVersions())
			}

			wg.Go(func() { jobs[i] = r.execute(ctx, v.Variant, selected, plan) })
		}
	}

	wg.Wait()

	return jobs
}

func (r matrixRenderer) execute(ctx context.Context, v Variant, selected *render.Snapshot, plan *render.FilePlan) renderedVariant {
	apis := v.apiVersions()

	var images render.ImageIndex
	if r.trackImages {
		images = values.IndexImages(v.Values, r.name, r.versioned)
	}

	j := renderedVariant{result: Result{
		ID: v.ID, GlobalProfile: v.GlobalProfile, ChartPath: r.chart, Images: images, WebInterfaces: v.WebInterfaces,
		Values: v.Values, APIVersions: apis,
	}}

	input, err := render.PrepareValues(v.Values)

	j.plan = plan
	if err == nil && !plan.Assembled() {
		snapshot := r.snapshot
		if selected != nil {
			snapshot = selected
		} else if r.cache != nil {
			snapshot, j.plan = r.cache.Select(v.Values, apis)
		}

		j.result.Objects, err = render.Render(ctx, r.namespace, r.name, render.Options{
			Snapshot: snapshot, Images: images, Path: r.chart,
			Prepared: input, ExtraAPIVersions: apis, Strict: true,
		})
	}

	if err != nil {
		j.failed = true
	} else if r.tracker != nil {
		j.evidence = r.tracker.ProbeVariant(ctx, r.namespace, r.name, input, apis, v.Values)
	}

	return j
}

func OutputRoot(output, kind string) (string, error) {
	if output == "" {
		return "", nil
	}

	root, err := fsutils.ExpandDir(output)
	if err != nil {
		return "", fmt.Errorf("expand output path: %w", err)
	}

	root = filepath.Join(root, kind)

	if err := os.MkdirAll(root, 0755); err != nil {
		return "", fmt.Errorf("create output: %w", err)
	}

	return root, nil
}

// WriteJSON publishes only complete JSON documents.
func WriteJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create report directory: %w", err)
	}

	f, err := os.CreateTemp(filepath.Dir(path), ".report-*")
	if err != nil {
		return fmt.Errorf("create temporary report: %w", err)
	}
	defer os.Remove(f.Name())

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(value)

	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}

	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("publish report: %w", err)
	}

	return nil
}

func hasWebObjects(objects []render.Object) bool {
	for _, o := range objects {
		if o.GetKind() == "Ingress" || o.GetKind() == "HTTPRoute" {
			return true
		}
	}

	return false
}
