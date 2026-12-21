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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func TestAggregation(t *testing.T) {
	c := newCollector(t, "rbac")
	a := fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: parent, labels: {tier: first}}
aggregationRule: {clusterRoleSelectors: [{matchLabels: {tier: second}}]}
rules: [{resources: ["*"],verbs: ["*"]}]`)
	b := fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: child, labels: {tier: second}}
aggregationRule:
  clusterRoleSelectors:
  - matchExpressions: [{key: tier, operator: In, values: [first, third]}]`)
	leaf := fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: read, labels: {tier: third}}
rules: [{resources: [pods], verbs: [list]}]`)
	require.NoError(t, c.Add("default", []render.Object{a, b, leaf}))
	require.NoError(t, c.Add("web", []render.Object{a, b}))
	rows := c.Report().(fields)["aggregatedRoles"].([]fields)
	require.Len(t, rows, 4)

	for _, r := range rows {
		require.Equal(t, true, r["cycle"])

		if r["variants"].([]string)[0] == "web" {
			require.Empty(t, r["rules"])
			continue
		}

		data, err := json.Marshal(r["rules"])
		require.NoError(t, err)
		require.JSONEq(t, `[{"apiGroups":[""],"resources":["pods"],"verbs":["list"]}]`, string(data))
	}
}

func TestCrossModuleRBAC(t *testing.T) {
	parent := newCollector(t, "rbac")
	leaf := newCollector(t, "rbac")
	leaf.module = "other"

	for _, id := range []string{"default", "matrix-0001", "projected-0001-default"} {
		require.NoError(t, parent.Add(id, []render.Object{fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:admin"}
aggregationRule: {clusterRoleSelectors: [{matchLabels: {tier: read}}]}`)}))
		require.NoError(t, leaf.Add(id, []render.Object{fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: some-role, labels: {tier: read}}
rules: [{resources: [pods],verbs: [list]}]`)}))
	}

	s := NewSummary()
	s.Add(parent)
	s.Add(leaf)
	data, err := json.Marshal(s.Resolve()[ModuleEdition{Module: "demo", Edition: "default"}])
	require.NoError(t, err)

	var result UserAuthz
	require.NoError(t, json.Unmarshal(data, &result))

	for _, key := range []string{"Admin", "aggregatedRoles"} {
		require.Len(t, result[key], 2)

		if key == "Admin" {
			for _, row := range result[key] {
				require.NotContains(t, row, "variants")
			}
		}

		require.Len(t, result[key][0]["rules"], 1)
		require.Empty(t, result[key][1]["rules"])
	}
}

func TestInvalidSelector(t *testing.T) {
	c := newCollector(t, "rbac")
	require.Error(t, c.Add("default", []render.Object{fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: broken}
aggregationRule: {clusterRoleSelectors: [{matchLabel: {team: demo}}]}`)}))
}

func TestUserAuthzSeniorModuleContributions(t *testing.T) {
	base := newCollector(t, "rbac")
	base.module = "user-authz"

	module := newCollector(t, "rbac")
	for _, variant := range []string{"default", "web", "matrix-0001"} {
		require.NoError(t, base.Add(variant, []render.Object{
			fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:admin"}
rules: [{resources: [deployments], verbs: [patch]}]`),
			fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:user"}
rules: [{resources: [pods], verbs: [list]}]`),
		}))
	}

	for _, variant := range []string{"web", "matrix-0001"} {
		require.NoError(t, module.Add(variant, []render.Object{
			fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  annotations:
    user-authz.deckhouse.io/access-level: Admin
  name: "d8:user-authz:demo:admin"
rules: [{resources: [pods], verbs: [list,get]}]`),
		}))
	}

	s := NewSummary()
	s.Add(base)
	s.Add(module)
	data, err := json.Marshal(s.Resolve()[ModuleEdition{Module: "demo", Edition: "default"}])
	require.NoError(t, err)

	var result UserAuthz
	require.NoError(t, json.Unmarshal(data, &result))
	// Only the annotated role reaches ClusterEditor. The shared parent
	// excludes list in web, but independent module matrices cannot be joined.
	require.Len(t, result["ClusterEditor"], 2)

	verbs := make([]any, 0, len(result["ClusterEditor"]))

	for _, row := range result["ClusterEditor"] {
		require.Equal(t, "Admin", row["sourceAccessLevel"])
		require.Equal(t, "demo", row["module"])
		require.NotContains(t, row, "variants")
		verbs = append(verbs, row["rules"].([]any)[0].(fields)["verbs"])
	}

	require.ElementsMatch(t, []any{[]any{"get"}, []any{"get", "list"}}, verbs)
}

func TestUserAuthzDistinctResourceNames(t *testing.T) {
	raw := []fields{
		{"resources": []string{"widgets"}, "resourceNames": []string{"a,b"}, "verbs": []string{"get"}},
		{"resources": []string{"widgets"}, "resourceNames": []string{"a", "b"}, "verbs": []string{"patch"}},
	}
	rules := permissions(raw).additional(nil)
	require.Len(t, rules, 2)

	for _, rule := range rules {
		if rule.Verbs[0] == "get" {
			require.Equal(t, []string{"a,b"}, rule.ResourceNames)
		}
	}
}

func TestRoleCacheIncludesLabelsAndSource(t *testing.T) {
	c := newCollector(t, "rbac")

	const body = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: reader, labels: {tier: first}}
rules: [{resources: [pods], verbs: [list]}]`

	add := func(id, file, label string) *clusterRole {
		t.Helper()
		o := fixture(t, body)
		o.FilePath = file
		o.SetLabels(map[string]string{"tier": label})
		require.NoError(t, c.Add(id, []render.Object{o}))

		return c.rbacRoles[scenarioKey{edition: c.edition, variant: id}][0]
	}
	first := add("default", "a.yaml", "first")
	require.Same(t, first, add("web", "a.yaml", "first"))
	require.NotSame(t, first, add("other", "a.yaml", "second"))
	require.NotSame(t, first, add("moved", "b.yaml", "first"))
}

func TestReuseMatrixPreservesSourcesAndRoles(t *testing.T) {
	objects := []render.Object{
		fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:admin"}
aggregationRule: {clusterRoleSelectors: [{matchLabels: {tier: read}}]}`),
		fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: some-role, labels: {tier: read}}
rules: [{resources: [pods],verbs: [list]}]`),
		fixture(t, `apiVersion: v1
kind: Pod
metadata: {name: demo}
spec: {containers: [{name: app, image: demo}]}`),
	}
	original := newCollector(t, "resources", "rbac")
	replay := newCollector(t, "resources", "rbac")

	const source = "matrix-0001"
	require.NoError(t, replay.Add(source, objects))
	require.NoError(t, original.Add(source, objects))

	for _, id := range []string{"matrix-0002", "matrix-0001-web"} {
		require.NoError(t, original.Add(id, objects))
		replay.ReuseMatrix(id, source)
	}

	summary := func(c *Collector) string {
		s := NewSummary()
		s.Add(c)
		data, err := json.Marshal(s.Resolve()[ModuleEdition{Module: "demo", Edition: "default"}])
		require.NoError(t, err)

		return string(data)
	}
	want := original.Report()
	require.Equal(t, want, replay.Report())
	require.Equal(t, want, replay.Report())
	require.JSONEq(t, summary(original), summary(replay))
}
