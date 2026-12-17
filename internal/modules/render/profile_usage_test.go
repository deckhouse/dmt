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

func TestWebProfileUsage(t *testing.T) {
	for _, body := range []string{
		`{{ .Values.global.modules.publicDomainTemplate }}`,
		`{{ $.Values.global.modules | toJson }}`,
		`{{ with .Values.global }}{{ .modules.publicDomainTemplate }}{{ end }}`,
		`{{ dig "modules" "publicDomainTemplate" "" .Values.global }}`,
		`{{ index .Values.global.modules "publicDomainTemplate" }}`,
		`{{ define "check" }}{{ $context := index . 0 }}{{ $context.Values.global.modules.publicDomainTemplate }}{{ end }}{{ include "check" (list .) }}`,
		`{{ include "helm_lib_module_public_domain" (list . "service") }}`,
		`{{ include "unknown" . }}`,
		`{{ tpl .Values.demo.template . }}`,
		`{{ now }}`,
	} {
		require.False(t, axisSnapshot(body).CanReuseWebProfile(), body)
	}

	s := axisSnapshot(`{{ dig "clusterID" "" .Values.global }}
		{{ .Values.global.modules.https.mode }}
		{{ set (deepCopy (.Values.demo.cfg | default dict)) "mode" "auto" }}
		{{ dig "nested" "flag" false .Values.demo }}`)
	require.True(t, s.CanReuseWebProfile())
	s.trace = true
	require.False(t, s.CanReuseWebProfile())
}

func TestIncludeReuseRequiresStableContext(t *testing.T) {
	for _, body := range []string{
		`{{ .Release }}`, `{{ $.Template.Name }}`, `{{ .Template | toJson }}`,
		`{{ $ctx := . }}{{ $ctx.Release.Name }}`,
		`{{ $context := index . 0 }}{{ $context.Template.Name }}`,
		`{{ include (print $.Template.BasePath "/file.yaml") (dict "Values" .Values.demo) }}`,
		`{{ with .Values.demo }}{{ include (print $.Template.BasePath "/file.yaml") . }}{{ end }}`,
		`{{range .Values.list}}{{$context := index . 0}}{{end}}`,
		`{{define "test"}}{{end}}{{with .Values.foo}}{{include "test" $}}{{end}}`,
		`{{ printf "%p" .Values.demo }}`, `{{ printf .Values.format .Values.demo }}`,
		`{{ .Values.demo | printf "%p" }}`, `{{ randAlphaNum 8 }}`,
	} {
		s := axisSnapshot(body)
		require.False(t, s.canMemoizeIncludes(), body)
	}

	s := axisSnapshot(`{{define "item"}}{{$context := index . 0}}
		{{ include (print $context.Template.BasePath "/configmap.yaml") $context | sha256sum }}
		{{ printf "d8-%s" $context.Chart.Name }}{{end}}
		{{include "item" (list . "id") | sha256sum}}`)
	require.True(t, s.canMemoizeIncludes())
	s.files = append(s.files, &common.BufferedFile{Name: "monitoring/extra.tpl"})
	require.False(t, s.canMemoizeIncludes())
	require.False(t, s.CanReuseWebProfile())
}
