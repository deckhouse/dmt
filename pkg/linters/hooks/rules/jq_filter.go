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

package rules

import (
	"context"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const JQFilterRuleName = "jq-filter"
const sdkPath = "github.com/deckhouse/module-sdk/pkg"

type JQFilterRule struct {
	pkg.RuleMeta
	module pkg.Module
	errors *errors.LintRuleErrorsList
}

func NewJQFilterRule(m pkg.Module, errs *errors.LintRuleErrorsList) *JQFilterRule {
	// This rule is mandatory even when hooks.impact is ignored.
	return &JQFilterRule{
		RuleMeta: pkg.RuleMeta{Name: JQFilterRuleName},
		module:   m,
		errors:   errs.WithRule(JQFilterRuleName).WithMaxLevel(nil),
	}
}

func (r *JQFilterRule) Check(ctx context.Context) {
	root := filepath.Clean(r.module.GetPath())
	index := r.indexGoSources(ctx, root)
	imports := &sdkImporter{
		info:    newTypesInfo(),
		funcs:   map[types.Object]*ast.BlockStmt{},
		checked: map[*ast.File]*types.Package{},
		sdk:     newSDKPackage(),
		fs:      token.NewFileSet(),
		files:   map[string][]*ast.File{},
		cache:   map[string]*types.Package{registryPath: newRegistryPackage()},
		strings: map[types.Object]constant.Value{},
	}
	// Parse bodies only for candidate registration packages and their local dependencies.
	loaded := map[string][]*ast.File{}

	var load func(string)

	load = func(key string) {
		if _, ok := loaded[key]; ok || ctx.Err() != nil {
			return
		}

		pkg := index[key]
		loaded[key] = nil

		for _, file := range pkg.paths {
			f, err := parser.ParseFile(imports.fs, file, nil, parser.SkipObjectResolution)
			if err != nil {
				if pkg.sdk || pkg.registry {
					r.errors.WithFilePath(fsutils.Rel(root, file)).Errorf("cannot parse Go hook: %v", err)
				}

				continue
			}

			loaded[key] = append(loaded[key], f)
		}

		if pkg.name != "" {
			imports.files[pkg.name] = loaded[key]
		}

		for _, dep := range pkg.deps {
			load(dep)
		}
	}

	keys := slices.Sorted(maps.Keys(index))
	for _, key := range keys {
		if index[key].registry {
			load(key)
		}
	}

	// Follow imports from actual SDK registrations, including packages which
	// only build configs. A registry import alone is insufficient.
	reachable := map[string]bool{}

	var include func(string)

	include = func(key string) {
		if reachable[key] {
			return
		}

		reachable[key] = true
		for _, dep := range index[key].deps {
			include(dep)
		}
	}
	analyses := map[string]*hookAnalysis{}

	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}

		files := loaded[key]
		if len(files) == 0 || !index[key].registry {
			continue
		}

		a := imports.analyze(files)

		analyses[key] = a
		if a.registered {
			include(key)
		}
	}

	seen := map[string]string{}

	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}

		if !reachable[key] || len(loaded[key]) == 0 {
			continue
		}

		a := analyses[key]
		if a == nil {
			a = imports.analyze(loaded[key])
		}

		r.checkPackage(root, imports.fs, a, seen)
	}
}

// Model just the SDK types needed for literal and constant resolution. Hook
// dependencies need not be installed, and linting never loads or runs them.
type sdkImporter struct {
	info    *types.Info
	funcs   map[types.Object]*ast.BlockStmt
	checked map[*ast.File]*types.Package
	sdk     *types.Package
	fs      *token.FileSet
	files   map[string][]*ast.File
	cache   map[string]*types.Package
	strings map[types.Object]constant.Value
}

// Use the nearest go.mod, including nested modules such as hooks/go.
func localImportPath(root, dir string) string {
	for base := dir; ; base = filepath.Dir(base) {
		if data, err := os.ReadFile(filepath.Join(base, "go.mod")); err == nil {
			if name := modfile.ModulePath(data); name != "" {
				return path.Join(name, filepath.ToSlash(fsutils.Rel(base, dir)))
			}

			return ""
		}

		if base == filepath.Clean(root) || base == filepath.Dir(base) {
			return ""
		}
	}
}

func (i *sdkImporter) Import(name string) (*types.Package, error) {
	if name == sdkPath {
		return i.sdk, nil
	}

	if pkg, seen := i.cache[name]; seen {
		if pkg == nil {
			return nil, fmt.Errorf("import cycle at %q", name)
		}

		return pkg, nil
	}

	files := i.files[name]
	if len(files) == 0 {
		return nil, fmt.Errorf("unavailable import %q", name)
	}

	i.cache[name] = nil
	pkg := i.check(name, files)
	i.cache[name] = pkg

	return pkg, nil
}

// Share type identities across local imports so registered handlers and
// comparison helpers can be followed across package boundaries.
func (i *sdkImporter) check(name string, files []*ast.File) *types.Package {
	if pkg := i.checked[files[0]]; pkg != nil {
		return pkg
	}

	cfg := types.Config{Importer: i, Error: func(error) {}}
	pkg, _ := cfg.Check(name, i.fs, files, i.info)

	i.checked[files[0]] = pkg
	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && i.info.Defs[fn.Name] != nil {
				i.funcs[i.info.Defs[fn.Name]] = fn.Body
			}
		}
	}

	maps.Copy(i.strings, variableInitializers(files, i.info))

	return pkg
}

func newSDKPackage() *types.Package {
	sdk := types.NewPackage(sdkPath, "pkg")
	for _, name := range []string{"KubernetesConfig", "ApplicationKubernetesConfig"} {
		obj := types.NewTypeName(token.NoPos, sdk, name, nil)
		field := types.NewField(token.NoPos, sdk, "JqFilter", types.Typ[types.String], false)
		types.NewNamed(obj, types.NewStruct([]*types.Var{field}, nil), nil)
		sdk.Scope().Insert(obj)
	}

	sdk.MarkComplete()

	return sdk
}

func (i *sdkImporter) analyze(files []*ast.File) *hookAnalysis {
	i.check(files[0].Name.Name, files)
	a := newHookAnalysis(files, i)
	maps.Copy(a.values, i.strings)

	return a
}

func (r *JQFilterRule) checkPackage(root string, fs *token.FileSet, a *hookAnalysis, seen map[string]string) {
	for _, binding := range a.bindings {
		pos := fs.PositionFor(binding.Pos(), false)
		rel := fsutils.Rel(root, pos.Filename)
		errs := r.errors.WithFilePath(rel).WithLineNumber(pos.Line)
		a.checkSubscription(binding, errs, seen, fmt.Sprintf("%s:%d", rel, pos.Line))
	}
}

func isSubscription(t types.Type, sdk *types.Package) bool {
	if t == nil {
		return false
	}

	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}

	named, ok := types.Unalias(t).(*types.Named)

	return ok && named.Obj().Pkg() == sdk
}

// SDK hooks commonly declare filters as vars. Only trust constant initializers
// when the variable has no other assignments in the package.
func variableInitializers(files []*ast.File, info *types.Info) map[types.Object]constant.Value {
	values := map[types.Object]constant.Value{}
	changed := map[types.Object]bool{}

	for _, file := range files {
		for node := range ast.Preorder(file) {
			switch n := node.(type) {
			case *ast.ValueSpec:
				if len(n.Names) != len(n.Values) {
					continue
				}

				for i, id := range n.Names {
					values[info.Defs[id]] = constantValue(info, n.Values[i])
				}
			case *ast.AssignStmt:
				for i, lhs := range n.Lhs {
					id, ok := ast.Unparen(lhs).(*ast.Ident)
					if !ok {
						continue
					}

					if obj := info.Defs[id]; obj != nil && len(n.Lhs) == len(n.Rhs) {
						values[obj] = constantValue(info, n.Rhs[i])
					} else {
						changed[info.Uses[id]] = true
					}
				}
			case *ast.UnaryExpr:
				if id, ok := ast.Unparen(n.X).(*ast.Ident); ok && n.Op == token.AND {
					changed[info.Uses[id]] = true
				}
			}
		}
	}

	for obj := range changed {
		delete(values, obj)
	}

	delete(values, nil)

	return values
}

func newTypesInfo() *types.Info {
	return &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}}
}

// Only expand %s and %q with known strings. Never run hook code.
func constantValue(info *types.Info, expr ast.Expr) constant.Value {
	if expr == nil {
		return nil
	}

	if v := info.Types[expr].Value; v != nil {
		return v
	}

	return formattedString(info, expr, func(arg ast.Expr) constant.Value { return info.Types[arg].Value })
}

func formattedString(info *types.Info, expr ast.Expr, lookup func(ast.Expr) constant.Value) constant.Value {
	if expr == nil {
		return nil
	}

	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) == 0 {
		return nil
	}

	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Sprintf" {
		return nil
	}

	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return nil
	}

	imported, ok := info.Uses[id].(*types.PkgName)
	if !ok || imported.Imported().Path() != "fmt" {
		return nil
	}

	format := info.Types[call.Args[0]].Value
	if format == nil || format.Kind() != constant.String {
		return nil
	}

	return expandFormat(constant.StringVal(format), call.Args[1:], lookup)
}

func expandFormat(format string, args []ast.Expr, lookup func(ast.Expr) constant.Value) constant.Value {
	var result strings.Builder

	for {
		head, tail, ok := strings.Cut(format, "%")
		result.WriteString(head)

		if !ok {
			break
		}

		if len(tail) == 0 {
			return nil
		}

		format = tail[1:]
		if tail[0] == '%' {
			result.WriteByte('%')
			continue
		}

		if len(args) == 0 {
			return nil
		}

		v := lookup(args[0])
		args = args[1:]

		if v == nil || v.Kind() != constant.String {
			return nil
		}

		switch tail[0] {
		case 's':
			result.WriteString(constant.StringVal(v))
		case 'q':
			result.WriteString(strconv.Quote(constant.StringVal(v)))
		default:
			return nil
		}
	}

	if len(args) != 0 {
		return nil
	}

	return constant.MakeString(result.String())
}

func literalField(lit *ast.CompositeLit, name string) ast.Expr {
	for _, elem := range lit.Elts {
		if kv, ok := elem.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == name {
				return kv.Value
			}
		}
	}

	return nil
}

func (a *hookAnalysis) checkSubscription(lit *ast.CompositeLit, errs *errors.LintRuleErrorsList, seen map[string]string, location string) {
	kind, _ := a.str(literalField(lit, "Kind"))
	filter := literalField(lit, "JqFilter")
	filters := a.filterVariants(filter)

	var result source

	switch {
	case filter == nil:
		errs.Errorf("Kubernetes subscription requires JqFilter selecting only the fields used by the hook")
	case len(filters) == 0:
		if sel, ok := a.resolve(filter).(*ast.SelectorExpr); ok && a.importedFilter(sel) {
			errs.Warnf("cannot verify imported JqFilter %s.%s offline. Check the imported definition", method(sel.X), sel.Sel.Name)
		} else {
			errs.Errorf("cannot verify JqFilter: use a string literal or a resolvable constant")
		}
	default:
		for _, raw := range filters {
			q, err := parseProjection(raw)
			if err != nil {
				errs.Errorf("invalid JqFilter: %v", err)
				continue
			}

			usage := a.snapshotUsage(lit)

			out, err := validateQuery(q, kind, usage)
			if out == nodeLabels {
				result = out
			}

			if err != nil {
				errs.Errorf("invalid JqFilter: %v", err)
			}

			a.checkDuplicate(lit, q, seen, location, errs)
			a.checkHandler(lit, q, usage, errs)
		}
	}

	a.checkScope(lit, kind, result, errs)
}

func (a *hookAnalysis) checkScope(lit *ast.CompositeLit, kind string, result source, errs *errors.LintRuleErrorsList) {
	if result == nodeLabels {
		errs.Warn("Node subscription includes all labels. Select individual keys when the required labels are known in advance")
		return
	}

	app := a.subscriptionType(lit) == "ApplicationKubernetesConfig"

	for _, key := range []string{"NameSelector", "LabelSelector", "FieldSelector", "NamespaceSelector"} {
		if a.hasSelector(literalField(lit, key), 0) {
			return
		}
	}

	switch kind {
	case "Secret", "ConfigMap", "Pod":
		if kind == "Pod" && !app && a.eventsDisabled(lit) {
			errs.Warn("Pod subscription watches the entire cluster with event triggers disabled. Check snapshot size")
		} else if !app {
			errs.Errorf("%s subscription requires a name, namespace, label or field selector", kind)
		}
	case "Node", "Namespace", "PersistentVolume":
		errs.Warnf("%s subscription watches the entire cluster without selectors", kind)
	}
}

// Reject empty selector literals, including nested empty namespace selectors.
func (a *hookAnalysis) hasSelector(expr ast.Expr, depth int) bool {
	if depth > 32 {
		return false
	}

	expr = a.resolve(expr)
	if expr == nil {
		return false
	}

	switch x := ast.Unparen(expr).(type) {
	case *ast.CallExpr:
		return method(x.Fun) != "new"
	case *ast.UnaryExpr:
		return a.hasSelector(x.X, depth+1)
	case *ast.Ident:
		return x.Name != "nil"
	case *ast.BasicLit:
		return x.Value != "\"\"" && x.Value != "``"
	case *ast.CompositeLit:
		// A label selector matches a key with an empty value, e.g. a node role.
		// An empty map, on the other hand, places no restriction on the watch.
		if _, ok := x.Type.(*ast.MapType); ok {
			return len(x.Elts) > 0
		}

		for _, elem := range x.Elts {
			if kv, ok := elem.(*ast.KeyValueExpr); ok {
				elem = kv.Value
			}

			if a.hasSelector(elem, depth+1) {
				return true
			}
		}

		return false
	default:
		return true
	}
}

func (a *hookAnalysis) subscriptionType(lit *ast.CompositeLit) string {
	t := types.Unalias(a.bindingTypes[lit])
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}

	return t.(*types.Named).Obj().Name()
}

func (a *hookAnalysis) importedFilter(sel *ast.SelectorExpr) bool {
	id, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}

	_, ok = a.info.Uses[id].(*types.PkgName)

	return ok
}
