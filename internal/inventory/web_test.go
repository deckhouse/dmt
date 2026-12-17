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

package inventory

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func TestWebClassification(t *testing.T) {
	c := newCollector(t, "webInterfaces")
	route := fixture(t, `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: demo}
spec:
  hostnames: [grafana.dmt.invalid, api.dmt.invalid, demo.dmt.invalid, grafana.example.org, forced.test, console.dmt.invalid]
  rules: [{backendRefs: [{name: backend}]}]`)

	c.SetWebInterfaces(map[string]string{"forced.test": "api", "console": "unknown", "console.dmt.invalid": "api", "demo": "ui"})
	require.NoError(t, c.Add("test", []render.Object{route}))

	byHost := map[any]fields{}
	for _, row := range c.rows("webInterfaces") {
		byHost[row["host"]] = row
	}

	require.Equal(t, "ui", byHost["grafana.dmt.invalid"]["classification"])
	require.Equal(t, "deckhouse", byHost["api.dmt.invalid"]["classificationSource"])
	require.Equal(t, "api", byHost["api.dmt.invalid"]["classification"])
	require.Equal(t, "unknown", byHost["grafana.example.org"]["classification"])
	require.Equal(t, "api", byHost["forced.test"]["classification"])
	require.Equal(t, "api", byHost["console.dmt.invalid"]["classification"])
	require.Equal(t, "ui", byHost["demo.dmt.invalid"]["classification"])
	require.Equal(t, "scenario", byHost["demo.dmt.invalid"]["classificationSource"])
}

func TestWebStubMerge(t *testing.T) {
	c := newCollector(t, "webInterfaces")
	route := func(hosts string) render.Object {
		return fixture(t, `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: demo}
spec:
  hostnames: [`+hosts+`]
  rules: [{backendRefs: [{name: backend}]}]`)
	}
	require.NoError(t, c.Add("default", []render.Object{route("grafana.example.com")}))
	require.NoError(t, c.Add("web", []render.Object{route("grafana.dmt.invalid")}))
	rows := c.rows("webInterfaces")
	require.Len(t, rows, 1)
	require.Equal(t, "grafana.dmt.invalid", rows[0]["host"])
	require.Len(t, rows[0]["sources"], 2)
	require.NoError(t, c.Add("both", []render.Object{route("grafana.example.com, grafana.dmt.invalid")}))
	require.Len(t, c.rows("webInterfaces"), 2)
}

func TestDashboardScope(t *testing.T) {
	c := newCollector(t)
	for _, src := range []string{"apiVersion: deckhouse.io/v1\nkind: GrafanaDashboardDefinition", "apiVersion: observability.deckhouse.io/v1alpha1\nkind: ClusterObservabilityPropagatedDashboard"} {
		require.Equal(t, "", c.namespaceFor(fixture(t, src)))
	}

	require.Empty(t, c.diagnostics)
}
