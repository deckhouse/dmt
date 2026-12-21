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

// Package coverage probes Helm branches in an isolated copy of the chart.
package coverage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template/parse"

	"github.com/deckhouse/dmt/internal/modules/render"
)

// Branch records whether each arm was reached in at least one successful probe.
type Branch struct {
	HasElse         bool   `json:"-"`
	ThenUnreachable string `json:"thenUnreachable,omitempty"`
	ElseUnreachable string `json:"elseUnreachable,omitempty"`
	File            string `json:"file"`
	Line            int    `json:"line"`
	Offset          int    `json:"offset"`
	Kind            string `json:"kind"`
	Then            bool   `json:"then"`
	Else            bool   `json:"else"`
	ThenVariant     string `json:"thenVariant,omitempty"`
	ElseVariant     string `json:"elseVariant,omitempty"`
}

// Condition keeps the original predicate for scenario planning. It must not be
// included in reports because its literals may contain sensitive data.
type Condition struct {
	guardIntact        bool
	thenFail, elseFail string
	// ExhaustiveEnum indicates an else outcome requiring an out-of-schema input.
	ExhaustiveEnum bool
	helper         string
	scoped         bool
	// Parent is the enclosing branch index (-1 at the template root).
	Parent     int
	ParentThen bool
	File       string
	Offset     int
	Pipe       *parse.PipeNode
	Kind       string
}

// Tracker accumulates branch evidence across variants of one module edition.
type Tracker struct {
	lint          bool
	allowReuse    bool
	directHelpers map[string]bool
	projection    *probeProjection
	snapshotMu    sync.Mutex
	snapshot      *render.Snapshot
	helpers       map[string]bool
	redirects     int
	dir           string
	branches      []Branch
	conditions    []Condition
	unknown       []string
	observed      bool
	hitOutcomes   int
	excluded      int
	failed        bool
}

// nelm renders deeper templates first, then reverse alphabetical order.
// The last template reads the same Release map that Helm passes to the chart.
// No probe output or extra values are used in the actual manifest render.
const output = "templates/!dmt-coverage.yaml"
const summary = `apiVersion: v1
kind: ConfigMap
metadata:
  name: dmt-coverage
data:
  hits: {{ keys (default dict .Release.dmtCoverage) | join "," | quote }}
`

// Helpers may receive a list, string or private context via include. Never
// assume $ is a root chart context. A detached trace contributes no hits.
const initTrace = `{{$dmtTrace := dict}}{{$dmtRoot := $}}{{if and (kindIs "slice" $) (gt (len $) 0)}}{{$dmtRoot = index $ 0}}{{end}}{{if and (kindIs "map" $dmtRoot) (typeIs "map[string]interface {}" $dmtRoot.Release)}}{{if not (hasKey $dmtRoot.Release "dmtCoverage")}}{{$_ := set $dmtRoot.Release "dmtCoverage" (dict)}}{{end}}{{$dmtTrace = $dmtRoot.Release.dmtCoverage}}{{end}}`

// New creates a probe chart. The caller must Close it after the final observation.
func New(modulePath string) (*Tracker, error) {
	return newTracker(context.Background(), modulePath, false, nil, false)
}

// NewForMatrix requires a successful strict render before every observation.
// The probe can then discard manifest text before nelm decodes it a second time.
func NewForMatrix(ctx context.Context, modulePath string, cache *render.FileCache) (*Tracker, error) {
	return newTracker(ctx, modulePath, true, cache, false)
}

// NewForLint tags direct fail calls only in the isolated diagnostic chart.
func NewForLint(ctx context.Context, modulePath string) (*Tracker, error) {
	return newTracker(ctx, modulePath, true, nil, true)
}

func newTracker(ctx context.Context, modulePath string, discard bool, cache *render.FileCache, lint bool) (*Tracker, error) {
	files, err := render.LoadChartFiles(ctx, modulePath)
	if err != nil {
		return nil, fmt.Errorf("read chart for coverage: %w", err)
	}

	dir, err := os.MkdirTemp("", "dmt-coverage-*")
	if err != nil {
		return nil, fmt.Errorf("create coverage directory: %w", err)
	}

	t := &Tracker{lint: lint, dir: dir, allowReuse: discard && cache.CanReuseProbes(), branches: []Branch{}, unknown: []string{}}

	// Collect definitions before editing calls, including forward references.
	t.helpers = map[string]bool{}
	t.directHelpers = map[string]bool{}
	parsed := make(map[string]map[string]*parse.Tree)

	for _, f := range files {
		if !strings.HasPrefix(f.Name, "templates/") {
			continue
		}

		parsed[f.Name] = parseModuleTemplates(f.Name, f.Data)
		for name, tree := range parsed[f.Name] {
			if name != f.Name {
				t.helpers[name] = t.helpers[name] || needsTrace(tree.Root)
			}
		}
	}

	for _, f := range files {
		// Files have already been filtered, including tracked Git exceptions.
		if f.Name == ".gitignore" || f.Name == ".helmignore" {
			continue
		}

		if !filepath.IsLocal(f.Name) || f.Name == output {
			_ = t.Close()
			return nil, errors.New("invalid or reserved coverage chart path")
		}

		data := f.Data
		if cache.OmittedHelper(f.Name) {
			data = nil
		} else if strings.HasPrefix(f.Name, "templates/") {
			if f.Name < output && strings.Count(f.Name, "/") == 1 {
				t.unknown = append(t.unknown, f.Name)
			}

			data = t.instrument(f.Name, data, parsed[f.Name], discard, cache.IndependentLeaf(f.Name))
		}

		if err := t.write(f.Name, data); err != nil {
			_ = t.Close()
			return nil, err
		}
	}

	if err := t.write(output, []byte(summary)); err != nil {
		_ = t.Close()
		return nil, err
	}

	return t, nil
}

func (t *Tracker) write(name string, data []byte) error {
	path := filepath.Join(t.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create probe directory: %w", err)
	}

	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("write probe: %w", err)
	}

	return nil
}

func (t *Tracker) Close() error {
	if err := os.RemoveAll(t.dir); err != nil {
		return fmt.Errorf("remove coverage chart: %w", err)
	}

	return nil
}

func parseModuleTemplates(file string, data []byte) map[string]*parse.Tree {
	tree := parse.New(file)
	tree.Mode = parse.SkipFuncCheck

	trees := map[string]*parse.Tree{}
	if _, err := tree.Parse(string(data), "{{", "}}", trees); err != nil || strings.Contains(string(data), "$dmtTrace") ||
		strings.Contains(string(data), "$dmtRoot") || strings.Contains(string(data), "$_dmtHit") || strings.Contains(string(data), "dmtCoverage") {
		return nil
	}

	return trees
}

// A leaf helper has no outcomes to record. Keep wrappers for callers too:
// even a branchless include can pass a scalar to a helper with branches.
func needsTrace(root *parse.ListNode) bool {
	for _, node := range root.Nodes {
		switch n := node.(type) {
		case *parse.TextNode:
			continue
		case *parse.ActionNode:
			if strings.Contains(n.String(), "include") {
				return true
			}
		default:
			return true
		}
	}

	return false
}

func (t *Tracker) instrument(file string, data []byte, trees map[string]*parse.Tree, discard, independent bool) []byte {
	if trees == nil {
		t.unknown = append(t.unknown, file)
		return data
	}

	before := len(t.branches) + t.redirects
	discard = discard && !strings.HasPrefix(filepath.Base(file), "_") && !strings.HasSuffix(file, "NOTES.txt")

	body := "__dmt_manifest." + file
	if _, exists := t.helpers[body]; exists {
		discard = false
	}

	var result strings.Builder

	for _, name := range slices.Sorted(maps.Keys(trees)) {
		root := trees[name].Root
		start := len(t.branches) + t.redirects
		// A partial may run only when its caller enters a branch.
		helper := name
		if name == file && discard {
			helper = ""
		} else if name == "" {
			t.allowReuse = false
		}

		t.walk(file, root, -1, false, helper)

		// Every probe follows a successful strict render. Avoid allocating
		// discarded output for an isolated file with no coverage events.
		if discard && independent && name == file && len(trees) == 1 && start == len(t.branches)+t.redirects {
			return nil
		}

		if name == file && discard {
			fmt.Fprintf(&result, "{{define %q}}", body)
		} else if name != file {
			fmt.Fprintf(&result, "{{define %q}}", name)
		}

		if start != len(t.branches)+t.redirects {
			result.WriteString(initTrace)
		}

		result.WriteString(root.String())

		if name == file && discard {
			// A checksum or another helper can include this file by path. In that
			// case Template.Name still identifies the caller and it needs the text.
			fmt.Fprintf(&result, `{{end}}{{if and (kindIs "map" .) (kindIs "map" .Template) (eq .Template.Name (print .Template.BasePath %q))}}{{$_ := include %q .}}{{else}}{{template %q .}}{{end}}`, strings.TrimPrefix(file, "templates"), body, body)
		} else if name != file {
			result.WriteString("{{end}}")

			if !t.helpers[name] {
				continue
			}

			// A list with one element preserves dot even for nil, false and zero.
			// Restore $ as well, so the helper sees exactly its original argument.
			fmt.Fprintf(&result, `{{define %q}}{{$dmtTrace := index . 0}}{{range list (index . 1)}}{{$ := .}}%s{{end}}{{end}}`, traceName(name), root.String())
		}
	}

	if !discard && before == len(t.branches)+t.redirects && len(trees) == 1 && trees[file] != nil {
		return data
	}

	return []byte(result.String())
}

func (t *Tracker) walk(file string, list *parse.ListNode, parent int, parentThen bool, helper string) {
	scoped := parent >= 0 && (t.conditions[parent].scoped || (parentThen && t.conditions[parent].Kind != "if"))

	intact := true

	for _, node := range list.Nodes {
		var (
			branch *parse.BranchNode
			kind   string
		)

		switch n := node.(type) {
		case *parse.IfNode:
			branch, kind = &n.BranchNode, "if"
		case *parse.RangeNode:
			branch, kind = &n.BranchNode, "range"
		case *parse.WithNode:
			branch, kind = &n.BranchNode, "with"
		case *parse.TextNode:
			// Parsing consumes whitespace trimmed by {{-. When the preceding
			// literal ends with a brace, serializing the AST can produce "{{{".
			// Preserve the character as an action so the next delimiter stays valid.
			if len(n.Text) > 0 && n.Text[len(n.Text)-1] == '{' {
				n.Text = append(n.Text[:len(n.Text)-1], `{{"{"}}`...)
			}

			continue
		case *parse.ActionNode:
			args := commandArgs(n.Pipe)
			if len(n.Pipe.Decl) != 1 || n.Pipe.IsAssign || len(args) != 1 || args[0].String() != "list" {
				intact = false
			}

			t.checkDynamic(file, n.Pipe, parent < 0 && helper == "")

			continue
		case *parse.TemplateNode:
			intact = false

			t.checkDynamic(file, n.Pipe, false)

			continue
		default:
			continue
		}

		t.checkDynamic(file, branch.Pipe, false)
		id := len(t.branches)
		t.branches = append(t.branches, Branch{HasElse: branch.ElseList != nil, File: file, Line: branch.Line, Offset: int(branch.Position()), Kind: kind})

		t.conditions = append(t.conditions, Condition{
			helper: helper, scoped: scoped, Parent: parent, ParentThen: parentThen,
			guardIntact: intact,
			File:        file, Offset: int(branch.Position()), Pipe: branch.Pipe, Kind: kind,
		})
		if t.lint {
			t.conditions[id].thenFail = tagFail(branch.List)
			t.conditions[id].elseFail = tagFail(branch.ElseList)
		}

		intact = false
		b := &t.branches[id]
		t.classify(b, t.conditions[id])

		if b.ThenUnreachable != "" {
			t.excluded++
		}

		if b.ElseUnreachable != "" {
			t.excluded++
		}

		if branch.ElseList == nil {
			branch.ElseList = &parse.ListNode{NodeType: parse.NodeList}
		}

		for side, body := range []*parse.ListNode{branch.List, branch.ElseList} {
			t.walk(file, body, id, side == 0, helper)

			hit := fmt.Sprintf(`{{$_dmtHit := set $dmtTrace "%d" true}}`, 2*id+side)
			body.Nodes = append([]parse.Node{&parse.TextNode{NodeType: parse.NodeText, Text: []byte(hit)}}, body.Nodes...)
		}
	}
}

func traceName(name string) string { return "__dmt_probe." + name }

// Pass the trace alongside a local helper's argument. Helpers may be called
// with scalars, for which there is no Release map available inside the body.
func (t *Tracker) redirectInclude(cmd *parse.CommandNode, direct bool) {
	if len(cmd.Args) != 3 {
		return
	}

	fn, ok := cmd.Args[0].(*parse.IdentifierNode)
	if !ok || fn.Ident != "include" {
		return
	}

	name, ok := cmd.Args[1].(*parse.StringNode)
	if !ok || !t.helpers[name.Text] {
		return
	}

	if t.allowReuse {
		previous, seen := t.directHelpers[name.Text]
		t.directHelpers[name.Text] = (!seen || previous) && direct && rootList(cmd.Args[2])
	}

	name.Text = traceName(name.Text)
	name.Quoted = strconv.Quote(name.Text)
	args := []parse.Node{parse.NewIdentifier("list"), &parse.VariableNode{NodeType: parse.NodeVariable, Ident: []string{"$dmtTrace"}}, cmd.Args[2]}
	cmd.Args[2] = &parse.PipeNode{NodeType: parse.NodePipe, Cmds: []*parse.CommandNode{{NodeType: parse.NodeCommand, Args: args}}}
	t.redirects++
}

func (t *Tracker) checkDynamic(file string, pipe *parse.PipeNode, direct bool) {
	if pipe == nil {
		return
	}

	for _, cmd := range pipe.Cmds {
		for _, arg := range cmd.Args {
			switch a := arg.(type) {
			case *parse.IdentifierNode:
				if a.Ident == "tpl" {
					t.unknown = append(t.unknown, fmt.Sprintf("%s:%d: tpl", file, pipe.Line))
				}
			case *parse.PipeNode:
				t.checkDynamic(file, a, false)
			}
		}

		t.redirectInclude(cmd, direct && cmd == pipe.Cmds[0])
	}
}

// Observe accumulates outcomes only after a successful, complete probe.
func (t *Tracker) Observe(ctx context.Context, namespace, releaseName string, vals map[string]any, extraAPIVersions []string) error {
	return t.ObserveVariant(ctx, namespace, releaseName, vals, extraAPIVersions, "")
}

// ObserveVariant records the first successful probe ID per outcome. Pass the
// planner's public variant ID, never a label containing raw override values.
func (t *Tracker) ObserveVariant(ctx context.Context, namespace, releaseName string, vals map[string]any, extraAPIVersions []string, variantID string) error {
	input, err := render.PrepareValues(vals)
	if err != nil {
		t.failed = true
		return errors.New("cannot prepare coverage values")
	}

	return t.ObservePrepared(ctx, namespace, releaseName, input, extraAPIVersions, variantID)
}

// ObservePrepared shares the serialized values of the successful main render.
func (t *Tracker) ObservePrepared(ctx context.Context, namespace, releaseName string, input *render.PreparedValues, extraAPIVersions []string, variantID string) error {
	return t.Record(t.Probe(ctx, namespace, releaseName, input, extraAPIVersions), variantID)
}

// Observation holds uncommitted evidence from one successful main render.
type Observation struct {
	expectedFail bool
	ticket       *probeTicket
	hits         string
	err          error
}

func (t *Tracker) saturated() bool {
	return len(t.branches) == 0 || (t.observed && t.hitOutcomes == 2*len(t.branches)-t.excluded)
}

func (t *Tracker) probeSnapshot(ctx context.Context) (*render.Snapshot, error) {
	t.snapshotMu.Lock()
	defer t.snapshotMu.Unlock()

	if t.snapshot == nil {
		snapshot, err := render.Prepare(ctx, t.dir, false)
		if err != nil {
			return nil, fmt.Errorf("prepare coverage probe: %w", err)
		}

		t.snapshot = snapshot
	}

	return t.snapshot, nil
}

// Probe can run concurrently with other probes in the same batch.
// Wait for the batch before recording any results or closing the tracker.
func (t *Tracker) Probe(ctx context.Context, namespace, releaseName string, input *render.PreparedValues, extraAPIVersions []string) Observation {
	return t.probe(ctx, namespace, releaseName, input, extraAPIVersions, "")
}

func (t *Tracker) probe(ctx context.Context, namespace, releaseName string, input *render.PreparedValues, extraAPIVersions []string, expected string) Observation {
	if t.saturated() {
		return Observation{}
	}

	snapshot, err := t.probeSnapshot(ctx)
	if err != nil {
		return Observation{err: err}
	}

	objects, err := render.Render(ctx, namespace, releaseName, render.Options{
		Snapshot: snapshot,
		Path:     t.dir, Prepared: input, ExtraAPIVersions: extraAPIVersions, Strict: true,
	})
	if err != nil {
		if expected != "" && strings.Contains(err.Error(), expected) {
			return Observation{expectedFail: true}
		}

		return Observation{err: errors.New("instrumented chart failed to render")}
	}

	for _, obj := range objects {
		if obj.FilePath != output {
			continue
		}

		data, _ := obj.Object["data"].(map[string]any)
		if hits, ok := data["hits"].(string); ok {
			return Observation{hits: hits}
		}

		break
	}

	return Observation{err: errors.New("missing coverage summary")}
}

// Record applies evidence in plan order. Ignore speculative probes after
// saturation, including errors the sequential execution would never see.
func (t *Tracker) Record(o Observation, variantID string) error {
	if !t.saturated() {
		if o.err != nil {
			t.failed = true
			return o.err
		}

		before := t.hitOutcomes
		if !t.recordHits(o.hits, variantID) {
			t.failed = true
			return errors.New("invalid branch probe")
		}

		if t.allowReuse && !t.failed && len(t.unknown) == 0 {
			if before != t.hitOutcomes || !t.observed {
				t.projection = t.remainingInputs()
			} else if t.projection != nil {
				t.projection.remember(o.ticket)
			}
		}
	}

	t.observed = true

	return nil
}

// Validate the full summary before attributing any outcomes to the variant.
func (t *Tracker) recordHits(hits, variantID string) bool {
	if hits == "" {
		return true
	}

	ids := make([]int, 0, strings.Count(hits, ",")+1)
	for token := range strings.SplitSeq(hits, ",") {
		id, err := strconv.Atoi(token)
		if err != nil || id < 0 || id/2 >= len(t.branches) {
			return false
		}

		ids = append(ids, id)
	}

	for _, id := range ids {
		b := &t.branches[id/2]
		if id%2 == 0 {
			if !b.Then {
				b.Then, b.ThenVariant = true, variantID
				t.hitOutcomes++
			}
		} else if !b.Else {
			b.Else, b.ElseVariant = true, variantID
			t.hitOutcomes++
		}
	}

	return true
}

// Complete requires every reachable outcome and no unmeasured regions.
func (t *Tracker) Complete() bool {
	if !t.observed || t.failed || len(t.unknown) != 0 {
		return false
	}

	for _, b := range t.branches {
		if b.Needs(true) || b.Needs(false) {
			return false
		}
	}

	return true
}

type Summary struct {
	Status      string `json:"status"`
	Hit         int    `json:"hitOutcomes"`
	Total       int    `json:"totalOutcomes"`
	Unreachable int    `json:"unreachableOutcomes,omitempty"`
}

type Report struct {
	Summary
	Branches []Branch `json:"branches"`
	Unknown  []string `json:"unknown"`
}

// Report returns coverage without template contents or values.
func (t *Tracker) Report() Report {
	status := "incomplete"
	if t.Complete() {
		status = "complete"
	} else if !t.observed || t.failed || len(t.unknown) > 0 {
		status = "unknown"
	}

	summary := Summary{Status: status, Total: 2*len(t.branches) - t.excluded, Unreachable: t.excluded}
	for _, b := range t.branches {
		if b.Then {
			summary.Hit++
		}

		if b.Else {
			summary.Hit++
		}
	}

	return Report{Summary: summary, Branches: t.branches, Unknown: t.unknown}
}

// Conditions returns the parsed predicates in stable order for read-only use.
func (t *Tracker) Conditions() []Condition { return t.conditions }

// Hit reports whether a particular arm of a template branch has been executed.
func (t *Tracker) Hit(file string, offset int, then bool) bool {
	for _, b := range t.branches {
		if b.File == file && b.Offset == offset {
			if then {
				return b.Then
			}

			return b.Else
		}
	}

	return false
}

// HitAt uses the shared order of Conditions and branches.
func (t *Tracker) HitAt(index int, then bool) bool {
	if then {
		return t.branches[index].Then
	}

	return t.branches[index].Else
}

// Needs reports whether an outcome remains a target for generation.
func (t *Tracker) Needs(index int, then bool) bool { return t.branches[index].Needs(then) }

func (t *Tracker) Hits() int      { return t.hitOutcomes }
func (o Observation) Valid() bool { return o.err == nil }
