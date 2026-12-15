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
	"go/constant"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"github.com/itchyny/gojq"

	"github.com/deckhouse/dmt/pkg/errors"
)

// Object identities keep local variables separate even when hooks reuse names.
type hookAnalysis struct {
	registered   bool
	info         *types.Info
	calls        map[types.Object][]*ast.CallExpr
	values       map[types.Object]constant.Value
	init         map[types.Object]ast.Expr
	funcs        map[types.Object]*ast.BlockStmt
	bindings     []*ast.CompositeLit
	bindingTypes map[*ast.CompositeLit]types.Type
	handlers     map[*ast.CompositeLit]*ast.BlockStmt
}

func newHookAnalysis(files []*ast.File, imports *sdkImporter) *hookAnalysis {
	info, sdk := imports.info, imports.sdk
	a := &hookAnalysis{
		info:         info,
		calls:        map[types.Object][]*ast.CallExpr{},
		values:       variableInitializers(files, info),
		init:         map[types.Object]ast.Expr{},
		funcs:        imports.funcs,
		bindingTypes: map[*ast.CompositeLit]types.Type{},
		handlers:     map[*ast.CompositeLit]*ast.BlockStmt{},
	}

	var registrations []*ast.CallExpr

	declBlock := map[types.Object]ast.Node{}
	builders := map[types.Object]*ast.CompositeLit{}
	changed := map[types.Object]bool{}

	var writes []*ast.AssignStmt

	blocks := map[*ast.AssignStmt]ast.Node{}
	zero := map[types.Object]*ast.CompositeLit{}
	replaced := map[*ast.CompositeLit]bool{}

	declare := func(id *ast.Ident, rhs ast.Expr, block ast.Node) {
		obj := info.Defs[id]
		if obj == nil || id.Name == "_" {
			return
		}

		if rhs == nil {
			a.init[obj] = ast.NewIdent("nil")
		} else {
			a.init[obj] = rhs
		}

		if !isSubscription(obj.Type(), sdk) {
			return
		}

		var lit *ast.CompositeLit

		if rhs == nil {
			if _, ptr := types.Unalias(obj.Type()).(*types.Pointer); ptr {
				return
			}
		}

		if rhs == nil || isNew(rhs, info, sdk) {
			lit = &ast.CompositeLit{Lbrace: id.Pos(), Rbrace: id.End()}
			a.bindings = append(a.bindings, lit)
			a.bindingTypes[lit] = obj.Type()

			a.init[obj] = lit
			if rhs == nil {
				zero[obj] = lit
			}
		} else {
			lit, _ = unref(rhs).(*ast.CompositeLit)
		}

		if lit != nil {
			builders[obj] = lit
			declBlock[obj] = block
		}
	}

	for _, file := range files {
		ast.PreorderStack(file, nil, func(node ast.Node, parents []ast.Node) bool {
			switch n := node.(type) {
			case *ast.Ident:
				// A later assignment cannot replace an already used zero value.
				delete(zero, info.Uses[n])
			case *ast.ValueSpec:
				block := enclosingBlock(parents)

				for i, id := range n.Names {
					if len(n.Values) == 0 {
						declare(id, nil, block)
					} else if len(n.Values) == len(n.Names) {
						declare(id, n.Values[i], block)
					}
				}
			case *ast.AssignStmt:
				if len(n.Lhs) != len(n.Rhs) {
					return true
				}

				block := enclosingBlock(parents)
				blocks[n] = block

				writes = append(writes, n)
				for i, x := range n.Lhs {
					if id, ok := x.(*ast.Ident); ok {
						if info.Defs[id] != nil {
							declare(id, n.Rhs[i], block)
						} else {
							obj := info.Uses[id]

							changed[obj] = true
							if lit := zero[obj]; lit != nil && block != nil && block == declBlock[obj] {
								if _, ok := unref(n.Rhs[i]).(*ast.CompositeLit); ok {
									replaced[lit] = true
								}
							}
						}
					}
				}
			case *ast.CompositeLit:
				if t := info.TypeOf(n); isSubscription(t, sdk) {
					a.bindings = append(a.bindings, n)
					a.bindingTypes[n] = t
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && !id.IsExported() {
					obj := info.Uses[id]
					if _, ok := obj.(*types.Func); ok {
						a.calls[obj] = append(a.calls[obj], n)
					}
				}

				if len(n.Args) == 2 {
					registrations = append(registrations, n)
				}
			}

			return true
		})
	}

	a.bindings = slices.DeleteFunc(a.bindings, func(lit *ast.CompositeLit) bool { return replaced[lit] })
	for obj := range changed {
		delete(a.init, obj)
	}
	// Reconstruct straight-line field assignments on a declared SDK config.
	for _, w := range writes {
		for i, x := range w.Lhs {
			sel, ok := x.(*ast.SelectorExpr)
			if !ok {
				continue
			}

			id, ok := sel.X.(*ast.Ident)
			if !ok {
				continue
			}

			if lit := builders[info.Uses[id]]; lit != nil {
				value := w.Rhs[i]

				sameBlock := blocks[w] != nil && blocks[w] == declBlock[info.Uses[id]]
				if sel.Sel.Name == "JqFilter" && (!sameBlock || literalField(lit, "JqFilter") != nil) {
					value = &ast.BadExpr{}
				}

				lit.Elts = append([]ast.Expr{&ast.KeyValueExpr{Key: sel.Sel, Value: value}}, lit.Elts...)
			}
		}
	}

	for _, reg := range registrations {
		if !a.isRegistration(reg.Fun) {
			continue
		}

		a.registered = true

		body := a.body(reg.Args[1])

		cfg, ok := a.resolve(reg.Args[0]).(*ast.CompositeLit)
		if !ok {
			continue
		}

		list, ok := a.resolve(literalField(cfg, "Kubernetes")).(*ast.CompositeLit)
		if !ok {
			continue
		}

		for _, elem := range list.Elts {
			if lit, ok := a.resolve(elem).(*ast.CompositeLit); ok {
				a.handlers[lit] = body
			}
		}
	}

	return a
}

func enclosingBlock(parents []ast.Node) ast.Node {
	for _, parent := range slices.Backward(parents) {
		switch parent.(type) {
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.IfStmt, *ast.ForStmt:
			return parent
		}
	}

	return nil
}

func isNew(expr ast.Expr, info *types.Info, sdk *types.Package) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}

	id, ok := call.Fun.(*ast.Ident)

	return ok && id.Name == "new" && isSubscription(info.TypeOf(call.Args[0]), sdk)
}

func unref(expr ast.Expr) ast.Expr {
	expr = ast.Unparen(expr)
	if u, ok := expr.(*ast.UnaryExpr); ok && u.Op == token.AND {
		return ast.Unparen(u.X)
	}

	return expr
}

func (a *hookAnalysis) resolve(expr ast.Expr) ast.Expr {
	for range 32 {
		expr = unref(expr)

		id, ok := expr.(*ast.Ident)
		if !ok {
			return expr
		}

		next := a.init[a.info.Uses[id]]
		if next == nil {
			return expr
		}

		expr = next
	}

	return nil
}

func (a *hookAnalysis) body(expr ast.Expr) *ast.BlockStmt {
	switch f := a.resolve(expr).(type) {
	case *ast.Ident:
		return a.funcs[a.info.Uses[f]]
	case *ast.FuncLit:
		return f.Body
	case *ast.SelectorExpr:
		return a.funcs[a.info.Uses[f.Sel]]
	}

	return nil
}

func method(expr ast.Expr) string {
	switch f := expr.(type) {
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr:
		return method(f.X)
	case *ast.Ident:
		return f.Name
	}

	return ""
}

func (a *hookAnalysis) str(expr ast.Expr) (string, bool) {
	v := constantValue(a.info, expr)
	if id, ok := ast.Unparen(expr).(*ast.Ident); ok && v == nil {
		v = a.values[a.info.Uses[id]]
	}

	if sel, ok := ast.Unparen(expr).(*ast.SelectorExpr); ok && v == nil {
		v = a.values[a.info.Uses[sel.Sel]]
	}

	if v == nil || v.Kind() != constant.String {
		return "", false
	}

	return constant.StringVal(v), true
}

// Only compare selectors whose complete structure is known.
func (a *hookAnalysis) signature(expr ast.Expr, depth int) (string, bool) {
	if depth > 20 {
		return "", false
	}

	if str, ok := a.str(expr); ok {
		return strconv.Quote(str), true
	}

	expr = a.resolve(expr)
	if expr == nil || method(expr) == "nil" {
		return "", true
	}

	switch n := expr.(type) {
	case *ast.CompositeLit:
		var parts []string

		for _, e := range n.Elts {
			prefix := ""

			if kv, ok := e.(*ast.KeyValueExpr); ok {
				if id, ok := kv.Key.(*ast.Ident); ok && a.info.Uses[id] == nil {
					prefix = id.Name
				} else {
					key, ok := a.str(kv.Key)
					if !ok {
						return "", false
					}

					prefix = strconv.Quote(key)
				}

				prefix += ":"
				e = kv.Value
			}

			part, ok := a.signature(e, depth+1)
			if !ok {
				return "", false
			}

			parts = append(parts, prefix+part)
		}

		slices.Sort(parts)

		return "{" + strings.Join(parts, ",") + "}", true
	case *ast.BasicLit:
		return n.Value, true
	}

	return "", false
}

func (a *hookAnalysis) checkDuplicate(lit *ast.CompositeLit, q *gojq.Query, seen map[string]string, location string, errs *errors.LintRuleErrorsList) {
	kind, ok := a.str(literalField(lit, "Kind"))
	if !ok {
		return
	}

	version := "v1"
	if expr := literalField(lit, "APIVersion"); expr != nil {
		version, ok = a.str(expr)
		if !ok {
			return
		}
	}

	parts := []string{a.subscriptionType(lit), version, kind, q.String()}

	for _, key := range []string{"NameSelector", "NamespaceSelector", "LabelSelector", "FieldSelector"} {
		v, ok := a.signature(literalField(lit, key), 0)
		if !ok {
			return
		}

		parts = append(parts, v)
	}

	sig := strings.Join(parts, "\x00")
	if prev, exists := seen[sig]; exists {
		errs.Warnf("duplicate %s subscription with the same selectors and JqFilter as %s", kind, prev)
	} else {
		seen[sig] = location
	}
}

// A private factory can interpolate different paths at each call site.
// Every expansion must be known, even if some calls use the same path.
func (a *hookAnalysis) filterVariants(expr ast.Expr) []string {
	if expr == nil {
		return nil
	}

	if v, ok := a.str(expr); ok {
		return []string{v}
	}

	for fn, calls := range a.calls {
		body := a.funcs[fn]
		if body == nil || expr.Pos() < body.Pos() || expr.End() > body.End() {
			continue
		}

		params := fn.Type().(*types.Signature).Params()

		var variants []string

		for _, call := range calls {
			if len(call.Args) != params.Len() {
				return nil
			}

			val := formattedString(a.info, expr, func(arg ast.Expr) constant.Value {
				if id, ok := arg.(*ast.Ident); ok {
					for i := range params.Len() {
						if a.info.Uses[id] == params.At(i) {
							return a.info.Types[call.Args[i]].Value
						}
					}
				}

				return a.info.Types[arg].Value
			})
			if val == nil {
				return nil
			}

			v := constant.StringVal(val)
			if !slices.Contains(variants, v) {
				variants = append(variants, v)
			}
		}

		return variants
	}

	return nil
}
