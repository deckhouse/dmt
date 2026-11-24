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
	ReleaseImageRuleName = "release-image"

	// VersionAnnotation is the manifest annotation a release image names its version in.
	VersionAnnotation = "packages.deckhouse.io/version"
	// PackageTypeLabel is the config label Deckhouse reads the package type from
	// (deckhouse-controller, package-repository-operation, detectPackageType).
	PackageTypeLabel = "io.deckhouse.package.type"
	// PackageTypeModule is the PackageTypeLabel value of a module. The other value
	// Deckhouse knows, Application, belongs to packages that d8 builds and verifies.
	PackageTypeModule = "Module"
)

func NewReleaseImageRule(m pkg.Module, errorList *errors.LintRuleErrorsList) *ReleaseImageRule {
	return &ReleaseImageRule{
		RuleMeta: pkg.RuleMeta{
			Name: ReleaseImageRuleName,
		},
		module:    m,
		errorList: errorList.WithRule(ReleaseImageRuleName),
	}
}

// ReleaseImageRule checks the metadata a release image carries outside its files.
//
// The version annotation must equal the tag the image was published under — the value
// version.json carries too — so a release:<tag> mutated from another tag's image is
// caught. The type label is how Deckhouse tells a module from an application; without
// it Deckhouse falls back to package.yaml, which a module release may not ship.
//
// A module read from disk has no image, and the rule has nothing to say about it.
type ReleaseImageRule struct {
	pkg.RuleMeta

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

var _ pkg.Rule = (*ReleaseImageRule)(nil)

func (r *ReleaseImageRule) Check(_ context.Context) {
	image := r.module.GetImage()
	if image == nil {
		return
	}

	version, ok := image.Annotations[VersionAnnotation]

	switch {
	case !ok:
		r.errorList.Errorf("release image has no %q annotation", VersionAnnotation)
	case version != image.Tag:
		r.errorList.WithValue(version).Errorf("annotation %q must equal the image tag %q", VersionAnnotation, image.Tag)
	}

	// A missing label is an error like a missing annotation. A module mid-migration lowers
	// the rule's impact in `remote.release` rather than the rule going soft for everyone.
	packageType, ok := image.Labels[PackageTypeLabel]

	switch {
	case !ok:
		r.errorList.Errorf("release image has no %q label", PackageTypeLabel)
	case packageType != PackageTypeModule:
		r.errorList.WithValue(packageType).Errorf("label %q must be %q", PackageTypeLabel, PackageTypeModule)
	}
}
