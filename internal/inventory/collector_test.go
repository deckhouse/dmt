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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func newCollector(t *testing.T, only ...string) *Collector {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "module.yaml"), []byte("name: demo\nnamespace: d8-demo\n"), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "crds"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "crds/widgets.yaml"), []byte("kind: CustomResourceDefinition\nspec: {group: example.io, names: {kind: Widget}, scope: Cluster}"), 0600))
	c, err := New(root, "demo", "default", only)
	require.NoError(t, err)

	return c
}

func fixture(t *testing.T, src string) render.Object {
	t.Helper()

	var m fields
	require.NoError(t, yaml.Unmarshal([]byte(src), &m))

	return render.Object{FilePath: "templates/all.yaml", Unstructured: &unstructured.Unstructured{Object: m}}
}

func TestSecurityEventScopes(t *testing.T) {
	c := newCollector(t, "resources")
	shipper := fixture(t, "apiVersion: security.deckhouse.io/v1alpha1\nkind: PodSecurityEventShipper\nmetadata: {name: demo}")
	require.Equal(t, "d8-demo", c.namespaceFor(shipper))

	for _, kind := range []string{"ClusterSecurityEventShipper", "SecurityEventDefinition"} {
		obj := fixture(t, "apiVersion: security.deckhouse.io/v1alpha1\nkind: "+kind+"\nmetadata: {name: demo}")
		require.Equal(t, "", c.namespaceFor(obj), kind)
	}
}

func TestResources(t *testing.T) {
	c := newCollector(t, "resources")
	require.Error(t, Validate([]string{"unknown"}))
	secret := fixture(t, "apiVersion: v1\nkind: Secret\nmetadata: {name: auth}\ndata: {token: private}")
	require.Error(t, c.Add("duplicate", []render.Object{secret, secret}))
	require.Empty(t, c.rows("resources"))

	for _, id := range []string{"web", "default"} {
		require.NoError(t, c.Add(id, []render.Object{
			secret,
			fixture(t, "apiVersion: example.io/v1\nkind: Widget\nmetadata: {name: first}"),
			fixture(t, "apiVersion: other.io/v1\nkind: Widget\nmetadata: {name: first}"),
			fixture(t, "apiVersion: v1\nkind: Pod\nmetadata: {generateName: demo-}"),
		}))
	}

	r := c.Report().(fields)
	require.NotContains(t, r, "alerts")
	require.Len(t, r["diagnostics"], 1)

	rows := c.rows("resources")
	require.Len(t, rows, 4)

	ns := map[string]any{}
	for _, row := range rows {
		ns[row["apiVersion"].(string)] = row["namespace"]
		require.Equal(t, []string{"default", "web"}, row["sources"].([]fields)[0]["variants"])
	}

	require.Equal(t, fields{"example.io/v1": "", "other.io/v1": nil, "v1": "d8-demo"}, ns)

	data, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(data), "private")
	require.Contains(t, string(data), "demo-")
}

func TestSections(t *testing.T) {
	c := newCollector(t)
	require.NoError(t, c.Add("base", []render.Object{
		fixture(t, `apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: {name: metrics}
spec:
  groups:
  - name: test
    rules:
    - {record: example, expr: up}
    - alert: Down
      expr: up == 0
      annotations: {summary: unavailable}
      labels: {severity: critical}`),
		fixture(t, `apiVersion: observability.deckhouse.io/v1alpha1
kind: ClusterObservabilityMetricsRulesGroup
metadata: {name: health}
spec: {rules: [{alert: Down, expr: unavailable}]}`),
		fixture(t, `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: dashboard}
spec:
  tls: [{hosts: [ui.dmt.invalid]}]
  rules:
  - host: ui.dmt.invalid
    http: {paths: [{path: /, backend: {service: {name: ui}}}]}`),
		fixture(t, `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: route}
spec: {hostnames: [example.org], rules: [{backendRefs: [{name: backend}]}, {backendRefs: [{name: other}]}]}`),
		fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: readers}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: user-authz:admin}`),
		fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:admin"}
rules: [{resources: [pods], verbs: [list]}]`),
	}))
	require.Len(t, c.rows("alerts"), 2)
	views := c.Report().(fields)["webInterfaces"].([]fields)
	require.Len(t, views, 2)

	byHost := map[any]fields{}

	for _, v := range views {
		require.NotContains(t, v, "sources")
		require.NotContains(t, v, "backendRefs")
		byHost[v["host"]] = v
	}

	require.Equal(t, "ui", byHost["ui.dmt.invalid"]["publicDomainName"])
	require.Equal(t, true, byHost["ui.dmt.invalid"]["tls"])
	require.NotContains(t, byHost["example.org"], "publicDomainName")

	summary := make(UserAuthz)
	summary.Add(c)
	require.Len(t, summary["Admin"], 1)
	require.Len(t, c.rows("rbac"), 2)

	for _, r := range c.rows("rbac") {
		if r["kind"] == "RoleBinding" {
			require.Equal(t, true, r["roleRendered"])
		}
	}
}

func TestSecurityPolicyExceptions(t *testing.T) {
	const manifest = `apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicyException
metadata: {name: demo}
spec:
  securityContext:
    capabilities:
      allowedValues: {drop: [ALL], add: [BPF, PERFMON]}
    runAsNonRoot: {allowedValue: false}
  network:
    hostPorts:
    - port: 4227
      protocol: TCP
      metadata: {description: Metrics}
  volumes:
    hostPath:
      allowedValues:
      - path: /proc
        readOnly: false
        metadata:
          description: Process data
`

	spe := fixture(t, manifest)
	localized := fixture(t, manifest+"          descriptionRu: Данные процессов\n")
	other := fixture(t, "apiVersion: example.io/v1\nkind: SecurityPolicyException\nmetadata: {name: demo}")

	c := newCollector(t, "securityPolicyExceptions")
	require.NoError(t, c.Add("base", []render.Object{spe, other}))
	require.NoError(t, c.Add("localized", []render.Object{localized}))
	require.NoError(t, c.Add("default", []render.Object{spe}))

	report := c.Report().(fields)
	require.NotContains(t, report, "resources")

	expected := func(obj render.Object) fields {
		return fields{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "SecurityPolicyException",
			"name":       "demo",
			"namespace":  "d8-demo",
			"spec":       obj.Object["spec"],
		}
	}
	require.ElementsMatch(t, []fields{
		expected(spe),
		expected(localized),
	}, report["securityPolicyExceptions"])
}

func TestPersistentVolumes(t *testing.T) {
	claim := fixture(t, `apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data}
spec:
  volumeName: disk
  storageClassName: ""
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 1Gi}}
`)
	volume := fixture(t, `apiVersion: v1
kind: PersistentVolume
metadata: {name: disk}
spec:
  capacity: {storage: 1Gi}
  accessModes: [ReadWriteOnce]
  claimRef: {namespace: d8-demo, name: data}
  persistentVolumeReclaimPolicy: Retain
  local: {path: /data}
`)
	other := fixture(t, "apiVersion: example.io/v1\nkind: PersistentVolumeClaim\nmetadata: {name: data}")
	c := newCollector(t, "persistentVolumes")
	require.NoError(t, c.Add("base", []render.Object{claim, volume, other}))
	report := c.Report().(fields)
	require.NotContains(t, report, "resources")
	rows := report["persistentVolumes"].([]fields)
	require.Len(t, rows, 2)

	for _, row := range rows {
		switch row["kind"] {
		case "PersistentVolume":
			require.Equal(t, "", row["namespace"])
			require.Equal(t, volume.Object["spec"], row["spec"])
		case "PersistentVolumeClaim":
			require.Equal(t, "d8-demo", row["namespace"])
			require.Equal(t, claim.Object["spec"], row["spec"])
		default:
			t.Fatalf("unexpected volume entry: %v", row)
		}
	}
}

func TestWorkloadClaims(t *testing.T) {
	c := newCollector(t)

	objects := []render.Object{
		fixture(t, `apiVersion: apps/v1
kind: StatefulSet
metadata: {name: db}
spec:
  volumeClaimTemplates:
  - metadata: {name: data}
    spec: {storageClassName: fast}
  template:
    spec:
      volumes:
      - name: config
        configMap: {name: config}
      - name: backup
        persistentVolumeClaim: {claimName: shared, readOnly: true}
`),
		fixture(t, `apiVersion: v1
kind: Pod
metadata: {name: worker}
spec:
  volumes:
  - name: scratch
    ephemeral:
      volumeClaimTemplate:
        spec: {storageClassName: temp}
`),
		fixture(t, `apiVersion: batch/v1
kind: CronJob
metadata: {name: sync}
spec:
  jobTemplate:
    spec:
      template:
        spec:
          volumes:
          - name: output
            persistentVolumeClaim: {claimName: shared, readOnly: false}
`),
		fixture(t, `apiVersion: example.io/v1
kind: Widget
metadata: {name: unrelated}
spec:
  volumes:
  - name: unrelated
    persistentVolumeClaim: {claimName: ignored}
`),
	}
	for _, variant := range []string{"base", "default"} {
		require.NoError(t, c.Add(variant, objects))
	}

	rows := c.Report().(fields)["persistentVolumes"].([]fields)
	require.Len(t, rows, 4)

	byVolume := map[string]fields{}

	for _, row := range rows {
		require.NotContains(t, row, "sources")
		byVolume[row["volumeName"].(string)] = row
	}

	require.Equal(t, "db", byVolume["data"]["name"])
	require.Equal(t, fields{"spec": fields{"storageClassName": "fast"}}, byVolume["data"]["volumeClaimTemplate"])
	require.Equal(t, fields{"claimName": "shared", "readOnly": true}, byVolume["backup"]["persistentVolumeClaim"])
	require.Equal(t, "Pod", byVolume["scratch"]["kind"])
	require.Equal(t, true, byVolume["scratch"]["ephemeral"])
	require.Equal(t, fields{"spec": fields{"storageClassName": "temp"}}, byVolume["scratch"]["volumeClaimTemplate"])
	require.Equal(t, "CronJob", byVolume["output"]["kind"])
	require.Equal(t, fields{"claimName": "shared", "readOnly": false}, byVolume["output"]["persistentVolumeClaim"])
}

func TestPolicyVariants(t *testing.T) {
	c := newCollector(t, "networkPolicies")
	for id, spec := range map[string]string{"default": "{}", "deny": "{ingress: []}"} {
		p := fixture(t, "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata: {name: policy}\nspec: "+spec)
		require.NoError(t, c.Add(id, []render.Object{p}))
	}

	require.Len(t, c.rows("resources"), 0)
	require.Len(t, c.rows("networkPolicies"), 2)
}

func TestStandaloneRules(t *testing.T) {
	c := newCollector(t)

	root := t.TempDir()
	for path, text := range map[string]string{
		"Chart.yaml":                           "name: demo\nversion: 0.1.0\napiVersion: v2\n",
		"templates/_helpers.tpl":               `{{ define "alertName" }}{{ .Values.alert }}{{ end }}`,
		"monitoring/prometheus-rules/raw.yaml": "- name: raw\n  rules: [{alert: Raw, expr: up}]",
		"monitoring/prometheus-rules/nested/info.tpl": `- name: nested
  rules:
  - alert: {{ include "alertName" . }}
    expr: down`,
	} {
		abs := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(abs), 0700))
		require.NoError(t, os.WriteFile(abs, []byte(text), 0600))
	}

	require.NoError(t, c.Add("default", nil))
	require.NoError(t, c.CollectRules(t.Context(), "default", root, fields{"alert": "Nested"}, nil))
	require.Empty(t, c.rows("resources"))
	require.Len(t, c.rows("alerts"), 2)

	for _, r := range c.rows("alerts") {
		require.Equal(t, true, r["referenceOnly"])
	}

	require.NoError(t, c.Add("later", []render.Object{
		fixture(t, `apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: {name: demo-raw}
spec: {groups: [{name: raw, rules: [{alert: Raw, expr: up}]}]}`),
	}))
	require.Len(t, c.rows("alerts"), 2)
	require.Len(t, c.rows("resources"), 1)
}

func TestUserAuthzScopedInheritance(t *testing.T) {
	c := newCollector(t, "rbac")
	user := fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:user"}
rules: [{resources: [pods], verbs: [list]}]`)
	admin := fixture(t, `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: "user-authz:admin"}
rules: [{resources: [pods], verbs: [get,list]}]`)
	require.NoError(t, c.Add("all", []render.Object{admin, user}))
	require.NoError(t, c.Add("limited", []render.Object{admin}))

	u := make(UserAuthz)
	u.Add(c)
	require.Len(t, u["Admin"], 2)
	data, err := json.Marshal(u["Admin"][0]["rules"])
	require.NoError(t, err)
	require.JSONEq(t, `[{"apiGroups":[""],"resources":["pods"],"verbs":["get"]}]`, string(data))
}

func TestAlertSourcesAcrossAPIs(t *testing.T) {
	c := newCollector(t, "alerts")
	require.NoError(t, c.Add("prometheus", []render.Object{fixture(t, `apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: {name: demo}
spec: {groups: [{name: app, rules: [{alert: Down, expr: unavailable}]}]}`)}))
	require.NoError(t, c.Add("observability", []render.Object{fixture(t, `apiVersion: observability.deckhouse.io/v1alpha1
kind: ClusterObservabilityMetricsRulesGroup
metadata: {name: demo-0}
spec: {rules: [{alert: Down, expr: unavailable}]}`)}))
	alerts := c.rows("alerts")
	require.Len(t, alerts, 1)
	require.Len(t, alerts[0]["sources"], 2)
}

func TestReferenceValuesAreIsolated(t *testing.T) {
	c := newCollector(t, "alerts")

	root := t.TempDir()
	for path, body := range map[string]string{
		"templates/_helpers.tpl": `{{ define "storage" }}{{ .Values.demo.mode }}{{ end }}`,
		"templates/app.yaml":     `{{ fail "unrelated" }}`,
		"monitoring/prometheus-rules/extra.tpl": `{{ if eq (include "storage" .) "s3" }}
- name: service
  rules: [{alert: StorageDown, expr: unavailable}]
{{ end }}`,
		"values-extra.yaml": "demo:\n  mode: s3\n",
	} {
		path = filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0600))
	}

	base := fields{"demo": fields{"mode": "local"}}
	require.NoError(t, c.CollectReference(t.Context(), filepath.Join(root, "values-extra.yaml"), root, base, nil))
	require.Equal(t, "local", object(base["demo"])["mode"])
	require.FileExists(t, filepath.Join(root, "templates/app.yaml"))

	rows := c.rows("alerts")
	require.Len(t, rows, 1)
	require.Equal(t, true, rows[0]["referenceOnly"])
	require.Equal(t, "StorageDown", rows[0]["alert"])
}

func TestDeckhouseAlertDocumentation(t *testing.T) {
	c := newCollector(t, "alerts")
	c.module = "deckhouse"
	require.NoError(t, c.addGroups("monitoring/prometheus-rules/licensing.yaml", "deckhouse-alerts", `
- name: alerts
  rules:
  - alert: LicenseMissing
    labels: {severity_level: "5"}
    annotations:
      d8_doc_description: static
      description: runtime
      summary: "**License** missing"
      plk_markup_format: markdown
  - alert: LicenseDynamic
    labels: {severity_level: "{{ $value }}"}
`))

	rows := c.ReportForModule("modules/002-deckhouse")["alerts"].([]fields)
	require.Len(t, rows, 2)

	byName := map[any]fields{}
	for _, row := range rows {
		byName[row["alert"]] = row
	}

	require.Equal(t, "undefined", byName["LicenseDynamic"]["severity"])
	row := byName["LicenseMissing"]
	require.Equal(t, true, row["documented"])
	require.Equal(t, "002-deckhouse", row["moduleUrl"])
	require.Equal(t, "be", row["edition"])
	require.Equal(t, "modules/002-deckhouse/monitoring/prometheus-rules/licensing.yaml", row["sourceFile"])
	require.Equal(t, "markdown", row["markupFormat"])
	require.Equal(t, "5", row["severity"])
	require.Equal(t, "**License** missing", row["summary"])
	require.Equal(t, "License missing\n", row["documentationSummary"])
	require.Equal(t, "static", row["description"])
}

func TestAlertDocumentationLinks(t *testing.T) {
	c := newCollector(t, "alerts")

	for _, host := range []string{"https://documentation.dmt.invalid", "https://documentation.kube.company.my", "http://documentation.kube.company.my", "https://deckhouse.io", "https://docs.example.org"} {
		row := fields{"alert": "Down", "expr": "up == 0", "description": "See " + host + "/modules/demo/"}
		if host == "https://deckhouse.io" {
			row["referenceOnly"] = true
		}

		record(c.entries["alerts"], "rules.yaml", host, row)
	}

	report := c.Report().(fields)
	rows := report["alerts"].([]fields)

	descriptions := make([]string, 0, len(rows))

	for _, row := range rows {
		require.NotContains(t, row, "referenceOnly")
		descriptions = append(descriptions, row["description"].(string))
	}

	require.ElementsMatch(t, []string{"See https://deckhouse.io/modules/demo/", "See https://docs.example.org/modules/demo/"}, descriptions)
	require.Equal(t, report, c.Report())
}
