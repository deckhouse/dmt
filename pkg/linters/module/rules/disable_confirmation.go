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
	"sort"
	"strings"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const DisableConfirmationRuleName = "disable-confirmation"

type DisableConfirmationRule struct {
	pkg.RuleMeta
	pkg.KindRule
	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewDisableConfirmationRule(excludes []pkg.KindRuleExclude, m pkg.Module, errorList *errors.LintRuleErrorsList) *DisableConfirmationRule {
	return &DisableConfirmationRule{
		RuleMeta:  pkg.RuleMeta{Name: DisableConfirmationRuleName},
		KindRule:  pkg.KindRule{ExcludeRules: excludes},
		module:    m,
		errorList: errorList.WithRule(DisableConfirmationRuleName),
	}
}

func (r *DisableConfirmationRule) Check(_ context.Context) {
	var resources []string

	for id, obj := range r.module.GetStorage() {
		if isStorageResource(obj.Unstructured.GroupVersionKind().Group, id.Kind) && r.Enabled(id.Kind, id.Name) {
			resources = append(resources, id.AsString())
		}
	}

	if len(resources) == 0 {
		return
	}

	findings := r.errorList.WithFilePath(ModuleConfigFilename)

	module, err := getDeckhouseModule(r.module.GetPath(), findings)
	if err != nil {
		return
	}

	if hasDisableWarning(module) {
		return
	}

	sort.Strings(resources)
	findings.Errorf("Disabling the module may delete data in %s. Set disable.confirmation: true and provide a warning "+
		"in disable.messages.en and disable.messages.ru (disable.message for Deckhouse < 1.77) in module.yaml", strings.Join(resources, ", "))
}

func hasDisableWarning(module *DeckhouseModule) bool {
	if module == nil || module.Disable == nil || !module.Disable.Confirmation {
		return false
	}

	d := module.Disable
	if requirementsGuaranteeDeckhouse177(module.Requirements) {
		return strings.TrimSpace(d.Messages.English) != "" && strings.TrimSpace(d.Messages.Russian) != ""
	}

	return strings.TrimSpace(d.Message) != ""
}

// Match instances, not classes, credentials or CRD declarations.
func isStorageResource(group, kind string) bool {
	switch group {
	case "managed-services.deckhouse.io":
		switch kind {
		case "Cassandra", "Clickhouse", "HiveMetastore", "Kafka", "Memcached", "Opensearch",
			"Postgres", "PostgresDatabase", "PostgresSnapshot", "Rabbit", "Starrocks", "Valkey", "S3", "S3Bucket":
			return true
		}
	case "storage.deckhouse.io":
		return kind == "Bucket" || kind == "S3" || kind == "S3Bucket"
	case "objectbucket.io":
		return kind == "ObjectBucket" || kind == "ObjectBucketClaim"
	case "":
		return kind == "PersistentVolume" || kind == "PersistentVolumeClaim"
	}

	return false
}
