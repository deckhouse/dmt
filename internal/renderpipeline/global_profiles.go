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
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
	"helm.sh/helm/v3/pkg/chartutil"
)

// LoadGlobalProfiles reads module-local test inputs in filename order.
func LoadGlobalProfiles(modulePath string) ([]Scenario, error) {
	dir := filepath.Join(modulePath, ".dmt", "global-values")

	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read global profiles directory: %w", err)
	}

	seen := map[string]bool{"default": true}

	var profiles []Scenario

	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if entry.IsDir() || (ext != ".yaml" && ext != ".yml") {
			continue
		}

		path := filepath.Join(dir, entry.Name())

		name := strings.TrimSuffix(entry.Name(), ext)
		if !validName.MatchString(name) || seen[name] {
			return nil, fmt.Errorf("%s: invalid, reserved or duplicate global profile name %q", path, name)
		}

		seen[name] = true

		if !entry.Type().IsRegular() {
			return nil, fmt.Errorf("%s: expected a regular file", path)
		}

		vals, err := readGlobalProfile(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}

		profiles = append(profiles, Scenario{Name: name, Values: vals})
	}

	if len(profiles) == 0 {
		return nil, fmt.Errorf("%s: no YAML global profiles", dir)
	}

	return profiles, nil
}

func readGlobalProfile(path string) (map[string]any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open global profile: %w", err)
	}
	defer f.Close()

	var doc struct {
		Global map[string]any `yaml:"global"`
	}

	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)

	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode global profile: %w", err)
	}

	if doc.Global == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected one YAML document with a global mapping")
	}

	return map[string]any{"global": doc.Global}, nil
}

func (s Scenario) globalVariant(base, overrides chartutil.Values, id string) Variant {
	v := s.apply(base, overrides, id+"-global-"+s.Name)
	v.GlobalProfile = s.Name

	return v
}

// ApplyValues returns an isolated values tree, including for empty overrides.
func (s Scenario) ApplyValues(base chartutil.Values) chartutil.Values {
	return s.apply(base, nil, s.Name).Values
}
