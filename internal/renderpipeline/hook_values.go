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

package renderpipeline

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/go-openapi/spec"
	"github.com/go-openapi/strfmt"
	"github.com/go-openapi/validate"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/fsutils"
)

// Some hooks copy Kubernetes resources into internal.<plural>. The values
// schema leaves the items open because the CRD defines their actual shape.
// Only use an unambiguous local storage schema, without running hook code.
func hookSamples(root string, schema *spec.Schema) map[string]any {
	fields := map[string]string{}

	for name, prop := range schema.Properties["internal"].Properties {
		if !prop.Type.Contains("array") || prop.Items == nil || prop.Items.Schema == nil {
			continue
		}

		item := prop.Items.Schema
		if item.Type.Contains("object") && len(item.Properties) == 0 && item.AdditionalProperties != nil && item.AdditionalProperties.Allows && item.Extensions["x-dmt-default"] == nil && item.Extensions["x-examples"] == nil && item.Extensions["x-example"] == nil {
			fields[strings.ToLower(name)] = name
		}
	}

	if len(fields) == 0 {
		return nil
	}

	samples := map[string]any{}
	seen := map[string]bool{}

	for _, file := range fsutils.GetFiles(filepath.Join(root, "crds"), true) {
		if (filepath.Ext(file) != ".yaml" && filepath.Ext(file) != ".yml") || strings.HasPrefix(filepath.Base(file), "doc-ru-") {
			continue
		}

		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}

		for _, doc := range fsutils.SplitManifests(string(data)) {
			// Do not attempt to resolve external schema references.
			if strings.Contains(doc, "$ref") {
				continue
			}

			var crd struct {
				Kind string
				Spec struct {
					Names    struct{ Plural string }
					Versions []struct {
						Storage bool
						Schema  struct{ OpenAPIV3Schema spec.Schema }
					}
				}
			}
			if yaml.Unmarshal([]byte(doc), &crd) != nil || crd.Kind != "CustomResourceDefinition" {
				continue
			}

			name, ok := fields[crd.Spec.Names.Plural]
			if !ok {
				continue
			}

			if seen[name] {
				delete(samples, name)
				continue
			}

			seen[name] = true

			for _, version := range crd.Spec.Versions {
				if !version.Storage {
					continue
				}

				shape, ok := version.Schema.OpenAPIV3Schema.Properties["spec"]
				if !ok || !shape.Type.Contains("object") {
					continue
				}

				sample := sampleSpec(shape)
				if validate.AgainstSchema(&shape, sample, strfmt.Default) == nil {
					samples[name] = map[string]any{"metadata": map[string]any{"name": "dmt-sample"}, "spec": sample}
				}
			}
		}
	}

	return samples
}

// Start with required properties, including one alternative for selectors.
// Leave optional nested objects out unless they have an explicit default.
func sampleSpec(shape spec.Schema) map[string]any {
	sample := map[string]any{}

	required := append([]string(nil), shape.Required...)
	if len(shape.AnyOf) > 0 {
		required = append(required, shape.AnyOf[0].Required...)
	}

	for _, name := range required {
		prop := shape.Properties[name]
		if prop.Type.Contains("object") {
			sample[name] = sampleSpec(prop)
		} else {
			populate(sample, name, prop)
		}
	}

	for name, prop := range shape.Properties {
		if _, ok := sample[name]; ok {
			continue
		}

		switch {
		case prop.Default != nil:
			sample[name] = prop.Default
		case prop.Type.Contains("boolean"):
			sample[name] = false
		case len(required) == 0 && prop.Type.Contains("array") && prop.Items != nil && prop.Items.Schema != nil && prop.Items.Schema.Type.Contains("string"):
			populate(sample, name, prop)
		}
	}

	return sample
}
