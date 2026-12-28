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
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestDisableConfirmation(t *testing.T) {
	const (
		managed   = "managed-services.deckhouse.io/v1alpha1"
		legacy    = "disable: {confirmation: true, message: Data will be deleted}"
		localized = "requirements: {deckhouse: '>= 1.77'}\ndisable: {confirmation: true, messages: {en: Data will be deleted, ru: Данные будут удалены}}"
	)

	for _, tc := range []struct {
		name, api, kind, yaml string
		excluded, wantError   bool
	}{
		{"missing file", managed, "Postgres", "", false, true},
		{"missing disable", "objectbucket.io/v1alpha1", "ObjectBucketClaim", "name: example", false, true},
		{"missing confirmation", "storage.deckhouse.io/v1alpha1", "Bucket", "disable: {message: Warning}", false, true},
		{"false", managed, "Kafka", "disable: {confirmation: false, message: Warning}", false, true},
		{"missing warning", managed, "Valkey", "disable: {confirmation: true}", false, true},
		{"blank warning", "v1", "PersistentVolumeClaim", "disable: {confirmation: true, message: '  '}", false, true},
		{"legacy message on modern Deckhouse", managed, "Postgres", "requirements: {deckhouse: '>= 1.77'}\n" + legacy, false, true},
		{"missing fallback", managed, "Valkey", "disable: {confirmation: true, messages: {en: Warning, ru: Внимание}}", false, true},
		{"partial translation", managed, "Clickhouse", "requirements: {deckhouse: '>= 1.77'}\ndisable: {confirmation: true, messages: {en: Warning}}", false, true},
		{"legacy", managed, "PostgresDatabase", legacy, false, false},
		{"localized", managed, "Cassandra", localized, false, false},
		{"excluded", managed, "Rabbit", "", true, false},
		{"class", managed, "PostgresClass", "", false, false},
		{"user", managed, "PostgresUser", "", false, false},
		{"other group", "example.org/v1", "Postgres", "", false, false},
		{"stateless", "apps/v1", "Deployment", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, ModuleConfigFilename, tc.yaml)
			obj := storage.StoreObject{Unstructured: unstructured.Unstructured{Object: map[string]any{
				"apiVersion": tc.api, "kind": tc.kind, "metadata": map[string]any{"name": "test"},
			}}}
			m := mocks.NewModuleMock(minimock.NewController(t))
			m.GetPathMock.Optional().Return(dir)
			m.GetStorageMock.Return(map[storage.ResourceIndex]storage.StoreObject{storage.GetResourceIndex(obj): obj})

			var excludes []pkg.KindRuleExclude
			if tc.excluded {
				excludes = []pkg.KindRuleExclude{{Kind: tc.kind, Name: "test"}}
			}

			list := errors.NewLintRuleErrorsList()
			NewDisableConfirmationRule(excludes, m, list).Check(t.Context())

			findings := list.GetErrors()
			if !tc.wantError {
				require.Empty(t, findings)
				return
			}

			require.Len(t, findings, 1)
			require.Equal(t, DisableConfirmationRuleName, findings[0].RuleID)
			require.Contains(t, findings[0].Text, tc.kind+"/test")
		})
	}
}
