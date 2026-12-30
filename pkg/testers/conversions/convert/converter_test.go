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

package convert

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMixedConversions(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v2.yaml"), []byte(`version: 2
conversions: [.count = 2]`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "v3.yaml"), []byte(`version: 3
conversions:
  up: [.replicas = .count, del(.count)]
  down: [.count = .replicas, del(.replicas)]`), 0644))

	c, err := NewConverter(dir)
	require.NoError(t, err)
	latest, err := c.ConvertTo(1, 0, nil)
	require.NoError(t, err)
	assert.True(t, MapsEqual(latest, map[string]any{"replicas": float64(2)}))

	v2, err := c.ConvertTo(3, 2, latest)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"count": 2}, v2)

	got, err := c.ConvertTo(3, 1, latest)
	require.ErrorContains(t, err, "missing down conversion from version 2 to 1")
	assert.Nil(t, got)

	for _, versions := range [][2]int{{0, 1}, {4, 2}, {1, 4}, {2, -1}} {
		_, err := c.ConvertTo(versions[0], versions[1], nil)
		assert.ErrorContains(t, err, "unsupported settings conversion")
	}
}

func TestValidateConversions(t *testing.T) {
	for _, tc := range []struct{ rules, want string }{
		{"[]", "empty conversions"},
		{"{up: [.]}", "must both be non-empty"},
		{"{down: [.]}", "must both be non-empty"},
		{"{up: [], down: [.]}", "must both be non-empty"},
		{"{up: [.], down: []}", "must both be non-empty"},
		{"{up: ['.a ='], down: [.]}", "parse up conversion"},
		{"{up: [.], down: ['.a =']}", "parse down conversion"},
	} {
		t.Run(tc.rules, func(t *testing.T) {
			dir := t.TempDir()
			data := "version: 2\nconversions: " + tc.rules
			require.NoError(t, os.WriteFile(filepath.Join(dir, "v2.yaml"), []byte(data), 0644))
			_, err := ValidateConversions(dir)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}
