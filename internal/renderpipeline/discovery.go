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

// Package renderpipeline discovers modules and streams rendered variants to consumers.
package renderpipeline

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-openapi/spec"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/internal/moduleloader"
	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/values"
)

const (
	openAPIDirName      = "openapi"
	editionValuesPrefix = "values_"
	editionValuesSuffix = ".yaml"
)

type Module struct {
	Path, Name, DeckhouseRoot string
	Editions                  []Edition
	Global                    *spec.Schema
	GlobalProfiles            []Scenario
}

type Edition struct{ Name, ValuesFile string }

func safeSegment(name string) bool {
	return filepath.IsLocal(name) && name != "." && filepath.Base(name) == name
}

// Walk visits modules sequentially. A failure in one module does not skip its siblings.
func Walk(dir string, shared bool, visit func(Module) error) error {
	root, err := fsutils.ExpandDir(dir)
	if err != nil {
		return fmt.Errorf("expand path: %w", err)
	}

	paths, err := moduleloader.GetModulePaths(root)
	if err != nil {
		return fmt.Errorf("discover modules: %w", err)
	}

	deckhouseRoot := getRootDirectory(root)

	global, err := values.GetGlobalValues(deckhouseRoot)
	if err != nil {
		return fmt.Errorf("load global values: %w", err)
	}

	seen := map[string]bool{}

	var failures []error

	for _, path := range paths {
		if !fsutils.IsDir(filepath.Join(path, "templates")) {
			continue
		}

		name := moduleName(path)
		if !safeSegment(name) || (shared && seen[name]) {
			failures = append(failures, fmt.Errorf("invalid or duplicate output module name %q at %s", name, path))
			continue
		}

		seen[name] = true

		files, err := discoverEditions(path)
		if err != nil {
			failures = append(failures, err)
			continue
		}

		editions := []Edition{{Name: "default", ValuesFile: "values.yaml"}}
		for _, ed := range slices.Sorted(maps.Keys(files)) {
			editions = append(editions, Edition{Name: ed, ValuesFile: files[ed]})
		}

		if err := visit(Module{DeckhouseRoot: deckhouseRoot, Path: path, Name: name, Editions: editions, Global: global}); err != nil {
			failures = append(failures, fmt.Errorf("module %s: %w", name, err))
		}
	}

	if len(seen) == 0 && len(failures) == 0 {
		fmt.Fprintln(os.Stderr, "⚠️ No modules found")
	}

	return errors.Join(failures...)
}

// discoverEditions returns the edition-specific values schema files found in the
// module's openapi directory, keyed by edition name (e.g. "ce" ->
// "values_ce.yaml").
func discoverEditions(modulePath string) (map[string]string, error) {
	entries, err := os.ReadDir(filepath.Join(modulePath, openAPIDirName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("read openapi directory: %w", err)
	}

	editions := make(map[string]string)

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if !strings.HasPrefix(name, editionValuesPrefix) || !strings.HasSuffix(name, editionValuesSuffix) {
			continue
		}

		edition := strings.TrimSuffix(strings.TrimPrefix(name, editionValuesPrefix), editionValuesSuffix)
		if edition == "" {
			continue
		}

		if !safeSegment(edition) || edition == "default" {
			return nil, fmt.Errorf("invalid edition %q", edition)
		}

		editions[edition] = name
	}

	return editions, nil
}

// moduleName returns the module's name taken from its 'module.yaml' (falling
// back to 'Chart.yaml' and finally to the directory name).
func moduleName(modulePath string) string {
	moduleYaml, err := modules.ParseModuleConfigFile(modulePath)
	if err != nil {
		moduleYaml = nil
	}

	chartYaml, err := modules.ParseChartFile(modulePath)
	if err != nil {
		chartYaml = nil
	}

	if name := modules.GetModuleName(moduleYaml, chartYaml); name != "" {
		return name
	}

	return filepath.Base(modulePath)
}

// getRootDirectory walks up from dir looking for a deckhouse repository root
// (one that ships global-hooks/openapi values). When found, those global values
// are used; otherwise the embedded defaults are used.
func getRootDirectory(dir string) string {
	for {
		if fsutils.IsDir(filepath.Join(dir, "global-hooks", "openapi")) &&
			fsutils.IsDir(filepath.Join(dir, "modules")) &&
			fsutils.IsFile(filepath.Join(dir, "global-hooks", "openapi", "config-values.yaml")) &&
			fsutils.IsFile(filepath.Join(dir, "global-hooks", "openapi", "values.yaml")) {
			return dir
		}

		parent := filepath.Dir(dir)
		if dir == parent || parent == "" {
			break
		}

		dir = parent
	}

	return ""
}
