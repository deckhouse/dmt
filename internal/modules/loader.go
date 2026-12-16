/*
Copyright 2025 Flant JSC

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

package modules

import (
	"context"
	"fmt"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"

	"github.com/deckhouse/dmt/internal/modules/render"
)

// LoadModuleAsChart loads a module as a chart
// default helm loader couldn't be used without Chart.yaml, but deckhouse module
// could exist without this file, deckhouse will create it automatically
func LoadModuleAsChart(moduleName, dir string) (*chart.Chart, error) {
	entries, err := render.LoadChartFiles(context.Background(), dir)
	if err != nil {
		return nil, fmt.Errorf("load chart files for %q: %w", moduleName, err)
	}

	files := make([]*loader.BufferedFile, 0, len(entries)+1)
	chartFileExists := false

	for _, entry := range entries {
		if entry.Name == "Chart.yaml" {
			chartFileExists = true
		}

		files = append(files, &loader.BufferedFile{Name: entry.Name, Data: entry.Data})
	}

	if !chartFileExists {
		files = append(files, &loader.BufferedFile{
			Name: "Chart.yaml",
			Data: []byte(fmt.Sprintf("name: %s\nversion: 0.2.0\n", moduleName)),
		})
	}

	loaded, err := loader.LoadFiles(files)
	if err != nil {
		return loaded, fmt.Errorf("load chart %q: %w", moduleName, err)
	}

	return loaded, nil
}
