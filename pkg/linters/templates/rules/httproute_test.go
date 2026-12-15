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

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	companionRoute = `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: web-route
  labels: {app: web}
`
	companionListenerManifest = `apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: gateway
`
)

// renderedObject builds a storage object with a name, an app label and, for an
// HTTPRoute, parentRefs to the named ListenerSet.
func renderedObject(kind, name, app, parent string) storage.StoreObject {
	obj := map[string]any{
		"apiVersion": "v1",
		"kind":       kind,
		"metadata":   map[string]any{"name": name, "labels": map[string]any{"app": app}},
	}
	if parent != "" {
		obj["spec"] = map[string]any{"parentRefs": []any{map[string]any{"kind": ListenerSetKind, "name": parent}}}
	}

	return storage.StoreObject{Unstructured: unstructured.Unstructured{Object: obj}}
}

func TestHTTPRouteRule_CompanionMustRenderWithIngress(t *testing.T) {
	const path = "templates/ingress.yaml"

	files := map[string]string{
		path: `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: frontend
  {{- if .Values.legacy }}
  labels: {app: legacy-web}
  {{- else }}
  labels: {app: web}
  {{- end }}
`,
		"templates/route.yaml": "{{ if .Values.gateway }}\n" + companionRoute +
			"spec:\n  parentRefs: [{name: gateway}]\n{{ end }}\n",
		"templates/listener.yaml": companionListenerManifest,
	}

	for _, tc := range []struct {
		name   string
		routes int
	}{
		{"companion renders", 1},
		{"companion is not emitted", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := renderedTemplateTextModule(t, files, map[string]any{"gateway": tc.routes > 0, "legacy": false})
			ingresses := collectStoreObjectsByKind(m, IngressKind)
			require.Len(t, ingresses, 1)
			require.Len(t, collectStoreObjectsByKind(m, HTTPRouteKind), tc.routes)
			require.Len(t, collectStoreObjectsByKind(m, ListenerSetKind), 1)

			errs := errors.NewLintRuleErrorsList()
			NewHTTPRouteRule(nil, m, errs).Check(t.Context())
			found := errs.GetErrors()

			if tc.routes > 0 {
				require.Empty(t, found, "the unrendered legacy label must not produce a finding")
				return
			}

			require.Len(t, found, 1, "a route in source is not a rendered companion")
			require.Equal(t, ingresses[0].Identity(), found[0].ObjectID)
			require.Equal(t, path, found[0].FilePath)
			require.Contains(t, found[0].Text, `no HTTPRoute with a matching "app"="web"`)
		})
	}
}

func TestHTTPRouteRule_RequiresNonemptyApp(t *testing.T) {
	ingress := renderedObject(IngressKind, "frontend", "", "")
	route := renderedObject(HTTPRouteKind, "web-route", "", "gateway")
	listener := renderedObject(ListenerSetKind, "gateway", "", "")
	m := templateTextModule(t, nil, ingress, route, listener)

	errs := errors.NewLintRuleErrorsList()
	NewHTTPRouteRule(nil, m, errs).Check(t.Context())

	found := errs.GetErrors()
	require.Len(t, found, 1)
	require.Equal(t, ingress.Identity(), found[0].ObjectID)
}

func TestHTTPRouteRule_AnyMatchingRouteCanProvideCompanion(t *testing.T) {
	ingress := renderedObject(IngressKind, "frontend", "web", "")
	routes := []storage.StoreObject{
		renderedObject(HTTPRouteKind, "invalid", "web", "missing"),
		renderedObject(HTTPRouteKind, "valid", "web", "gateway"),
	}
	listenerSets := []storage.StoreObject{renderedObject(ListenerSetKind, "gateway", "", "")}

	errs := errors.NewLintRuleErrorsList()
	rule := NewHTTPRouteRule(nil, templateTextModule(t, nil), errs)
	rule.checkRenderedCompanion(ingress, routes, listenerSets)
	require.Empty(t, errs.GetErrors())
}

func TestHTTPRouteRules_ListenerSetParentRefs(t *testing.T) {
	namespace := func(ns string) string {
		if ns == "" {
			return ""
		}

		return "  namespace: " + ns + "\n"
	}

	for _, tc := range []struct {
		name, routeNS, listenerNS, refs string
		valid                           bool
	}{
		{"omitted kind and group", "public", "public", "[{name: gateway, sectionName: web-http}]", true},
		{"omitted route namespace defaults to release", "", "d8-my-module", "[{name: gateway, sectionName: web-http}]", true},
		{"omitted ListenerSet namespace defaults to release", "d8-my-module", "", "[{name: gateway, sectionName: web-http}]", true},
		{"same name in another namespace", "private", "public", "[{name: gateway, sectionName: web-http}]", false},
		{"explicit wrong namespace", "public", "public", "[{name: gateway, sectionName: web-http, namespace: private}]", false},
		{"explicit cross-namespace target", "private", "public", "[{name: gateway, sectionName: web-http, namespace: public, kind: ListenerSet, group: gateway.networking.k8s.io}]", true},
		{"explicit Gateway is not a ListenerSet", "public", "public", "[{name: gateway, sectionName: web-http, kind: Gateway}]", false},
		{"wrong API group", "public", "public", "[{name: gateway, sectionName: web-http, group: other.example.com}]", false},
		{"explicit core group is not an omitted group", "public", "public", `[{name: gateway, sectionName: web-http, group: ""}]`, false},
		{"empty kind is not omitted", "public", "public", `[{name: gateway, sectionName: web-http, kind: ""}]`, false},
		{"non-string kind is not omitted", "public", "public", "[{name: gateway, sectionName: web-http, kind: false}]", false},
		{"empty namespace is not omitted", "public", "public", `[{name: gateway, sectionName: web-http, namespace: ""}]`, false},
		{"non-string namespace is not omitted", "public", "public", "[{name: gateway, sectionName: web-http, namespace: false}]", false},
		{"one valid reference suffices", "public", "public", "[{name: gateway, sectionName: web-http, kind: Gateway}, {name: gateway, sectionName: web-http}]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := renderedTemplateTextModule(t, map[string]string{
				"templates/ingress.yaml": "apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata: {name: frontend, labels: {app: web}}\n",
				"templates/route.yaml":   companionRoute + namespace(tc.routeNS) + "spec:\n  parentRefs: " + tc.refs + "\n  rules:\n" + webRedirectRules,
				"templates/listener.yaml": companionListenerManifest + namespace(tc.listenerNS) +
					"spec:\n  listeners:\n" + webHTTPSListener + webHTTPListener,
			}, nil)

			want := 1
			if tc.valid {
				want = 0
			}

			companion := errors.NewLintRuleErrorsList()
			NewHTTPRouteRule(nil, m, companion).Check(t.Context())
			require.Len(t, companion.GetErrors(), want, HTTPRouteRuleName)

			redirect := errors.NewLintRuleErrorsList()
			NewHTTPRouteRedirectRule(nil, m, redirect).Check(t.Context())
			require.Len(t, redirect.GetErrors(), want, HTTPRouteRedirectRuleName)
		})
	}
}
