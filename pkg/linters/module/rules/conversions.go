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

package rules

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	settings "github.com/deckhouse/dmt/internal/conversion"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	ConversionsRuleName = "conversions"
)

func NewConversionsRule(disable bool,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *ConversionsRule {
	return &ConversionsRule{
		RuleMeta: pkg.RuleMeta{
			Name: ConversionsRuleName,
		},
		BoolRule: pkg.BoolRule{
			Exclude: disable,
		},
		module:    m,
		errorList: errorList.WithRule(ConversionsRuleName),
	}
}

type ConversionsRule struct {
	pkg.RuleMeta
	pkg.BoolRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

const (
	conversionsFolder = "openapi/conversions"
	configValuesFile  = "openapi/config-values.yaml"
)

var regexVersionFile = regexp.MustCompile(`^v([1-9]\d{0,2})\.ya?ml$`)

type conversion struct {
	Conversions json.RawMessage `json:"conversions"`
	Version     *int            `json:"version,omitempty"`
	Description *description    `json:"description,omitempty"`
}

type description struct {
	English string `json:"en,omitempty"`
	Russian string `json:"ru,omitempty"`
}

type configValues struct {
	ConfigVersion int `json:"x-config-version"`
}

var _ pkg.Rule = (*ConversionsRule)(nil)

func (r *ConversionsRule) Check(_ context.Context) {
	modulePath := r.module.GetPath()
	errorList := r.errorList

	if !r.Enabled() {
		errorList = errorList.WithMaxLevel(ptr.To(pkg.Ignored))
	}

	configFilePath := filepath.Join(modulePath, configValuesFile)

	_, err := os.Stat(configFilePath)
	if err != nil && os.IsNotExist(err) {
		return
	}

	f, err := os.ReadFile(configFilePath)
	if err != nil {
		errorList.WithFilePath(configValuesFile).
			Errorf("Cannot open config-values.yaml file: %s", err)

		return
	}

	var cv configValues

	err = yaml.Unmarshal(f, &cv)
	if err != nil {
		errorList.WithFilePath(configValuesFile).
			Errorf("Cannot decode config-values.yaml file: %s", err)

		return
	}

	folder := filepath.Join(modulePath, conversionsFolder)

	stat, err := os.Stat(folder)
	if err != nil && !os.IsNotExist(err) {
		errorList.WithFilePath(conversionsFolder).
			Errorf("Cannot stat conversions folder: %s", err)

		return
	}

	if err != nil || !stat.IsDir() {
		if cv.ConfigVersion > 0 {
			errorList.WithFilePath(conversionsFolder).
				Error("Conversions folder is not exist")
		}

		return
	}

	versions := make([]int, 0)

	_ = filepath.Walk(folder, func(path string, _ fs.FileInfo, err error) error {
		if err != nil {
			errorList.Errorf("Walk error with file: %q", path)

			return nil
		}

		if !regexVersionFile.MatchString(filepath.Base(path)) {
			return nil
		}

		// TODO: return error that name is matched and is dir

		conv, err := parseConversion(path)
		if err != nil {
			errorList.WithFilePath(conversionsFolder).
				Error(strings.ToTitle(err.Error()))

			return nil
		}

		conversionCheck(conv, path, errorList)

		if conv.Version == nil {
			return nil
		}

		versions = append(versions, *conv.Version)

		compareWithFileName(conv, path, errorList)

		return nil
	})

	if len(versions) == 0 {
		if cv.ConfigVersion > 0 {
			errorList.Errorf("No versions in folder: %q", folder)
		}

		return
	}

	if cv.ConfigVersion == 0 {
		errorList.WithFilePath(configValuesFile).
			Error("x-config-version is not set in config-values.yaml, but conversions exist")

		return
	}

	slices.Sort(versions)

	latestVersion := versions[len(versions)-1]
	if cv.ConfigVersion != latestVersion {
		errorList.WithFilePath(configValuesFile).
			Errorf("x-config-version (%d) does not match latest conversion version (%d)", cv.ConfigVersion, latestVersion)
	}

	if versions[0] != 2 {
		errorList.Errorf("You need to start with version number: 2")
	}

	for i := 1; i < len(versions); i++ {
		if versions[i]-versions[i-1] > 1 {
			errorList.Errorf("No sequential versions between %d and %d", versions[i], versions[i-1])
		}
	}
}

func parseConversion(path string) (*conversion, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open file to read conversion %q: %w", conversionsFolder, err)
	}

	c := new(conversion)

	err = yaml.Unmarshal(file, c)
	if err != nil {
		return nil, fmt.Errorf("cannot decode yaml %q: %w", conversionsFolder, err)
	}

	return c, nil
}

func conversionCheck(conv *conversion, path string, errorList *errors.LintRuleErrorsList) {
	descriptionCheck(conv, path, errorList)

	if _, err := settings.ParseStep(conv.Conversions); err != nil {
		errorList.WithFilePath(path).Errorf("Invalid conversions in %q: %s", filepath.Base(path), err)
	}

	if conv.Version == nil {
		errorList.WithFilePath(path).
			Errorf("Version is empty, filename: %q", filepath.Base(path))
	}
}

func descriptionCheck(conv *conversion, path string, errorList *errors.LintRuleErrorsList) {
	if conv.Description == nil {
		errorList.WithFilePath(path).
			Errorf("Description is empty, filename: %q", filepath.Base(path))

		return
	}

	if conv.Description.Russian == "" {
		errorList.WithFilePath(path).
			Errorf("No description for conversion: russian, filename: %q", filepath.Base(path))
	}

	if conv.Description.English == "" {
		errorList.WithFilePath(path).
			Errorf("No description for conversion: english, filename: %q", filepath.Base(path))
	}
}

func compareWithFileName(conv *conversion, path string, errorList *errors.LintRuleErrorsList) {
	versions := regexVersionFile.FindStringSubmatch(filepath.Base(path))
	if len(versions) <= 1 {
		errorList.WithFilePath(path).
			Errorf("Bad filename %q", filepath.Base(path))

		return
	}

	fileVersion, err := strconv.Atoi(versions[1])
	if err != nil {
		errorList.WithFilePath(path).
			Errorf("Cannot convert version from file name %q: %s", filepath.Base(path), err)

		return
	}

	if *conv.Version != fileVersion {
		errorList.WithFilePath(path).
			Errorf("File name %q doesn't correspond with contained version %d", filepath.Base(path), *conv.Version)
	}
}
