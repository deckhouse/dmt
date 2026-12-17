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
	"strings"

	"github.com/deckhouse/dmt/internal/modules/render"
)

func (c *Collector) SetImageIndex(idx render.ImageIndex) { c.images = idx }

func collectImages(spec fields, idx render.ImageIndex, emit func(string, fields)) {
	for _, kind := range []string{"containers", "initContainers", "ephemeralContainers"} {
		for _, item := range list(spec[kind]) {
			container := object(item)
			ref, _ := container["image"].(string)

			digest := ref
			if _, suffix, ok := strings.Cut(ref, "@"); ok {
				digest = suffix
			}

			row := fields{"container": container["name"], "containerType": kind}
			if img, ok := idx[digest]; ok {
				row["imageName"] = img.Name
				row["imageModule"] = img.Module
			} else if ref == "" || strings.HasPrefix(ref, "registry.example.com/deckhouse@") || strings.HasPrefix(ref, "sha256:") {
				row["unresolved"] = true
			} else {
				row["image"] = ref
			}

			emit("images", row)
		}
	}
}
