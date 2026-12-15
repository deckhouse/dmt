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

package rules

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

// kindLineRe matches a top-level kind field and captures its scalar, including any quotes.
func kindLineRe(kinds ...string) *regexp.Regexp {
	values := make([]string, 0, 3*len(kinds))
	for _, k := range kinds {
		k = regexp.QuoteMeta(k)
		values = append(values, k, `"`+k+`"`, `'`+k+`'`)
	}

	// Also accept an indented scalar on the next line. A comment must be separated
	// from the value: `kind: HTTPRoute#suffix` is not an HTTPRoute.
	return regexp.MustCompile(`(?m)^(?:kind|"kind"|'kind')[ \t]*:(?:[ \t]+|(?:[ \t]+#[^\r\n]*|[ \t]*)\r?\n +)(` +
		strings.Join(values, "|") + `)(?:[ \t]+#.*)?[ \t]*\r?$`)
}

func storageHasKind(m pkg.Module, kinds ...string) bool {
	for _, object := range m.GetStorage() {
		if slices.Contains(kinds, object.Unstructured.GetKind()) {
			return true
		}
	}

	return false
}

// A same-file helper mention is a source convention, not proof that the helper
// controls the manifest. Checking behavior requires renders with explicit values.
func checkEnablementHelperMention(
	m pkg.Module,
	errorList *errors.LintRuleErrorsList,
	pathRule pkg.PathRule,
	kindRe *regexp.Regexp,
	helperName, kindLabel, valuesHint string,
) {
	helper := []byte(helperName)

	for file, content := range rootManifestTemplates(m) {
		if !pathRule.Enabled(file) {
			continue
		}

		content = withoutHelmComments(content)
		if bytes.Contains(content, helper) {
			continue
		}

		loc := kindRe.FindIndex(content)
		if loc == nil {
			continue
		}

		errorList.WithFilePath(file).
			WithLineNumber(bytes.Count(content[:loc[0]], []byte("\n"))+1).
			Errorf(
				"Template declares %s without mentioning %q. Use the shared helper to honor %s: "+
					"{{- if eq (include %q .) \"true\" }} ... {{- end }} (requires lib_helm v1.72.21+).",
				kindLabel, helperName, valuesHint, helperName,
			)
	}
}
