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
	"cmp"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/itchyny/gojq"

	"github.com/deckhouse/dmt/pkg/errors"
)

// Paths use JSON names, with each map key kept intact (labels may contain dots).
type fieldPath []string

func watchedPath(q *gojq.Query) fieldPath {
	if q == nil {
		return nil
	}

	switch q.Op {
	case gojq.OpAlt, gojq.OpEq, gojq.OpNe:
		if q.Right != nil && len(watchedPath(q.Right)) == 0 {
			return watchedPath(q.Left)
		}
	}

	if q.Term != nil && q.Term.Query != nil && len(q.Term.SuffixList) == 0 {
		return watchedPath(q.Term.Query)
	}

	return jqPath(q)
}

func jqPath(q *gojq.Query) fieldPath {
	if q == nil || q.Term == nil || q.Term.Index == nil {
		return nil
	}

	key := indexName(q.Term.Index)
	if key == "" {
		return nil
	}

	p := fieldPath{key}

	for _, suffix := range q.Term.SuffixList {
		if suffix.Optional || suffix.Iter {
			continue
		}

		name := indexName(suffix.Index)
		if name == "" {
			return nil
		}

		p = append(p, name)
	}

	return p
}

// Map each projected output field to the resource path it copies directly.
// An unknown shape is left unchecked rather than inferred from the source text.
type outputFields map[string]fieldPath

func outputs(q *gojq.Query) outputFields {
	if q == nil || q.Term == nil || q.Term.Object == nil || len(q.Term.SuffixList) != 0 {
		return nil
	}

	fields := outputFields{}

	for _, kv := range q.Term.Object.KeyVals {
		key := kv.Key
		if kv.KeyString != nil {
			key = kv.KeyString.Str
		}

		if key == "" || kv.KeyQuery != nil {
			return nil
		}

		if kv.Val == nil {
			fields[key] = fieldPath{key}
		} else {
			fields[key] = watchedPath(kv.Val)
		}
	}

	return fields
}

func (a *hookAnalysis) snapshotUsage(lit *ast.CompositeLit) *snapshotUse {
	name, _ := a.str(literalField(lit, "Name"))

	body, registered := a.handlers[lit]
	if !registered || name == "" {
		return nil
	}

	u := &snapshotUse{
		indirect: map[types.Type]bool{},
		writes:   map[ast.Expr]bool{},
		aliases:  map[types.Object]string{},
		versions: map[string]bool{},
		status:   map[string]*statusReads{},
		analysis: a,
		name:     name,
		raw:      map[types.Object]bool{},
		decoded:  map[types.Object]types.Type{},
		reads:    map[string]bool{},
		whole:    map[string]bool{},
		fixed:    map[string]bool{},
	}
	queue := []*ast.BlockStmt{body}
	seen := map[*ast.BlockStmt]bool{}

	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]

		if b == nil || seen[b] {
			continue
		}

		seen[b] = true
		for n := range ast.Preorder(b) {
			if assign, ok := n.(*ast.AssignStmt); ok && assign.Tok == token.ASSIGN {
				for _, lhs := range assign.Lhs {
					u.writes[ast.Unparen(lhs)] = true
				}
			}

			u.visit(n)

			if lit, ok := n.(*ast.CompositeLit); ok {
				queue = append(queue, u.interfaceMethods(lit)...)
			}

			if call, ok := n.(*ast.CallExpr); ok {
				if next := u.localCall(call); next != nil {
					queue = append(queue, next)
				}

				for _, arg := range call.Args {
					if body := u.methodArgument(arg); body != nil {
						queue = append(queue, body)
					}
				}
			}
		}
	}

	u.visited = seen

	return u
}

// Follow direct local helpers and methods, binding snapshot arguments by Go
// object identity. Each function body is visited at most once per subscription.
func (u *snapshotUse) localCall(call *ast.CallExpr) *ast.BlockStmt {
	a := u.analysis

	var fn *types.Func

	switch f := call.Fun.(type) {
	case *ast.Ident:
		fn, _ = a.info.Uses[f].(*types.Func)
	case *ast.SelectorExpr:
		_, typ := u.source(f.X)

		fn, _ = a.info.Uses[f.Sel].(*types.Func)
		if typ == nil && fn == nil {
			return nil
		}

		if fn == nil {
			var pkg *types.Package
			if named, ok := types.Unalias(typ).(*types.Named); ok {
				pkg = named.Obj().Pkg()
			}

			obj, _, _ := types.LookupFieldOrMethod(typ, true, pkg, f.Sel.Name)
			fn, _ = obj.(*types.Func)
		}

		if typ != nil && fn != nil && fn.Signature().Recv() != nil {
			u.decoded[fn.Signature().Recv()] = typ
		}
	}

	if fn == nil || a.funcs[fn] == nil {
		return nil
	}

	params := fn.Signature().Params()
	if params.Len() == len(call.Args) {
		for i, arg := range call.Args {
			raw, typ := u.source(arg)
			if raw && fn.Signature().Results().Len() > 0 {
				if slice, ok := fn.Signature().Results().At(0).Type().Underlying().(*types.Slice); ok {
					u.indirect[slice.Elem()] = true
				}
			}

			if raw || typ != nil {
				u.raw[params.At(i)], u.decoded[params.At(i)] = raw, typ
			}
		}
	}

	return a.funcs[fn]
}

func (a *hookAnalysis) checkHandler(lit *ast.CompositeLit, q *gojq.Query, usage *snapshotUse, errs *errors.LintRuleErrorsList) {
	if usage != nil {
		for _, msg := range usage.review {
			errs.Warnf("snapshot %q: %s", usage.name, msg)
		}
	}

	body := a.handlers[lit]
	if body == nil {
		return
	}

	for n := range ast.Preorder(body) {
		if call, ok := n.(*ast.CallExpr); ok && a.checkPatch(lit, q, call, errs) {
			break
		}
	}

	if usage == nil {
		return
	}

	name := usage.name
	if len(usage.reads) == 0 {
		return
	}

	fields := outputs(q)
	if fields == nil {
		if slices.Equal(jqPath(q), fieldPath{"spec"}) && !usage.escaped {
			errs.Warnf("snapshot %q: handler reads only %s directly from .spec; consider projecting those fields", name, strings.Join(slices.Sorted(maps.Keys(usage.reads)), ", "))
		}

		return
	}

	var unused []string

	for key, p := range fields {
		if !hasJSONKey(usage.reads, key) && !usage.escaped && len(p) > 0 {
			unused = append(unused, key)
		}
	}

	if len(unused) > 0 {
		slices.Sort(unused)
		errs.Warnf("snapshot %q: no direct handler reads found for projected fields %s; check whether they are needed as triggers", name, strings.Join(unused, ", "))
	}

	for _, key := range slices.Sorted(maps.Keys(usage.reads)) {
		if !hasJSONKey(fields, key) {
			errs.Warnf("snapshot %q: handler reads %q but the JqFilter object does not contain that key", name, key)
		}
	}
}

type snapshotUse struct {
	writes            map[ast.Expr]bool
	indirect          map[types.Type]bool
	visited           map[*ast.BlockStmt]bool
	versions          map[string]bool
	status            map[string]*statusReads
	stable            stableInputs
	creationRead      bool
	aliases           map[types.Object]string
	fixed             map[string]bool
	analysis          *hookAnalysis
	name              string
	raw               map[types.Object]bool
	decoded           map[types.Object]types.Type
	reads             map[string]bool
	escaped           bool
	whole             map[string]bool
	counted, consumed bool
	review            []string
}

// An unavailable import still identifies a decoded snapshot. Keep tracking its
// origin through local helpers even when its fields cannot be resolved.
func (a *hookAnalysis) snapshotType(expr ast.Expr) types.Type {
	return cmp.Or[types.Type](a.info.TypeOf(expr), types.Typ[types.Invalid])
}

func (u *snapshotUse) source(e ast.Expr) (bool, types.Type) {
	a := u.analysis

	switch x := unref(e).(type) {
	case *ast.Ident:
		obj := a.info.ObjectOf(x)
		return u.raw[obj], u.decoded[obj]
	case *ast.StarExpr:
		return u.source(x.X)
	case *ast.IndexExpr:
		raw, typ := u.source(x.X)
		if typ != nil {
			if _, isMap := typ.Underlying().(*types.Map); isMap {
				return false, nil
			}
		}

		return raw, typ
	case *ast.CallExpr:
		if method(x.Fun) == "Get" && len(x.Args) == 1 {
			if s, ok := x.Fun.(*ast.SelectorExpr); ok && method(s.X) == "Snapshots" {
				key, _ := a.str(x.Args[0])
				return key == u.name, nil
			}
		}

		if f, ok := x.Fun.(*ast.IndexExpr); ok && method(f.X) == "UnmarshalToStruct" && len(x.Args) == 2 && method(x.Args[0]) == "Snapshots" {
			if key, _ := a.str(x.Args[1]); key == u.name {
				return false, a.snapshotType(f.Index)
			}
		}
	}

	return false, nil
}

func (u *snapshotUse) bind(target, src ast.Expr) {
	if id, ok := target.(*ast.Ident); ok && id.Name != "_" {
		obj := u.analysis.info.ObjectOf(id)
		if obj != nil {
			u.raw[obj], u.decoded[obj] = u.source(src)
			delete(u.aliases, obj)

			if sel, ok := src.(*ast.SelectorExpr); ok {
				if _, typ := u.source(sel.X); typ != nil {
					if key := jsonField(typ, sel.Sel.Name); key != "" {
						u.aliases[obj] = key
					}
				}
			}
		}
	}
}

func (u *snapshotUse) visit(n ast.Node) {
	a := u.analysis

	switch x := n.(type) {
	case *ast.IfStmt:
		u.versionGuard(x)
	case *ast.ReturnStmt:
		for _, e := range x.Results {
			if _, typ := u.source(e); typ != nil {
				u.escaped = true
			}
		}
	case *ast.RangeStmt:
		u.useWhole(x.X)

		if raw, _ := u.source(x.X); raw {
			u.consumed = true
		}

		if call, ok := x.X.(*ast.CallExpr); ok && len(call.Args) == 1 {
			if f, ok := call.Fun.(*ast.IndexExpr); ok && method(f.X) == "SnapshotIter" {
				if raw, _ := u.source(call.Args[0]); raw {
					u.consumed = true
					if id, ok := x.Key.(*ast.Ident); ok && a.info.ObjectOf(id) != nil {
						u.decoded[a.info.ObjectOf(id)] = a.snapshotType(f.Index)
					}
				}

				return
			}
		}

		u.bind(x.Value, x.X)
	case *ast.AssignStmt:
		if len(x.Rhs) == 1 {
			if idx, ok := x.Lhs[0].(*ast.IndexExpr); ok {
				if _, typ := u.source(x.Rhs[0]); typ != nil {
					u.bind(idx.X, x.Rhs[0])
				}
			}

			if _, local := x.Lhs[0].(*ast.Ident); !local {
				u.useWhole(x.Rhs[0])

				if _, typ := u.source(x.Rhs[0]); typ != nil {
					u.escaped = true
				}
			}

			if call, ok := x.Rhs[0].(*ast.CallExpr); ok && method(call.Fun) == "append" && len(call.Args) > 1 && call.Ellipsis.IsValid() {
				u.bind(x.Lhs[0], call.Args[len(call.Args)-1])
			} else if !ok || method(call.Fun) != "make" {
				u.bind(x.Lhs[0], x.Rhs[0])
			}
		}
	case *ast.ValueSpec:
		if len(x.Values) == 1 {
			u.bind(x.Names[0], x.Values[0])
		}
	case *ast.CallExpr:
		u.recordCall(x)

		if _, typ := u.source(x); typ != nil {
			u.consumed = true
		}

		if method(x.Fun) == "len" && len(x.Args) == 1 {
			if _, typ := u.source(x.Args[0]); typ == nil {
				u.useWhole(x.Args[0])
			} else if _, isMap := typ.Underlying().(*types.Map); isMap {
				u.useWhole(x.Args[0])
			}

			if raw, _ := u.source(x.Args[0]); raw {
				u.counted = true
			}
		}

		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "UnmarshalTo" && len(x.Args) == 1 {
			if raw, _ := u.source(sel.X); raw {
				u.consumed = true

				if id, ok := unref(x.Args[0]).(*ast.Ident); ok {
					if obj := a.info.ObjectOf(id); obj != nil {
						u.decoded[obj] = obj.Type()
					}
				}
			}
		}

		if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
			if _, typ := u.source(sel.X); typ != nil {
				if sel.Sel.Name == "GetCreationTimestamp" && len(x.Args) == 0 {
					u.creationRead = true
				}

				u.escaped = true
			}

			if sel.Sel.Name == "UnmarshalTo" {
				return
			}
		}

		for _, arg := range x.Args {
			if method(x.Fun) != "len" && method(x.Fun) != "cap" {
				if raw, _ := u.source(arg); raw {
					u.consumed = true
				}

				u.useWhole(arg)
			}

			if _, typ := u.source(arg); typ != nil && method(x.Fun) != "len" && method(x.Fun) != "cap" {
				u.escaped = true
			}
		}
	case *ast.IndexExpr:
		if raw, _ := u.source(x.X); raw {
			u.consumed = true
		}

		if _, known := a.str(x.Index); !known {
			u.useWhole(x.X)
		} else if sel, ok := x.X.(*ast.SelectorExpr); ok {
			if _, typ := u.source(sel.X); typ != nil {
				key := jsonField(typ, sel.Sel.Name)
				if key == "" {
					key = sel.Sel.Name
				}

				u.fixed[key] = true
			}
		}

		if _, typ := u.source(x.X); typ != nil {
			if _, ok := typ.Underlying().(*types.Map); ok {
				if key, known := a.str(x.Index); known {
					u.fixed[""] = true
					u.reads[key] = true
				} else {
					u.escaped = true
				}
			}
		}
	case *ast.SelectorExpr:
		if u.writes[x] {
			return
		}

		if x.Sel.Name == "CreationTimestamp" {
			receiver := x.X
			if meta, ok := receiver.(*ast.SelectorExpr); ok && meta.Sel.Name == "ObjectMeta" {
				receiver = meta.X
			}

			if _, typ := u.source(receiver); typ != nil {
				u.creationRead = true
			}
		}

		if status := u.statusValue(x.X); status != nil {
			status.read[x.Sel.Name] = true
		}

		if _, typ := u.source(x.X); typ != nil {
			if key := jsonField(typ, x.Sel.Name); key != "" {
				u.reads[key] = true
				if status := u.schema("", typ); status != nil {
					status.read[x.Sel.Name] = true
				}
			}
		}
	}
}

func jsonField(t types.Type, name string) string {
	if ptr, ok := t.Underlying().(*types.Pointer); ok {
		t = ptr.Elem()
	}

	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return ""
	}

	for i := range st.NumFields() {
		f := st.Field(i)
		if f.Name() == name && f.Exported() {
			key, _, _ := strings.Cut(reflect.StructTag(st.Tag(i)).Get("json"), ",")
			if key == "-" {
				return ""
			}

			if key == "" {
				return name
			}

			return key
		}
	}

	return ""
}

func hasJSONKey[T any](m map[string]T, key string) bool {
	for name := range m {
		if strings.EqualFold(key, name) {
			return true
		}
	}

	return false
}

// A dynamic lookup or iteration can require every key. Reading one fixed
// key from a map does not justify retaining the entire Secret.
func (u *snapshotUse) useWhole(e ast.Expr) {
	if sel, ok := unref(e).(*ast.SelectorExpr); ok {
		if _, typ := u.source(sel.X); typ != nil {
			key := jsonField(typ, sel.Sel.Name)
			// Offline analysis may lack the imported Secret or ConfigMap type.
			if key == "" && sel.Sel.Name == "Data" && typ.Underlying() == types.Typ[types.Invalid] {
				key = "data"
			}

			if key != "" {
				u.whole[key] = true
			}
		}

		return
	}

	if id, ok := unref(e).(*ast.Ident); ok {
		if key := u.aliases[u.analysis.info.ObjectOf(id)]; key != "" {
			u.whole[key] = true
		}
	}

	if _, typ := u.source(e); typ != nil {
		switch typ.Underlying().(type) {
		case *types.Basic, *types.Map:
			u.whole[""] = true
		}
	}
}

// Context-specific exceptions only apply to direct outputs. Nested expressions
// and computed fallback values must pass the regular projection checks.
func (u *snapshotUse) project(q *gojq.Query, input source) (source, error) {
	if u == nil || len(q.Patterns) > 0 || len(q.FuncDefs) > 0 || len(q.Imports) > 0 {
		return projection(q, input)
	}

	if plainObject(q) {
		if len(q.Term.Object.KeyVals) == 0 && u.counted && !u.consumed {
			return selected, nil
		}

		return objectProjection(q.Term.Object, input, u, false)
	}

	if u.accepts("", q, "") {
		return selected, nil
	}

	return projection(q, input)
}

func (u *snapshotUse) accepts(key string, q *gojq.Query, shorthand string) bool {
	path := shorthand

	if q != nil {
		for q.Term != nil && q.Term.Query != nil && len(q.Term.SuffixList) == 0 && len(q.FuncDefs) == 0 && len(q.Patterns) == 0 {
			q = q.Term.Query
		}

		if q.Op == gojq.OpAlt && len(q.Patterns) == 0 && len(q.FuncDefs) == 0 {
			switch q.Right.String() {
			case "0", "null", "\"\"", "{}":
				q = q.Left
			default:
				return false
			}
		}

		if len(q.FuncDefs) > 0 || len(q.Patterns) > 0 {
			return false
		}

		switch q.String() {
		case ".metadata.uid", ".metadata.generation", ".metadata.creationTimestamp", ".metadata.resourceVersion", ".status", ".data", ".parameters":
			path = strings.TrimPrefix(q.String(), ".")
		default:
			return false
		}
	}

	switch path {
	case "metadata.creationTimestamp":
		if key != "" && (hasJSONKey(u.reads, key) || u.indirectRead(key)) {
			u.stable.creation = true
			return true
		}
	case "metadata.resourceVersion":
		if key != "" && hasJSONKey(u.versions, key) {
			u.stable.version = true
			return true
		}
	case "status":
		if !u.status[strings.ToLower(key)].complete() {
			return false
		}
		// The probe varies observedGeneration together with generation.
		u.stable.generation = true

		return true
	case "metadata.uid", "metadata.generation":
		if path == "metadata.generation" {
			u.stable.generation = true
		}

		if (key != "" && (hasJSONKey(u.reads, key) || u.indirectRead(key))) || (key == "" && u.whole[""]) {
			return true
		}

		if !u.escaped && (len(u.reads) > 0 || u.counted) {
			return false
		}

		u.review = append(u.review, "cannot confirm use of ."+path+" in the handler")

		return true
	case "data", "parameters":
		if hasJSONKey(u.fixed, key) && !hasJSONKey(u.whole, key) {
			return false
		}

		if hasJSONKey(u.whole, key) {
			return true
		}

		if len(u.reads) == 0 || u.escaped {
			u.review = append(u.review, "cannot confirm whether all keys of ."+path+" are required")
			return true
		}
	}

	return false
}

// A callback such as hash(Secret.fields) can read fields on the decoded
// receiver even when the handler passes the method as a value.
func (u *snapshotUse) methodArgument(arg ast.Expr) *ast.BlockStmt {
	sel, ok := arg.(*ast.SelectorExpr)
	if !ok || !u.analysis.info.Types[sel.X].IsType() {
		return nil
	}

	fn, ok := u.analysis.info.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Signature().Recv() == nil {
		return nil
	}

	receiver := fn.Signature().Recv()
	for _, typ := range u.decoded {
		if typ != nil && types.Identical(typ, receiver.Type()) {
			u.decoded[receiver] = typ
			return u.analysis.funcs[fn]
		}
	}

	return nil
}
