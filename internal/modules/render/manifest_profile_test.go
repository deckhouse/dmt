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

package render

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManifestBranchProjection(t *testing.T) {
	s := cacheFixture(map[string]string{
		"_helper.tpl": `{{define "payload"}}{{.Values.demo.left}}{{end}}`,
		"choice.yaml": `{{if .Values.demo.show}}{{if eq .Values.demo.mode "a"}}{{include "payload" .}}{{else}}{{.Values.demo.right}}{{end}}{{else}}hidden{{end}}`,
		"other.yaml":  `{{.Values.demo.other}}`,
	})
	axes := [][]string{{"show"}, {"mode"}, {"left"}, {"right"}, {"other"}}
	c := s.NewFileCache()
	c.StartManifestProfile("demo", axes)
	require.Len(t, c.files, 2)
	// Exhaust the 32 inputs. The first file has five distinct active
	// inputs, the second has two. Both can contribute to one variant.
	counts := map[string]int{}

	for mask := range 32 {
		show, mode, left, right, other := mask&16 != 0, "a", "l0", "r0", "o0"
		if mask&8 != 0 {
			mode = "b"
		}

		if mask&4 != 0 {
			left = "l1"
		}

		if mask&2 != 0 {
			right = "r1"
		}

		if mask&1 != 0 {
			other = "o1"
		}

		want := "hidden"
		if show {
			want = left
			if mode == "b" {
				want = right
			}
		}

		expected := map[string]string{"templates/choice.yaml": want, "templates/other.yaml": other}
		values := map[string]any{"demo": map[string]any{"show": show, "mode": mode, "left": left, "right": right, "other": other}}
		selected, plan := c.ManifestBatch().Select(values, nil)

		files := map[string]string{}
		for _, f := range selected.files {
			if _, ok := expected[f.Name]; ok && len(f.Data) > 0 {
				counts[f.Name]++
				files[f.Name] = expected[f.Name]
			}
		}

		require.Equal(t, len(files) == 0, plan.Assembled())
		require.True(t, plan.Resolve())
		plan.Merge(files)
		require.Equal(t, expected, files)
	}

	require.Equal(t, map[string]int{"templates/choice.yaml": 5, "templates/other.yaml": 2}, counts)
	c.StartManifestProfile("demo", axes)
	require.Zero(t, c.profileSize)
	c.StartManifestProfile("demo", nil)
	require.Nil(t, c.ManifestBatch())
}

func TestManifestBatchColdReuse(t *testing.T) {
	s := cacheFixture(map[string]string{"a.yaml": "{{.Values.demo.a}}", "b.yaml": "{{.Values.demo.b}}"})
	c := s.NewFileCache()
	c.StartManifestProfile("demo", [][]string{{"a"}, {"b"}})
	batch := c.ManifestBatch()
	selectPair := func(a, b bool) *FilePlan {
		_, p := batch.Select(map[string]any{"demo": map[string]any{"a": a, "b": b}}, nil)
		return p
	}
	first, second, third := selectPair(true, false), selectPair(false, true), selectPair(true, true)
	require.False(t, first.Assembled())
	require.False(t, second.Assembled())
	require.True(t, third.Assembled())
	require.False(t, third.Resolve(), "a failed producer must trigger a retry")
	first.Merge(map[string]string{"templates/a.yaml": "one"})
	second.Merge(map[string]string{"templates/b.yaml": "two"})
	require.True(t, third.Resolve())

	files := map[string]string{}
	third.Merge(files)
	require.Equal(t, map[string]string{"templates/a.yaml": "one", "templates/b.yaml": "two"}, files)

	_, empty := c.ManifestBatch().Select(map[string]any{"demo": map[string]any{"a": false, "b": false}}, nil)
	require.True(t, empty.Assembled())

	files = map[string]string{}
	empty.Merge(files)
	require.Empty(t, files)
}

func TestManifestUnknownBranch(t *testing.T) {
	for _, test := range []string{".Values.demo.show", "not .Values.demo.show", `ne .Values.demo.show "a"`, "and .Values.demo.show .Values.demo.other"} {
		s := cacheFixture(map[string]string{"a.yaml": "{{if " + test + "}}{{.Values.demo.a}}{{else}}{{.Values.demo.b}}{{end}}"})
		c := s.NewFileCache()
		c.StartManifestProfile("demo", [][]string{{"show"}, {"a"}, {"b"}})

		selectPlan := func(a, b bool) *FilePlan {
			_, p := c.ManifestBatch().Select(map[string]any{"demo": map[string]any{"a": a, "b": b}}, nil)
			return p
		}
		selectPlan(false, false).Merge(nil)
		require.False(t, selectPlan(false, true).Assembled(), test)
		require.False(t, selectPlan(true, false).Assembled(), test)
	}
}

func TestManifestProfileBudget(t *testing.T) {
	s := cacheFixture(map[string]string{"a.yaml": "{{.Values.demo.a}}"})
	c := s.NewFileCache()
	c.StartManifestProfile("demo", [][]string{{"a"}})

	for i := range 90 {
		_, p := c.ManifestBatch().Select(map[string]any{"demo": map[string]any{"a": i}}, nil)
		p.Merge(map[string]string{"templates/a.yaml": strings.Repeat("x", 16<<10)})
	}

	require.Equal(t, 512<<10, c.profileSize)
	require.Len(t, c.files[0].projection, 32)
}

func TestManifestGuardOutcome(t *testing.T) {
	for _, tc := range []struct {
		body  string
		reuse bool
	}{
		{`{{if ne .Values.demo.mode "a"}}other{{end}}`, true},
		{`{{if ne .Values.demo.mode "a"}}{{.Values.demo.mode}}{{end}}`, false},
		{`{{if ne .Values.demo.mode "a"}}other{{end}}{{.Values.demo.mode}}`, false},
	} {
		s := cacheFixture(map[string]string{"a.yaml": tc.body})
		c := s.NewFileCache()
		c.StartManifestProfile("demo", [][]string{{"mode"}})

		plan := func(value any) *FilePlan {
			_, p := c.ManifestBatch().Select(map[string]any{"demo": map[string]any{"mode": value}}, nil)
			return p
		}
		plan("b").Merge(map[string]string{"templates/a.yaml": "other"})
		require.Equal(t, tc.reuse, plan("c").Assembled(), tc.body)
		require.False(t, plan("a").Assembled())
		require.False(t, plan(123).Assembled())
	}
}
