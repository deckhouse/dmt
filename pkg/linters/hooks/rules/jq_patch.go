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
	"go/types"
	"slices"
	"strings"

	"github.com/itchyny/gojq"

	"github.com/deckhouse/dmt/pkg/errors"
)

func (a *hookAnalysis) checkPatch(lit *ast.CompositeLit, q *gojq.Query, call *ast.CallExpr, errs *errors.LintRuleErrorsList) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || method(sel.X) != "PatchCollector" || len(call.Args) < 4 {
		return false
	}

	kind, known := a.str(literalField(lit, "Kind"))

	target, _ := a.str(call.Args[2])
	if !known || !strings.EqualFold(kind, target) {
		return false
	}

	if version, ok := a.str(call.Args[1]); ok {
		v, known := a.str(literalField(lit, "APIVersion"))
		if !known && literalField(lit, "APIVersion") == nil {
			v = "v1"
			known = true
		}

		if known && v != version {
			return false
		}
	}

	if a.eventsDisabled(lit) {
		return false
	}

	if len(call.Args) >= 5 {
		if a.excludes(literalField(lit, "NameSelector"), call.Args[4]) {
			return false
		}

		if ns, ok := a.resolve(literalField(lit, "NamespaceSelector")).(*ast.CompositeLit); ok && a.excludes(literalField(ns, "NameSelector"), call.Args[3]) {
			return false
		}
	}

	var writes []fieldPath

	switch sel.Sel.Name {
	case "PatchWithMerge":
		writes = a.mergeFields(call.Args[0], nil)
	case "PatchWithJSON":
		writes = a.jsonWrites(call.Args[0])
	case "PatchWithJQ":
		if raw, ok := a.str(call.Args[0]); ok {
			if patch, err := gojq.Parse(raw); err == nil && patch.Op >= gojq.OpAssign {
				writes = append(writes, jqPath(patch.Left))
			}
		}
	}

	if len(writes) == 0 {
		return false
	}

	reads := []fieldPath{watchedPath(q)}
	for _, p := range outputs(q) {
		reads = append(reads, p)
	}

	for _, w := range writes {
		for _, r := range reads {
			n := min(len(w), len(r))
			if n > 0 && slices.Equal(w[:n], r[:n]) {
				errs.Warnf("possible hook feedback loop: %s patch changes watched field %s; check that repeated updates converge", kind, strings.Join(w, "."))
				return true
			}
		}
	}

	return false
}

func (a *hookAnalysis) excludes(selector, target ast.Expr) bool {
	lit, ok := a.resolve(selector).(*ast.CompositeLit)
	if !ok {
		return false
	}

	names, ok := a.resolve(literalField(lit, "MatchNames")).(*ast.CompositeLit)
	if !ok || len(names.Elts) == 0 {
		return false
	}

	name, ok := a.str(target)
	if !ok {
		return false
	}

	for _, x := range names.Elts {
		if v, ok := a.str(x); !ok || v == name {
			return false
		}
	}

	return true
}

func (a *hookAnalysis) mergeFields(e ast.Expr, prefix fieldPath) []fieldPath {
	obj, ok := a.resolve(e).(*ast.CompositeLit)
	if !ok || len(prefix) > 20 {
		return []fieldPath{prefix}
	}

	var fields []fieldPath

	for _, elem := range obj.Elts {
		if kv, ok := elem.(*ast.KeyValueExpr); ok {
			if key, ok := a.str(kv.Key); ok {
				fields = append(fields, a.mergeFields(kv.Value, append(slices.Clone(prefix), key))...)
			}
		}
	}

	return fields
}

func (a *hookAnalysis) jsonWrites(expr ast.Expr) []fieldPath {
	ops, ok := a.resolve(expr).(*ast.CompositeLit)
	if !ok {
		return nil
	}

	var writes []fieldPath

	for _, op := range ops.Elts {
		obj, ok := a.resolve(op).(*ast.CompositeLit)
		if !ok {
			continue
		}

		var operation, path string

		for _, elem := range obj.Elts {
			kv, ok := elem.(*ast.KeyValueExpr)
			if !ok {
				continue
			}

			key, known := a.str(kv.Key)
			if !known {
				key = strings.ToLower(method(kv.Key))
			}

			switch key {
			case "op", "operation":
				operation, _ = a.str(kv.Value)
			case "path":
				path, _ = a.str(kv.Value)
			}
		}

		if operation == "test" || !strings.HasPrefix(path, "/") {
			continue
		}

		parts := strings.Split(path[1:], "/")
		for i, s := range parts {
			parts[i] = jsonPointerDecoder.Replace(s)
		}

		writes = append(writes, parts)
	}

	return writes
}

var jsonPointerDecoder = strings.NewReplacer("~1", "/", "~0", "~")

func (a *hookAnalysis) eventsDisabled(lit *ast.CompositeLit) bool {
	e := a.resolve(literalField(lit, "ExecuteHookOnEvents"))
	if c, ok := e.(*ast.CallExpr); ok && len(c.Args) == 1 {
		switch method(c.Fun) {
		case "Bool", "To", "new":
			e = a.resolve(c.Args[0])
		}
	}

	id, ok := e.(*ast.Ident)

	return ok && id.Name == "false" && a.info.Uses[id] == types.Universe.Lookup("false")
}
