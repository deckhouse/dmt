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

type AlertDocs []AlertDoc

func (docs *AlertDocs) Add(c *Collector, dir string) {
	editions := map[string]string{"modules": "ce", "ee/modules": "ee", "ee/be/modules": "be", "ee/fe/modules": "fe", "ee/se/modules": "se", "ee/se-plus/modules": "se-plus"}

	edition, ok := editions[path.Dir(dir)]
	if !ok {
		return
	}

	for _, a := range c.alertDocs {
		a.Module = c.module
		a.ModuleURL = path.Base(dir)
		a.Source = path.Join(dir, a.Source)

		a.Edition = edition
		if a.Source == "modules/002-deckhouse/monitoring/prometheus-rules/licensing.yaml" {
			a.Edition = "be"
		}

		*docs = append(*docs, a)
	}
}

// AddStandalone builds the catalog from observed rules, including those
// declared inline. An external module has no Deckhouse product directory
// from which to infer an edition. Prefer the actual rule file over a helper.
func (docs *AlertDocs) AddStandalone(c *Collector) {
	for _, row := range c.rows("alerts") {
		var file string

		for _, src := range row["sources"].([]fields) {
			candidate := src["file"].(string)
			if strings.HasPrefix(candidate, "monitoring/prometheus-rules/") {
				file = candidate
				break
			}

			if file == "" {
				file = candidate
			}
		}

		a := newAlertDoc(row, file)
		a.Module, a.ModuleURL = c.module, c.module
		*docs = append(*docs, a)
	}
}

func (docs AlertDocs) Report() fields {
	key := func(a AlertDoc) string {
		return strings.ToLower(strings.Join([]string{a.Name, a.Module, a.Severity, a.Description, a.Source}, " "))
	}
	slices.SortStableFunc(docs, func(a, b AlertDoc) int { return strings.Compare(key(a), key(b)) })

	// Multiple OpenAPI editions can expose the same documentation entry.
	seen := make(map[AlertDoc]bool, len(docs))
	unique := slices.DeleteFunc(slices.Clone(docs), func(a AlertDoc) bool {
		duplicate := seen[a]
		seen[a] = true

		return duplicate
	})

	return fields{"alerts": unique}
}
