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

package renderpipeline

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"strings"

	"github.com/deckhouse/dmt/internal/modules/render"
)

type replayCandidate struct {
	key      [sha256.Size]byte
	source   string
	reusable bool
}

type inventoryReplay struct {
	context [sha256.Size]byte
	valid   bool
	web     bool
	seen    map[[sha256.Size]byte]string
	module  string
	source  *render.Snapshot
	stream  *manifestStream
	ignore  [][]string
}

func newInventoryReplay(source *render.Snapshot, module string, stream *manifestStream) *inventoryReplay {
	r := &inventoryReplay{source: source, module: module, stream: stream, seen: make(map[[sha256.Size]byte]string)}
	r.web = source.CanReuseWebProfile()

	return r
}

// Keep the original sweep and all of its IDs. Only the identity used for
// inventory replay ignores fields that both consumers cannot observe.
func (r *inventoryReplay) observeAxes(paths [][]string) [][]string {
	for _, path := range r.source.UnusedAxes(r.module, paths) {
		// Image indexing also reads the effective Kubernetes version.
		if len(path) == 0 || (path[0] == "internal" && (len(path) == 1 || path[1] == "effectiveKubernetesVersion")) {
			continue
		}

		r.ignore = append(r.ignore, path)
	}

	return nil
}

// The common subtree, API versions and classifications do not change
// during one sweep. Hash them once before the planner merges each input.
func (r *inventoryReplay) profile(shared Variant) {
	if r.web {
		shared.Values = maps.Clone(shared.Values)
		omitField(shared.Values, []string{"global", "modules", "publicDomainTemplate"})
	}

	raw, err := json.Marshal([]any{shared.Values, shared.ExtraAPIVersions, shared.OmitDefaultAPIs, shared.WebInterfaces})
	r.valid = err == nil
	r.context = sha256.Sum256(raw)
}

// Workers see only successful observations from earlier batches. A YAML
// attempt still needs real objects, even when inventory could replay it.
func (r *inventoryReplay) lookup(v Variant) replayCandidate {
	if r == nil || !r.valid || !strings.HasPrefix(v.ID, "matrix-") {
		return replayCandidate{}
	}

	keep := r.stream != nil && r.stream.ready && r.stream.kept[v.ID]

	module, ok := v.Values[r.module].(map[string]any)
	if !ok || module == nil {
		return replayCandidate{}
	}

	projected := maps.Clone(module)
	for _, path := range r.ignore {
		omitField(projected, path)
	}

	raw, err := json.Marshal(projected)
	if err != nil {
		return replayCandidate{}
	}

	c := replayCandidate{key: sha256.Sum256(append(raw, r.context[:]...)), reusable: true}
	if !keep {
		c.source = r.seen[c.key]
	}

	return c
}

// Clone only ancestors of omitted fields. Never change worker inputs or
// turn a malformed parent into an empty map.
func omitField(m map[string]any, path []string) {
	if len(path) == 1 {
		delete(m, path[0])
		return
	}

	if child, ok := m[path[0]].(map[string]any); ok && child != nil {
		clone := maps.Clone(child)
		m[path[0]] = clone
		omitField(clone, path[1:])
	}
}
