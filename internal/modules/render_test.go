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

package modules

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func TestManifestEncoderReusesOnlyMatchingDocuments(t *testing.T) {
	var encoder ManifestEncoder

	object := func(name, value string) render.Object {
		return render.Object{FilePath: "items.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{
			"kind": "ConfigMap", "metadata": map[string]any{"name": name}, "data": map[string]any{"value": value},
		}}}
	}

	a, b, c := object("a", "001"), object("b", "first"), object("b", "updated")
	for _, variant := range [][]render.Object{{a, b}, {c, a}, {a}, {b, a, c}} {
		var expected strings.Builder

		for i, obj := range variant {
			data, err := yaml.Marshal(obj.Object)
			require.NoError(t, err)

			if i > 0 {
				expected.WriteString("---\n")
			}

			expected.Write(data)
		}

		files, err := encoder.Files(variant)
		require.NoError(t, err)
		require.Equal(t, expected.String(), files["items.yaml"])
		require.Equal(t, encoder.recent.Len(), len(encoder.documents))
	}
}

func TestManifestEncoderMatchesJSONRoundTrip(t *testing.T) {
	for _, value := range []any{
		nil, true, int64(-9223372036854775808), int64(9223372036854775807),
		[]any{"on", "001", "true", "null", "1.2", "a\nb\n", "---", "\t\x00\r\n<&>", "Привет", "a\u2028b"},
		map[string]any{"<<": "ok", "a2": int64(1), "a10": int64(10), "n": nil, "false": map[string]any{}},
		map[string]any{strings.Repeat("x", 1100): true}, map[string]any{strings.Repeat(">", 600): 1},
		float64(1e14), float64(1e-8), []byte("raw"), []any(nil), map[string]any(nil),
		"a\u0085b", "bad\xff", "\x7f", "💡",
	} {
		object := map[string]any{"data": value}
		want, err := yaml.Marshal(object)
		got, actualErr := ManifestFiles([]render.Object{{FilePath: "manifest.yaml", Unstructured: &unstructured.Unstructured{Object: object}}})

		if err != nil {
			require.Error(t, actualErr)
			continue
		}

		require.NoError(t, actualErr)
		require.Equal(t, string(want), got["manifest.yaml"], "%#v", value)
	}
}

func TestManifestEncoderBudget(t *testing.T) {
	var (
		encoder ManifestEncoder
		objects []render.Object
	)

	for i := range 32 {
		objects = append(objects, render.Object{FilePath: "resources.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{
			"id": int64(i), "text": strings.Repeat("x", 24<<10),
		}}})
	}

	large := render.Object{FilePath: "dashboard.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{"d": strings.Repeat("x", 80<<10)}}}
	objects = append([]render.Object{large}, objects...)
	first, err := encoder.Files(objects)
	require.NoError(t, err)
	require.Contains(t, first["dashboard.yaml"], strings.Repeat("x", 80<<10))

	total := 0

	for _, elem := range encoder.documents {
		entry := elem.Value.(encodedManifest)
		total += len(entry.key) + len(entry.text)
		require.LessOrEqual(t, len(entry.key)+len(entry.text), 64<<10)
	}

	require.Equal(t, total, encoder.bytes)
	require.Positive(t, total)
	require.LessOrEqual(t, total, 1<<20)

	second, err := encoder.Files(objects)
	require.NoError(t, err)
	require.Equal(t, first, second)
}

func TestManifestEncoderKeepsRecentDocumentsAcrossVariants(t *testing.T) {
	var encoder ManifestEncoder

	object := func(id int) render.Object {
		return render.Object{FilePath: "items.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{"id": id}}}
	}
	write := func(id int) {
		t.Helper()

		_, err := encoder.Files([]render.Object{object(id)})
		require.NoError(t, err)
	}
	write(0)

	first := encoder.recent.Front()

	for i := 1; i < 256; i++ {
		write(i)
	}

	_, err := encoder.Files(nil)
	require.NoError(t, err)
	write(0)
	require.Same(t, first, encoder.recent.Front())
	write(256)
	require.Len(t, encoder.documents, 256)
	require.NotContains(t, encoder.documents, `{"id":1}`)
	require.Same(t, first, encoder.documents[`{"id":0}`])
}
