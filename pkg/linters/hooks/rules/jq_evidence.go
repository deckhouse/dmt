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
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// Only allow a complete status when the decoded schema is known and every
// exported JSON field is read. Maps and unresolved external types fail closed.
type statusReads struct {
	schema *types.Struct
	read   map[string]bool
}

func (s *statusReads) complete() bool {
	if s == nil {
		return false
	}

	fields := 0

	for i := range s.schema.NumFields() {
		f := s.schema.Field(i)
		if jsonField(s.schema, f.Name()) == "" {
			continue
		}

		if !s.read[f.Name()] {
			return false
		}

		fields++
	}

	return fields > 0
}

func (u *snapshotUse) statusValue(e ast.Expr) *statusReads {
	sel, ok := unref(e).(*ast.SelectorExpr)
	if !ok {
		return nil
	}

	_, typ := u.source(sel.X)
	if typ == nil {
		return nil
	}

	key := strings.ToLower(jsonField(typ, sel.Sel.Name))
	if key == "" {
		return nil
	}

	field, _, _ := types.LookupFieldOrMethod(typ, true, nil, sel.Sel.Name)
	if field == nil {
		return nil
	}

	return u.schema(key, field.Type())
}

func (u *snapshotUse) schema(key string, t types.Type) *statusReads {
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}

	st, ok := t.Underlying().(*types.Struct)
	if !ok {
		return nil
	}

	if u.status[key] == nil {
		u.status[key] = &statusReads{schema: st, read: map[string]bool{}}
	}

	return u.status[key]
}

func (u *snapshotUse) recordMarshal(f *ast.SelectorExpr, arg ast.Expr) {
	id, ok := f.X.(*ast.Ident)
	if !ok {
		return
	}

	pkg, ok := u.analysis.info.Uses[id].(*types.PkgName)
	if !ok {
		return
	}

	switch pkg.Imported().Path() {
	case "encoding/json", "sigs.k8s.io/yaml", "gopkg.in/yaml.v2", "gopkg.in/yaml.v3", "go.yaml.in/yaml/v3":
	default:
		return
	}

	sel, ok := arg.(*ast.SelectorExpr)
	if !ok {
		return
	}

	_, typ := u.source(sel.X)
	if typ == nil {
		return
	}
	// Kubernetes types may be unavailable to the offline importer.
	key := jsonField(typ, sel.Sel.Name)
	if key == "" {
		key = sel.Sel.Name
	}

	u.whole[key] = true
}

func (u *snapshotUse) recordCall(call *ast.CallExpr) {
	info := u.analysis.info

	var fn types.Object

	switch f := call.Fun.(type) {
	case *ast.Ident:
		fn = info.Uses[f]
	case *ast.SelectorExpr:
		fn = info.Uses[f.Sel]
		if f.Sel.Name == "Delete" && len(call.Args) >= 3 {
			for _, arg := range call.Args[2:] {
				u.deletePrecondition(arg)
			}
		}

		if f.Sel.Name == "Marshal" && len(call.Args) == 1 {
			u.recordMarshal(f, call.Args[0])
		}
	case *ast.IndexExpr:
		// A generic snapshot decoder may fill a field in a larger input struct.
		if len(call.Args) == 2 && u.decoder(f.X) {
			if key, ok := u.analysis.str(call.Args[1]); ok && key == u.name {
				u.indirect[info.TypeOf(f.Index)] = true
			}
		}
	}

	body := u.analysis.funcs[fn]
	if body == nil {
		return
	}

	params := fn.Type().(*types.Signature).Params()
	if params.Len() != len(call.Args) {
		return
	}

	for i, arg := range call.Args {
		status := u.statusValue(arg)
		if status == nil {
			if _, typ := u.source(arg); typ != nil {
				status = u.schema("", typ)
			}
		}

		if status == nil {
			continue
		}

		writes := map[ast.Expr]bool{}

		for n := range ast.Preorder(body) {
			if assign, ok := n.(*ast.AssignStmt); ok && assign.Tok == token.ASSIGN {
				for _, lhs := range assign.Lhs {
					writes[ast.Unparen(lhs)] = true
				}
			}

			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := unref(sel.X).(*ast.Ident); ok && !writes[sel] && info.Uses[id] == params.At(i) {
					status.read[sel.Sel.Name] = true
				}
			}
		}
	}
}

// A stale version must stop the operation. Merely printing, copying or
// checking the presence of a resourceVersion is not a concurrency guard.
func (u *snapshotUse) versionGuard(stmt *ast.IfStmt) {
	if len(stmt.Body.List) == 0 {
		return
	}

	switch end := stmt.Body.List[len(stmt.Body.List)-1].(type) {
	case *ast.ReturnStmt:
	case *ast.BranchStmt:
		if end.Tok != token.CONTINUE && end.Tok != token.BREAK {
			return
		}
	default:
		return
	}

	var check func(ast.Expr)

	check = func(expr ast.Expr) {
		cmp, ok := ast.Unparen(expr).(*ast.BinaryExpr)
		if !ok {
			return
		}

		if cmp.Op == token.LOR {
			check(cmp.X)
			check(cmp.Y)

			return
		}

		if cmp.Op != token.NEQ {
			return
		}

		u.checkVersionPair(cmp.X, cmp.Y)
		u.checkVersionPair(cmp.Y, cmp.X)
	}
	check(stmt.Cond)
}

func (u *snapshotUse) checkVersionPair(snapshot, live ast.Expr) {
	s, ok := ast.Unparen(snapshot).(*ast.SelectorExpr)
	if !ok {
		return
	}

	other, ok := ast.Unparen(live).(*ast.SelectorExpr)
	if !ok || other.Sel.Name != "ResourceVersion" {
		return
	}

	_, typ := u.source(s.X)

	_, same := u.source(other.X)
	if typ == nil || same != nil {
		return
	}

	if key := jsonField(typ, s.Sel.Name); key != "" {
		u.versions[key] = true
	}
}

// Recognize local snapshot helpers by the SDK operations in their bodies.
func (u *snapshotUse) decoder(expr ast.Expr) bool {
	var id *ast.Ident

	switch f := expr.(type) {
	case *ast.SelectorExpr:
		id = f.Sel
	case *ast.Ident:
		id = f
	default:
		return false
	}

	body := u.analysis.funcs[u.analysis.info.Uses[id]]
	if body == nil {
		return false
	}

	get, decode := false, false

	for n := range ast.Preorder(body) {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				get = get || sel.Sel.Name == "Get" && method(sel.X) == "Snapshots"
				decode = decode || sel.Sel.Name == "UnmarshalTo"
			}
		}
	}

	return get && decode
}

// A parser returning []T can feed a scheduler via a slice of interfaces.
// Follow the methods actually required by that interface on each literal.
func (u *snapshotUse) interfaceMethods(lit *ast.CompositeLit) []*ast.BlockStmt {
	info := u.analysis.info

	typ := info.TypeOf(lit)
	if typ == nil {
		return nil
	}

	list, ok := typ.Underlying().(*types.Slice)
	if !ok {
		return nil
	}

	iface, ok := list.Elem().Underlying().(*types.Interface)
	if !ok {
		return nil
	}

	var bodies []*ast.BlockStmt

	for _, elem := range lit.Elts {
		t := info.TypeOf(elem)
		if t == nil {
			continue
		}

		for i := range iface.NumMethods() {
			m := iface.Method(i)

			obj, _, _ := types.LookupFieldOrMethod(t, false, m.Pkg(), m.Name())
			if body := u.analysis.funcs[obj]; body != nil {
				bodies = append(bodies, body)
			}
		}
	}

	return bodies
}

func (u *snapshotUse) indirectRead(key string) bool {
	if len(u.indirect) == 0 {
		return false
	}

	info := u.analysis.info
	for body := range u.visited {
		for n := range ast.Preorder(body) {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				continue
			}

			t := info.TypeOf(sel.X)
			if t == nil {
				continue
			}

			if p, ok := t.(*types.Pointer); ok {
				t = p.Elem()
			}

			if !u.writes[sel] && u.indirect[t] && strings.EqualFold(jsonField(t, sel.Sel.Name), key) {
				return true
			}
		}
	}

	return false
}

// A controller-runtime client can pass the version from the snapshot directly
// to the API server instead of comparing it with a fresh object in the hook.
func (u *snapshotUse) deletePrecondition(arg ast.Expr) {
	lit, ok := u.analysis.resolve(arg).(*ast.CompositeLit)
	if !ok {
		return
	}

	typ, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "Preconditions" {
		return
	}

	id, ok := typ.X.(*ast.Ident)
	if !ok {
		return
	}

	pkg, ok := u.analysis.info.Uses[id].(*types.PkgName)
	if !ok || pkg.Imported().Path() != "sigs.k8s.io/controller-runtime/pkg/client" {
		return
	}

	sel, ok := u.analysis.resolve(literalField(lit, "ResourceVersion")).(*ast.SelectorExpr)
	if !ok {
		return
	}

	if _, t := u.source(sel.X); t != nil {
		if key := jsonField(t, sel.Sel.Name); key != "" {
			u.versions[key] = true
		}
	}
}
