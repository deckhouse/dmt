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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"dario.cat/mergo"
	"github.com/mohae/deepcopy"
	yamlv3 "gopkg.in/yaml.v3"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/internal/modules/render"
)

// Built-in render profiles use placeholder hosts for the same documentation.
var documentationLinks = strings.NewReplacer(
	"https://documentation.dmt.invalid/", "https://deckhouse.io/",
	"http://documentation.dmt.invalid/", "https://deckhouse.io/",
	"https://documentation.kube.company.my/", "https://deckhouse.io/",
	"http://documentation.kube.company.my/", "https://deckhouse.io/",
)

func alertKey(row fields) string {
	data, _ := json.Marshal(pick(row, "alert", "expr", "labels", "for", "markupFormat", "summary", "description"))
	return string(data)
}

// CollectRules checks files not covered by the Deckhouse monitoring helper.
// chartPath must be an isolated chart copy. Raw files retain Prometheus
// templates verbatim. Only .tpl files are evaluated by Helm.
func (c *Collector) CollectRules(ctx context.Context, variant, chartPath string, vals map[string]any, apis []string) error {
	if _, enabled := c.entries["alerts"]; !enabled {
		return nil
	}

	root := filepath.Join(chartPath, "monitoring", "prometheus-rules")

	var templates []string

	for _, path := range fsutils.GetFiles(root, true) {
		ext := filepath.Ext(path)
		if ext != ".yaml" && ext != ".yml" && ext != ".tpl" {
			continue
		}

		stem := strings.TrimSuffix(filepath.ToSlash(fsutils.Rel(root, path)), ext)

		name := c.module + "-" + strings.NewReplacer("/", "-", " ", "-", ".", "-", "_", "-").Replace(stem)
		if c.ruleNames[name] || c.ruleNames[strings.ReplaceAll(name, "propagated-", "")] {
			continue
		}

		rel := filepath.ToSlash(fsutils.Rel(chartPath, path))
		if ext == ".tpl" {
			templates = append(templates, rel)
			continue
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("cannot read %s", rel)
		}

		if err := c.addGroups(rel, variant, string(data)); err != nil {
			return err
		}
	}

	if len(templates) == 0 {
		return nil
	}
	// Render all missing templates together with the original helpers and
	// values. Quoting each result keeps rule text isolated from manifests.
	file, err := os.CreateTemp(filepath.Join(chartPath, "templates"), "dmt-rules-*.yaml")
	if err != nil {
		return fmt.Errorf("create rule probe: %w", err)
	}
	defer os.Remove(file.Name())

	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: dmt-rule-probe\ndata:\n")

	for i, path := range templates {
		fmt.Fprintf(&b, "  rule%d: {{ tpl (.Files.Get %q) . | quote }}\n", i, path)
	}

	_, err = file.WriteString(b.String())

	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return errors.New("write rule probe")
	}

	objects, err := render.Render(ctx, c.namespace, c.module, render.Options{Path: chartPath, Values: vals, ExtraAPIVersions: apis, Strict: true})
	if err != nil {
		return fmt.Errorf("cannot render standalone rule templates for %s", variant)
	}

	for _, o := range objects {
		if o.FilePath != "templates/"+filepath.Base(file.Name()) {
			continue
		}

		for i, path := range templates {
			text, ok := object(o.Object["data"])[fmt.Sprintf("rule%d", i)].(string)
			if !ok {
				return fmt.Errorf("missing rule output for %s", path)
			}

			if err := c.addGroups(path, variant, text); err != nil {
				return err
			}
		}

		return nil
	}

	return errors.New("rule probe did not render")
}

func (c *Collector) addGroups(path, variant, text string) error {
	// YAML block scalars can end at EOF. Trimming a document before decoding
	// changes the final line break in alert descriptions.
	decoder := yamlv3.NewDecoder(strings.NewReader(text))

	for {
		var groups []fields

		err := decoder.Decode(&groups)
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return fmt.Errorf("cannot parse alert groups in %s", path)
		}

		for _, group := range groups {
			collectAlerts(group, func(_ string, row fields) {
				row["referenceOnly"] = true
				record(c.entries["alerts"], path, variant, row)
			})
		}
	}

	return nil
}

// CollectReference applies the same module-specific fixtures as Deckhouse's
// alert generator. Keep their effects confined to the reference rules.
func (c *Collector) CollectReference(ctx context.Context, source, chart string, base map[string]any, apis []string) error {
	if !fsutils.IsDir(filepath.Join(chart, "monitoring/prometheus-rules")) {
		return nil
	}

	data, err := os.ReadFile(source)
	if os.IsNotExist(err) {
		c.ruleNames = nil
		return c.CollectRules(ctx, "deckhouse-alerts", chart, base, apis)
	}

	if err != nil {
		return fmt.Errorf("read alert values: %w", err)
	}

	var extra fields
	if yaml.UnmarshalStrict(data, &extra) != nil {
		return errors.New("invalid alert template values")
	}

	vals := deepcopy.Copy(base).(fields)
	if err := mergo.Merge(&vals, extra, mergo.WithOverride, mergo.WithOverwriteWithEmptyValue); err != nil {
		return fmt.Errorf("merge alert template values: %w", err)
	}

	dir, err := os.MkdirTemp("", "dmt-alerts-*")
	if err != nil {
		return fmt.Errorf("create reference chart: %w", err)
	}
	defer os.RemoveAll(dir)

	if err := render.CopyChart(ctx, chart, dir); err != nil {
		return fmt.Errorf("copy reference chart: %w", err)
	}
	// These inputs are valid for rules and their helpers, but may be
	// insufficient for unrelated manifests such as Deployments.
	for _, file := range fsutils.GetFiles(filepath.Join(dir, "templates"), true) {
		if !strings.HasPrefix(filepath.Base(file), "_") {
			if err := os.Remove(file); err != nil {
				return fmt.Errorf("isolate reference helpers: %w", err)
			}
		}
	}

	c.ruleNames = nil

	return c.CollectRules(ctx, "deckhouse-alerts", dir, vals, apis)
}
