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
	"text/template/parse"

	"github.com/stretchr/testify/require"
	"github.com/werf/nelm/v2/pkg/common"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func cacheFixture(src map[string]string) *Snapshot {
	s := &Snapshot{}
	for name, body := range src {
		s.files = append(s.files, &common.BufferedFile{Name: "templates/" + name, Data: []byte(body)})
	}

	return s
}

func TestFileCacheDependencies(t *testing.T) {
	s := cacheFixture(map[string]string{
		"_helpers.tpl":  `{{define "outer"}}{{include "inner" .}}{{end}}{{define "inner"}}{{$.Values.demo.flag}}{{end}}`,
		"read.yaml":     `{{include "outer" .}}`,
		"static.yaml":   `{{.Chart.Name}}`,
		"api.yaml":      `{{if .Capabilities.APIVersions.Has "test"}}enabled{{end}}`,
		"rand.yaml":     `{{randAlphaNum 8}}`,
		"data.yaml":     `{{.Values.demo.other}}`,
		"checksum.yaml": `{{include (print $.Template.BasePath "/data.yaml") . | sha256sum}}`,
	})
	c := s.NewFileCache()
	require.Len(t, c.files, 3)

	vals := func(flag bool, other string) map[string]any {
		return map[string]any{"demo": map[string]any{"flag": flag, "other": other}}
	}
	snapshot, plan := c.Select(vals(true, "a"), nil)
	require.Same(t, s, snapshot)
	plan.Merge(map[string]string{"templates/read.yaml": "one", "templates/static.yaml": "fixed"})

	hit, pending := c.Select(vals(true, "b"), nil)
	require.NotSame(t, s, hit)

	for i, f := range hit.files {
		require.NotEmpty(t, s.files[i].Data)

		switch f.Name {
		case "templates/read.yaml", "templates/static.yaml", "templates/api.yaml":
			require.Empty(t, f.Data)
		default:
			require.NotEmpty(t, f.Data)
		}
	}
	// Worker 2 observes the previous batch even after worker 1 publishes.
	_, changed := c.Select(vals(false, "b"), []string{"test"})
	files := map[string]string{"templates/read.yaml": "two", "templates/api.yaml": "enabled"}
	changed.Merge(files)
	require.Equal(t, "two", files["templates/read.yaml"])
	require.Equal(t, "enabled", files["templates/api.yaml"])
	require.Equal(t, "fixed", files["templates/static.yaml"])

	restored := map[string]string{}
	pending.Merge(restored)
	require.Equal(t, map[string]string{"templates/read.yaml": "one", "templates/static.yaml": "fixed"}, restored)
}

func TestFileCacheFallback(t *testing.T) {
	for _, body := range []string{
		`{{$_ := set .Values "flag" true}}`,
		`{{tpl .Values.src .}}`,
		`{{tpl_debug .Values.src .}}`,
		`{{include_debug "write" .}}`,
		`{{include "demo/charts/deckhouse_lib_helm/templates/_dns_policy.tpl" . | sha256sum}}`,
		`{{include (print $.Template.BasePath "/_dns_policy.tpl") .}}`,
		`{{include .Values.name .}}`,
		`{{include "write" .}}`,
		`{{if}}`,
	} {
		s := cacheFixture(map[string]string{"read.yaml": `{{.Values.flag}}`, "other.yaml": body, "_helpers.tpl": `{{define "write"}}{{unset .Values "flag"}}{{end}}`})
		require.Empty(t, s.NewFileCache().files, body)
	}

	for _, body := range []string{
		`{{now}}`, `{{.Values}}`, `{{printf "%p" .Values.demo}}`,
		`{{$ := .Values.other}}{{$.Values.flag}}`, `{{$x := now}}{{$x}}`,
		`{{dig .Values.key false .Values.demo}}`, `{{dig "a.b" false .Values.demo}}`,
		`{{.Values.demo | dig "a" "b" .Values.other}}`, `{{ .Values.AsMap | toJson }}`, `{{index .Values "flag"}}`, `{{range .Values.list}}{{.}}{{end}}`,
		`{{define "helm_lib_module_labels"}}{{now}}{{end}}{{include "helm_lib_module_labels" (list .)}}`,
	} {
		require.Empty(t, cacheFixture(map[string]string{"test.yaml": body}).NewFileCache().files, body)
	}
}

func TestFileCacheMissingFields(t *testing.T) {
	f := cachedTemplate{fields: [][]string{{"demo", "flag"}}}
	seen := map[[32]byte]bool{}

	for _, v := range []map[string]any{
		{}, {"demo": nil}, {"demo": map[string]any{}}, {"demo": map[string]any{"flag": nil}}, {"demo": map[string]any{"flag": false}}, {"demo": "invalid"},
	} {
		key, err := f.key(v, nil)
		require.NoError(t, err)
		require.False(t, seen[key], "%v", v)
		seen[key] = true
	}
}

func TestMonitoringRequiresReviewedHelpers(t *testing.T) {
	const (
		dashboards = "helm_lib_grafana_dashboard_definitions"
		rules      = "helm_lib_prometheus_rules"
	)

	src := `{{ include "helm_lib_grafana_dashboard_definitions" . }}
{{ include "helm_lib_prometheus_rules" (list . "d8-example") }}`
	tree := parse.New("monitoring.yaml")
	tree.Mode = parse.SkipFuncCheck
	_, err := tree.Parse(src, "{{", "}}", map[string]*parse.Tree{})
	require.NoError(t, err)

	sources := map[string]string{
		"helm_lib_module_labels":    labelsSource,
		dashboards:                  dashboardsSource,
		dashboards + "_recursion":   dashboardsSource,
		"helm_lib_single_dashboard": dashboardsSource,
		rules:                       rulesSource,
		rules + "_recursion":        rulesSource,
	}
	graph := templateGraph{sources: sources}
	inspect := func() *dependencies {
		d := &dependencies{values: map[string]bool{}}
		graph.walk(d, tree.Root, "")

		return d
	}
	d := inspect()
	require.Equal(t, map[string]bool{
		"global.enabledModules":                     true,
		"global.discovery.apiVersions":              true,
		"global.discovery.prometheusScrapeInterval": true,
	}, d.values)
	require.Empty(t, d.calls)
	require.False(t, d.dynamic)

	for name, source := range sources {
		sources[name] = "changed"
		require.NotEmpty(t, inspect().calls, name)
		sources[name] = source
	}
}

func TestFileCacheBudget(t *testing.T) {
	s := cacheFixture(map[string]string{"large.yaml": "constant"})
	c := s.NewFileCache()
	_, plan := c.Select(nil, nil)
	plan.Merge(map[string]string{"templates/large.yaml": strings.Repeat("x", (8<<20)+1)})

	next, _ := c.Select(nil, nil)
	require.Same(t, s, next)
}

func TestHelperReachability(t *testing.T) {
	g := templateGraph{
		roots: map[string]*dependencies{"templates/app.yaml": {calls: []string{"outer"}, values: map[string]bool{}}},
		defs: map[string][]*dependencies{
			"outer":  {{calls: []string{"inner"}}},
			"inner":  {{calls: []string{"outer"}, monitoring: true}},
			"unused": {{}},
		},
	}

	used := map[string]bool{}
	roots := g.independent(used)
	require.True(t, roots["templates/app.yaml"].monitoring)
	require.Equal(t, map[string]bool{"outer": true, "inner": true}, used)

	part := parsedTemplate{name: "charts/helm_lib/templates/_helpers.tpl", trees: map[string]*parse.Tree{"unused": nil}}
	require.True(t, part.unusedHelper(used))
	part.trees["inner"] = nil
	require.False(t, part.unusedHelper(used))

	delete(part.trees, "inner")

	for _, source := range []string{labelsSource, dashboardsSource, rulesSource, kindSource, proxySource} {
		part.source = source
		require.False(t, part.unusedHelper(used))
	}

	s := cacheFixture(map[string]string{"app.yaml": "constant"})
	s.files = append(s.files, &common.BufferedFile{Name: part.name, Data: []byte(`{{define "unused"}}custom{{end}}`)})
	cache := s.NewFileCache()
	require.False(t, cache.OmittedHelper(part.name))
	require.Same(t, s, cache.snapshot)
}

func TestCacheLocalExpressions(t *testing.T) {
	s := cacheFixture(map[string]string{
		"_helpers.tpl": `{{ define "enabled" }}{{ dig "peer" "enabled" .Values.fallback .Values.demo }}{{ end }}`,
		"role.yaml":    `{{ include "enabled" . }}`,
		"guard.yaml":   `{{ set (deepCopy (.Values.guard | default dict)) "mode" .Values.mode | toJson }}`,
		"secret.yaml":  `{{ $v := .Values.secret }}{{ if .Values.alt }}{{ $v = .Values.other }}{{ end }}{{ $v | b64enc }}`,
	})
	c := s.NewFileCache()
	require.Len(t, c.files, 3)

	demo := func(enabled, unrelated bool) map[string]any {
		return map[string]any{"peer": map[string]any{"enabled": enabled}, "unrelated": unrelated}
	}
	values := map[string]any{"demo": demo(false, false)}
	_, plan := c.Select(values, nil)
	plan.Merge(map[string]string{
		"templates/role.yaml": "role", "templates/guard.yaml": "guard", "templates/secret.yaml": "secret",
	})

	for field, changed := range map[string]struct {
		value any
		miss  string
	}{
		"demo":     {demo(true, false), "role"},
		"fallback": {false, "role"},
		"guard":    {map[string]any{"strict": true}, "guard"},
		"mode":     {"Audit", "guard"},
		"secret":   {"a", "secret"},
		"other":    {"b", "secret"},
		"alt":      {true, "secret"},
		"ignored":  {true, ""},
	} {
		snapshot, _ := c.Select(map[string]any{"demo": demo(false, true), field: changed.value}, nil)
		for _, file := range snapshot.files {
			if strings.HasSuffix(file.Name, ".yaml") {
				require.Equal(t, file.Name == "templates/"+changed.miss+".yaml", len(file.Data) > 0, field, file.Name)
			}
		}
	}
}

func TestReviewedAPIAndProxyDependencies(t *testing.T) {
	const src = `{{ $name := "policy" }}{{ if include "helm_lib_kind_exists" (list . "ValidatingAdmissionPolicy") }}
{{ include "helm_lib_get_api_version_by_kind" (list . "ValidatingAdmissionPolicy") }}{{ $name }}{{ end }}
{{ include "helm_lib_kube_rbac_proxy_ca_certificate" (list . (printf "d8-%s" .Chart.Name)) }}`

	tree := parse.New("test.yaml")
	tree.Mode = parse.SkipFuncCheck
	_, err := tree.Parse(src, "{{", "}}", map[string]*parse.Tree{})
	require.NoError(t, err)

	graph := templateGraph{sources: map[string]string{
		"helm_lib_module_labels":                  labelsSource,
		"helm_lib_kind_exists":                    kindSource,
		"helm_lib_get_api_version_by_kind":        kindSource,
		"helm_lib_kube_rbac_proxy_ca_certificate": proxySource,
	}}
	d := &dependencies{values: map[string]bool{}}
	graph.walk(d, tree.Root, "")
	require.False(t, d.dynamic)
	require.True(t, d.apis)
	require.Empty(t, d.calls)
	require.Equal(t, map[string]bool{"global.internal.modules.kubeRBACProxyCA.cert": true}, d.values)

	for name, source := range graph.sources {
		graph.sources[name] = "changed"
		changed := &dependencies{values: map[string]bool{}}
		graph.walk(changed, tree.Root, "")
		require.True(t, changed.dynamic, name)
		graph.sources[name] = source
	}
}

func TestAlternatingFileResults(t *testing.T) {
	s := cacheFixture(map[string]string{"switch.yaml": "{{.Values.flag}}", "large.yaml": "constant"})
	c := s.NewFileCache()
	render := func(flag bool, text, large string, wantHit bool) {
		t.Helper()

		_, plan := c.Select(map[string]any{"flag": flag}, nil)
		for i, item := range c.files {
			if s.files[item.index].Name == "templates/switch.yaml" {
				require.Equal(t, wantHit, plan.hits[i] != nil)
			}
		}

		files := map[string]string{"templates/large.yaml": large}
		if !wantHit && text != "" {
			files["templates/switch.yaml"] = text
		}

		plan.Merge(files)
		require.Equal(t, text, files["templates/switch.yaml"])
	}

	render(false, "off", "", false)
	render(true, "", "", false)
	render(true, "", "", true)
	render(false, "off", "", true)
	render(true, "", "", true)

	c = s.NewFileCache()
	large := strings.Repeat("x", (8<<20)-3)
	render(false, "off", large, false)
	render(true, "on", large, false)
	render(false, "off", large, false)

	c = s.NewFileCache()
	long := strings.Repeat("y", (16<<10)+1)
	render(false, long, "", false)
	render(true, "on", "", false)
	render(false, long, "", false)
}

func TestPromoteAfterOversizedResult(t *testing.T) {
	c := cacheFixture(map[string]string{"switch.yaml": "{{.Values.flag}}"}).NewFileCache()
	choose := func(flag bool) *FilePlan {
		_, plan := c.Select(map[string]any{"flag": flag}, nil)
		return plan
	}

	choose(false).Merge(map[string]string{"templates/switch.yaml": "small"})
	choose(true).Merge(map[string]string{"templates/switch.yaml": strings.Repeat("x", (8<<20)+1)})
	require.Nil(t, c.files[0].last)
	require.NotNil(t, c.files[0].previous)

	files := map[string]string{}
	choose(false).Merge(files)
	require.Equal(t, "small", files["templates/switch.yaml"])
	require.NotNil(t, c.files[0].last)
	require.Nil(t, c.files[0].previous)
}

func TestInventoryCacheKeepsImageTraceAndIndependentObjects(t *testing.T) {
	s := cacheFixture(map[string]string{
		imageTraceFile: string(inventoryStub),
		"item.yaml":    "{{.Values.flag}}",
		"other.yaml":   "{{.Values.other}}",
	})
	s.trace = true
	c := s.NewInventoryCache()
	require.NotNil(t, c)
	require.Len(t, c.files, 2)

	values := map[string]any{"flag": true}
	_, plan := c.Select(values, nil)
	item := Object{FilePath: "templates/item.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{"kind": "Secret"}}}
	plan.MergeObjects([]Object{item}, "ns")

	values["other"] = true
	hit, next := c.Select(values, nil)
	require.True(t, hit.trace)

	for _, f := range hit.files {
		switch f.Name {
		case "templates/" + imageTraceFile:
			require.Equal(t, inventoryStub, f.Data)
		case "templates/item.yaml":
			require.Empty(t, f.Data)
		default:
			require.NotEmpty(t, f.Data)
		}
	}

	other := Object{FilePath: "templates/other.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{"kind": "Service"}}}
	require.Equal(t, []Object{item, other}, next.MergeObjects([]Object{other}, "ns"))
	delete(values, "other")

	values["flag"] = false
	_, miss := c.Select(values, nil)
	require.Empty(t, miss.MergeObjects(nil, "ns"))

	_, empty := c.Select(values, nil)
	require.Empty(t, empty.MergeObjects(nil, "ns"))
	require.Nil(t, cacheFixture(map[string]string{"opaque.yaml": `{{tpl .Values.text .}}`}).NewInventoryCache())
}

func TestCombinedImageIsolation(t *testing.T) {
	const ref = "private:5000/repo@sha256:example"

	obj := Object{FilePath: "templates/agent/daemonset.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"containers":     []any{map[string]any{"image": ref, "args": []any{ref}}},
			"initContainers": []any{map[string]any{"image": ref}, map[string]any{"image": "literal@sha256:other"}},
		}}},
	}}}
	original := obj.DeepCopy()
	p := FilePlan{cache: &FileCache{restoreImages: true}}
	encoded := p.ForEncoding([]Object{obj}, ImageIndex{"sha256:example": {Name: "test"}})
	require.Equal(t, original, obj.Unstructured)

	data, err := encoded[0].MarshalJSON()
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(string(data), "private:5000/repo@"+OfflineDigest))
	require.Equal(t, 1, strings.Count(string(data), ref))
	require.Contains(t, string(data), "literal@sha256:other")
}

func TestCombinedRejectsUnreviewedDigestAccess(t *testing.T) {
	for _, body := range []string{
		"{{.Values.global.modulesImages.digests}}",
		"{{.Values.global.modulesImages | toJson}}",
		"{{.Values.global | toJson}}",
		`{{dig "modulesImages" "digests" "" .Values.global}}`,
	} {
		plain := cacheFixture(map[string]string{"app.yaml": body})
		traced := cacheFixture(map[string]string{"app.yaml": body, imageTraceFile: string(inventoryStub)})
		traced.trace = true
		require.Nil(t, traced.NewInventoryCache().ShareManifests(plain), body)
	}
}

func TestProfileCache(t *testing.T) {
	s := cacheFixture(map[string]string{
		"_helpers.tpl":              `{{define "test"}}{{.Values.demo.flag}}{{end}}`,
		"operator/rbac-for-us.yaml": `{{include "test" .}}`,
		"configmap.yaml":            `{{include "test" .}}`,
		"_ref.tpl":                  `{{define "hash"}}{{include (print $.Template.BasePath "/configmap.yaml") . | sha256sum}}{{end}}`,
	})
	c := s.NewInventoryCache()
	paths := s.TemplateAxes("demo", [][]string{{"flag"}, {"unused"}})
	c.StartProfile("demo", paths)
	require.Len(t, c.files, 1)

	item := Object{FilePath: "templates/operator/rbac-for-us.yaml", Unstructured: &unstructured.Unstructured{Object: map[string]any{"kind": "Secret"}}}
	selectPlan := func(flag int, unused bool) *FilePlan {
		_, plan := c.Select(map[string]any{"demo": map[string]any{"flag": flag, "unused": unused}}, nil)
		return plan
	}
	a, b := selectPlan(0, false), selectPlan(0, true)
	a.MergeObjects([]Object{item}, "ns")

	size := c.profileSize
	require.Positive(t, size)
	b.MergeObjects([]Object{item}, "ns")
	require.Equal(t, size, c.profileSize)

	for i := 1; i < 40; i++ {
		p := selectPlan(i, false)
		require.Nil(t, p.hits[0])
		p.MergeObjects(nil, "ns")
	}

	require.Len(t, c.files[0].projection, 32)
	require.Equal(t, []Object{item}, selectPlan(0, true).MergeObjects(nil, "ns"))
	require.NotNil(t, selectPlan(1, true).hits[0], "empty result")
	c.StartProfile("demo", paths)
	require.Zero(t, c.profileSize)
	require.Nil(t, selectPlan(0, true).hits[0])
	c.StartProfile("demo", nil)
	require.Empty(t, c.files)
}

func TestVerifiedImageCalls(t *testing.T) {
	const (
		image    = `{{ include "helm_lib_module_image" (list . "demo") }}`
		manifest = "apiVersion: apps/v1\nkind: Deployment\nspec:\n  template:\n    spec:\n      containers:\n      - name: app\n        image: " + image
	)
	require.True(t, cacheFixture(map[string]string{"app.yaml": manifest}).verifiedImageCalls())

	for _, src := range []string{
		"apiVersion: v1\nkind: ConfigMap\ndata:\n  script: |\n        image: " + image,
		strings.Replace(manifest, "containers:", "env:", 1),
		manifest + "\n# include \"other\" (list . \"x\") | sha256sum",
	} {
		require.False(t, cacheFixture(map[string]string{"app.yaml": src}).verifiedImageCalls(), src)
	}

	require.False(t, cacheFixture(map[string]string{"_work.tpl": "{{define \"work\"}}\n" + manifest + "\n{{end}}", "other.yaml": `name: {{include "work" . | quote}}`}).verifiedImageCalls())
}
