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
	require.NoDirExists(t, filepath.Join(out, "rendered"))
	require.Equal(t, plain, readOutput(t, file))
	require.NoError(t, runCommand(t, newRenderCommand(), append(args, "--matrix")...))

	for _, ed := range []string{"ce", "default"} {
		path := filepath.Join(out, "inventory/sample", ed)
		data := readOutput(t, filepath.Join(path, "inventory.json"))
		require.NotContains(t, string(data), "never-copy-this")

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
		require.Equal(t, readOutput(t, filepath.Join(path, "coverage.json")), readOutput(t, filepath.Join(rendered, "coverage.json")))
		require.Equal(t, plain, readOutput(t, filepath.Join(rendered, "default/templates/item.yaml")))
	}

	require.NoError(t, runCommand(t, newInventoryCommand(), append(args, "--only", "alerts")...))
	filtered := readOutput(t, filepath.Join(out, "inventory/sample/default/inventory.json"))
	require.NotContains(t, string(filtered), `"resources"`)
	require.Contains(t, string(filtered), `"alerts"`)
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
	scenario := filepath.Join(t.TempDir(), "custom.yaml")
	require.NoError(t, os.WriteFile(scenario, []byte("scenarios:\n- name: bad\n  values:\n    sample:\n      enabled: true\n"), 0600))
	err := runCommand(t, newInventoryCommand(), dir, "--matrix-limit", "1", "--scenarios", scenario)
	require.ErrorContains(t, err, "scenario-bad")
	require.NotContains(t, err.Error(), "sensitive-info")
	require.Contains(t, string(readOutput(t, filepath.Join(dir, "inventory/index.json"))), "partial")
	require.NotContains(t, string(readOutput(t, filepath.Join(dir, "inventory/default/coverage.json"))), "sensitive-info")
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

	var catalog struct {
		Alerts []map[string]string `json:"alerts"`
	}
	require.NoError(t, json.Unmarshal(readOutput(t, file), &catalog))
	require.Len(t, catalog.Alerts, 1)
	require.Equal(t, "templates/item.yaml", catalog.Alerts[0]["sourceFile"])
	require.Equal(t, "Down", catalog.Alerts[0]["name"])
	require.Equal(t, "4", catalog.Alerts[0]["severity"])
	require.Empty(t, catalog.Alerts[0]["edition"])
	require.NoError(t, runCommand(t, newInventoryCommand(), append(args, "images")...))
	require.NoFileExists(t, file)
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
		return string(readOutput(t, filepath.Join(out, "inventory/sample/default/coverage.json")))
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
