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
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	FilesRuleName = "files"
)

var (
	// Extensions must include the leading dot to match filepath.Ext, which is
	// what fsutils.FilterFileByExtensions compares against.
	fileExtensions = []string{".yaml", ".yml", ".json", ".go"}

	// module.yaml and rbac.yaml carry the module's localized texts by design (descriptions.ru, the
	// ru titles and descriptions of capabilities the rbac declaration requires), so they are not judged.
	// Matched against the path relative to the module: only the rbac.yaml at the module root is the
	// declaration.
	skipDocRe  = `doc-ru-.+\.y[a]?ml$|\.ru\.y[a]?ml$|\.ru\.json$|\.ru\.md$|\.ru\.html$|_RU\.md$|_ru\.html$|docs/site/_.+|docs/documentation/_.+|tools/spelling/.+|openapi/conversions/.+|module.yaml|^rbac\.yaml$|ru\..+`
	skipSelfRe = `no_cyrillic(_test)?.go$`
	skipI18NRe = `/i18n/`

	// localizedAnnotationRe matches the Russian title and description the RBACv2 role model requires
	// on every role and capability (ru.meta.deckhouse.io/*, enforced by the rbac contract rule). That
	// is product text the console shows to whoever grants access, not a source comment, so those
	// lines are not judged -- otherwise every module would need the same exclusion for
	// templates/rbacv2 in its own .dmtlint.yaml.
	// Only a YAML key at the start of a line counts, quoted or not; a block scalar value (|, >) is
	// followed on the next, deeper-indented lines.
	localizedAnnotationRe = regexp.MustCompile(`^(\s*)["']?ru\.meta\.deckhouse\.io/(title|description)["']?\s*:(.*)$`)
)

func NewFilesRule(excludeFileRules []pkg.StringRuleExclude,
	excludeDirectoryRules []pkg.DirectoryRuleExclude,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *FilesRule {
	return &FilesRule{
		RuleMeta: pkg.RuleMeta{
			Name: FilesRuleName,
		},
		PathRule: pkg.PathRule{
			ExcludeStringRules:    excludeFileRules,
			ExcludeDirectoryRules: excludeDirectoryRules,
		},
		skipDocRe:  regexp.MustCompile(skipDocRe),
		skipI18NRe: regexp.MustCompile(skipI18NRe),
		skipSelfRe: regexp.MustCompile(skipSelfRe),
		module:     m,
		errorList:  errorList.WithRule(FilesRuleName),
	}
}

type FilesRule struct {
	pkg.RuleMeta
	pkg.PathRule

	skipDocRe  *regexp.Regexp
	skipI18NRe *regexp.Regexp
	skipSelfRe *regexp.Regexp

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

var _ pkg.Rule = (*FilesRule)(nil)

func (r *FilesRule) Check(_ context.Context) {
	modulePath := r.module.GetPath()
	// Guard the walk: fsutils.GetFiles("") would traverse the working directory.
	if modulePath == "" {
		return
	}

	for _, fileName := range fsutils.GetFiles(modulePath, false,
		fsutils.FilterFileByExtensions(fileExtensions...)) {
		r.checkFile(fileName)
	}
}

// checkFile must stay a separate method rather than being inlined into the loop
// above: its early returns end the check for one file, not for the whole rule.
func (r *FilesRule) checkFile(fileName string) {
	errorList := r.errorList

	fName := fsutils.Rel(r.module.GetPath(), fileName)
	if !r.Enabled(fName) {
		// TODO: add metrics
		return
	}

	if r.skipDocRe.MatchString(fName) {
		return
	}

	if r.skipI18NRe.MatchString(fileName) {
		return
	}

	if r.skipSelfRe.MatchString(fileName) {
		return
	}

	lines, err := getFileContent(fileName)
	if err != nil {
		errorList.Error(err.Error())

		return
	}

	if isYAMLFile(fileName) {
		lines = removeLocalizedAnnotations(lines)
	}

	cyrMsg, hasCyr := checkCyrillicLettersInArray(lines)
	if hasCyr {
		errorList.WithFilePath(fName).WithValue(cyrMsg).
			Error("has cyrillic letters")
	}
}

func getFileContent(filename string) ([]string, error) {
	fileBytes, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("read file for Cyrillic check: %w", err)
	}

	sliceData := strings.Split(string(fileBytes), "\n")

	return sliceData, nil
}

// removeLocalizedAnnotations drops the ru.meta.deckhouse.io/title|description lines: Russian there is
// required by the role model, not a mistake.
func removeLocalizedAnnotations(lines []string) []string {
	out := make([]string, 0, len(lines))

	// blockIndent is the indentation of a localized key whose value is a block scalar, -1 outside
	// one: the lines below it that are indented deeper belong to the value.
	blockIndent := -1

	for _, line := range lines {
		if blockIndent >= 0 {
			if strings.TrimSpace(line) == "" || len(line)-len(strings.TrimLeft(line, " ")) > blockIndent {
				continue
			}

			blockIndent = -1
		}

		if m := localizedAnnotationRe.FindStringSubmatch(line); m != nil {
			if value := strings.TrimSpace(m[3]); value != "" && strings.ContainsAny(value[:1], "|>") {
				blockIndent = len(m[1])
			}

			continue
		}

		out = append(out, line)
	}

	return out
}

// isYAMLFile reports whether the file is one the localized annotations can live in.
func isYAMLFile(fileName string) bool {
	switch filepath.Ext(fileName) {
	case ".yaml", ".yml":
		return true
	}

	return false
}
