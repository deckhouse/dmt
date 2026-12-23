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
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/itchyny/gojq"
)

func parseProjection(filter string) (*gojq.Query, error) {
	if strings.TrimSpace(filter) == "" {
		return nil, errors.New("expected a non-empty projection of the required fields")
	}

	query, err := gojq.Parse(filter)
	if err != nil {
		return nil, fmt.Errorf("parse jq projection: %w", err)
	}

	return query, nil
}

func validateQuery(q *gojq.Query, kind string, usage *snapshotUse) (source, error) {
	if name := unstableFunction(reflect.ValueOf(q)); name != "" {
		return literal, fmt.Errorf("non-deterministic jq function %s changes snapshots independently of the object", name)
	}

	code, err := gojq.Compile(q)
	if err != nil {
		return literal, fmt.Errorf("compile jq projection: %w", err)
	}

	input := resource
	if kind == "Node" {
		input = nodeResource
	}

	result, err := usage.project(q, input)
	if err != nil {
		return literal, err
	}

	if result == dataMap {
		return literal, errors.New("select the required .data keys instead of the entire map")
	}

	if !result.allowed() {
		return literal, errors.New("select explicit fields instead of a whole resource, metadata, data or status")
	}

	var keep stableInputs
	if usage != nil {
		keep = usage.stable
	}

	return result, checkStability(q, code, keep)
}

// Track the input at each pipe. Once the input is projected, later stages
// cannot read the original resource. Bindings that could retain it are rejected.
type source int

const (
	literal source = iota
	selected
	managedFields
	resource
	nodeResource
	nodeMetadata
	nodeLabels
	objectList
	listEntry
	narrow
	dataMap
	metadata
)

func (s source) allowed() bool {
	return s == selected || s == managedFields || s == nodeLabels
}

// Keep the all-labels warning when a projection nests the map in an object.
func (s source) include(child source) (source, error) {
	switch {
	case child == literal:
		return s, nil
	case !child.allowed():
		return literal, errors.New("select individual fields from resource, metadata, data or status")
	case child == nodeLabels || s == nodeLabels:
		return nodeLabels, nil
	default:
		return selected, nil
	}
}

// Only testing for deletion is allowed. Reading the timestamp itself, even
// alongside an allowed comparison in the same object, still fails.
func deletionCheck(path, other *gojq.Query, input source) bool {
	if other.Term == nil || other.Term.Type != gojq.TermTypeNull || len(other.Term.SuffixList) != 0 {
		return false
	}

	t := path.Term
	if t == nil || t.Type != gojq.TermTypeIndex {
		return false
	}

	switch input {
	case resource, nodeResource:
		return indexName(t.Index) == "metadata" && len(t.SuffixList) == 1 && indexName(t.SuffixList[0].Index) == "deletionTimestamp"
	case metadata, nodeMetadata:
		return indexName(t.Index) == "deletionTimestamp" && len(t.SuffixList) == 0
	default:
		return false
	}
}

func projection(q *gojq.Query, input source) (source, error) {
	if q == nil {
		return literal, nil
	}

	if len(q.Patterns) > 0 || len(q.FuncDefs) > 0 {
		return literal, errors.New("cannot verify jq bindings or function definitions")
	}

	if q.Op == gojq.OpPipe {
		left, err := projection(q.Left, input)
		if err != nil {
			return literal, err
		}

		if left == literal || left == selected {
			return left, nil
		}

		return projection(q.Right, left)
	}

	if q.Op == gojq.OpAlt && emptyCollection(q.Right) {
		return projection(q.Left, input)
	}

	if (q.Op == gojq.OpEq || q.Op == gojq.OpNe) && (deletionCheck(q.Left, q.Right, input) || deletionCheck(q.Right, q.Left, input) || generationCheck(q, input)) {
		return selected, nil
	}

	if q.Op != 0 {
		if q.Op >= gojq.OpAssign {
			return literal, errors.New("updates retain the input object")
		}

		return combine(input, q.Left, q.Right)
	}

	if q.Term == nil {
		return literal, errors.New("expected a jq expression")
	}

	result, err := termSource(q.Term, input)
	if err != nil {
		return literal, err
	}

	t := q.Term
	for _, suffix := range t.SuffixList {
		if idx := suffix.Index; idx != nil {
			// Index expressions are evaluated against the original input.
			if _, err := combine(input, idx.Start, idx.End); err != nil {
				return literal, err
			}

			if idx.Str != nil && idx.Str.Queries != nil {
				return literal, errors.New("cannot verify interpolated index")
			}
		}

		if result == dataMap && metadataMapKey(suffix.Index) {
			result = selected
			continue
		}

		if result == objectList && (suffix.Iter || numericIndex(suffix.Index)) {
			result = listEntry
			continue
		}

		if result == managedFields && (suffix.Iter || numericIndex(suffix.Index)) {
			continue
		}

		if result == literal || result == selected || suffix.Optional {
			continue
		}

		var err error

		result, err = field(result, indexName(suffix.Index))
		if err != nil {
			return literal, err
		}
	}

	return result, nil
}

func termSource(t *gojq.Term, input source) (source, error) {
	switch t.Type {
	case gojq.TermTypeIndex:
		return field(input, indexName(t.Index))
	case gojq.TermTypeIdentity:
		return input, nil
	case gojq.TermTypeQuery:
		return projection(t.Query, input)
	case gojq.TermTypeObject:
		return objectProjection(t.Object, input, nil, false)
	case gojq.TermTypeArray:
		return combine(input, t.Array.Query)
	case gojq.TermTypeString:
		return combine(input, t.Str.Queries...)
	case gojq.TermTypeTrue, gojq.TermTypeFalse, gojq.TermTypeNull, gojq.TermTypeNumber:
		return literal, nil
	case gojq.TermTypeUnary:
		return combine(input, &gojq.Query{Term: t.Unary.Term})
	case gojq.TermTypeIf:
		if t.If.Else == nil {
			return literal, errors.New("jq if without else can retain the input")
		}

		branches := []*gojq.Query{t.If.Cond, t.If.Then, t.If.Else}
		for _, e := range t.If.Elif {
			branches = append(branches, e.Cond, e.Then)
		}

		return combine(input, branches...)
	case gojq.TermTypeFunc:
		f := t.Func
		if (input == metadata || input == nodeMetadata) && f.Name == "has" && len(f.Args) == 1 && stringKey(f.Args[0]) && f.Args[0].Term.Str.Str == "deletionTimestamp" {
			return selected, nil
		}

		if input == objectList && f.Name == "length" {
			return selected, nil
		}

		if (input == nodeLabels || input == dataMap) && f.Name == "keys" {
			return selected, nil
		}

		if input == nodeLabels && f.Name == "to_entries" {
			return selected, nil
		}

		if f.Name == "first" && len(f.Args) == 1 {
			return combine(input, f.Args[0])
		}

		if (f.Name == "any" || f.Name == "all") && len(f.Args) == 2 {
			// The predicate receives the projected generator result.
			out, err := projection(f.Args[0], input)
			if err != nil {
				return literal, err
			}

			if out == selected || out == listEntry {
				return selected, nil
			}
		}

		if t.Func.Name == "empty" {
			return literal, nil
		}

		if input == dataMap && explicitDataKeys(t.Func) {
			return selected, nil
		}

		if input == managedFields && t.Func.Name == "map" {
			return combine(input, t.Func.Args...)
		}

		if t.Func.Name == "select" {
			if _, err := combine(input, t.Func.Args...); err != nil {
				return literal, err
			}

			return input, nil
		}

		return literal, fmt.Errorf("project .spec or stable .metadata fields before calling %s", t.Func.Name)
	default:
		return literal, fmt.Errorf("cannot verify jq expression %s", t)
	}
}

func combine(input source, queries ...*gojq.Query) (source, error) {
	result := literal

	for _, q := range queries {
		child, err := projection(q, input)
		if err != nil {
			return literal, err
		}

		result, err = result.include(child)
		if err != nil {
			return literal, err
		}
	}

	return result, nil
}

func field(input source, name string) (source, error) {
	switch input {
	case nodeResource:
		switch name {
		case "metadata":
			return nodeMetadata, nil
		case "spec":
			return narrow, nil
		}

		return field(resource, name)
	case nodeMetadata:
		if name == "labels" {
			return nodeLabels, nil
		}

		if name == "annotations" {
			return narrow, nil
		}

		return field(metadata, name)
	case narrow, dataMap, nodeLabels, listEntry:
		if name == "" {
			return literal, errors.New("select a specific field with a static key")
		}

		return selected, nil
	case resource:
		switch name {
		case "data":
			return dataMap, nil
		case "status":
			return narrow, nil
		case "webhooks", "subjects":
			return objectList, nil
		case "parameters":
			return narrow, nil
		case "kind", "apiVersion", "type", "allowVolumeExpansion", "provisioner", "volumeBindingMode", "reclaimPolicy":
			return selected, nil
		case "spec":
			return selected, nil
		case "metadata":
			return metadata, nil
		}

		return literal, fmt.Errorf("unsupported top-level field .%s", name)
	case managedFields:
		switch name {
		case "manager", "operation", "apiVersion", "fieldsType", "fieldsV1", "subresource":
			return selected, nil
		}

		return literal, fmt.Errorf("unsafe .metadata.managedFields entry field %q", name)
	case metadata:
		switch name {
		case "managedFields":
			return managedFields, nil
		case "ownerReferences":
			return objectList, nil
		case "name", "namespace", "labels", "annotations", "finalizers":
			return selected, nil
		}

		return literal, fmt.Errorf("unsafe .metadata.%s: select stable fields or a deletion flag", name)
	default:
		return input, nil
	}
}

func numericIndex(idx *gojq.Index) bool {
	return idx != nil && idx.Start != nil && idx.Start.Term != nil && idx.Start.Term.Type == gojq.TermTypeNumber
}

// Only a single, statically named annotation or label can supply a data key.
// jqPath alone also accepts iterators, which could select multiple entries.
func metadataMapKey(idx *gojq.Index) bool {
	if idx == nil || idx.IsSlice || idx.Start == nil {
		return false
	}

	path := jqPath(idx.Start)

	return len(path) == 3 && len(idx.Start.Term.SuffixList) == 2 &&
		path[0] == "metadata" && (path[1] == "annotations" || path[1] == "labels")
}

func indexName(idx *gojq.Index) string {
	if idx == nil {
		return ""
	}

	if idx.Str != nil {
		return idx.Str.Str
	}

	if q := idx.Start; q != nil && !idx.IsSlice && q.Term != nil && q.Term.Str != nil && len(q.Term.SuffixList) == 0 && q.Term.Str.Queries == nil {
		return q.Term.Str.Str
	}

	return idx.Name
}

// Recognize with_entries(select(.key == "x")) and the equivalent IN form.
// Arbitrary predicates could retain the whole Secret.
func explicitDataKeys(f *gojq.Func) bool {
	if f.Name != "with_entries" || len(f.Args) != 1 {
		return false
	}

	sel := f.Args[0].Term
	if sel == nil || sel.Func == nil || sel.Func.Name != "select" || len(sel.Func.Args) != 1 || len(sel.SuffixList) != 0 {
		return false
	}

	pred := sel.Func.Args[0]
	if pred.Left == nil || pred.Left.String() != ".key" || pred.Right == nil {
		return false
	}

	switch pred.Op {
	case gojq.OpEq:
		return stringKey(pred.Right)
	case gojq.OpPipe:
		right := pred.Right.Term
		if right == nil || right.Func == nil || right.Func.Name != "IN" || len(right.Func.Args) != 1 || len(right.SuffixList) != 0 {
			return false
		}

		return stringKeyList(right.Func.Args[0])
	}

	return false
}

func stringKey(q *gojq.Query) bool {
	return q.Term != nil && q.Term.Str != nil && q.Term.Str.Queries == nil && len(q.Term.SuffixList) == 0
}

func stringKeyList(q *gojq.Query) bool {
	if q.Op == gojq.OpComma {
		return stringKeyList(q.Left) && stringKeyList(q.Right)
	}

	return stringKey(q)
}

// gojq exposes no generic visitor. Inspect the parsed tree, including functions
// in interpolations and downstream stages, without matching strings or keys.
func unstableFunction(v reflect.Value) string {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			return ""
		}

		if f, ok := v.Interface().(*gojq.Func); ok {
			switch f.Name {
			case "now", "input", "inputs", "env", "$ENV":
				return f.Name
			}
		}

		return unstableFunction(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if name := unstableFunction(v.Field(i)); name != "" {
				return name
			}
		}
	case reflect.Slice:
		for i := range v.Len() {
			if name := unstableFunction(v.Index(i)); name != "" {
				return name
			}
		}
	}

	return ""
}

func emptyCollection(q *gojq.Query) bool {
	t := q.Term
	return t != nil && len(t.SuffixList) == 0 && ((t.Object != nil && len(t.Object.KeyVals) == 0) || (t.Array != nil && t.Array.Query == nil))
}

// Reconciliation readiness is a boolean, unlike a raw revision counter.
func generationCheck(q *gojq.Query, input source) bool {
	if input != resource && input != nodeResource {
		return false
	}

	a, b := jqPath(q.Left), jqPath(q.Right)
	generation := fieldPath{"metadata", "generation"}
	observed := fieldPath{"status", "observedGeneration"}

	return slices.Equal(a, generation) && slices.Equal(b, observed) || slices.Equal(a, observed) && slices.Equal(b, generation)
}

func plainObject(q *gojq.Query) bool {
	return q != nil && q.Term != nil && q.Term.Object != nil && len(q.Term.SuffixList) == 0 &&
		len(q.Patterns) == 0 && len(q.FuncDefs) == 0 && len(q.Imports) == 0
}

func objectProjection(obj *gojq.Object, input source, usage *snapshotUse, inMetadata bool) (source, error) {
	result := literal

	for _, kv := range obj.KeyVals {
		if kv.KeyQuery != nil || (kv.KeyString != nil && kv.KeyString.Queries != nil) {
			return literal, errors.New("cannot verify dynamic object keys")
		}

		var (
			child source
			err   error
		)

		name := kv.Key
		if kv.KeyString != nil {
			name = kv.KeyString.Str
		}

		switch {
		case usage != nil && !inMetadata && name == "metadata" && plainObject(kv.Val):
			child, err = objectProjection(kv.Val.Term.Object, input, usage, true)
		case inMetadata && name == "creationTimestamp" && usage.creationRead && kv.Val != nil && kv.Val.String() == ".metadata.creationTimestamp":
			usage.stable.creation = true
			child = selected
		case usage != nil && !inMetadata && usage.accepts(name, kv.Val, kv.Key):
			child = selected
		case kv.Val != nil:
			child, err = projection(kv.Val, input)
		default:
			child, err = field(input, name)
		}

		if err != nil {
			return literal, fmt.Errorf("output %q: %w", name, err)
		}

		result, err = result.include(child)
		if err != nil {
			return literal, fmt.Errorf("output %q: %w", name, err)
		}
	}

	return result, nil
}
