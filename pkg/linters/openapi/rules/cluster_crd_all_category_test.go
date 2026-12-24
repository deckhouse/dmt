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
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestClusterCRDAllCategoryRule(t *testing.T) {
	const manifest = `apiVersion: apiextensions.k8s.io/v1
kind: %s
metadata:
  name: %s
spec:
  scope: %s
  names:
    categories: %s
`

	const kind = "CustomResourceDefinition"

	data := fmt.Sprintf(manifest, kind, "namespaced.deckhouse.io", "Namespaced", "[all]") +
		"---\n" + fmt.Sprintf(manifest, kind, "others.deckhouse.io", "Cluster", "[other, all-other]") +
		"---\n" + fmt.Sprintf(manifest, kind, "excluded.deckhouse.io", "Cluster", "[all]") +
		"---\n" + fmt.Sprintf(manifest, "Other", "other", "Cluster", "[all]") +
		"---\n" + fmt.Sprintf(manifest, kind, "widgets.example.org", "Cluster", "[other, all]")

	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "crds"), 0o700))
	path := filepath.Join("crds", "widgets.yaml")
	require.NoError(t, os.WriteFile(filepath.Join(root, path), []byte(data), 0o600))

	cfg := &pkg.OpenAPILinterConfig{}
	cfg.ExcludeRules.CRDNamesExcludes = []string{"excluded.deckhouse.io"}
	findings := errors.NewLintRuleErrorsList()
	NewClusterCRDAllCategoryRule(cfg, moduleAt(t, root), findings).Check(t.Context())

	got := findings.GetErrors()
	require.Len(t, got, 1)
	require.Equal(t, pkg.Warn, got[0].Level)
	require.Equal(t, ClusterCRDAllCategoryRuleName, got[0].RuleID)
	require.Equal(t, path, got[0].FilePath)
	require.Equal(t, "widgets.example.org", got[0].ObjectID)
}
