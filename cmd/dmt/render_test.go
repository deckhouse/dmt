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

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func runCommand(t *testing.T, cmd *cobra.Command, args ...string) error {
	t.Helper()

	cmd.SilenceErrors = true
	cmd.SetArgs(args)

	if err := cmd.ExecuteContext(t.Context()); err != nil {
		return fmt.Errorf("execute command: %w", err)
	}

	return nil
}

func fixture(t *testing.T, body string) string {
	t.Helper()

	dir := t.TempDir()
	for path, content := range map[string]string{
		"module.yaml":         "name: sample\nnamespace: d8-test\n",
		"openapi/values.yaml": "type: object\nproperties:\n  enabled:\n    type: boolean\n    default: false\n",
		"templates/item.yaml": body,
	} {
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	}

	return dir
}

func readOutput(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return data
}

func TestRenderAndInventory(t *testing.T) {
	dir := fixture(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if .Values.sample.enabled }}active{{ else }}inactive{{ end }}
---
apiVersion: v1
kind: Secret
metadata:
  name: example
stringData:
  key: never-copy-this
`)
	require.NoError(t, runCommand(t, newRenderCommand(), dir))
	file := filepath.Join(dir, "rendered/templates/item.yaml")
	plain := readOutput(t, file)
	require.Contains(t, string(plain), "---")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values_ce.yaml"), readOutput(t, filepath.Join(dir, "openapi/values.yaml")), 0600))
	out := t.TempDir()
	args := []string{dir, "-o", out, "--require-coverage", "--matrix-limit", "3"}
	require.NoError(t, runCommand(t, newInventoryCommand(), args...))
	require.NoFileExists(t, filepath.Join(out, "inventory/user-authz.json"))
	require.NoDirExists(t, filepath.Join(out, "rendered"))
	require.Equal(t, plain, readOutput(t, file))
	require.NoError(t, runCommand(t, newRenderCommand(), append(args, "--matrix")...))

	for _, ed := range []string{"ce", "default"} {
		path := filepath.Join(out, "inventory/sample", ed)
		data := readOutput(t, filepath.Join(path, "inventory.json"))
		require.NotContains(t, string(data), "never-copy-this")
		require.NotContains(t, string(data), `"sources":`)

		var report struct {
			Resources []struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"resources"`
		}
		require.NoError(t, json.Unmarshal(data, &report))
		require.Len(t, report.Resources, 3)

		for _, r := range report.Resources {
			require.Equal(t, "d8-test", r.Namespace)
		}

		rendered := filepath.Join(out, "rendered/sample", ed)

		var inventory struct {
			Coverage json.RawMessage `json:"coverage"`
		}
		require.NoError(t, json.Unmarshal(data, &inventory))
		require.JSONEq(t, string(readOutput(t, filepath.Join(rendered, "coverage.json"))), string(inventory.Coverage))
		require.NoFileExists(t, filepath.Join(path, "coverage.json"))
		require.Equal(t, plain, readOutput(t, filepath.Join(rendered, "default/templates/item.yaml")))
	}

	require.NoError(t, runCommand(t, newInventoryCommand(), append(args, "--only", "alerts")...))
	filtered := readOutput(t, filepath.Join(out, "inventory/sample/default/inventory.json"))
	require.NotContains(t, string(filtered), `"resources"`)
	require.NotContains(t, string(filtered), `"alerts"`)
	require.NoFileExists(t, filepath.Join(out, "inventory/sample/default/coverage.json"))
	require.NotContains(t, string(readOutput(t, filepath.Join(out, "inventory/index.json"))), `"coverage":`)
	require.NoFileExists(t, filepath.Join(out, "inventory/user-authz.json"))
}

func TestMatrixErrors(t *testing.T) {
	dir := fixture(t, `{{ if .Values.sample.enabled }}{{ fail "sensitive-info" }}{{ end }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: ok
`)
	require.ErrorContains(t, runCommand(t, newRenderCommand(), dir, "--matrix-limit", "1"), "requires --matrix")
	require.Error(t, runCommand(t, newInventoryCommand(), dir, "--only", "bad"))
	require.Error(t, runCommand(t, newInventoryCommand(), dir, "--matrix-limit", "0"))
	require.Error(t, runCommand(t, newInventoryCommand(), dir, "--format", "csv"))
	require.ErrorContains(t, runCommand(t, newInventoryCommand(), dir, "--matrix-limit", "1", "--require-coverage"), "incomplete branch coverage")
	index := string(readOutput(t, filepath.Join(dir, "inventory/index.json")))
	require.Contains(t, index, `"status": "ok"`)
	require.Contains(t, index, `"status": "incomplete"`)
	require.Contains(t, string(readOutput(t, filepath.Join(dir, "inventory/incomplete.json"))), "budget")
	scenario := filepath.Join(t.TempDir(), "custom.yaml")
	require.NoError(t, os.WriteFile(scenario, []byte("scenarios:\n- name: bad\n  values:\n    sample:\n      enabled: true\n"), 0600))
	err := runCommand(t, newInventoryCommand(), dir, "--matrix-limit", "1", "--scenarios", scenario)
	require.ErrorContains(t, err, "scenario-bad")
	require.NotContains(t, err.Error(), "sensitive-info")
	require.Contains(t, string(readOutput(t, filepath.Join(dir, "inventory/index.json"))), "partial")
	data := string(readOutput(t, filepath.Join(dir, "inventory/default/inventory.json")))
	require.Contains(t, data, "scenario-bad")
	require.Contains(t, data, "render failed")
	require.NotContains(t, data, "sensitive-info")
	require.NoDirExists(t, filepath.Join(dir, "rendered"))
}

func TestInventoryImages(t *testing.T) {
	dir := fixture(t, `apiVersion: batch/v1
kind: CronJob
metadata:
  name: backup
spec:
  jobTemplate:
    spec:
      template:
        spec:
          initContainers:
            - name: prepare
              image: {{ include "helm_lib_module_common_image_no_fail" (list . "prepare") }}
          containers:
            - name: work
              image: {{ include "helm_lib_module_image" (list . (printf "worker%d" 42)) }}
            - name: other
              image: registry.local/app@{{ include "helm_lib_module_image_digest_no_fail" (list . "worker42" "external") }}
            - name: fixed
              image: registry.local/plain:1
---
apiVersion: v1
kind: Pod
metadata:
  name: debug
spec:
  ephemeralContainers:
    - name: debug
      image: {{ include "helm_lib_module_image_no_fail" (list . "worker42") }}
  containers:
    - name: direct
      image: registry.local/job@{{ .Values.global.modulesImages.digests.sample.localJob }}
    - name: versioned
      image: registry.local/job@{{ get .Values.global.modulesImages.digests.sample "localJob136" }}
`)
	imagePath := filepath.Join(dir, "images/local-job")
	require.NoError(t, os.MkdirAll(imagePath, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(imagePath, "werf.inc.yaml"), []byte(`{{ range .CandiVersionMap.k8s }}
image: {{ $.ModuleName }}/{{ $.ImageName }}-{{ $version | replace "." "-" }}
{{ end }}`), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte("type: object\nproperties:\n  internal:\n    type: object\n    properties:\n      effectiveKubernetesVersion: {type: string, default: '1.36'}\n"), 0600))
	args := []string{dir, "--matrix-limit", "1", "--only", "resources,images"}
	require.NoError(t, runCommand(t, newInventoryCommand(), args...))

	file := filepath.Join(dir, "inventory/default/inventory.json")
	data := readOutput(t, file)

	var report struct {
		Images    []map[string]any `json:"images"`
		Resources []map[string]any `json:"resources"`
	}
	require.NoError(t, json.Unmarshal(data, &report))
	require.Len(t, report.Resources, 2)
	require.Len(t, report.Images, 7)

	byName := map[string]map[string]any{}
	for _, row := range report.Images {
		byName[row["container"].(string)] = row
	}

	require.Equal(t, "sample", byName["work"]["imageModule"])
	require.Equal(t, "worker42", byName["work"]["imageName"])
	require.Equal(t, "external", byName["other"]["imageModule"])
	require.Equal(t, "common", byName["prepare"]["imageModule"])
	require.Equal(t, "initContainers", byName["prepare"]["containerType"])
	require.Equal(t, "registry.local/plain:1", byName["fixed"]["image"])
	require.Equal(t, "debug", byName["debug"]["name"])
	require.Equal(t, "ephemeralContainers", byName["debug"]["containerType"])
	require.Equal(t, "worker42", byName["debug"]["imageName"])
	require.Equal(t, "localJob", byName["direct"]["imageName"])
	require.Equal(t, "localJob136", byName["versioned"]["imageName"])
	require.NoError(t, runCommand(t, newInventoryCommand(), args...))
	require.Equal(t, data, readOutput(t, file))
	require.NoFileExists(t, filepath.Join(dir, "templates/!dmt-image-trace.yaml"))
}

func TestStandaloneAlertCatalog(t *testing.T) {
	dir := fixture(t, `apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata: {name: demo}
spec:
  groups:
    - name: test
      rules:
        - alert: Down
          expr: up
          labels: {severity_level: "4"}
`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values_ee.yaml"), readOutput(t, filepath.Join(dir, "openapi/values.yaml")), 0600))
	out := t.TempDir()
	args := []string{dir, "-o", out, "--matrix-limit", "1", "--only"}
	require.NoError(t, runCommand(t, newInventoryCommand(), append(args, "alerts")...))

	file := filepath.Join(out, "inventory/deckhouse-alerts.json")
	require.NoFileExists(t, file)
	require.NoFileExists(t, filepath.Join(out, "inventory/sample/default/coverage.json"))
	require.NoFileExists(t, filepath.Join(out, "inventory/user-authz.json"))

	for _, ed := range []string{"default", "ee"} {
		var doc struct {
			Alerts []map[string]any `json:"alerts"`
		}
		require.NoError(t, json.Unmarshal(readOutput(t, filepath.Join(out, "inventory/sample", ed, "inventory.json")), &doc))
		require.Len(t, doc.Alerts, 1)
		row := doc.Alerts[0]
		require.Equal(t, "templates/item.yaml", row["sourceFile"])
		require.Equal(t, "Down", row["alert"])
		require.Equal(t, "sample", row["moduleUrl"])
		require.Equal(t, "4", row["severity"])
		require.Empty(t, row["edition"])
	}

	require.NoError(t, runCommand(t, newInventoryCommand(), append(args, "images")...))
	require.NotContains(t, string(readOutput(t, filepath.Join(out, "inventory/sample/default/inventory.json"))), `"alerts":`)
}

func TestMatrixRestoresGCOnError(t *testing.T) {
	previous := debug.SetGCPercent(123)
	defer debug.SetGCPercent(previous)

	dir := t.TempDir()
	err := runCommand(t, newRenderCommand(), filepath.Join(dir, "missing"), "--matrix")
	require.Error(t, err)
	require.Equal(t, 123, debug.SetGCPercent(123))
}

func TestCombinedMatchesSeparateCommands(t *testing.T) {
	for _, body := range []string{
		`apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if .Values.sample.enabled }}active{{ else }}inactive{{ end }}`,
		`apiVersion: v1
kind: Pod
metadata: {name: sample}
spec:
  containers:
  - name: test
    image: {{ include "helm_lib_module_image" (list . "worker") }}`,
	} {
		dir := fixture(t, body)
		ref, out := t.TempDir(), t.TempDir()
		require.ErrorContains(t, runCommand(t, newRenderCommand(), dir, "--inventory"), "--matrix")
		require.NoError(t, runCommand(t, newInventoryCommand(), dir, "--matrix-limit", "3", "-o", ref))
		require.NoError(t, runCommand(t, newRenderCommand(), dir, "--matrix", "--matrix-limit", "3", "-o", ref))
		require.NoError(t, runCommand(t, newRenderCommand(), dir, "--matrix", "--inventory", "--matrix-limit", "3", "-o", out))

		tree := func(root string) map[string]string {
			files := map[string]string{}
			err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}

				rel, err := filepath.Rel(root, path)
				require.NoError(t, err)
				files[rel] = string(readOutput(t, path))

				return nil
			})
			require.NoError(t, err)

			return files
		}
		require.Equal(t, tree(ref), tree(out))
	}
}

func TestProjectedInventoryRejectsOpaqueTemplate(t *testing.T) {
	dir := fixture(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: '{{ now | unixEpoch }}'}\n")
	out := t.TempDir()
	require.NoError(t, runCommand(t, newInventoryCommand(), dir, "-o", out))
	index := filepath.Join(out, "inventory", "index.json")
	before := readOutput(t, index)
	require.ErrorContains(t, runCommand(t, newInventoryCommand(), dir, "--projected", "-o", out), "cannot establish template dependencies")
	require.Equal(t, before, readOutput(t, index))
}

func TestAutomaticInventoryProjection(t *testing.T) {
	dir := fixture(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Values.sample.enabled | quote }}
data:
  payload: {{ .Values.sample.payload | quote }}
`)
	schema := filepath.Join(dir, "openapi/values.yaml")
	require.NoError(t, os.WriteFile(schema, append(readOutput(t, schema), []byte("  payload: {type: boolean}\n  ignored: {type: boolean}\n")...), 0600))
	out := t.TempDir()
	run := func(limit string) string {
		require.NoError(t, runCommand(t, newInventoryCommand(), dir, "-o", out, "--matrix-limit", limit))

		var doc struct {
			Coverage json.RawMessage `json:"coverage"`
		}
		require.NoError(t, json.Unmarshal(readOutput(t, filepath.Join(out, "inventory/sample/default/inventory.json")), &doc))

		return string(doc.Coverage)
	}

	var report struct {
		Strategy   string `json:"strategy"`
		Projection struct {
			Inventory struct {
				Axes [][]string `json:"axes"`
			} `json:"inventory"`
		} `json:"projection"`
	}
	require.NoError(t, json.Unmarshal([]byte(run("100")), &report))
	require.Equal(t, "projected-cartesian", report.Strategy)
	require.Equal(t, [][]string{{"enabled"}}, report.Projection.Inventory.Axes)
	inv := string(readOutput(t, filepath.Join(out, "inventory/sample/default/inventory.json")))
	require.Contains(t, inv, `"name": "true"`)
	require.Contains(t, inv, `"name": "false"`)
	require.NotContains(t, run("5"), "projected-cartesian")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/item.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: '{{ now | unixEpoch }}'}\n"), 0600))
	require.NotContains(t, run("100"), "projected-cartesian")
}

func TestInventorySharedAccess(t *testing.T) {
	root, out := t.TempDir(), t.TempDir()
	for name, role := range map[string]string{
		"first": `metadata: {name: "user-authz:admin"}
aggregationRule:
  clusterRoleSelectors:
  - matchLabels: {tier: read}`,
		"second": `metadata: {name: reader, labels: {tier: read}}
rules: [{apiGroups: [""], resources: [pods], verbs: [list]}]`,
	} {
		dir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "openapi"), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte("type: object\nproperties: {}\n"), 0600))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "templates"), 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "module.yaml"), []byte("name: "+name+"\nnamespace: d8-test\n"), 0600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/role.yaml"), []byte("apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\n"+role), 0600))
	}

	base := filepath.Join(out, "inventory")

	oldFiles := []string{"first/default/coverage.json", "user-authz.json", "deckhouse-alerts.json"}
	for _, file := range oldFiles {
		path := filepath.Join(base, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
		require.NoError(t, os.WriteFile(path, []byte("{}"), 0600))
	}

	require.NoError(t, runCommand(t, newInventoryCommand(), root, "-o", out, "--only", "rbac", "--matrix-limit", "1"))

	for _, file := range oldFiles {
		require.NoFileExists(t, filepath.Join(base, file))
	}

	var report struct {
		UserAuthz       map[string][]map[string]any `json:"userAuthz"`
		AggregatedRoles []map[string]any            `json:"aggregatedRoles"`
	}
	require.NoError(t, json.Unmarshal(readOutput(t, filepath.Join(base, "first/default/inventory.json")), &report))
	require.NotContains(t, report.UserAuthz, "aggregatedRoles")
	require.NotEmpty(t, report.AggregatedRoles)
	require.NotEmpty(t, report.UserAuthz["Admin"])
	row := report.UserAuthz["Admin"][0]
	require.NotContains(t, row, "variants")
	require.Equal(t, "first", row["module"])
	require.NotEmpty(t, row["rules"])
	require.NotContains(t, string(readOutput(t, filepath.Join(base, "second/default/inventory.json"))), `"userAuthz":`)
}

func TestIncompleteInventoryReport(t *testing.T) {
	dir := fixture(t, `apiVersion: v1
kind: ConfigMap
metadata: {name: sample}
{{ if .Values.sample.enabled }}
{{ if eq .Values.sample.message "private-literal" }}{{ fail "private-error" }}{{ end }}
{{ end }}
`)
	out := t.TempDir()
	run := func(limit string) []byte {
		require.NoError(t, runCommand(t, newInventoryCommand(), dir, "-o", out, "--matrix-limit", limit))
		return readOutput(t, filepath.Join(out, "inventory/incomplete.json"))
	}
	data := run("1")
	require.NotContains(t, string(data), "private-")

	var report struct {
		Entries []struct {
			Module          string         `json:"module"`
			Edition         string         `json:"edition"`
			Strategy        string         `json:"strategy"`
			MatrixLimit     int            `json:"matrixLimit"`
			ReasonCounts    map[string]int `json:"reasonCounts"`
			MissingOutcomes []struct {
				File      string `json:"file"`
				Kind      string `json:"kind"`
				Outcome   string `json:"outcome"`
				Reason    string `json:"reason"`
				Line      int    `json:"line"`
				BlockedBy *struct {
					Line    int    `json:"line"`
					Outcome string `json:"outcome"`
				} `json:"blockedBy"`
			} `json:"missingOutcomes"`
		} `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(data, &report))
	require.Len(t, report.Entries, 1)
	entry := report.Entries[0]
	require.Equal(t, "sample", entry.Module)
	require.Equal(t, "default", entry.Edition)
	require.NotEmpty(t, entry.Strategy)
	require.Equal(t, 1, entry.MatrixLimit)
	require.Len(t, entry.MissingOutcomes, 3)
	first := entry.MissingOutcomes[0]
	require.Equal(t, "templates/item.yaml", first.File)
	require.Equal(t, "if", first.Kind)
	require.Equal(t, "then", first.Outcome)
	require.Equal(t, 4, first.Line)
	require.Contains(t, first.Reason, "budget")
	require.Equal(t, 3, entry.ReasonCounts[first.Reason])

	for _, nested := range entry.MissingOutcomes[1:] {
		require.NotNil(t, nested.BlockedBy)
		require.Equal(t, 4, nested.BlockedBy.Line)
		require.Equal(t, "then", nested.BlockedBy.Outcome)
	}

	require.Equal(t, data, run("1"))
	// Never leave stale gaps in a reused output directory.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "templates/item.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: ok}\n"), 0600))
	require.JSONEq(t, `{"schemaVersion":1,"entries":[]}`, string(run("1")))
}

func TestIncompleteTargetReasons(t *testing.T) {
	dir := fixture(t, `apiVersion: v1
kind: ConfigMap
metadata: {name: sample}
{{ if eq .Values.sample.mode "private-target" }}{{ fail "private-failure" }}{{ end }}
{{ if eq .Values.sample.level "private-forbidden" }}{{ end }}
{{ if eq (upper .Values.sample.mode) "private-never" }}{{ end }}
`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`type: object
properties:
  mode: {type: string, default: standard}
  level: {type: string, default: normal, enum: [normal]}
`), 0600))
	err := runCommand(t, newInventoryCommand(), dir)
	require.ErrorContains(t, err, "render failed")
	data := string(readOutput(t, filepath.Join(dir, "inventory/incomplete.json")))
	require.NotContains(t, data, "private-")
	require.Contains(t, data, "Rendering the targeted input failed")
	require.Contains(t, data, "target-0001")
	require.Contains(t, data, "schema rejected")
	require.Contains(t, data, "could not construct")
	require.NotContains(t, string(readOutput(t, filepath.Join(dir, "inventory/default/inventory.json"))), "missingOutcomes")
}

func TestInventoryAdaptiveVersion(t *testing.T) {
	dir := fixture(t, `{{ $raw := .Values.global.deckhouseVersion | default "dev" }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ if and (regexMatch "^v?[0-9]" $raw) (semverCompare ">=1.79.0" $raw) }}new{{else}}old{{end}}
`)
	path := filepath.Join(dir, "inventory/default/inventory.json")
	require.ErrorContains(t, runCommand(t, newInventoryCommand(), dir, "--matrix-limit", "100", "--require-coverage"), "incomplete branch coverage")
	require.NotContains(t, string(readOutput(t, path)), "target-adaptive-")
	require.NoError(t, runCommand(t, newInventoryCommand(), dir, "--require-coverage"))
	first := readOutput(t, path)
	require.Contains(t, string(first), "target-adaptive-")
	require.NoError(t, runCommand(t, newInventoryCommand(), dir, "--require-coverage"))
	require.JSONEq(t, string(first), string(readOutput(t, path)))
}

func TestInventoryInternalCRD(t *testing.T) {
	dir := fixture(t, `{{ range .Values.sample.internal.policies }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ required "missing name" .metadata.name }}
data:
  value: {{ required "missing action" .spec.action | quote }}
{{ end }}`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`type: object
properties:
  internal:
    type: object
    properties:
      policies:
        type: array
        default: []
        items: {type: object, additionalProperties: true}
`), 0600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "crds"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crds/policy.yaml"), []byte(`kind: CustomResourceDefinition
spec:
  names: {plural: policies}
  versions:
  - storage: true
    schema:
      openAPIV3Schema:
        properties:
          spec:
            type: object
            required: [action]
            properties:
              action: {type: string, enum: [allow, deny]}
`), 0600))
	require.NoError(t, runCommand(t, newInventoryCommand(), dir, "--require-coverage"))
}

func TestInventoryAdaptivePredicates(t *testing.T) {
	dir := fixture(t, `apiVersion: v1
kind: ConfigMap
metadata:
  name: demo
data:
  size: '{{ if gt (int .Values.sample.internal.replicas) 200 }}large{{else}}small{{end}}'
  flag: '{{ if get .Values.sample.internal.flags "ready" }}yes{{else}}no{{end}}'
`)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi/values.yaml"), []byte(`type: object
properties:
  internal:
    type: object
    properties:
      replicas: {type: integer, default: 1}
      flags:
        type: object
        additionalProperties: {type: boolean}
        x-dmt-default: {ready: false}
`), 0600))
	require.NoError(t, runCommand(t, newInventoryCommand(), dir, "--require-coverage"))
}

func TestInventoryAdaptiveRejection(t *testing.T) {
	dir := fixture(t, `{{ $raw := .Values.global.deckhouseVersion | default "dev" }}
{{ if and (regexMatch "^v?[0-9]" $raw) (semverCompare ">1.79.0" $raw) }}{{ fail "sensitive-info" }}{{ end }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: demo
`)
	require.NoError(t, runCommand(t, newInventoryCommand(), dir))
	data := string(readOutput(t, filepath.Join(dir, "inventory/default/inventory.json")))
	require.Contains(t, data, `"rejected": 1`)
	require.Contains(t, data, `"added": 0`)
	require.NotContains(t, data, "target-adaptive-")
	require.NotContains(t, data, "sensitive-info")
	require.ErrorContains(t, runCommand(t, newInventoryCommand(), dir, "--require-coverage"), "incomplete branch coverage")
}

func TestInventorySameBranchesDifferentResources(t *testing.T) {
	dir := fixture(t, `{{ range .Values.sample.policies }}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .name }}
{{ end }}`)
	scenario := filepath.Join(dir, "scenarios.yaml")
	require.NoError(t, os.WriteFile(scenario, []byte(`scenarios:
- name: first
  values:
    sample:
      policies: [{name: policy-a}]
- name: second
  values:
    sample:
      policies: [{name: policy-b}]
`), 0600))
	require.NoError(t, runCommand(t, newInventoryCommand(), dir, "--scenarios", scenario, "--require-coverage"))
	data := string(readOutput(t, filepath.Join(dir, "inventory/default/inventory.json")))
	require.Contains(t, data, `"name": "policy-a"`)
	require.Contains(t, data, `"name": "policy-b"`)
}
