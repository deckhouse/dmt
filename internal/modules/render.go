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

package modules

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/go-openapi/spec"
	yamlv2 "go.yaml.in/yaml/v2"
	"helm.sh/helm/v3/pkg/chartutil"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/modules/render"
	"github.com/deckhouse/dmt/internal/modules/values"
	"github.com/deckhouse/dmt/internal/storage"
	dmtErrors "github.com/deckhouse/dmt/pkg/errors"
)

// RunRender renders the module's chart through nelm's public action.ChartRender
// and stores the resulting objects for the linters. The render is tolerant per
// template (see render.Render): a template that aborts — an intentional `fail`, or
// a `required` on a value dmt cannot supply offline — is dropped and reported as a
// non-fatal warning, so the rest of the chart is still stored and linted. Only a
// render error that cannot be localized to a droppable template fails module
// creation. Image references resolve from dmt's value stubs (global.modulesImages,
// scanned from images/).
func RunRender(m *Module, vals chartutil.Values, objectStore *storage.UnstructuredObjectStore, errorList *dmtErrors.LintRuleErrorsList) error {
	objects, err := render.Render(context.Background(), m.GetNamespace(), m.GetName(), render.Options{
		Path:             m.GetPath(),
		Values:           vals,
		ExtraAPIVersions: render.ExtraAPIVersions(),
		OnDrop: func(templatePath, cause string) {
			errorList.WithModule(m.GetName()).WithFilePath(templatePath).WithValue(cause).
				Warnf("template %q failed to render and was skipped; the rest of the chart was still linted", templatePath)
		},
	})
	if err != nil {
		return fmt.Errorf("helm chart render: %w", err)
	}

	return storeRendered(m, objects, objectStore, errorList)
}

// RenderedVariant shares immutable metadata with the original module. Each
// strict render gets a separate pooled store, released by the lint manager.
func (m *Module) RenderedVariant(vals map[string]any, objects []render.Object, list *dmtErrors.LintRuleErrorsList) (*Module, error) {
	v := *m
	v.values = vals

	v.objectStore = objectStorePool.Get().(*storage.UnstructuredObjectStore)
	if err := storeRendered(&v, objects, v.objectStore, list); err != nil {
		v.Release()
		return nil, err
	}

	return &v, nil
}

func storeRendered(m *Module, objects []render.Object, objectStore *storage.UnstructuredObjectStore, errorList *dmtErrors.LintRuleErrorsList) error {
	var resultErr error

	for _, obj := range objects {
		restoreStrippedNamespace(obj, m.GetNamespace())

		absPath, err := filepath.Abs(filepath.Join(m.GetPath(), obj.FilePath))
		if err != nil {
			absPath = obj.FilePath
		}

		docBytes, err := yaml.Marshal(obj.Object)
		if err != nil {
			resultErr = errors.Join(resultErr, err)

			continue
		}

		if err := objectStore.Put(absPath, obj.FilePath, obj.Object, docBytes); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}

	if resultErr != nil {
		errorList.WithFilePath(m.GetPath()).WithModule(m.GetName()).
			WithValue(resultErr.Error()).Error("module contains duplicate objects")
	}

	return nil
}

// clusterScopedKinds are the Kubernetes kinds that have no namespace. A rendered
// object of any other kind is namespaced; see restoreStrippedNamespace. An unknown
// custom-resource kind is treated as namespaced — the cross-object linters only key
// namespaced built-ins (ServiceAccount, Role, RoleBinding, …) by namespace, so a
// stray namespace on an unrecognised cluster-scoped CR is harmless.
var clusterScopedKinds = map[string]struct{}{
	"Namespace": {}, "Node": {}, "PersistentVolume": {}, "ComponentStatus": {},
	"ClusterRole": {}, "ClusterRoleBinding": {}, "CustomResourceDefinition": {},
	"ValidatingWebhookConfiguration": {}, "MutatingWebhookConfiguration": {},
	"ValidatingAdmissionPolicy": {}, "ValidatingAdmissionPolicyBinding": {},
	"StorageClass": {}, "VolumeAttachment": {}, "CSIDriver": {}, "CSINode": {},
	"PriorityClass": {}, "CertificateSigningRequest": {}, "APIService": {},
	"FlowSchema": {}, "PriorityLevelConfiguration": {}, "IngressClass": {},
	"RuntimeClass": {}, "ClusterIssuer": {},
}

// IsClusterScopedKind reports whether kind is a known cluster-scoped kind.
func IsClusterScopedKind(kind string) bool {
	_, ok := clusterScopedKinds[kind]
	return ok
}

// restoreStrippedNamespace re-attaches the module's namespace to a namespaced object
// that nelm rendered without one. nelm drops metadata.namespace whenever it equals
// the release namespace (as a real install does — the namespace is then implied), but
// the linters resolve objects across the store by namespace: an RBAC binding looks up
// its ServiceAccount by (name, kind, namespace), the placement rule checks a Role's
// namespace, and so on. Restoring the namespace here mirrors both the previous
// renderer and where the object actually lands in the cluster. Cluster-scoped objects
// legitimately have no namespace and are left untouched.
func restoreStrippedNamespace(obj render.Object, namespace string) {
	if namespace == "" || obj.GetNamespace() != "" {
		return
	}

	if IsClusterScopedKind(obj.GetKind()) {
		return
	}

	obj.SetNamespace(namespace)
}

// RenderModuleWithValues renders the module at modulePath with the supplied user
// values (the ".Values" tree, e.g. holding "global" and the module's own section)
// and returns the rendered manifests keyed by chart-relative source file path.
//
// Image references resolve from dmt's image/registry stubs (digests scanned from
// images/, injected by values.HelmFormatModuleImages). Suitable for golden-snapshot tests.
func RenderModuleWithValues(modulePath string, userValues map[string]any) (map[string]string, error) {
	mod, err := newModuleFromPath(modulePath)
	if err != nil {
		return nil, err
	}

	if userValues == nil {
		userValues = map[string]any{}
	}

	renderValues, err := values.HelmFormatModuleImages(mod.GetPath(), mod.GetName(), userValues)
	if err != nil {
		return nil, fmt.Errorf("prepare render values: %w", err)
	}

	return mod.RenderFiles(context.Background(), renderValues, false)
}

// PrepareRender loads the module and generates its base values once per edition
// from the global schema and the module's OpenAPI files.
func PrepareRender(modulePath string, globalSchema *spec.Schema, valuesFile string) (*Module, error) {
	mod, err := newModuleFromPath(modulePath)
	if err != nil {
		return nil, err
	}

	renderValues, err := values.ComposeValuesFromSchemasForValuesFile(mod.GetPath(), mod.GetName(), globalSchema, valuesFile)
	if err != nil {
		return nil, fmt.Errorf("compose values: %w", err)
	}

	mod.values = renderValues

	return mod, nil
}

// RenderFiles renders the module through nelm and returns the
// manifests keyed by chart-relative source path. Multiple documents rendered from
// one template file are joined with a "---" separator, preserving the previous
// map[path]->manifests shape its callers expect.
func (m *Module) RenderFiles(ctx context.Context, vals map[string]any, strict bool) (map[string]string, error) {
	objects, err := m.RenderObjects(ctx, vals, strict)
	if err != nil {
		return nil, err
	}

	return ManifestFiles(objects)
}

// RenderObjects renders a prepared module with a single set of values.
func (m *Module) RenderObjects(ctx context.Context, vals map[string]any, strict bool) ([]render.Object, error) {
	objects, err := render.Render(ctx, m.GetNamespace(), m.GetName(), render.Options{
		Strict:           strict,
		Path:             m.GetPath(),
		Values:           vals,
		ExtraAPIVersions: render.ExtraAPIVersions(),
	})
	if err != nil {
		return nil, fmt.Errorf("render module: %w", err)
	}

	return objects, nil
}

// ManifestFiles groups rendered objects by source template in document order.
func ManifestFiles(objects []render.Object) (map[string]string, error) {
	return new(ManifestEncoder).Files(objects)
}

// ManifestEncoder reuses JSON-to-YAML conversions within one edition.
// A document can recur after several profiles or be absent from a batch
// because the whole file was cached. Keep recent documents across those gaps.
// Use serially and do not copy the encoder after the first call to Files.
type ManifestEncoder struct {
	documents map[string]*list.Element
	recent    list.List
	bytes     int
}

type encodedManifest struct {
	key, text string
}

func (e *ManifestEncoder) remember(raw []byte, text string) {
	size := len(raw) + len(text)
	if size > 64<<10 {
		return
	}

	if e.documents == nil {
		e.documents = make(map[string]*list.Element)
	}

	for e.bytes+size > 1<<20 || len(e.documents) >= 256 {
		oldest := e.recent.Remove(e.recent.Back()).(encodedManifest)
		delete(e.documents, oldest.key)
		e.bytes -= len(oldest.key) + len(oldest.text)
	}

	key := string(raw)
	e.documents[key] = e.recent.PushFront(encodedManifest{key: key, text: text})
	e.bytes += size
}

func (e *ManifestEncoder) Files(objects []render.Object) (map[string]string, error) {
	documents := make(map[string][]string)

	for _, obj := range objects {
		raw, err := json.Marshal(obj.Object)
		if err != nil {
			return nil, fmt.Errorf("marshal manifest %q: %w", obj.FilePath, err)
		}

		var text string

		if hit := e.documents[string(raw)]; hit != nil {
			e.recent.MoveToFront(hit)
			text = hit.Value.(encodedManifest).text
		} else {
			// JSONToYAML would decode raw with yaml.v2, then call this
			// same marshaler. Skip reconstructing an equivalent tree.
			var data []byte
			if plainManifest(obj.Object, 0) {
				data, err = yamlv2.Marshal(obj.Object)
			} else {
				data, err = yaml.JSONToYAML(raw)
			}

			if err != nil {
				return nil, fmt.Errorf("encode manifest %q: %w", obj.FilePath, err)
			}

			text = string(data)
			e.remember(raw, text)
		}

		documents[obj.FilePath] = append(documents[obj.FilePath], text)
	}

	files := make(map[string]string, len(documents))
	for file, docs := range documents {
		files[file] = strings.Join(docs, "---\n")
	}

	return files, nil
}

// Keep the original conversion for numbers with ambiguous formatting,
// typed nil collections, custom JSON types and unusual YAML input.
func plainManifest(value any, depth int) bool {
	if depth > 128 {
		return false
	}

	switch v := value.(type) {
	case nil, bool, int64, int:
		return true
	case string:
		return plainString(v)
	case map[string]any:
		if v == nil {
			return false
		}

		for k, item := range v {
			// A JSON escape can take six bytes. Preserve the YAML parser's
			// 1024-character simple key limit, including the surrounding quotes.
			if len(k) > (1024-2)/6 || !plainString(k) || !plainManifest(item, depth+1) {
				return false
			}
		}

		return true
	case []any:
		if v == nil {
			return false
		}

		for _, item := range v {
			if !plainManifest(item, depth+1) {
				return false
			}
		}

		return true
	}

	return false
}

func plainString(s string) bool {
	for _, r := range s {
		// YAML v2 rejects most C1 control characters and folds U+0085.
		// Leave malformed UTF-8 and non-BMP strings to the standard path.
		if (r >= 0x7f && r <= 0x9f) || r >= 0xfffd {
			return false
		}
	}

	return true
}
