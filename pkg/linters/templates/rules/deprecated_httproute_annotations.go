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
	"context"
	"regexp"
	"strings"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	DeprecatedHTTPRouteAnnotationsRuleName = "deprecated-httproute-annotations"
)

// deprecatedAnnotation is one annotation key that must no longer appear in
// module templates, along with the reason it was banned and a workaround
// snippet demonstrating the replacement, both surfaced in the finding.
type deprecatedAnnotation struct {
	Key        string
	Reason     string
	Workaround string
}

// deprecatedAnnotations is the list of annotations this rule flags. Add an entry
// here to ban another annotation; the scan and reporting are shared.
var deprecatedAnnotations = []deprecatedAnnotation{
	{
		Key:    "alb.network.deckhouse.io/response-headers-to-add",
		Reason: "deprecated in favor of the native Gateway API HTTPRoute ResponseHeaderModifier filter",
		Workaround: `  rules:
  - backendRefs: [...]
    matches: [...]
    filters:
    - type: ResponseHeaderModifier
      responseHeaderModifier:
        add:
        - name: Strict-Transport-Security
          value: max-age=31536000; includeSubDomains`,
	},
}

type DeprecatedHTTPRouteAnnotationsRule struct {
	pkg.RuleMeta
	pkg.PathRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewDeprecatedHTTPRouteAnnotationsRule(excludeFileRules []pkg.StringRuleExclude,
	excludeDirectoryRules []pkg.DirectoryRuleExclude,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *DeprecatedHTTPRouteAnnotationsRule {
	return &DeprecatedHTTPRouteAnnotationsRule{
		RuleMeta: pkg.RuleMeta{
			Name: DeprecatedHTTPRouteAnnotationsRuleName,
		},
		PathRule: pkg.PathRule{
			ExcludeStringRules:    excludeFileRules,
			ExcludeDirectoryRules: excludeDirectoryRules,
		},
		module:    m,
		errorList: errorList.WithRule(DeprecatedHTTPRouteAnnotationsRuleName),
	}
}

var _ pkg.Rule = (*DeprecatedHTTPRouteAnnotationsRule)(nil)

// Check looks for deprecated annotations on rendered networking resources and
// scans the module's own templates for literal uses when one of those resources renders.
func (r *DeprecatedHTTPRouteAnnotationsRule) Check(_ context.Context) {
	var rendered []storage.StoreObject

	for _, object := range r.module.GetStorage() {
		switch object.Unstructured.GetKind() {
		case IngressKind, HTTPRouteKind, ListenerSetKind:
			rendered = append(rendered, object)
		}
	}

	if len(rendered) == 0 {
		return
	}

	type finding struct{ file, key string }

	rawReported := map[finding]bool{}

	for relPath, content := range rootManifestTemplates(r.module) {
		if !r.Enabled(relPath) {
			continue
		}

		for _, annotation := range deprecatedAnnotations {
			re := regexp.MustCompile(regexp.QuoteMeta(annotation.Key))
			for _, loc := range re.FindAllIndex(content, -1) {
				line := strings.Count(string(content[:loc[0]]), "\n") + 1
				annotation.report(r.errorList.WithFilePath(relPath).WithLineNumber(line))
				rawReported[finding{relPath, annotation.Key}] = true
			}
		}
	}

	for _, object := range rendered {
		relPath := object.ShortPath()
		if !r.Enabled(relPath) {
			continue
		}

		annotations := object.Unstructured.GetAnnotations()
		for _, annotation := range deprecatedAnnotations {
			if _, present := annotations[annotation.Key]; present && !rawReported[finding{relPath, annotation.Key}] {
				annotation.report(r.errorList.WithFilePath(relPath).WithObjectID(object.Identity()))
			}
		}
	}
}

func (a deprecatedAnnotation) report(errorList *errors.LintRuleErrorsList) {
	errorList.WithValue(a.Key).
		Errorf("Annotation %q must not be used: %s. Add this filter to the relevant HTTPRoute rule instead:\n%s",
			a.Key, a.Reason, a.Workaround)
}
