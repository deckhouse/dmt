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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const gcrdTestCRD = `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgetclasses.example.deckhouse.io
spec:
  group: example.deckhouse.io
  scope: Cluster
  names:
    kind: WidgetClass
    plural: widgetclasses
    singular: widgetclass
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: ingressclasses.example.deckhouse.io
spec:
  group: example.deckhouse.io
  scope: Cluster
  names:
    kind: IngressClass
    plural: ingressclasses
    singular: ingressclass
`

// gcrd builds a GrantableClusterResourceDefinition; an empty kind makes it value-backed.
func gcrd(name, group, kind string) storage.StoreObject {
	obj := map[string]any{
		"apiVersion": "multitenancy.deckhouse.io/v1alpha1",
		"kind":       "GrantableClusterResourceDefinition",
		"metadata":   map[string]any{"name": name},
		"spec":       map[string]any{},
	}

	if kind != "" {
		obj["spec"] = map[string]any{
			"grantedResource": map[string]any{"apiGroup": group, "kind": kind},
		}
	}

	return storage.StoreObject{
		Unstructured: unstructured.Unstructured{Object: obj},
		AbsPath:      "/test/templates/grants.yaml",
	}
}

func runGCRDRule(t *testing.T, excludes []pkg.StringRuleExclude, objects ...storage.StoreObject) []pkg.LinterError {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "crds"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "crds", "widgetclasses.yaml"), []byte(gcrdTestCRD), 0o600))

	objectStore := map[storage.ResourceIndex]storage.StoreObject{}
	for i, object := range objects {
		objectStore[storage.ResourceIndex{Kind: object.Unstructured.GetKind(), Name: object.Unstructured.GetName() + string(rune('a'+i))}] = object
	}

	mc := minimock.NewController(t)
	mod := mocks.NewModuleMock(mc)
	mod.GetStorageMock.Return(objectStore)
	mod.GetPathMock.Optional().Return(dir)
	mod.GetNameMock.Optional().Return("example")

	errorList := errors.NewLintRuleErrorsList()
	NewGrantableDefinitionNameRule(excludes, mod, errorList).Check(t.Context())

	return errorList.GetErrors()
}

func TestGrantableDefinitionNameRule(t *testing.T) {
	tests := []struct {
		name      string
		object    storage.StoreObject
		wantLevel pkg.Level // zero with wantText empty: no finding
		wantText  []string
	}{
		{
			name:   "own CRD, plural",
			object: gcrd("widgetclasses", "example.deckhouse.io", "WidgetClass"),
		},
		{
			name:   "own CRD, plural.group",
			object: gcrd("widgetclasses.example.deckhouse.io", "example.deckhouse.io", "WidgetClass"),
		},
		{
			name:      "own CRD, mismatch",
			object:    gcrd("widgets", "example.deckhouse.io", "WidgetClass"),
			wantLevel: pkg.Error,
			wantText: []string{`Module "example"`, `"widgets"`,
				`expected "widgetclasses", or "widgetclasses.example.deckhouse.io" if "widgetclasses" collides`},
		},
		{
			name:   "own CRD colliding with a builtin plural, plural.group",
			object: gcrd("ingressclasses.example.deckhouse.io", "example.deckhouse.io", "IngressClass"),
		},
		{
			name:      "own CRD colliding with a builtin plural, short plural",
			object:    gcrd("ingressclasses", "example.deckhouse.io", "IngressClass"),
			wantLevel: pkg.Error,
			wantText: []string{`"ingressclasses" must be named "ingressclasses.example.deckhouse.io"`,
				"taken by the built-in resource networking.k8s.io/IngressClass", "must carry the group"},
		},
		{
			name:      "own CRD colliding with a builtin plural, mismatch",
			object:    gcrd("ingress-classes", "example.deckhouse.io", "IngressClass"),
			wantLevel: pkg.Error,
			wantText:  []string{`"ingress-classes" must be named "ingressclasses.example.deckhouse.io"`},
		},
		{
			name:   "builtin, plural",
			object: gcrd("storageclasses", "storage.k8s.io", "StorageClass"),
		},
		{
			name:      "builtin, plural.group",
			object:    gcrd("volumesnapshotclasses.snapshot.storage.k8s.io", "snapshot.storage.k8s.io", "VolumeSnapshotClass"),
			wantLevel: pkg.Error,
			wantText: []string{`"volumesnapshotclasses.snapshot.storage.k8s.io" must be named "volumesnapshotclasses"`,
				"built-in resource", "takes no group suffix"},
		},
		{
			name:      "builtin, mismatch",
			object:    gcrd("priority-classes", "scheduling.k8s.io", "PriorityClass"),
			wantLevel: pkg.Error,
			wantText:  []string{`Module "example"`, `"priority-classes" must be named "priorityclasses"`},
		},
		{
			name:   "core group, plural",
			object: gcrd("namespaces", "", "Namespace"),
		},
		{
			name:      "core group, no qualified form",
			object:    gcrd("namespaces.", "", "Namespace"),
			wantLevel: pkg.Error,
			wantText:  []string{`must be named "namespaces"`},
		},
		{
			name:      "foreign kind",
			object:    gcrd("gadgets", "other.deckhouse.io", "Gadget"),
			wantLevel: pkg.Warn,
			wantText:  []string{`Module "example"`, `"gadgets"`, "cannot be verified", "other.deckhouse.io/Gadget"},
		},
		{
			name:   "value-backed, kebab-case",
			object: gcrd("loadbalancerclasses", "", ""),
		},
		{
			name:      "value-backed, bad format",
			object:    gcrd("LoadBalancer_Classes", "", ""),
			wantLevel: pkg.Error,
			wantText:  []string{`Module "example"`, `"LoadBalancer_Classes"`, "kebab-case"},
		},
		{
			name:      "value-backed, too long",
			object:    gcrd(strings.Repeat("a", 64), "", ""),
			wantLevel: pkg.Error,
			wantText:  []string{"at most 63 characters"},
		},
		{
			name:      "value-backed, builtin plural",
			object:    gcrd("storageclasses", "", ""),
			wantLevel: pkg.Error,
			wantText: []string{`value-backed GrantableClusterResourceDefinition "storageclasses" must not be named after the plural`,
				"storage.k8s.io/StorageClass"},
		},
		{
			name:      "value-backed, own CRD plural",
			object:    gcrd("widgetclasses", "", ""),
			wantLevel: pkg.Error,
			wantText:  []string{`"widgetclasses" must not be named after the plural`, "example.deckhouse.io/WidgetClass"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errs := runGCRDRule(t, nil, tt.object)

			if tt.wantText == nil {
				assert.Empty(t, errs)
				return
			}

			require.Len(t, errs, 1)
			assert.Equal(t, tt.wantLevel, errs[0].Level)
			assert.Equal(t, GrantableDefinitionNameRuleName, errs[0].RuleID)

			for _, text := range tt.wantText {
				assert.Contains(t, errs[0].Text, text)
			}
		})
	}
}

func TestGrantableDefinitionNameRule_RenderedCRD(t *testing.T) {
	crd := storage.StoreObject{Unstructured: unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": "gizmos.rendered.deckhouse.io"},
		"spec": map[string]any{
			"group": "rendered.deckhouse.io",
			"names": map[string]any{"kind": "Gizmo", "plural": "gizmos"},
		},
	}}}

	assert.Empty(t, runGCRDRule(t, nil, crd, gcrd("gizmos", "rendered.deckhouse.io", "Gizmo")))
}

func TestGrantableDefinitionNameRule_IgnoresOtherObjects(t *testing.T) {
	other := gcrd("anything", "storage.k8s.io", "StorageClass")
	other.Unstructured.SetAPIVersion("other.deckhouse.io/v1")

	reference := gcrd("anything", "storage.k8s.io", "StorageClass")
	reference.Unstructured.SetKind("GrantableClusterResourceReference")

	assert.Empty(t, runGCRDRule(t, nil, other, reference))
}

func TestGrantableDefinitionNameRule_Excluded(t *testing.T) {
	errs := runGCRDRule(t, []pkg.StringRuleExclude{"widgets"}, gcrd("widgets", "example.deckhouse.io", "WidgetClass"))
	assert.Empty(t, errs)
}
