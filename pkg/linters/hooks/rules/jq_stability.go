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
	"strconv"

	"github.com/itchyny/gojq"
)

type stableInputs struct{ generation, creation, version bool }

// Probe only bounded, single-result projections. Hook sources are untrusted:
// never evaluate arbitrary jq functions, loops or expanding streams in DMT.
func checkStability(q *gojq.Query, code *gojq.Code, keep stableInputs) error {
	if !probeable(q) {
		return nil
	}

	before, ok := probe(code, 1, keep)
	if !ok {
		return nil
	}

	after, ok := probe(code, 2, keep)
	if ok && !reflect.DeepEqual(before, after) {
		return errors.New("snapshot changes when only server-managed metadata changes")
	}

	return nil
}

func probe(code *gojq.Code, version int, keep stableInputs) (any, bool) {
	generation := version
	if keep.generation {
		generation = 1
	}

	created, revision := version, version
	if keep.creation {
		created = 1
	}

	if keep.version {
		revision = 1
	}

	input := map[string]any{
		"metadata": map[string]any{
			"name": "sample", "namespace": "default", "labels": map[string]any{}, "annotations": map[string]any{},
			"resourceVersion": strconv.Itoa(revision), "generation": generation,
			"creationTimestamp": fmt.Sprintf("2026-01-0%dT00:00:00Z", created),
			"deletionTimestamp": fmt.Sprintf("2026-02-0%dT00:00:00Z", version),
			"managedFields":     []any{map[string]any{"manager": "sample", "operation": "Apply"}},
		},
		"spec": map[string]any{}, "status": map[string]any{"observedGeneration": generation}, "data": map[string]any{},
	}
	value, ok := code.Run(input).Next()
	_, failed := value.(error)

	return value, ok && !failed
}

func probeable(q *gojq.Query) bool {
	if q == nil || len(q.FuncDefs) != 0 || len(q.Patterns) != 0 || len(q.Imports) != 0 {
		return false
	}

	if q.Op == gojq.OpAlt || q.Op == gojq.OpEq || q.Op == gojq.OpNe {
		return probeable(q.Left) && probeable(q.Right)
	}

	t := q.Term
	if t == nil {
		return false
	}

	for _, s := range t.SuffixList {
		if !s.Optional && indexName(s.Index) == "" {
			return false
		}
	}

	switch t.Type {
	case gojq.TermTypeIndex:
		return indexName(t.Index) != ""
	case gojq.TermTypeIdentity, gojq.TermTypeFalse, gojq.TermTypeTrue, gojq.TermTypeNull, gojq.TermTypeNumber:
		return true
	case gojq.TermTypeString:
		return t.Str.Queries == nil
	case gojq.TermTypeQuery:
		return probeable(t.Query)
	case gojq.TermTypeObject:
		for _, kv := range t.Object.KeyVals {
			if kv.KeyQuery != nil || (kv.KeyString != nil && kv.KeyString.Queries != nil) || (kv.Val != nil && !probeable(kv.Val)) {
				return false
			}
		}

		return true
	}

	return false
}
