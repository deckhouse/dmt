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

package convert

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/itchyny/gojq"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/conversion"
)

var versionFile = regexp.MustCompile(`^v[0-9]+\.ya?ml$`)

type Converter struct {
	latestVersion int
	conversions   map[int]conversion.Step
}

func NewConverter(path string) (*Converter, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read conversions dir: %w", err)
	}

	c := &Converter{conversions: make(map[int]conversion.Step), latestVersion: 1}

	for _, entry := range entries {
		if entry.IsDir() || !versionFile.MatchString(entry.Name()) {
			continue
		}

		data, err := os.ReadFile(filepath.Join(path, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read file: %w", err)
		}

		var file struct {
			Version     int
			Conversions json.RawMessage
		}
		if err := yaml.Unmarshal(data, &file); err != nil {
			return nil, fmt.Errorf("unmarshal %s: %w", entry.Name(), err)
		}

		if file.Version < 2 {
			return nil, fmt.Errorf("invalid conversion version %d in %s: must be >= 2", file.Version, entry.Name())
		}

		if _, ok := c.conversions[file.Version]; ok {
			return nil, fmt.Errorf("duplicate conversion version %d", file.Version)
		}

		step, err := conversion.ParseStep(file.Conversions)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name(), err)
		}

		c.conversions[file.Version] = step
		c.latestVersion = max(c.latestVersion, file.Version)
	}

	for v := 2; v <= c.latestVersion; v++ {
		if _, ok := c.conversions[v]; !ok {
			return nil, fmt.Errorf("conversion version %d is missing", v)
		}
	}

	return c, nil
}

func (c *Converter) LatestVersion() int {
	return c.latestVersion
}

func (c *Converter) ConvertTo(currentVersion, targetVersion int, settings map[string]any) (map[string]any, error) {
	if targetVersion == 0 {
		targetVersion = c.latestVersion
	}

	if currentVersion < 1 || currentVersion > c.latestVersion || targetVersion < 1 || targetVersion > c.latestVersion {
		return nil, fmt.Errorf("unsupported settings conversion %d -> %d (latest %d)", currentVersion, targetVersion, c.latestVersion)
	}

	if settings == nil && currentVersion != targetVersion {
		settings = make(map[string]any)
	}

	for currentVersion != targetVersion {
		next := currentVersion + 1

		var query *gojq.Query
		if currentVersion < targetVersion {
			query = c.conversions[next].Up
		} else {
			next = currentVersion - 1

			query = c.conversions[currentVersion].Down
			if query == nil {
				return nil, fmt.Errorf("missing down conversion from version %d to %d", currentVersion, next)
			}
		}

		result, err := applyConversion(query, settings)
		if err != nil {
			return nil, fmt.Errorf("convert settings %d -> %d: %w", currentVersion, next, err)
		}

		settings, currentVersion = result, next
	}

	return settings, nil
}

func applyConversion(query *gojq.Query, settings map[string]any) (map[string]any, error) {
	iter := query.Run(settings)

	result, ok := iter.Next()
	if !ok || result == nil {
		return nil, nil
	}

	if err, ok := result.(error); ok {
		return nil, err
	}

	filtered, ok := result.(map[string]any)
	if !ok {
		return nil, errors.New("conversion result is not a map")
	}

	return filtered, nil
}

// ValidateConversions checks the entire chain without running testcases.
func ValidateConversions(convFolder string) (int, error) {
	c, err := NewConverter(convFolder)
	if err != nil {
		return 0, err
	}

	return c.LatestVersion(), nil
}

func ParseYAML(data string) (map[string]any, error) {
	var result map[string]any
	if err := yaml.Unmarshal([]byte(data), &result); err != nil {
		return nil, fmt.Errorf("unmarshal: %w", err)
	}

	return result, nil
}

func FormatYAML(data map[string]any) string {
	if data == nil {
		return "{}\n"
	}

	out, err := yaml.Marshal(data)
	if err != nil {
		return fmt.Sprintf("<error formatting yaml: %v>\n", err)
	}

	return string(out)
}

func MapsEqual(a, b map[string]any) bool {
	// jq can produce integers where YAML unmarshals the same number as float64.
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}

	right, err := json.Marshal(b)

	return err == nil && bytes.Equal(left, right)
}
