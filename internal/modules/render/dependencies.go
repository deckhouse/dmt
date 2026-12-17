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

	"sigs.k8s.io/yaml"
)

// Template dependencies are scoped to one immutable chart and release.
// A file is reusable only if its inputs are known, it cannot change the
// context and no other template can include its text by path.
type dependencies struct {
	values     map[string]bool
	apis       bool
	monitoring bool
	calls      []string
	dynamic    bool
	writes     bool
}

// These Deckhouse helpers pass the root through lists and local variables.
// Their behavior cannot be inferred from a simple field expression. Bind
// their contracts to the reviewed sources (deckhouse_lib_helm 1.72.31 and 1.72.49),
// never to a helper name or a version alone. Changed sources fall back to
// normal analysis. The monitoring helpers only evaluate tpl on *.tpl assets.
const (
	kindSource       = "968f045bb7a75cdd2568a24062a9ab8b6a42aecf52acf326b56633e257651bc1"
	proxySource      = "62a9ac8c88929d5b986f884e699eb1883395cbf10d5ccdbeb4f6b9181caeba12"
	labelsSource     = "d00ac46086049e585b3c8ea949245237924764463f1e42ae88901ee516a0e0e1"
	dashboardsSource = "949700485051804a2b7eed64cb4c25d481ec64c749ddb3a4da39666743933666"
	rulesSource      = "e4ead05ae3af2c521c40cb3dbbb4e7a1bccac7589eb1216d20a557d44efbd76f"
	resourcesSource  = "9f06cf4333f504e0361dbc175786a486ef7783f9a7271ffdc75ea777df34da85"
)

type templateGraph struct {
	defs       map[string][]*dependencies
	sources    map[string]string
	roots      map[string]*dependencies
	referenced map[string]bool
	manifests  []string
}

type parsedTemplate struct {
	name, source string
	trees        map[string]*parse.Tree
}

func (s *Snapshot) dependencies(omit map[string]bool) map[string]*dependencies {
	if s.trace || s.NeedsSerialRender() {
		return nil
	}

	g := templateGraph{
		defs:       map[string][]*dependencies{},
		sources:    map[string]string{},
		roots:      map[string]*dependencies{},
		referenced: map[string]bool{},
	}
	assets := false

	var (
		files      []parsedTemplate
		library    []string
		otherChart bool
	)

	for _, f := range s.files {
		// Conditions and imports can change coalesced values or remove
		// helper definitions without changing the directly read fields.
		if f.Name == "Chart.yaml" {
			var meta struct {
				Dependencies []any `json:"dependencies"`
			}
			if yaml.Unmarshal(f.Data, &meta) != nil || len(meta.Dependencies) > 0 {
				return nil
			}
		}

		root := strings.HasPrefix(f.Name, "templates/")
		if !root && !strings.HasPrefix(f.Name, "charts/") {
			if strings.HasSuffix(f.Name, ".tpl") {
				assets = true
			}

			if strings.HasPrefix(f.Name, "ts/") || f.Name == "requirements.yaml" {
				return nil
			}

			continue
		}

		if !root {
			switch {
			case f.Name == "charts/helm_lib/Chart.yaml", strings.HasPrefix(f.Name, "charts/helm_lib/templates/"):
				library = append(library, fmt.Sprintf("%s:%x\n", f.Name, sha256.Sum256(f.Data)))
			case f.Name == "charts/helm_lib/README.md", f.Name == "charts/helm_lib/LICENSE":
			default:
				otherChart = true
			}

			_, name, ok := strings.Cut(strings.TrimPrefix(f.Name, "charts/"), "/")
			if !ok || strings.HasPrefix(name, "charts/") || strings.HasPrefix(name, "ts/") {
				return nil
			}

			if !strings.HasPrefix(name, "templates/") {
				continue
			}

			if !strings.HasPrefix(path.Base(name), "_") {
				return nil
			}
		}

		t := parse.New(f.Name)
		t.Mode = parse.SkipFuncCheck

		trees := map[string]*parse.Tree{}
		if _, err := t.Parse(string(f.Data), "{{", "}}", trees); err != nil {
			return nil
		}

		src := fmt.Sprintf("%x", sha256.Sum256(f.Data))
		for name := range trees {
			if name != f.Name {
				if strings.Contains(name, "/templates/") {
					return nil
				}

				if _, ok := g.sources[name]; ok {
					g.sources[name] = ""
				} else {
					g.sources[name] = src
				}
			}
		}

		files = append(files, parsedTemplate{f.Name, src, trees})
		if root {
			g.manifests = append(g.manifests, f.Name)
		}
	}

	if assets {
		// A dashboard or rule asset can execute arbitrary template code.
		// Leave those calls in the graph so tpl disables caching.
		delete(g.sources, "helm_lib_grafana_dashboard_definitions")
		delete(g.sources, "helm_lib_prometheus_rules")
	}

	for _, f := range files {
		for name, t := range f.trees {
			d := &dependencies{values: map[string]bool{}}

			g.walk(d, t.Root, f.source)

			if name == f.name {
				d.dynamic = d.dynamic || len(f.trees) != 1 || !strings.HasSuffix(name, ".yaml") || strings.HasPrefix(path.Base(name), "_")
				g.roots[name] = d
			} else {
				g.defs[name] = append(g.defs[name], d)
			}
		}
	}

	used := make(map[string]bool)
	deps := g.independent(used)

	if deps != nil && !assets && !otherChart && len(library) > 0 && reviewedLibrary(library) {
		for _, f := range files {
			if f.unusedHelper(used) {
				omit[f.name] = true
			}
		}
	}

	return deps
}

// Partial files do not execute as manifests. Keep the whole file if
// any definition is reachable, including the reviewed calls handled
// directly by deckhouseInclude outside the graph.
func (f parsedTemplate) unusedHelper(used map[string]bool) bool {
	if !strings.HasPrefix(f.name, "charts/helm_lib/templates/_") {
		return false
	}

	switch f.source {
	case labelsSource, dashboardsSource, rulesSource, kindSource, proxySource:
		return false
	}

	for name := range f.trees {
		if used[name] {
			return false
		}
	}

	return true
}

func (g *templateGraph) independent(used map[string]bool) map[string]*dependencies {
	// Walk all reachable helpers, including the ones called by uncached
	// files. They could mutate a value used by a later manifest.
	for _, root := range g.roots {
		seen := map[string]bool{}

		for i := 0; i < len(root.calls); i++ {
			name := root.calls[i]
			if seen[name] {
				continue
			}

			seen[name] = true
			used[name] = true

			defs := g.defs[name]
			if len(defs) != 1 {
				root.dynamic = true
			}

			for _, d := range defs {
				root.calls = append(root.calls, d.calls...)
				root.dynamic = root.dynamic || d.dynamic
				root.writes = root.writes || d.writes

				root.apis = root.apis || d.apis
				root.monitoring = root.monitoring || d.monitoring

				for key := range d.values {
					root.values[key] = true
				}
			}
		}

		if root.writes {
			return nil
		}
	}

	for name, d := range g.roots {
		if d.dynamic || g.referenced[name] {
			delete(g.roots, name)
		}
	}

	return g.roots
}

func (g *templateGraph) walk(d *dependencies, n parse.Node, src string) {
	switch a := n.(type) {
	case *parse.ListNode:
		if a != nil {
			for _, child := range a.Nodes {
				g.walk(d, child, src)
			}
		}
	case *parse.ActionNode:
		g.walk(d, a.Pipe, src)
	case *parse.IfNode:
		g.branch(d, &a.BranchNode, src)
	case *parse.RangeNode:
		d.dynamic = true
		g.branch(d, &a.BranchNode, src)
	case *parse.WithNode:
		d.dynamic = true
		g.branch(d, &a.BranchNode, src)
	case *parse.TemplateNode:
		d.dynamic = true
		g.link(d, a.Name)
		g.walk(d, a.Pipe, src)
	case *parse.PipeNode:
		if a != nil {
			// A local variable depends on its initializer and every
			// assignment, all of which we walk. Rebinding $ changes
			// the meaning of root-relative reads.
			for _, v := range a.Decl {
				if v.Ident[0] == "$" {
					d.dynamic = true
				}
			}

			for i, cmd := range a.Cmds {
				// A pipeline supplies an extra final argument to later commands.
				if i == 0 && g.literalDig(d, cmd.Args, src) {
					continue
				}

				g.walk(d, cmd, src)
			}
		}
	case *parse.CommandNode:
		if fn, ok := a.Args[0].(*parse.IdentifierNode); ok {
			switch {
			case fn.Ident == "include" && len(a.Args) >= 2:
				if g.include(d, a) {
					return
				}
			case fn.Ident == "set" && len(a.Args) == 4 && copiedMap(a.Args[1]):
				// Only the private copy changes. Track both the original
				// map and the key/value expressions, including any calls.
				g.walk(d, commandArgs(a.Args[1])[1], src)
				g.walk(d, a.Args[2], src)
				g.walk(d, a.Args[3], src)

				return
			default:
				d.function(fn.Ident, src)
			}

			for _, arg := range a.Args[1:] {
				g.walk(d, arg, src)
			}
		} else {
			for _, arg := range a.Args {
				g.walk(d, arg, src)
			}
		}
	case *parse.ChainNode:
		d.dynamic = true
		g.walk(d, a.Node, src)
	case *parse.FieldNode:
		d.field(a.Ident)
	case *parse.VariableNode:
		if a.Ident[0] == "$" {
			d.field(a.Ident[1:])
		} else if len(a.Ident) > 1 {
			d.dynamic = true
		}
	case *parse.IdentifierNode:
		d.function(a.Ident, src)
	case *parse.TextNode, *parse.NumberNode, *parse.StringNode, *parse.BoolNode, *parse.NilNode:
	default:
		d.dynamic = true
	}
}

// dig "a" "b" fallback .Values.module reads just module.a.b and
// evaluates fallback even when the lookup succeeds.
func (g *templateGraph) literalDig(d *dependencies, args []parse.Node, src string) bool {
	if len(args) < 4 {
		return false
	}

	fn, ok := args[0].(*parse.IdentifierNode)
	if !ok || fn.Ident != "dig" {
		return false
	}

	base, ok := args[len(args)-1].(*parse.FieldNode)
	if !ok || len(base.Ident) < 2 || base.Ident[0] != "Values" {
		return false
	}

	keys := slices.Clone(base.Ident)

	for _, arg := range args[1 : len(args)-2] {
		key, ok := arg.(*parse.StringNode)
		if !ok || key.Text == "" || strings.Contains(key.Text, ".") {
			return false
		}

		keys = append(keys, key.Text)
	}

	d.field(keys)
	g.walk(d, args[len(args)-2], src)

	return true
}

func (g *templateGraph) branch(d *dependencies, b *parse.BranchNode, src string) {
	g.walk(d, b.Pipe, src)
	g.walk(d, b.List, src)
	g.walk(d, b.ElseList, src)
}

// These Helm Values methods can inspect the entire tree. A field lookup
// by the method name would omit the actual dependencies from the key.
func valuesMethod(key string) bool {
	switch key {
	case "YAML", "Table", "AsMap", "Encode", "PathValue":
		return true
	}

	return false
}

func (d *dependencies) field(parts []string) {
	if len(parts) < 2 {
		d.dynamic = true
		return
	}

	switch parts[0] {
	case "Values":
		if valuesMethod(parts[1]) {
			d.dynamic = true
			return
		}

		d.values[strings.Join(parts[1:], ".")] = true
	case "Capabilities":
		d.apis = true
	case "Chart":
		if len(parts) != 2 || parts[1] != "Name" {
			d.dynamic = true
		}
	case "Template":
	default:
		d.dynamic = true
	}
}

func (d *dependencies) function(name, src string) {
	switch name {
	case "tpl", "tpl_debug", "include_debug":
		// nelm executes the debug variants even when debug logging is off.
		// Their targets can use any helper or modify shared values.
		d.writes = true
	case "set", "unset":
		// These helpers modify only fresh dicts or decoded YAML.
		d.writes = d.writes || src != resourcesSource
	case "merge", "mergeOverwrite", "mustMerge", "mustMergeOverwrite", "include", "call":
		d.writes = true
	case "eq", "ne", "and", "or", "not", "lt", "gt", "le", "ge",
		"has", "default", "quote", "nindent", "indent", "print", "ternary",
		"dict", "list", "len", "upper", "lower", "toJson", "toYaml", "sha256sum",
		"join", "replace", "contains", "empty", "hasKey", "get", "index", "b64enc":
		return
	}

	d.dynamic = true
}

func (g *templateGraph) link(d *dependencies, name string) {
	if _, rel, ok := strings.Cut(name, "/templates/"); ok {
		// Helm can execute a partial by its full template path. For a
		// subchart this uses the chart name, not the directory name in
		// the snapshot. Its root text (even whitespace) may be hashed.
		if strings.HasPrefix(path.Base(rel), "_") {
			d.writes = true
		}

		g.referenced["templates/"+rel] = true
	}

	d.calls = append(d.calls, name)
}

// A recognized include consumes its arguments here. All other arguments
// still need walking, even when the caller itself cannot be cached.
func (g *templateGraph) include(d *dependencies, cmd *parse.CommandNode) bool {
	name, ok := cmd.Args[1].(*parse.StringNode)
	if !ok {
		d.dynamic = true
		g.dynamicInclude(d, cmd.Args[1])

		return false
	}

	if len(cmd.Args) == 3 {
		arg := cmd.Args[2]
		if g.deckhouseInclude(d, name.Text, arg) {
			return true
		}

		if _, ok := arg.(*parse.DotNode); ok {
			g.link(d, name.Text)
			return true
		}
	}

	g.link(d, name.Text)
	d.dynamic = true

	return false
}

func commandArgs(n parse.Node) []parse.Node {
	p, ok := n.(*parse.PipeNode)
	if !ok || len(p.Cmds) != 1 || len(p.Decl) != 0 {
		return nil
	}

	return p.Cmds[0].Args
}

func (g *templateGraph) dynamicInclude(d *dependencies, n parse.Node) {
	args := commandArgs(n)
	if len(args) == 3 {
		// Checksum includes need the original text at the referenced path.
		if file, ok := args[2].(*parse.StringNode); ok && args[0].String() == "print" && strings.HasSuffix(args[1].String(), ".Template.BasePath") && strings.HasPrefix(file.Text, "/") {
			if strings.HasPrefix(path.Base(file.Text), "_") {
				d.writes = true
				return
			}

			for _, fileEntry := range g.manifests {
				if strings.HasSuffix(fileEntry, file.Text) {
					g.referenced[fileEntry] = true
				}
			}

			for name := range g.sources {
				if strings.HasSuffix(name, file.Text) {
					g.link(d, name)
				}
			}

			return
		}
		// Resolve a printf with a fixed helper prefix to every possible target.
		if format, ok := args[1].(*parse.StringNode); ok && args[0].String() == "printf" {
			prefix, ok := strings.CutSuffix(format.Text, "%s")
			if ok && strings.HasPrefix(prefix, "_") && !strings.ContainsAny(prefix, "%/") {
				for helper := range g.sources {
					if strings.HasPrefix(helper, prefix) {
						g.link(d, helper)
					}
				}

				return
			}
		}
	}
	// An unknown target may read a cached file or mutate shared values.
	d.writes = true
}

func (g *templateGraph) deckhouseInclude(d *dependencies, name string, arg parse.Node) bool {
	if g.sources["helm_lib_module_labels"] != labelsSource {
		return false
	}

	args := commandArgs(arg)
	list := len(args) >= 2 && args[0].String() == "list" && args[1].String() == "."

	switch name {
	case "helm_lib_module_labels":
		if !list {
			return false
		}

		for _, v := range args[2:] {
			g.walk(d, v, "")
		}

		return true
	case "helm_lib_kind_exists", "helm_lib_get_api_version_by_kind":
		if !list || len(args) != 3 || g.sources[name] != kindSource {
			return false
		}

		d.apis = true
		g.walk(d, args[2], "")

		return true
	case "helm_lib_kube_rbac_proxy_ca_certificate":
		if !list || len(args) != 3 || g.sources[name] != proxySource {
			return false
		}

		d.values["global.internal.modules.kubeRBACProxyCA.cert"] = true
		// General printf can print pointer addresses. This exact
		// namespace expression depends only on the immutable chart.
		if args[2].String() != `printf "d8-%s" .Chart.Name` {
			g.walk(d, args[2], "")
		}

		return true
	case "helm_lib_grafana_dashboard_definitions":
		if arg.String() != "." || g.sources[name] != dashboardsSource ||
			g.sources["helm_lib_grafana_dashboard_definitions_recursion"] != dashboardsSource ||
			g.sources["helm_lib_single_dashboard"] != dashboardsSource {
			return false
		}
	case "helm_lib_prometheus_rules":
		if !list || len(args) != 3 || g.sources[name] != rulesSource ||
			g.sources["helm_lib_prometheus_rules_recursion"] != rulesSource {
			return false
		}

		if _, ok := args[2].(*parse.StringNode); !ok {
			return false
		}

		d.values["global.discovery.apiVersions"] = true
		d.values["global.discovery.prometheusScrapeInterval"] = true
	default:
		return false
	}

	d.monitoring = true
	d.values["global.enabledModules"] = true

	return true
}

func copiedMap(n parse.Node) bool {
	args := commandArgs(n)
	return len(args) == 2 && args[0].String() == "deepCopy"
}
