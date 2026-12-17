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
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
)

func TestInventoryReplay(t *testing.T) {
	r := inventoryReplay{module: "demo", ignore: [][]string{{"unused"}, {"internal", "flag"}}, web: true, seen: make(map[[sha256.Size]byte]string)}
	modules := map[string]any{"publicDomainTemplate": "original"}
	shared := Variant{ID: "default", Values: chartutil.Values{"global": map[string]any{"modules": modules}}}
	nested := map[string]any{"flag": false}
	module := map[string]any{"used": true, "unused": true, "internal": nested}
	v := Variant{ID: "matrix-0001", Values: chartutil.Values{"demo": module}}
	require.False(t, r.lookup(v).reusable)
	r.profile(shared)
	c := r.lookup(v)
	require.True(t, c.reusable)
	require.Equal(t, "original", modules["publicDomainTemplate"])
	require.Equal(t, true, module["unused"])
	require.Equal(t, false, nested["flag"])

	modules["publicDomainTemplate"] = "web"
	shared.ID = "web"
	r.profile(shared)

	alias := v
	alias.ID += "-web"
	nested["flag"] = true

	delete(module, "unused")
	require.Empty(t, r.lookup(alias).source)
	r.seen[c.key] = v.ID
	require.Equal(t, v.ID, r.lookup(alias).source)

	for _, id := range []string{"target-1", "web", "default"} {
		other := alias
		other.ID = id
		require.False(t, r.lookup(other).reusable)
	}

	module["used"] = false

	require.Empty(t, r.lookup(alias).source)

	module["used"] = true
	module["internal"] = "invalid"

	require.Empty(t, r.lookup(alias).source)

	module["internal"] = nested

	for _, profile := range []Variant{
		{Values: shared.Values, ExtraAPIVersions: []string{"apps/v1"}},
		{Values: shared.Values, OmitDefaultAPIs: true},
		{Values: shared.Values, WebInterfaces: map[string]string{"ui": "host"}},
		{Values: chartutil.Values{"global": map[string]any{"modules": map[string]any{"other": true}}}},
	} {
		r.profile(profile)
		require.Empty(t, r.lookup(alias).source)
	}

	r.profile(shared)
	require.Equal(t, v.ID, r.lookup(alias).source)
	r.stream = &manifestStream{ready: true, kept: map[string]bool{alias.ID: true}}
	require.Empty(t, r.lookup(alias).source)
}
