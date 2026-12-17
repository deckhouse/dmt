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
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"strings"
	"text/template/parse"
)

// A profile fixes global values, capabilities and all non-schema inputs.
// Fields read inside an if belong only to the selected arm. A missing or
// coalesced value cannot prove a branch dead, so retain both arms.
type inputGroup struct {
	fields   [][]string
	branches []inputBranch
}

type inputBranch struct {
	path    []string
	literal *string
	negate  bool
	yes, no inputGroup
}

func (b inputBranch) choose(values map[string]any) (bool, bool) {
	var value any = values
	for _, part := range b.path {
		obj, ok := value.(map[string]any)
		if !ok {
			return false, false
		}

		value = obj[part]
	}

	if b.literal != nil {
		v, ok := value.(string)
		return (v == *b.literal) != b.negate, ok
	}

	v, ok := value.(bool)

	return v != b.negate, ok
}

func (g inputGroup) appendInputs(args []any, values map[string]any) []any {
	args = appendFields(args, values, g.fields)
	for _, b := range g.branches {
		yes, known := b.choose(values)
		switch {
		case !known:
			args = append(args, nil)
			if b.path != nil {
				args = appendFields(args, values, [][]string{b.path})
			}

			args = b.yes.appendInputs(args, values)
			args = b.no.appendInputs(args, values)
		case yes:
			args = b.yes.appendInputs(append(args, true), values)
		default:
			args = b.no.appendInputs(append(args, false), values)
		}
	}

	return args
}

// Recognize only root-relative boolean tests and string comparisons.
// Never interpret Go template truthiness for maps, numbers or nil.
func branchTest(p *parse.PipeNode) (inputBranch, bool) {
	var b inputBranch
	if len(p.Cmds) != 1 || len(p.Decl) != 0 {
		return b, false
	}

	args := p.Cmds[0].Args
	switch {
	case len(args) == 1:
	case len(args) == 2 && args[0].String() == "not":
		b.negate = true
		args = args[1:]
	case len(args) == 3 && (args[0].String() == "eq" || args[0].String() == "ne"):
		literal, ok := args[2].(*parse.StringNode)
		if !ok {
			return b, false
		}

		b.literal = &literal.Text
		b.negate = args[0].String() == "ne"
		args = args[1:]
	default:
		return b, false
	}

	field, ok := args[0].(*parse.FieldNode)
	if !ok || len(field.Ident) < 3 || field.Ident[0] != "Values" {
		return b, false
	}

	b.path = field.Ident[1:]

	return b, true
}

type profileCompiler struct {
	usage axisUsage
	roots map[string]*parse.ListNode
}

// Includes inherit the guard of their call site. Inside a helper, with
// or range, dot may have changed, so keep its complete read set.
func (c profileCompiler) group(list *parse.ListNode, paths [][]string) (inputGroup, bool) {
	var g inputGroup
	if list == nil {
		return g, true
	}

	u := c.usage
	u.unused = slices.Clone(paths)
	seen := map[string]bool{}

	var pending []string

	call := func(name string) {
		if (u.local[name] || strings.HasPrefix(name, "templates/")) && !seen[name] {
			seen[name] = true
			pending = append(pending, name)
		}
	}

	for _, node := range list.Nodes {
		if cond, ok := node.(*parse.IfNode); ok {
			// A recognized predicate contributes its outcome. Other reads
			// of the same field are tracked independently. For a complex
			// predicate retain all reads, but still inspect nested guards.
			test, known := branchTest(cond.Pipe)
			if !known {
				if !u.walk(cond.Pipe, false) {
					return g, false
				}

				templateCalls(cond.Pipe, call)

				test = inputBranch{}
			}

			test.yes, ok = c.group(cond.List, paths)
			if !ok {
				return g, false
			}

			test.no, ok = c.group(cond.ElseList, paths)
			if !ok {
				return g, false
			}

			g.branches = append(g.branches, test)

			continue
		}

		if !u.walk(node, false) {
			return g, false
		}

		templateCalls(node, call)
	}

	for len(pending) > 0 {
		root := c.roots[pending[0]]
		pending = pending[1:]

		if root == nil || !u.walk(root, false) {
			return g, false
		}

		templateCalls(root, call)
	}

	for _, p := range paths {
		if len(u.unused) > 0 && slices.Equal(u.unused[0], p) {
			u.unused = u.unused[1:]
			continue
		}

		g.fields = append(g.fields, append([]string{u.key}, p...))
	}

	return g, true
}

// Compile once per edition. Files used by include must remain available
// to Helm even when their serialized manifest is already cached.
func (c *FileCache) manifestGroups(module string, paths [][]string) map[int]inputGroup {
	s := c.source

	compiler := profileCompiler{usage: axisUsage{key: module, memoize: true}, roots: map[string]*parse.ListNode{}}
	if !s.checkUsage(&compiler.usage) {
		return nil
	}

	candidates := map[int]string{}
	referenced := map[string]bool{}

	for i, f := range s.files {
		if !strings.HasPrefix(f.Name, "templates/") || f.Name == "templates/"+imageStubFile {
			continue
		}

		t := parse.New(f.Name)
		t.Mode = parse.SkipFuncCheck

		trees := map[string]*parse.Tree{}
		if _, err := t.Parse(string(f.Data), "{{", "}}", trees); err != nil {
			return nil
		}

		if len(trees) == 1 && !strings.HasPrefix(path.Base(f.Name), "_") && (strings.HasSuffix(f.Name, ".yaml") || strings.HasSuffix(f.Name, ".yml")) {
			candidates[i] = f.Name
		}

		for name, tr := range trees {
			compiler.roots[name] = tr.Root
			templateCalls(tr.Root, func(call string) { referenced[call] = true })
		}
	}

	groups := map[int]inputGroup{}

	var shared []int

	for i, name := range candidates {
		if referenced[name] {
			shared = append(shared, i)
			continue
		}

		g, ok := compiler.group(compiler.roots[name], paths)
		if !ok {
			continue
		}

		if compiler.usage.library {
			for _, p := range paths {
				switch p[0] {
				case "nodeSelector", "tolerations", "highAvailability":
					g.fields = append(g.fields, append([]string{module}, p...))
				}
			}
		}

		groups[i] = g
	}

	c.memoizePaths(shared)

	return groups
}

// A file included by path also runs as a standalone manifest. Render
// its exact text once inside Helm, before hashing or YAML normalization.
// checkUsage has ruled out Release readers, custom include contexts,
// mutations and caller-specific dependencies. Never modify the source
// snapshot used by coverage or inventory.
func (c *FileCache) memoizePaths(indices []int) {
	if len(indices) == 0 {
		return
	}

	clone := *c.snapshot

	clone.files = slices.Clone(clone.files)
	for _, i := range indices {
		f := *clone.files[i]
		f.Data = []byte(fmt.Sprintf(`{{define %[1]q}}%[2]s{{end}}{{if not (hasKey .Release %[1]q)}}{{$_ := set .Release %[1]q (include %[1]q .)}}{{end}}{{get .Release %[1]q}}`, "__dmt/"+f.Name, f.Data))
		clone.files[i] = &f
	}

	c.snapshot = &clone
}

// StartManifestProfile changes the cache namespace only between drained
// worker batches. Supply every varying schema path in a fixed order for
// this edition. Passing nil restores the ordinary cross-profile cache.
func (c *FileCache) StartManifestProfile(module string, paths [][]string) {
	if c.profileActive {
		c.files = c.baseFiles
		c.baseFiles = nil
		c.profileSize = 0
		c.profileActive = false
	}

	if len(paths) == 0 || module == "" || module == "global" || !c.deterministic || c.snapshot.trace {
		return
	}

	if c.groups == nil {
		for _, p := range paths {
			if len(p) == 0 {
				return
			}
		}

		c.groups = c.manifestGroups(module, paths)
	}

	if len(c.groups) == 0 {
		return
	}

	c.baseFiles = c.files
	c.files = nil
	c.profileActive = true
	// Release previous serialized results before allocating the new budget.
	for i := range c.baseFiles {
		f := &c.baseFiles[i]

		f.last, f.previous = nil, nil
		if _, ok := c.groups[f.index]; !ok {
			c.files = append(c.files, *f)
		}
	}

	c.completeProfile = true
	for i, file := range c.snapshot.files {
		if group, ok := c.groups[i]; ok {
			c.files = append(c.files, cachedTemplate{index: i, group: group, projection: make(map[[sha256.Size]byte]*fileResult)})
		} else if strings.HasPrefix(file.Name, "crds/") || (strings.HasPrefix(file.Name, "templates/") && !strings.HasPrefix(path.Base(file.Name), "_")) {
			c.completeProfile = false
		}
	}
}

// A batch is planned serially in publication order. Only the first worker
// for a cold (file, input) pair runs that template. Later workers can run
// concurrently because they consume the result only at publication time.
type ManifestBatch struct {
	cache *FileCache
	plans []*FilePlan
}

func (c *FileCache) ManifestBatch() *ManifestBatch {
	if c == nil || !c.profileActive {
		return nil
	}

	return &ManifestBatch{cache: c}
}

func (c *FileCache) blank(s *Snapshot, index int) *Snapshot {
	if s == c.snapshot {
		clone := *s
		clone.files = slices.Clone(s.files)
		s = &clone
	}

	file := *s.files[index]
	file.Data = nil
	s.files[index] = &file

	return s
}

func (b *ManifestBatch) Select(values map[string]any, apis []string) (*Snapshot, *FilePlan) {
	s, p := b.cache.Select(values, apis)
	if p == nil {
		return s, nil
	}

	p.assembled = b.cache.completeProfile
	for i, key := range p.keys {
		if p.hits[i] != nil {
			continue
		}

		var producer *FilePlan

		for _, prior := range b.plans {
			if prior.keys[i] == key {
				producer = prior
				break
			}
		}

		if producer == nil {
			p.assembled = false
			continue
		}

		if p.producers == nil {
			p.producers = make([]*FilePlan, len(p.keys))
		}

		p.producers[i] = producer
		s = b.cache.blank(s, b.cache.files[i].index)
	}

	b.plans = append(b.plans, p)

	return s, p
}

// Assembled indicates that all manifests have producers and the chart
// has no other executable outputs. Branch probes still run independently.
func (p *FilePlan) Assembled() bool { return p != nil && p.assembled }

// Resolve returns false if an earlier worker failed before Merge. Retry
// independently so an unrelated file failure cannot erase this variant.
func (p *FilePlan) Resolve() bool {
	if p == nil {
		return true
	}

	for i, producer := range p.producers {
		if producer == nil {
			continue
		}

		p.hits[i] = producer.hits[i]
		if p.hits[i] == nil {
			return false
		}
	}

	return true
}
