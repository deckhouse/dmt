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
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/werf/nelm/v2/pkg/common"
)

func axisSnapshot(text string) *Snapshot {
	return &Snapshot{files: []*common.BufferedFile{{Name: "templates/app.yaml", Data: []byte(text)}}}
}

func TestUnusedAxes(t *testing.T) {
	snapshot := axisSnapshot(`
 {{define "check"}}{{$context := index . 0}}{{if $context.Values.demo.nested.used}}{{index . 1}}{{end}}{{end}}
 {{ include "check" (list . "enabled") }}
 {{ dig "peering" "enabled" false .Values.demo }}
 {{ dig "clusterID" "" .Values.global }}
 {{ with $.Values.demo.list }}{{range .}}{{.}}{{end}}{{end}}
 {{set (deepCopy (.Values.demo.guard | default dict)) "mode" .Values.demo.internal.mode | toJson}}`)
	paths := [][]string{{"nested"}, {"nested", "used"}, {"nested", "unused"}, {"peering", "enabled"}, {"peering", "id"}, {"list", "item"}, {"guard", "mode"}, {"guard", "other"}, {"internal", "mode"}, {"mode"}}

	want := [][]string{{"nested", "unused"}, {"peering", "id"}, {"guard", "mode"}, {"mode"}}
	for range 2 {
		require.Equal(t, want, snapshot.UnusedAxes("demo", paths))
	}

	snapshot.files = append(snapshot.files, &common.BufferedFile{Name: "templates/another.yaml", Data: []byte(`{{ .Values.demo.guard.mode }}`)})
	require.Equal(t, [][]string{{"nested", "unused"}, {"peering", "id"}, {"mode"}}, snapshot.UnusedAxes("demo", paths))
}

func TestUnusedAxesFallback(t *testing.T) {
	for _, text := range []string{
		`{{ .Values.demo | toYaml }}`, `{{ $.Values.AsMap }}`, `{{ $all := . }}{{ $all | toJson }}`,
		`{{ index .Values.demo .Values.global.key }}`, `{{ dig .Values.global.key false .Values.demo }}`,
		`{{ dict | dig "x" 0 .Values.demo }}`, `{{ set .Values.demo "other" true }}`,
		`{{ unset .Values.demo "flag" }}`, `{{ merge (dict) .Values.demo }}`,
		`{{ include .Values.global.name . }}`, `{{ include "unknown" . }}`,
		`{{ define "check" }}{{ index . 1 }}{{end}}{{ include "check" (list 1 .) }}`,
		`{{ tpl (.Files.Get "rules.yaml") . }}`, `{{ now }}`, `{{ randAlphaNum 12 }}`,
		`{{ uuidv4 }}`, `{{ .Subcharts.child.Values }}`, `{{ if }}`,
	} {
		require.Nil(t, axisSnapshot(text).UnusedAxes("demo", [][]string{{"flag"}}), text)
	}

	for name, data := range map[string]string{
		"values.schema.json": "{}", "Chart.yaml": "dependencies: [{name: other}]", "charts/helm_lib/templates/_changed.tpl": "", "monitoring/prometheus-rules/extra.tpl": "", "ts/src/index.ts": "", "patches.yaml": "", ".werf-data/values.yaml": "",
	} {
		snapshot := axisSnapshot("static")
		snapshot.files = append(snapshot.files, &common.BufferedFile{Name: name, Data: []byte(data)})
		require.Nil(t, snapshot.UnusedAxes("demo", [][]string{{"flag"}}), name)
	}
}
