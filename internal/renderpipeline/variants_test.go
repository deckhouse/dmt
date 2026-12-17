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
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"

	"github.com/deckhouse/dmt/internal/coverage"
	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/render"
)

func TestPlan(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "values_ce.yaml"), []byte("type: object\nproperties:\n  feature:\n    type: boolean\n"), 0600))
	path := filepath.Join(dir, "scenarios.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`scenarios:
- name: manual
  edition: ce
  module: test-module
  values:
    testModule:
      flag: false
      count: 0
      list: []
  delete: [testModule.removeMe]
  apiVersions: [example.io/v1]
  webInterfaces: {example.org: api}
- name: exclude
  edition: ee
- name: other
  module: other-module
`), 0600))
	scenarios, err := LoadScenarios(path)
	require.NoError(t, err)

	base := chartutil.Values{
		"global":     map[string]any{"enabledModules": []any{"cert-manager"}},
		"testModule": map[string]any{"flag": true, "count": 3, "list": []any{"item"}, "removeMe": true},
	}
	seq, strategy, err := Plan(dir, "test-module", "ce", "values_ce.yaml", base, 100, scenarios, nil)
	require.NoError(t, err)
	require.Equal(t, "cartesian", strategy)

	variants := slices.Collect(seq)
	require.Equal(t, variants, slices.Collect(seq))
	require.Len(t, variants, 21)

	seen := map[string]Variant{}
	for _, v := range variants {
		require.NotContains(t, seen, v.ID)
		seen[v.ID] = v
	}

	require.Equal(t, base, seen["default"].Values)
	require.Equal(t, map[string]any{"flag": false, "count": 0, "list": []any{}}, seen["scenario-manual"].Values["testModule"])
	require.Equal(t, "api", seen["scenario-manual"].WebInterfaces["example.org"])
	require.Equal(t, []string{"example.io/v1"}, seen["scenario-manual"].ExtraAPIVersions)
	require.Equal(t, []any{"cert-manager", "operator-prometheus-crd", "observability"}, seen["observability"].Values["global"].(map[string]any)["enabledModules"])
	require.Equal(t, "%s.dmt.invalid", seen["web"].Values["global"].(map[string]any)["modules"].(map[string]any)["publicDomainTemplate"])
	require.Equal(t, true, seen["matrix-0001"].Values["testModule"].(map[string]any)["feature"])
	require.Equal(t, false, seen["matrix-0002"].Values["testModule"].(map[string]any)["feature"])
	seen["default"].Values["testModule"].(map[string]any)["count"] = 42

	require.Equal(t, 3, base["testModule"].(map[string]any)["count"])
	require.Equal(t, 3, seen["web"].Values["testModule"].(map[string]any)["count"])

	seq, strategy, err = Plan(dir, "test-module", "ce", "values_ce.yaml", base, 1, scenarios, nil)
	require.NoError(t, err)
	require.Equal(t, "limited", strategy)
	require.Len(t, slices.Collect(seq), 7)

	_, _, err = Plan(dir, "test-module", "ce", "values_ce.yaml", base, 1, append(scenarios, scenarios[0]), nil)
	require.Error(t, err)
}

func TestInvalidScenarios(t *testing.T) {
	for _, doc := range []string{"[]", "scenarios: [{name: test, webInterfaces: {abc: browser}}]", "scenarios: [{name: test, webInterfaces: {'': api}}]", "scenarios: [{name: ../escape}]", "scenarios: [{name: test, typo: true}]", "scenarios: [{name: test, delete: [a..b]}]", "scenarios: [{name: test}]\n---\n{}"} {
		path := filepath.Join(t.TempDir(), "scenarios.yaml")
		require.NoError(t, os.WriteFile(path, []byte(doc), 0600))
		_, err := LoadScenarios(path)
		require.Error(t, err)
	}
}

func TestTargets(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0755))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte("apiVersion: v2\nname: example\nversion: 0.1.0\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", "branch.yaml"), []byte(`
{{ if eq .Values.example.mode "custom" }}{{ end }}
{{ if ne .Values.example.mode "INVALID" }}{{ end }}
{{ range .Values.example.items }}{{ end }}
{{ with .Values.example.groups }}{{ end }}
`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "values.yaml"), []byte(`
type: object
properties:
  mode:
    type: string
    pattern: '^[a-z]+$'
  items:
    type: array
    items: {type: string}
  groups:
    type: array
    items: {type: string, default: demo}
`), 0600))
	tracker, err := coverage.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tracker.Close()) })

	base := chartutil.Values{"example": map[string]any{"mode": "default", "items": []any{"first"}, "groups": []any{}}}
	seq, _, err := Plan(dir, "example", "default", "values.yaml", base, 100, nil, tracker)
	require.NoError(t, err)

	variants := slices.Collect(seq)
	require.Len(t, variants, 9)
	require.Equal(t, "custom", variants[6].Values["example"].(map[string]any)["mode"])
	require.Empty(t, variants[7].Values["example"].(map[string]any)["items"])
	require.Equal(t, []any{"demo"}, variants[8].Values["example"].(map[string]any)["groups"])

	seq, _, err = Plan(dir, "example", "default", "values.yaml", base, 2, nil, tracker)
	require.NoError(t, err)
	require.Len(t, slices.Collect(seq), 7)
}

func TestCompoundTargets(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0755))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Chart.yaml"), []byte("apiVersion: v2\nname: example\nversion: 0.1.0\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates", "branch.yaml"), []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: tests
data:
  test: |
    {{ if and ($.Values.global.enabledModules | has "snapshot-controller") (not (has "test" .Values.global.enabledModules)) (eq .Values.example.mode "custom") }}
    {{ if hasKey .Values.example "optional" }}present{{else}}absent{{end}}
    {{ end }}
    {{ if or .Values.example.active (hasKey .Values.example "new") }}enabled{{ end }}
`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "values.yaml"), []byte(`type: object
properties:
  mode: {type: string}
  optional: {type: string}
  active: {type: boolean}
  new: {type: string, default: demo}
  extraA: {type: boolean}
  extraB: {type: boolean}
  extraC: {type: boolean}
`), 0600))
	tracker, err := coverage.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tracker.Close()) })

	base := chartutil.Values{"example": map[string]any{"mode": "default", "optional": "present", "active": false}, "global": map[string]any{"enabledModules": []any{"test"}}}
	seq, _, err := Plan(dir, "example", "default", "values.yaml", base, 8, nil, tracker)
	require.NoError(t, err)

	attempts := 0
	for v := range seq {
		attempts++

		require.NoError(t, tracker.Observe(t.Context(), "default", "example", v.Values, nil))
	}

	require.Equal(t, 13, attempts)
	require.True(t, tracker.Complete(), "%+v", tracker.Report())
}

func TestCapabilityAndLengthTargets(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`type: object
properties:
  items:
    type: array
    items: {type: string, default: ok}
`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/branch.yaml"), []byte(`
{{ if and (.Capabilities.APIVersions.Has "test.io/v1/Probe") (has "test.io/v1/Probe" .Values.global.discovery.apiVersions) (gt (len .Values.example.items) 0) }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: found
{{end}}`), 0600))
	tracker, err := coverage.New(dir)
	require.NoError(t, err)

	defer tracker.Close()

	base := chartutil.Values{"global": map[string]any{"discovery": map[string]any{"apiVersions": []any{}}}, "example": map[string]any{"items": []any{}}}
	seq, _, err := Plan(dir, "example", "default", "values.yaml", base, 5, nil, tracker)
	require.NoError(t, err)

	for v := range seq {
		require.NoError(t, tracker.Observe(t.Context(), "default", "example", v.Values, v.ExtraAPIVersions))
	}

	require.True(t, tracker.Complete())
}

func TestMembershipAndStringTargets(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "templates"), 0700))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`type: object
properties:
  settings:
    type: object
    properties:
      methods:
        type: array
        items: {type: string, pattern: '^[a-z]+$'}
      mode:
        type: string
        default: active
        pattern: '^[a-z]+$'
        minLength: 3
`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/branch.yaml"), []byte(`
{{ if has "basic" .Values.example.settings.methods }}{{ end }}
{{ if $.Values.example.settings.methods | has "basic" }}{{ end }}
{{ if has "INVALID" .Values.example.settings.methods }}{{ end }}
{{ if has "extra" .Values.example.settings.methods }}{{ end }}
{{ if eq "active" .Values.example.settings.mode }}{{ end }}
{{ if ne .Values.example.settings.mode "active" }}{{ end }}`), 0600))
	tracker, err := coverage.New(dir)
	require.NoError(t, err)

	defer tracker.Close()

	settings := map[string]any{"methods": []any{"basic", "stable"}, "mode": "active"}
	base := chartutil.Values{"example": map[string]any{"settings": settings}}

	// Leave the probes unobserved, as for guards in an uncalled helper.
	// The three available slots suffice only when repeated targets are skipped.
	seq, _, err := Plan(dir, "example", "default", "values.yaml", base, 4, nil, tracker)
	require.NoError(t, err)

	var targets []map[string]any

	for v := range seq {
		if strings.HasPrefix(v.ID, "target-") {
			targets = append(targets, v.Values["example"].(map[string]any)["settings"].(map[string]any))
		}
	}

	require.Len(t, targets, 3)
	require.Equal(t, []any{"stable"}, targets[0]["methods"])
	require.Equal(t, []any{"basic", "stable", "extra"}, targets[1]["methods"])
	require.NotEqual(t, "active", targets[2]["mode"])
	require.Regexp(t, "^[a-z]{3,}$", targets[2]["mode"])
	require.Equal(t, []any{"basic", "stable"}, settings["methods"])
}

func TestDedupAfterScenarioOverrides(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte("type: object\nproperties:\n  enabled: {type: boolean}\n"), 0600))

	base := chartutil.Values{"sample": map[string]any{"enabled": false}}
	scenarios := []Scenario{
		{Name: "same"},
		{Name: "custom", APIVersions: []string{"test.io/v1/Probe"}},
		{Name: "forced", Values: map[string]any{"sample": map[string]any{"enabled": true}}},
	}
	reused := map[string]string{}
	seq, _, err := plan(dir, "sample", "default", "values.yaml", base, 100, scenarios, nil, planHooks{reused: reused})
	require.NoError(t, err)

	actual := map[string]Variant{}
	for v := range seq {
		actual[v.ID] = v
	}

	require.Contains(t, actual, "scenario-same")
	require.Contains(t, actual, "scenario-forced")
	require.Contains(t, actual, "matrix-0001-scenario-custom")
	require.Contains(t, actual, "matrix-0001-web")
	require.Equal(t, "default", reused["matrix-0002"])
	require.Equal(t, "scenario-forced", reused["matrix-0001"])
	require.Equal(t, "scenario-custom", reused["matrix-0002-scenario-custom"])
	require.Equal(t, 27, len(actual)+len(reused))

	for alias, id := range reused {
		require.NotContains(t, actual, alias)
		require.Contains(t, actual, id)
	}
}

func TestExactFitKeepsAllBooleanCombinations(t *testing.T) {
	dir := t.TempDir()
	for path, body := range map[string]string{
		"openapi/values.yaml": "type: object\nproperties:\n  a: {type: boolean}\n  b: {type: boolean}\n",
		"templates/flags.yaml": `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if .Values.demo.a }}a{{else}}x{{end}}-{{ if .Values.demo.b }}b{{else}}y{{end}}
`,
	} {
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}

	tracker, err := coverage.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tracker.Close()) })

	base := chartutil.Values{"demo": map[string]any{"a": true, "b": true}}
	seq, _, err := Plan(dir, "demo", "default", "values.yaml", base, 5, nil, tracker)
	require.NoError(t, err)

	seen := map[[2]bool]bool{}

	for v := range seq {
		flags := v.Values["demo"].(map[string]any)
		seen[[2]bool{flags["a"].(bool), flags["b"].(bool)}] = true

		require.NoError(t, tracker.Observe(t.Context(), "default", "demo", v.Values, nil))
	}

	require.True(t, tracker.Complete())
	require.Len(t, seen, 4)
}

func TestProfileGroupsMatchIndependentMerges(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`
type: object
properties:
  config:
    type: object
    x-examples: [{enabled: true}, {enabled: false}, {mode: other}]
    properties:
      enabled: {type: boolean}
  flag: {type: boolean}
`), 0600))

	base := chartutil.Values{"demo": map[string]any{"config": map[string]any{"enabled": true}, "flag": false}}

	scenarios := []Scenario{
		{Name: "remove", Delete: []string{"demo.config.mode"}, APIVersions: []string{"extra/v1"}},
		{Name: "override", Values: map[string]any{"demo": map[string]any{"config": map[string]any{"enabled": false}}}},
	}
	for _, limit := range []int{13, 18, 88, 97} {
		// The standalone iterator has no alias table and merges every input.
		plain, _, err := Plan(dir, "demo", "default", "values.yaml", base, limit, scenarios, nil)
		require.NoError(t, err)

		aliases := map[string]string{}
		grouped, _, err := plan(dir, "demo", "default", "values.yaml", base, limit, scenarios, nil, planHooks{reused: aliases})
		require.NoError(t, err)

		got := slices.Collect(grouped)
		require.Equal(t, slices.Collect(plain), got)
		require.Equal(t, limit+7, len(got)+len(aliases))

		actual := map[string]bool{}
		for _, v := range got {
			actual[v.ID] = true
		}

		for alias, id := range aliases {
			require.False(t, actual[alias])
			require.True(t, actual[id], "%s points to another alias %s", alias, id)
		}

		if limit == 97 {
			require.Equal(t, "matrix-0001-scenario-remove", aliases["matrix-0005-scenario-remove"])
		}
	}
}

func TestRunPublishesBatchesInPlanOrder(t *testing.T) {
	dir := t.TempDir()
	for path, body := range map[string]string{
		"module.yaml": "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": `type: object
properties:
  mode: {type: string, default: standard}
`,
		"templates/branch.yaml": `{{ if eq .Values.demo.mode "failed" }}{{ fail "private" }}{{end}}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if eq .Values.demo.mode "custom" }}custom{{else}}regular{{end}}
data:
  feature: '{{ if eq .Values.demo.mode "custom" }}on{{else}}off{{end}}'
`,
	} {
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}

	m := Module{Path: dir, Name: "demo"}
	opts := Options{Limit: 12, Scenarios: []Scenario{
		{Name: "broken", Values: map[string]any{"demo": map[string]any{"mode": "failed"}}},
		{Name: "another"},
		{Name: "last"},
	}}
	run := func(workers int) (Report, []string) {
		prev := runtime.GOMAXPROCS(workers)
		defer runtime.GOMAXPROCS(prev)

		var ids []string

		report, err := m.Run(t.Context(), Edition{Name: "default", ValuesFile: "values.yaml"}, opts, func(r Result) error {
			ids = append(ids, r.ID)
			return nil
		})
		require.ErrorContains(t, err, "scenario-broken: render failed")
		require.NotContains(t, err.Error(), "private")
		require.NotContains(t, ids, "scenario-broken")
		require.Contains(t, ids, "scenario-last")
		require.Contains(t, ids, "target-0002")
		require.NotContains(t, report.Reused, "target-0003")
		require.Equal(t, "scenario-broken", report.Reused["target-0001"])
		require.Equal(t, "default", report.Coverage.Branches[1].ElseVariant)
		require.Equal(t, "target-0002", report.Coverage.Branches[2].ThenVariant)
		require.False(t, report.Coverage.Branches[0].Then)

		return report, ids
	}
	serial, want := run(1)
	parallel, got := run(4)
	require.Equal(t, want, got)
	require.Equal(t, serial, parallel)
}

func TestTargetsOnlyUseSpareCartesianSlots(t *testing.T) {
	dir := t.TempDir()
	for path, body := range map[string]string{
		"openapi/values.yaml": "type: object\nproperties:\n  enabled: {type: boolean}\n",
		"templates/item.yaml": `{{if .Capabilities.APIVersions.Has "test.io/v1/Foo"}}{{end}}`,
	} {
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}

	tracker, err := coverage.New(dir)
	require.NoError(t, err)

	defer tracker.Close()

	base := chartutil.Values{"demo": map[string]any{"enabled": true}}

	for _, limit := range []int{13, 14} {
		reused := map[string]string{}
		seq, strategy, err := plan(dir, "demo", "default", "values.yaml", base, limit, nil, tracker, planHooks{reused: reused})
		require.NoError(t, err)
		require.Equal(t, "cartesian", strategy)

		ids := map[string]bool{}
		for v := range seq {
			ids[v.ID] = true
		}

		for id := range reused {
			ids[id] = true
		}

		require.Len(t, ids, limit+5)
		require.True(t, ids["matrix-0002-minimal"])
		require.Equal(t, limit == 14, ids["target-0001"])
	}
}

func TestVariantCopiesNestedValues(t *testing.T) {
	base := chartutil.Values{
		"items":  []any{map[string]any{"key": "original"}},
		"flags":  []string{"a"},
		"typed":  map[string][]int{"key": {1}},
		"nilMap": map[string]any(nil), "nilList": []any(nil),
		"empty": []any{},
	}
	v := Scenario{}.apply(base, nil, "one")
	require.Equal(t, base, v.Values)
	v.Values["items"].([]any)[0].(map[string]any)["key"] = "changed"
	v.Values["flags"].([]string)[0] = "b"
	v.Values["typed"].(map[string][]int)["key"][0] = 2

	require.Equal(t, "original", base["items"].([]any)[0].(map[string]any)["key"])
	require.Equal(t, "a", base["flags"].([]string)[0])
	require.Equal(t, 1, base["typed"].(map[string][]int)["key"][0])
}

func TestPlanEffectiveInputs(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "values.yaml"), []byte("type: object\nproperties:\n  feature:\n    type: boolean\n"), 0600))

	reversed := render.ExtraAPIVersions()
	slices.Reverse(reversed)
	scenarios := []Scenario{
		{Name: "explicit", OmitDefaultAPIs: true, APIVersions: render.ExtraAPIVersions()},
		{Name: "reversed", OmitDefaultAPIs: true, APIVersions: reversed},
		{Name: "mapping", WebInterfaces: map[string]string{"example.org": "api"}},
		{Name: "drop", Delete: []string{"global.token"}},
	}
	base := chartutil.Values{"global": map[string]any{"token": "test"}}
	reused := map[string]string{}
	seq, _, err := plan(dir, "demo", "", "values.yaml", base, 100, scenarios, nil, planHooks{reused: reused})
	require.NoError(t, err)

	seen := map[string]Variant{}
	for v := range seq {
		seen[v.ID] = v
	}

	require.Contains(t, seen, "scenario-explicit")
	require.Equal(t, "matrix-0001", reused["matrix-0001-scenario-explicit"])
	require.NotContains(t, seen, "matrix-0001-scenario-explicit")
	require.Equal(t, reversed, seen["matrix-0001-scenario-reversed"].ExtraAPIVersions)
	require.Equal(t, "api", seen["matrix-0001-scenario-mapping"].WebInterfaces["example.org"])
	require.Equal(t, map[string]any{}, seen["matrix-0001-scenario-drop"].Values["global"])
	require.Equal(t, map[string]any{"token": "test"}, seen["matrix-0001"].Values["global"])
}

func TestModuleInputs(t *testing.T) {
	seen := moduleInputs{}
	require.False(t, seen.remember("demo", Variant{ID: "missing"}, nil))
	require.False(t, seen.remember("demo", Variant{ID: "null", Values: chartutil.Values{"demo": nil}}, nil))
	require.True(t, seen.remember("demo", Variant{ID: "missing-again"}, nil))

	unsupported := Variant{Values: chartutil.Values{"demo": make(chan int)}}
	require.False(t, seen.remember("demo", unsupported, nil))
	require.False(t, seen.remember("demo", unsupported, nil))
}

func TestRunManifestsMatchesUncachedObjects(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"module.yaml": "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": `type: object
properties:
  show: {type: boolean, default: true}
  mode: {type: string, enum: [alpha,beta], default: alpha}
  other: {type: boolean, default: false}
`,
		"templates/_helper.tpl": `{{define "mode"}}{{.Values.demo.mode}}{{end}}`,
		"templates/optional.yaml": `{{ if .Values.demo.show }}
apiVersion: v1
kind: ConfigMap
metadata: {name: {{include "mode" .}}}
---
apiVersion: v1
kind: Secret
metadata: {name: same}
{{end}}`,
		"templates/static.yaml": `apiVersion: v1
kind: ServiceAccount
metadata: {name: fixed}`,
		"templates/config.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: config}
data:
  value: {{ .Values.demo.other | quote }}`,
		"templates/check.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: checksum}
data:
  digest: {{ include (print $.Template.BasePath "/config.yaml") . | sha256sum | quote }}`,
	} {
		file = filepath.Join(dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
	}

	m := Module{Path: dir, Name: "demo"}
	ed := Edition{Name: "default", ValuesFile: "values.yaml"}
	opts := Options{Limit: 100}
	want := map[string]map[string]string{}
	ref, err := m.Run(t.Context(), ed, opts, func(v Result) error {
		files, err := modules.ManifestFiles(v.Objects)
		require.NoError(t, err)

		want[v.ID] = files

		return nil
	})
	require.NoError(t, err)
	require.Greater(t, len(want), 8)

	// The object consumer still sees every distinct input. Compare all
	// logical IDs after resolving the manifest-only aliases.
	require.Contains(t, want, "matrix-0001-web")

	for alias, id := range ref.Reused {
		want[alias] = want[id]
	}

	for _, width := range []int{1, 4} {
		prev := runtime.GOMAXPROCS(width)
		got := map[string]map[string]string{}
		report, err := m.RunManifests(t.Context(), ed, opts, func(id string, files map[string]string) error {
			got[id] = files
			return nil
		})

		runtime.GOMAXPROCS(prev)
		require.NoError(t, err)
		require.Equal(t, ref.Strategy, report.Strategy)
		require.Equal(t, ref.Coverage, report.Coverage)
		require.Equal(t, ref.Complete, report.Complete)
		require.Equal(t, ref.ExcludedAxes, report.ExcludedAxes)
		require.Contains(t, got, "web")
		require.Equal(t, "matrix-0001", report.Reused["matrix-0001-web"])
		require.Equal(t, "default", report.Reused["matrix-0003-web"])

		kept := slices.DeleteFunc(slices.Clone(ref.Attempts), func(a Attempt) bool {
			return strings.HasSuffix(a.ID, "-web")
		})
		require.Equal(t, kept, report.Attempts)

		for alias, id := range report.Reused {
			require.NotContains(t, report.Reused, id)
			require.Contains(t, got, id)
			got[alias] = got[id]
		}

		require.Equal(t, want, got)
	}
}

func TestRunManifestsProjectsOnlyUnusedAxes(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"module.yaml": "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": `type: object
properties:
  enabled: {type: boolean, default: false}
  ignored: {type: boolean, default: false}
  mode: {type: string, enum: [alpha,beta], default: alpha}
`,
		"templates/_helpers.tpl": `{{define "mode"}}{{.Values.demo.mode}}{{end}}`,
		"templates/app.yaml": `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{include "mode" .}}
data:
  state: {{if .Values.demo.enabled}}"on"{{else}}"off"{{end}}
`,
	} {
		file = filepath.Join(dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
	}

	m := Module{Path: dir, Name: "demo"}
	ed := Edition{Name: "default", ValuesFile: "values.yaml"}
	opts := Options{Limit: 100, Scenarios: []Scenario{{Name: "manual", Values: map[string]any{"demo": map[string]any{"ignored": true}}}}}
	before := map[string]string{}
	unique := map[string]bool{}
	ref, err := m.Run(t.Context(), ed, opts, func(v Result) error {
		files, err := modules.ManifestFiles(v.Objects)
		require.NoError(t, err)

		content := files["templates/app.yaml"]
		before[v.ID] = content
		unique[content] = true

		return nil
	})
	require.NoError(t, err)
	require.Empty(t, ref.ExcludedAxes)
	require.Len(t, unique, 4)

	// Inventory needs the original IDs even when the ignored input
	// cannot affect a manifest. Image tracing must preserve those IDs too.
	for _, trace := range []bool{false, true} {
		inventoryOpts := opts
		inventoryOpts.TrackImages = trace
		collected := map[string]string{}
		report, err := m.RunInventory(t.Context(), ed, inventoryOpts, func(v Result) error {
			files, err := modules.ManifestFiles(v.Objects)
			require.NoError(t, err)

			collected[v.ID] = files["templates/app.yaml"]

			return nil
		})
		require.NoError(t, err)
		require.Equal(t, ref, report)
		require.Equal(t, before, collected)
	}

	after := map[string]string{}
	actual := map[string]bool{}
	report, err := m.RunManifests(t.Context(), ed, opts, func(id string, files map[string]string) error {
		content := files["templates/app.yaml"]
		after[id] = content
		actual[content] = true

		return nil
	})
	require.NoError(t, err)
	require.Equal(t, [][]string{{"ignored"}}, report.ExcludedAxes)
	require.Less(t, len(report.Attempts), len(ref.Attempts))
	require.Equal(t, unique, actual)
	require.Equal(t, ref.Coverage.Summary, report.Coverage.Summary)

	for _, id := range []string{"default", "web", "prometheus", "observability", "cluster", "minimal", "scenario-manual"} {
		require.Contains(t, after, id)
	}

	for id, content := range after {
		original := id
		if prior, ok := ref.Reused[id]; ok {
			original = prior
		}

		require.Equal(t, before[original], content, id)
	}
}

func TestProfileWarmupPreservesPlan(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "values.yaml"), []byte("type: object\nproperties:\n  mode:\n    type: string\n    enum: [a, b, c]\n"), 0600))

	base := chartutil.Values{"global": map[string]any{}}
	normal, _, err := Plan(dir, "demo", "ce", "values.yaml", base, 100, nil, nil)
	require.NoError(t, err)

	var (
		got     []Variant
		batches [][]string
		pending []string
	)

	flush := func() {
		if len(pending) > 0 {
			batches = append(batches, pending)
			pending = nil
		}
	}
	warm, _, err := plan(dir, "demo", "ce", "values.yaml", base, 100, nil, nil, planHooks{warmProfile: true, flush: flush})
	require.NoError(t, err)

	for v := range warm {
		got = append(got, v)
		pending = append(pending, v.ID)
	}

	flush()
	require.Equal(t, slices.Collect(normal), got)

	n := len(deckhouseProfiles(base))
	require.Len(t, batches, 3*n)

	for i := range n {
		require.Len(t, batches[i], 1)
		require.Len(t, batches[n+2*i], 1)
		require.Len(t, batches[n+2*i+1], 2)
	}
}

func TestWebReusePreservesBudgetAndScenarios(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "openapi"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "values.yaml"), []byte(`type: object
properties:
  feature: {type: boolean}
`), 0600))

	scenarios := []Scenario{{Name: "web", APIVersions: []string{"test.io/v1/Probe"}}}

	for _, tc := range []struct {
		limit   int
		modules any
		reuse   bool
	}{
		{4, map[string]any{}, true}, // Only the first web tuple fits.
		{15, map[string]any{}, true},
		{15, nil, false},
		{15, false, false},
	} {
		base := chartutil.Values{"global": map[string]any{"modules": tc.modules}}
		aliases := map[string]string{}
		seq, _, err := plan(dir, "demo", "", "values.yaml", base, tc.limit, scenarios, nil, planHooks{reused: aliases, reuseWeb: true})
		require.NoError(t, err)

		actual := map[string]bool{}
		for v := range seq {
			actual[v.ID] = true
		}

		require.Equal(t, tc.limit+6, len(actual)+len(aliases))
		require.True(t, actual["web"])
		require.True(t, actual["scenario-web"])

		if tc.reuse {
			require.Equal(t, "matrix-0001", aliases["matrix-0001-web"])
		} else {
			require.True(t, actual["matrix-0001-web"])
		}

		if tc.limit == 4 {
			require.NotContains(t, aliases, "matrix-0002-web")
			require.NotContains(t, actual, "matrix-0001-prometheus")
		} else {
			require.True(t, actual["matrix-0001-scenario-web"])
		}
	}
}

// CanReuseWebProfile only proves independence from this one leaf. Adding
// other overrides, API settings or deletions requires extending that proof.
func TestWebProfileOnlyChangesPublicDomainTemplate(t *testing.T) {
	profiles := deckhouseProfiles(nil)
	require.Equal(t, Scenario{Name: "default"}, profiles[0])
	require.Equal(t, Scenario{
		Name: "web",
		Values: map[string]any{
			"global": map[string]any{
				"modules": map[string]any{"publicDomainTemplate": "%s.dmt.invalid"},
			},
		},
	}, profiles[1])
}

func TestCombinedStreamsEligibleManifests(t *testing.T) {
	dir := t.TempDir()
	for path, body := range map[string]string{
		"module.yaml":         "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": "type: object\nproperties:\n  enabled: {type: boolean, default: false}\n",
		"templates/item.yaml": `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if .Values.demo.enabled }}active{{ else }}inactive{{ end }}`,
	} {
		file := filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0700))
		require.NoError(t, os.WriteFile(file, []byte(body), 0600))
	}

	m := Module{Path: dir, Name: "demo"}
	ed := Edition{Name: "default", ValuesFile: "values.yaml"}
	opts := Options{Limit: 100}

	var seen, written []string

	inv, report, err := m.RunCombined(t.Context(), ed, opts, func(v Result) error {
		seen = append(seen, v.ID)
		return nil
	}, func(id string, files map[string]string) error {
		require.Contains(t, files, "templates/item.yaml")

		written = append(written, id)

		return nil
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	require.Len(t, seen, len(inv.Attempts))
	require.Len(t, written, len(report.Attempts))
	require.Equal(t, inv.Coverage, report.Coverage)
	require.Contains(t, seen, "matrix-0001-web")
	require.NotContains(t, written, "matrix-0001-web")
	require.Equal(t, "matrix-0001", report.Reused["matrix-0001-web"])
}

// Compare every serialized file with a full Helm render. No file is
// referenced by path, so complete variants can be assembled without Helm.
func TestCartesianManifestAssembly(t *testing.T) {
	dir := t.TempDir()
	for file, body := range map[string]string{
		"module.yaml": "name: demo\nnamespace: demo\n",
		"openapi/values.yaml": `type: object
properties:
  show: {type: boolean, default: true}
  mode: {type: string, enum: [alpha,beta,gamma], default: alpha}
  left: {type: boolean, default: true}
  right: {type: boolean, default: true}
  other: {type: boolean, default: false}
`,
		"templates/_helpers.tpl": `{{define "payload"}}{{.Values.demo.left | quote}}{{end}}`,
		"templates/choice.yaml": `{{if .Values.demo.show}}
apiVersion: v1
kind: ConfigMap
metadata: {name: choice}
data:
  value: {{if eq .Values.demo.mode "alpha"}}{{include "payload" .}}{{else}}{{.Values.demo.right | quote}}{{end}}
{{end}}`,
		"templates/other.yaml": `apiVersion: v1
kind: ConfigMap
metadata: {name: other}
data:
  value: {{.Values.demo.other | quote}}`,
	} {
		path := filepath.Join(dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}

	m := Module{Path: dir, Name: "demo"}
	ed := Edition{Name: "default", ValuesFile: "values.yaml"}
	opts := Options{Limit: 500}
	want := map[string]map[string]string{}
	ref, err := m.Run(t.Context(), ed, opts, func(v Result) error {
		files, err := modules.ManifestFiles(v.Objects)
		require.NoError(t, err)

		want[v.ID] = files

		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "cartesian", ref.Strategy)

	for alias, id := range ref.Reused {
		want[alias] = want[id]
	}

	got := map[string]map[string]string{}
	report, err := m.RunManifests(t.Context(), ed, opts, func(id string, files map[string]string) error {
		got[id] = files
		return nil
	})
	require.NoError(t, err)

	for alias, id := range report.Reused {
		got[alias] = got[id]
	}

	require.GreaterOrEqual(t, len(got), 48)
	require.Equal(t, want, got)
	require.Equal(t, ref.Coverage, report.Coverage)
}
