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

package coverage_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/modules/values"
)

func TestUnreachableLintOutcomes(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`type: object
properties:
  items: {type: array, items: {type: string}}
  mode: {type: string, default: one, enum: [one, two]}
`), 0600))
	schema, err := values.GetModuleValuesForValuesFile(dir, "values.yaml")
	require.NoError(t, err)

	const file = "templates/configmap.yaml"

	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0755))

	inspect := func(body string) []int {
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(body), 0600))
		tracker, err := coverage.NewForMatrix(t.Context(), dir, nil)
		require.NoError(t, err)

		defer tracker.Close()

		tracker.PrepareLint("myModule", schema)

		var lines []int

		for i, b := range tracker.Report().Branches {
			if b.ThenUnreachable != "" || b.ElseUnreachable != "" || tracker.Conditions()[i].ExhaustiveEnum {
				lines = append(lines, b.Line)
			}
		}

		return lines
	}
	found := inspect(`{{ if .Values.myModule.items }}
{{ $parts := list }}{{ range .Values.myModule.items }}{{ end }}{{ end }}
{{ with .Values.myModule.items }}{{ range . }}{{ end }}{{ end }}
{{ if eq .Values.myModule.mode "one" }}a
{{ else if eq .Values.myModule.mode "two" }}b{{ else }}{{ fail "sensitive-info" }}{{ end }}
{{ if and (.Values.myModule.mode) (ne .Values.myModule.mode "one") }}
{{ if eq .Values.myModule.mode "two" }}b{{ end }}{{ end }}
{{ if false }}never{{ end }}
{{ range splitList "," .Values.text }}{{ end }}`)
	require.Equal(t, []int{2, 3, 5, 7, 8, 9}, found)
	require.Empty(t, inspect(`{{ if .Values.flag }}ok{{ end }}
{{ if .Values.myModule.items }}{{ range .Values.other }}{{ end }}{{ end }}
{{ if .Values.myModule.items }}{{ $_ := set .Values "items" (list) }}{{ range .Values.myModule.items }}{{ end }}{{ end }}
{{ range splitList "" .Values.text }}{{ end }}
{{ if eq .Values.myModule.mode "one" }}a{{ else if eq .Values.myModule.mode "three" }}b{{ end }}
{{ with .Values.other }}{{ if eq .Values.myModule.mode "one" }}a{{ end }}{{ end }}`))
}
