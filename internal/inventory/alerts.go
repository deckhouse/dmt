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
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
)

// AlertDoc follows the Deckhouse alert_templates documentation format.
// Module availability is independent of the OpenAPI edition used to render.
type AlertDoc struct {
	Name        string `json:"name"`
	Source      string `json:"sourceFile"`
	ModuleURL   string `json:"moduleUrl"`
	Module      string `json:"module"`
	Edition     string `json:"edition"`
	Description string `json:"description"`
	Summary     string `json:"summary"`
	Severity    string `json:"severity"`
	Format      string `json:"markupFormat"`
}

var tags = regexp.MustCompile(`<.*?>`)

func newAlertDoc(row fields, source string) AlertDoc {
	a := AlertDoc{Source: source, Severity: "undefined"}
	a.Name, _ = row["alert"].(string)
	a.Description, _ = row["description"].(string)

	a.Format, _ = row["markupFormat"].(string)
	if _, ok := object(row["labels"])["severity_level"]; ok {
		a.Severity, _ = row["severity"].(string)
	}

	if summary, ok := row["summary"].(string); ok {
		var buf bytes.Buffer

		a.Summary = summary
		if goldmark.Convert([]byte(strings.ReplaceAll(summary, "\n", " ")), &buf) == nil {
			a.Summary = tags.ReplaceAllString(buf.String(), "")
		}
	}

	return a
}

// Prefer the reference pass, then monitoring files, then inline rules.
// The product edition is independent of the OpenAPI edition used to render.
func (c *Collector) documentAlert(row fields, dir string) {
	var file string

	for _, src := range row["sources"].([]fields) {
		candidate := src["file"].(string)
		if slices.Contains(src["variants"].([]string), "deckhouse-alerts") {
			file = candidate
			row["documented"] = true

			break
		}

		if file == "" || (strings.HasPrefix(candidate, "monitoring/prometheus-rules/") && !strings.HasPrefix(file, "monitoring/prometheus-rules/")) {
			file = candidate
		}
	}

	doc := newAlertDoc(row, file)
	doc.ModuleURL = c.module

	if dir != "" {
		editions := map[string]string{"modules": "ce", "ee/modules": "ee", "ee/be/modules": "be", "ee/fe/modules": "fe", "ee/se/modules": "se", "ee/se-plus/modules": "se-plus"}
		doc.ModuleURL = path.Base(dir)
		doc.Source = path.Join(dir, file)

		doc.Edition = editions[path.Dir(dir)]
		if doc.Source == "modules/002-deckhouse/monitoring/prometheus-rules/licensing.yaml" {
			doc.Edition = "be"
		}
	}

	row["sourceFile"] = doc.Source
	row["moduleUrl"] = doc.ModuleURL

	row["edition"] = doc.Edition
	if doc.Summary != "" && doc.Summary != row["summary"] {
		row["documentationSummary"] = doc.Summary
	}

	if doc.Severity != row["severity"] {
		row["documentationSeverity"] = doc.Severity
	}
}
