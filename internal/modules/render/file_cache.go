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

package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"text/template/parse"

	"github.com/werf/nelm/v2/pkg/resource/spec"
)

// FileCache stores per-file projections during schema sweeps and the
// most recent independent results outside those sweeps.
// Empty results are cacheable. The cache belongs to one module edition.
type FileCache struct {
	source          *Snapshot
	baseFiles       []cachedTemplate
	groups          map[int]inputGroup
	profileActive   bool
	completeProfile bool
	inventorySource *Snapshot
	profileEligible map[string]bool
	profileCount    int
	profileSize     int
	snapshot        *Snapshot
	files           []cachedTemplate
	leaves          map[string]bool
	omitted         map[string]bool
	monitoring      bool
	deterministic   bool
	restoreImages   bool
}

type cachedTemplate struct {
	retained   int
	group      inputGroup
	projection map[[sha256.Size]byte]*fileResult
	index      int
	fields     [][]string
	apis       bool
	last       *fileResult
	previous   *fileResult
}

type fileResult struct {
	key     [sha256.Size]byte
	text    string
	objects []Object
	size    int
}

// FilePlan belongs to a single worker. Read the cache during the batch,
// then merge successful renders serially in the original plan order.
type FilePlan struct {
	producers []*FilePlan
	assembled bool
	cache     *FileCache
	keys      [][sha256.Size]byte
	hits      []*fileResult
}

func (s *Snapshot) NewFileCache() *FileCache {
	c := &FileCache{source: s, snapshot: s, leaves: make(map[string]bool), omitted: make(map[string]bool)}

	deps := s.dependencies(c.omitted)
	if len(c.omitted) > 0 {
		clone := *s
		clone.files = slices.Clone(s.files)
		c.snapshot = &clone
	}

	for i, f := range s.files {
		if c.omitted[f.Name] {
			blank := *f
			blank.Data = nil
			c.snapshot.files[i] = &blank

			continue
		}

		if d := deps[f.Name]; d != nil {
			c.monitoring = c.monitoring || d.monitoring

			if len(d.calls) == 0 {
				c.leaves[f.Name] = true
			}

			item := cachedTemplate{index: i, apis: d.apis}
			for field := range d.values {
				item.fields = append(item.fields, strings.Split(field, "."))
			}

			c.files = append(c.files, item)
		}
	}

	if s.canMemoizeIncludes() {
		c.deterministic = true
		c.memoizeChecksums()
	}

	return c
}

// NewInventoryCache analyzes the same untraced chart used by coverage.
// Initially skip only independent leaves. StartProfile can also cache
// reviewed callers of local helpers with no image tracing effects.
func (s *Snapshot) NewInventoryCache() *FileCache {
	source, trace := s.untraced()
	if source == nil {
		return nil
	}

	plain := *source
	plain.files = slices.Clone(source.files)

	cache := plain.NewFileCache()
	if !cache.deterministic {
		return nil
	}

	// Replay requires stable template inputs and no separately rendered rules.
	if !source.hasRuleTemplates() {
		cache.inventorySource = source
	}

	cache.files = slices.DeleteFunc(cache.files, func(f cachedTemplate) bool {
		return !cache.leaves[s.files[f.index].Name]
	})
	if trace >= 0 {
		cache.snapshot.trace = true
		cache.snapshot.files[trace] = s.files[trace]
	}

	return cache
}

// ProjectionSource returns an untraced chart for static analysis only.
// Rendering still uses the original image-tracing snapshot.
func (s *Snapshot) ProjectionSource() *Snapshot {
	plain, _ := s.untraced()
	return plain
}

func (s *Snapshot) untraced() (*Snapshot, int) {
	plain := *s

	trace := -1
	if s.trace {
		for i, f := range s.files {
			if f.Name == "templates/"+imageStubFile {
				return nil, -1
			}

			if f.Name == "templates/"+imageTraceFile && bytes.Equal(f.Data, inventoryStub) {
				trace = i
			}
		}

		if trace < 0 {
			return nil, -1
		}

		plain.trace = false
		plain.files = slices.Clone(s.files)
		stub := *s.files[trace]
		stub.Name, stub.Data = "templates/"+imageStubFile, imageStubTemplate
		plain.files[trace] = &stub
	}

	return &plain, trace
}

// InventorySource returns the analyzed chart only when inventory can
// replay observations without re-evaluating the variant's raw inputs.
func (c *FileCache) InventorySource() *Snapshot {
	if c == nil {
		return nil
	}

	return c.inventorySource
}

// StartProfile extends the inventory cache for an automatic schema sweep.
// The caller must finish all pending batches before changing profiles and
// supply TemplateAxes for the full schema. Pass nil before arbitrary inputs.
func (c *FileCache) StartProfile(module string, axes map[string][][]string) {
	if c.InventorySource() == nil {
		return
	}

	n := len(c.files) - c.profileCount
	clear(c.files[n:])
	c.files = c.files[:n]
	c.profileCount, c.profileSize = 0, 0

	if len(axes) == 0 || module == "" || module == "global" {
		return
	}

	if c.profileEligible == nil {
		c.profileEligible = c.inventorySource.profileFiles()
	}

	for i, file := range c.snapshot.files {
		if !c.profileEligible[file.Name] {
			continue
		}

		used, ok := axes[file.Name]
		if !ok || c.leaves[file.Name] {
			continue
		}

		item := cachedTemplate{index: i, projection: make(map[[sha256.Size]byte]*fileResult)}
		for _, p := range used {
			item.fields = append(item.fields, append([]string{module}, p...))
		}

		c.files = append(c.files, item)
		c.profileCount++
	}
}

// MergeObjects restores read-only inventory objects. Collectors inspect the
// complete set, including cached objects, for each variant. Latest leaf
// results and profile projections share one serialized JSON size budget.
func (p *FilePlan) MergeObjects(objects []Object, namespace string) []Object {
	if p == nil {
		return objects
	}

	budget := (1 << 20) - p.cache.profileSize
	fresh := objects

	for i := range p.cache.files {
		f := &p.cache.files[i]

		result := p.hits[i]
		if result != nil {
			objects = append(objects, result.objects...)
		} else {
			name := p.cache.snapshot.files[f.index].Name
			result = &fileResult{key: p.keys[i]}

			for _, obj := range fresh {
				if obj.FilePath == name {
					result.objects = append(result.objects, obj)
				}
			}

			if len(result.objects) > 0 {
				data, err := json.Marshal(result.objects)
				if err != nil || len(data) > budget {
					f.last = nil
					continue
				}

				result.size = len(data)
			}
		}

		if f.projection != nil {
			// A batch can observe the same miss in several workers.
			// Bound empty entries as well as serialized object bytes.
			if len(f.projection) < 32 && f.projection[result.key] == nil && result.size <= budget {
				f.projection[result.key] = result
				p.cache.profileSize += result.size
				budget -= result.size
			}

			continue
		}

		f.last = nil
		if result.size <= budget {
			f.last = result
			budget -= result.size
		}
	}

	if len(objects) != len(fresh) {
		sortInventory(objects, namespace)
	}

	return objects
}

// Restore nelm's resource order after merging hits. In particular,
// aggregates and their contributing ClusterRoles appear in this order in
// user-authz.json. Avoid copying annotations, labels or entire manifests.
func sortInventory(objects []Object, namespace string) {
	items := make([]spec.ResourceSpec, len(objects))

	meta := make([]spec.ResourceMeta, len(objects))
	for i, obj := range objects {
		ns := obj.GetNamespace()
		if ns == namespace {
			ns = ""
		}

		meta[i] = spec.ResourceMeta{GroupVersionKind: obj.GroupVersionKind(), Name: obj.GetName(), Namespace: ns, FilePath: obj.FilePath}
		items[i] = spec.ResourceSpec{ResourceMeta: &meta[i], Unstruct: obj.Unstructured}
	}

	sort.SliceStable(items, func(i, j int) bool {
		return spec.ResourceSpecSortHandler(&items[i], &items[j])
	})

	for i, item := range items {
		objects[i] = Object{FilePath: item.FilePath, Unstructured: item.Unstruct}
	}
}

// CanReuseProbes requires a chart without opaque helpers, mutable inputs
// or functions whose results vary between identical renders.
func (c *FileCache) CanReuseProbes() bool { return c != nil && c.deterministic }

// HasMonitoring identifies large profile-dependent dashboard and rule outputs.
func (c *FileCache) HasMonitoring() bool { return c.monitoring }

// OmittedHelper keeps the coverage chart in sync with the strict render.
func (c *FileCache) OmittedHelper(name string) bool {
	return c != nil && c.omitted[name]
}

// IndependentLeaf reports whether a manifest has no callers, side effects
// or calls to unreviewed helpers. The coverage probe still needs to check
// for branches in the manifest itself.
func (c *FileCache) IndependentLeaf(name string) bool {
	return c != nil && c.leaves[name]
}

// Preserve missing versus null and malformed intermediate values, which
// can cause execution errors even when the final field would be absent.
func (f *cachedTemplate) key(values map[string]any, apis []string) ([sha256.Size]byte, error) {
	if len(f.fields) == 0 && !f.apis && len(f.group.fields) == 0 && len(f.group.branches) == 0 {
		return [sha256.Size]byte{}, nil
	}

	args := make([]any, 0, (len(f.fields)+len(f.group.fields))*2+len(f.group.branches)+1)
	if f.apis {
		args = append(args, apis)
	}

	args = appendFields(args, values, f.fields)
	args = f.group.appendInputs(args, values)
	data, err := json.Marshal(args)

	return sha256.Sum256(data), err
}

func appendFields(args []any, values map[string]any, fields [][]string) []any {
	for _, field := range fields {
		var v any = values

		depth := 0

		for _, key := range field {
			obj, ok := v.(map[string]any)
			if !ok || obj == nil {
				depth = -depth - 1
				break
			}

			v, ok = obj[key]
			if !ok {
				break
			}

			depth++
		}

		args = append(args, depth, v)
	}

	return args
}

// Select returns a private file list on a hit. It never edits the chart,
// the original snapshot, or the coverage probe's separate snapshot.
func (c *FileCache) Select(values map[string]any, apis []string) (*Snapshot, *FilePlan) {
	if len(c.files) == 0 {
		return c.snapshot, nil
	}

	plan := &FilePlan{cache: c, keys: make([][sha256.Size]byte, len(c.files)), hits: make([]*fileResult, len(c.files))}

	s := c.snapshot
	for i := range c.files {
		f := &c.files[i]

		key, err := f.key(values, apis)
		if err != nil {
			return c.snapshot, nil
		}

		plan.keys[i] = key

		hit := f.last
		if f.projection != nil {
			hit = f.projection[key]
		}

		if hit == nil || hit.key != key {
			hit = f.previous
		}

		if hit == nil || hit.key != key {
			continue
		}

		plan.hits[i] = hit

		s = c.blank(s, f.index)
	}

	return s, plan
}

// Merge restores cached files and remembers newly encoded files. Never
// retain more than 8 MiB of manifest text across consecutive variants.
func (p *FilePlan) Merge(files map[string]string) {
	if p == nil {
		return
	}

	budget := (8 << 20) - p.cache.profileSize

	for i := range p.cache.files {
		f := &p.cache.files[i]
		name := p.cache.snapshot.files[f.index].Name

		result := p.hits[i]
		if result == nil {
			result = &fileResult{key: p.keys[i], text: files[name]}
			p.hits[i] = result
		} else if result.text != "" {
			files[name] = result.text
		}

		if f.projection != nil {
			// Do not let a large high-cardinality template displace the others.
			if len(f.projection) < 64 && f.projection[result.key] == nil && len(result.text) <= budget && (len(f.projection) == 0 || f.retained+len(result.text) <= 512<<10) {
				f.retained += len(result.text)
				f.projection[result.key] = result
				budget -= len(result.text)
				p.cache.profileSize += len(result.text)
			}

			continue
		}

		if f.last != nil && f.last.key != result.key {
			f.previous = f.last
		} else if f.previous != nil && f.previous.key == result.key {
			// Promoting a hit after an oversized miss leaves no older entry.
			f.previous = nil
		}

		f.last = nil
		if len(result.text) <= budget {
			f.last = result
			budget -= len(result.text)
		}
	}

	// Give latest results priority over older ones. A second dashboard
	// should never displace another manifest or double the cache budget.
	for i := range p.cache.files {
		f := &p.cache.files[i]
		if f.previous == nil {
			continue
		}

		size := len(f.previous.text)
		if size > 16<<10 || size > budget {
			f.previous = nil
			continue
		}

		budget -= size
	}
}

// A cache hit blanks the file. Keep definitions, referenced manifests and
// every transitive caller of an image helper available to Helm.
func (s *Snapshot) profileFiles() map[string]bool {
	eligible := map[string]bool{}
	calls := map[string][]string{}
	referenced := map[string]bool{}

	for _, f := range s.files {
		if !strings.HasPrefix(f.Name, "templates/") || f.Name == "templates/"+imageStubFile {
			continue
		}

		t := parse.New(f.Name)
		t.Mode = parse.SkipFuncCheck

		trees := map[string]*parse.Tree{}
		if _, err := t.Parse(string(f.Data), "{{", "}}", trees); err != nil {
			return nil
		}

		if len(trees) == 1 {
			eligible[f.Name] = true
		}

		for name, tr := range trees {
			templateCalls(tr.Root, func(call string) {
				referenced[call] = true
				calls[name] = append(calls[name], call)
			})
		}
	}

	for name := range eligible {
		if referenced[name] {
			delete(eligible, name)
			continue
		}

		pending := []string{name}
		seen := map[string]bool{}

		for len(pending) > 0 {
			id := pending[0]
			pending = pending[1:]

			if seen[id] {
				continue
			}

			seen[id] = true
			if strings.HasPrefix(id, "helm_lib_") && strings.Contains(id, "image") {
				delete(eligible, name)
				break
			}

			pending = append(pending, calls[id]...)
		}
	}

	return eligible
}
