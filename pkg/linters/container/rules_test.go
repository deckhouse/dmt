package container

import (
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/set"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
	"github.com/deckhouse/dmt/pkg/linters/container/rules"
)

func moduleWith(t *testing.T, object storage.StoreObject) pkg.Module {
	t.Helper()

	return moduleWithStorage(t, map[storage.ResourceIndex]storage.StoreObject{
		{Kind: object.Unstructured.GetKind(), Name: object.Unstructured.GetName()}: object,
	})
}

func moduleWithStorage(t *testing.T, objects map[storage.ResourceIndex]storage.StoreObject) *mocks.ModuleMock {
	t.Helper()

	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetNameMock.Return("test-module")
	m.GetPathMock.Return("")
	m.GetChartMock.Optional().Return(nil)
	m.GetStorageMock.Return(objects)

	return m
}

func TestContainerLint_RenderedIngressAPIVersion(t *testing.T) {
	const (
		path   = "templates/ingress.yaml"
		source = `{{ if .Values.legacy }}
apiVersion: extensions/v1beta1
kind: Ingress
metadata: {name: web}
{{ else }}
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
{{ end }}
`
	)

	for _, tc := range []struct {
		name, version string
		legacy        bool
	}{
		{"current Ingress", "networking.k8s.io/v1", false},
		{"legacy Ingress", "extensions/v1beta1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &chart.Chart{Metadata: &chart.Metadata{Name: "test-module"}, Templates: []*chart.File{{Name: path, Data: []byte(source)}}}
			values, err := chartutil.ToRenderValues(c, map[string]any{"legacy": tc.legacy}, chartutil.ReleaseOptions{}, chartutil.DefaultCapabilities)
			require.NoError(t, err)
			rendered, err := engine.Render(c, values)
			require.NoError(t, err)

			doc := []byte(rendered[c.Name()+"/"+path])

			var obj map[string]any
			require.NoError(t, yaml.Unmarshal(doc, &obj))

			store := storage.NewUnstructuredObjectStore()
			require.NoError(t, store.Put(path, path, obj, doc))
			ingress := store.Get(storage.ResourceIndex{Kind: "Ingress", Name: "web"})
			require.Equal(t, tc.version, ingress.Unstructured.GetAPIVersion())

			m := moduleWithStorage(t, store.Storage)
			m.GetChartMock.Return(c)

			errs := errors.NewLintRuleErrorsList()
			New(&pkg.ContainerLinterConfig{}, set.New(rules.APIVersionRuleName), m, errs).Lint(t.Context())
			found := errs.GetErrors()

			if !tc.legacy {
				require.Empty(t, found, "the unrendered Ingress must not produce a finding")
				return
			}

			require.Len(t, found, 1)
			require.Equal(t, path, found[0].FilePath)
			require.Equal(t, ingress.Identity(), found[0].ObjectID)
			require.Contains(t, found[0].Text, `wanted "networking.k8s.io/v1"`)
		})
	}
}

func TestContainerLint_NoContainers(t *testing.T) {
	cfg := &pkg.ContainerLinterConfig{}
	errList := errors.NewLintRuleErrorsList()

	obj := storage.StoreObject{
		AbsPath: "test.yaml",
		Unstructured: unstructured.Unstructured{
			Object: map[string]any{
				"kind":     "Pod",
				"metadata": map[string]any{"name": "test-obj"},
				"spec":     map[string]any{},
			},
		},
	}

	mod := moduleWith(t, obj)
	New(cfg, everyRule(cfg, mod), mod, errList).Lint(t.Context())
	errs := errList.GetErrors()
	assert.NotEmpty(t, errs, "Should report errors for missing labels and security context")

	var foundModule, foundHeritage, foundSecurityContext bool

	for _, e := range errs {
		if e.Text == "Object does not have the label \"module\"" {
			foundModule = true
		}

		if e.Text == "Object does not have the label \"heritage\"" {
			foundHeritage = true
		}

		if e.Text == "Object's SecurityContext is not defined" {
			foundSecurityContext = true
		}
	}

	assert.True(t, foundModule, "Should report missing 'module' label")
	assert.True(t, foundHeritage, "Should report missing 'heritage' label")
	assert.True(t, foundSecurityContext, "Should report missing SecurityContext")
}

func TestContainerLint_ContainersError(t *testing.T) {
	cfg := &pkg.ContainerLinterConfig{}
	errList := errors.NewLintRuleErrorsList()

	obj := storage.StoreObject{
		AbsPath: "test.yaml",
		Unstructured: unstructured.Unstructured{
			Object: map[string]any{
				"kind":     "UnknownKind",
				"metadata": map[string]any{"name": "test-obj"},
			},
		},
	}

	mod := moduleWith(t, obj)
	New(cfg, everyRule(cfg, mod), mod, errList).Lint(t.Context())
	assert.NotEmpty(t, errList.GetErrors(), "Error expected if GetAllContainers returns error")
}

func TestContainerLint_AllRules(t *testing.T) {
	cfg := &pkg.ContainerLinterConfig{}
	errList := errors.NewLintRuleErrorsList()

	obj := storage.StoreObject{
		AbsPath: "test.yaml",
		Unstructured: unstructured.Unstructured{
			Object: map[string]any{
				"kind":       "Deployment",
				"apiVersion": "apps/v1",
				"metadata": map[string]any{
					"name":      "test-deploy",
					"namespace": "test-ns",
					// no labels to trigger label rules
				},
				"spec": map[string]any{
					"template": map[string]any{
						"spec": map[string]any{
							"containers": []any{
								map[string]any{
									"name":  "c1",
									"image": "nginx:latest",
									"env": []any{
										map[string]any{"name": "FOO", "value": "1"},
										map[string]any{"name": "FOO", "value": "2"}, // duplicate env
									},
									"ports": []any{
										map[string]any{"containerPort": 80},
									},
									// no securityContext to trigger rule
								},
								map[string]any{
									"name":  "c1", // duplicate name
									"image": "nginx@sha256:1234567890abcdef",
								},
							},
							// no liveness/readiness probes
						},
					},
					// no revisionHistoryLimit, priorityClassName, dnsPolicy
				},
			},
		},
	}

	mod := moduleWith(t, obj)
	New(cfg, everyRule(cfg, mod), mod, errList).Lint(t.Context())
	errs := errList.GetErrors()

	var (
		foundModule, foundHeritage, foundNameDup, foundEnvDup, foundSecCtx, foundLiveness, foundReadiness bool
	)

	for _, e := range errs {
		if e.Text == "Object does not have the label \"module\"" {
			foundModule = true
		}

		if e.Text == "Object does not have the label \"heritage\"" {
			foundHeritage = true
		}

		if e.Text == "Duplicate container name" {
			foundNameDup = true
		}

		if e.Text == "Container has two env variables with same name" {
			foundEnvDup = true
		}

		if e.Text == "Object's SecurityContext is not defined" {
			foundSecCtx = true
		}

		if e.Text == "Container does not contain liveness-probe" {
			foundLiveness = true
		}

		if e.Text == "Container does not contain readiness-probe" {
			foundReadiness = true
		}
	}

	assert.True(t, foundModule, "Should report missing 'module' label")
	assert.True(t, foundHeritage, "Should report missing 'heritage' label")
	assert.True(t, foundNameDup, "Should report duplicate container name")
	assert.True(t, foundEnvDup, "Should report duplicate env var")
	assert.True(t, foundSecCtx, "Should report missing SecurityContext")
	assert.True(t, foundLiveness, "Should report missing liveness probe")
	assert.True(t, foundReadiness, "Should report missing readiness probe")
}
