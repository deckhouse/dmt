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

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	HasPackageLabelsRuleName = "has-package-labels"

	// PackageTypeLabel is the config label Deckhouse reads the package type from
	// (deckhouse-controller, package-repository-operation, detectPackageType).
	PackageTypeLabel = "io.deckhouse.package.type"
	// PackageTypeModule is the PackageTypeLabel value of a module. The other value
	// Deckhouse knows, Application, belongs to packages that d8 builds and verifies.
	PackageTypeModule = "Module"

	// PackageVersionLabel is the config label a release image names its version in.
	PackageVersionLabel = "io.deckhouse.package.version"
)

func NewHasPackageLabelsRule(m pkg.Module, errorList *errors.LintRuleErrorsList) *HasPackageLabelsRule {
	return &HasPackageLabelsRule{
		RuleMeta: pkg.RuleMeta{
			Name: HasPackageLabelsRuleName,
		},
		module:    m,
		errorList: errorList.WithRule(HasPackageLabelsRuleName),
	}
}

// HasPackageLabelsRule checks the config labels a release image describes itself with:
//   - PackageTypeLabel is Module, so Deckhouse tells the module from an application
//     without falling back to package.yaml, which a module release may not ship;
//   - PackageVersionLabel equals the tag the image was published under — the value
//     version.json carries too — so a release:<tag> retagged from another tag's image
//     is caught.
//
// A missing label is an error. A module mid-migration lowers the rule's impact in
// `remote.release` rather than the rule going soft for everyone. A module read from
// disk has no image, and the rule has nothing to say about it.
type HasPackageLabelsRule struct {
	pkg.RuleMeta

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

var _ pkg.Rule = (*HasPackageLabelsRule)(nil)

func (r *HasPackageLabelsRule) Check(_ context.Context) {
	image := r.module.GetImage()
	if image == nil {
		return
	}

	r.checkLabel(image, PackageTypeLabel, PackageTypeModule)
	r.checkLabel(image, PackageVersionLabel, image.Tag)
}

func (r *HasPackageLabelsRule) checkLabel(image *pkg.Image, label, want string) {
	got, ok := image.Labels[label]

	switch {
	case !ok:
		r.errorList.Errorf("release image has no %q label", label)
	case got != want:
		r.errorList.WithValue(got).Errorf("label %q must be %q", label, want)
	}
}
