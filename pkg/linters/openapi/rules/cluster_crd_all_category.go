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
	"os"
	"slices"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const ClusterCRDAllCategoryRuleName = "cluster-crd-all-category"

type ClusterCRDAllCategoryRule struct {
	pkg.RuleMeta
	pkg.StringRule
	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewClusterCRDAllCategoryRule(cfg *pkg.OpenAPILinterConfig, m pkg.Module, errorList *errors.LintRuleErrorsList) *ClusterCRDAllCategoryRule {
	return &ClusterCRDAllCategoryRule{
		RuleMeta:   pkg.RuleMeta{Name: ClusterCRDAllCategoryRuleName},
		StringRule: pkg.StringRule{ExcludeRules: cfg.ExcludeRules.CRDNamesExcludes.Get()},
		module:     m,
		errorList:  errorList.WithRule(ClusterCRDAllCategoryRuleName),
	}
}

func (r *ClusterCRDAllCategoryRule) Check(_ context.Context) {
	root := r.module.GetPath()
	for _, path := range crdFiles(root) {
		data, err := os.ReadFile(path)
		if err != nil {
			// deckhouse-crds reports read and parse errors.
			continue
		}

		for _, doc := range splitManifests(string(data)) {
			var crd apiextensionsv1.CustomResourceDefinition
			if err := yaml.Unmarshal([]byte(doc), &crd); err != nil {
				continue
			}

			if crd.Kind != "CustomResourceDefinition" || crd.Spec.Scope != apiextensionsv1.ClusterScoped {
				continue
			}

			if slices.Contains(crd.Spec.Names.Categories, "all") && r.Enabled(crd.Name) {
				r.errorList.WithFilePath(fsutils.Rel(root, path)).
					WithObjectID(crd.Name).
					Warnf(`Remove "all" from spec.names.categories of cluster-scoped CRD %q to keep it out of kubectl get all`, crd.Name)
			}
		}
	}
}
