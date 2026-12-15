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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func httpRouteObject(name string, parentRefs, rules []map[string]any) storage.StoreObject {
	u := unstructured.Unstructured{}
	u.SetKind(HTTPRouteKind)
	u.SetName(name)
	u.SetNamespace(testLSNamespace)

	if parentRefs != nil {
		_ = unstructured.SetNestedSlice(u.Object, toAnySlice(parentRefs), "spec", "parentRefs")
	}

	if rules != nil {
		_ = unstructured.SetNestedSlice(u.Object, toAnySlice(rules), "spec", "rules")
	}

	return storage.StoreObject{Unstructured: u, AbsPath: "/test/" + name + ".yaml"}
}

func listenerSetParentRef(sectionName string) map[string]any {
	return map[string]any{
		"group":       "gateway.networking.k8s.io",
		"kind":        ListenerSetKind,
		"name":        testLSName,
		"namespace":   testLSNamespace,
		"sectionName": sectionName,
	}
}

func redirectRule(scheme string, port int64) map[string]any {
	requestRedirect := map[string]any{"statusCode": int64(301)}
	if scheme != "" {
		requestRedirect["scheme"] = scheme
	}

	if port != 0 {
		requestRedirect["port"] = port
	}

	return map[string]any{
		"filters": []any{
			map[string]any{"type": requestRedirectFilterType, "requestRedirect": requestRedirect},
		},
	}
}

// redirectListenerSet is a ListenerSet with one HTTPS host and its port 80 redirect
// section (istio-redirect), the shape both redirect rules expect.
func redirectListenerSet() storage.StoreObject {
	return listenerSetObject([]map[string]any{
		httpsListener("istio", "grafana.example.com"),
		httpRedirectListener("istio-redirect", "grafana.example.com"),
	})
}

func runHTTPRouteRedirectRule(t *testing.T, exclude []pkg.HTTPRouteRedirectExclude, objects ...storage.StoreObject) *errors.LintRuleErrorsList {
	t.Helper()

	mod := templateTextModule(t, nil, objects...)

	errorList := errors.NewLintRuleErrorsList()
	NewHTTPRouteRedirectRule(exclude, mod, errorList).Check(t.Context())

	return errorList
}

func TestHTTPRouteRedirectRule_MissingRedirectRoute(t *testing.T) {
	assert.True(t, runHTTPRouteRedirectRule(t, nil, redirectListenerSet()).ContainsErrors())
}

func TestHTTPRouteRedirectRule_RouteTargetsWrongSection(t *testing.T) {
	route := httpRouteObject("kiali-redirect",
		[]map[string]any{listenerSetParentRef("some-other-section")},
		[]map[string]any{redirectRule(httpsScheme, 0)},
	)

	assert.True(t, runHTTPRouteRedirectRule(t, nil, redirectListenerSet(), route).ContainsErrors())
}

func TestHTTPRouteRedirectRule_RenderedSchemeBelongsToFilter(t *testing.T) {
	rule := map[string]any{"filters": []any{
		map[string]any{"type": requestRedirectFilterType, "requestRedirect": map[string]any{"port": int64(443)}},
		map[string]any{"type": "URLRewrite", "requestRedirect": map[string]any{"scheme": "https"}},
	}}
	route := httpRouteObject("redirect", []map[string]any{listenerSetParentRef("istio-redirect")}, []map[string]any{rule})
	assert.Len(t, runHTTPRouteRedirectRule(t, nil, redirectListenerSet(), route).GetErrors(), 1)
}

func TestHTTPRouteRedirectRule_RedirectByPort443WithoutScheme(t *testing.T) {
	// Without a scheme the redirect keeps the scheme of the request: a plain-HTTP
	// request is sent to http://host:443/, which is not a redirect to HTTPS.
	route := httpRouteObject("kiali-redirect",
		[]map[string]any{listenerSetParentRef("istio-redirect")},
		[]map[string]any{redirectRule("", 443)},
	)

	assert.True(t, runHTTPRouteRedirectRule(t, nil, redirectListenerSet(), route).ContainsErrors())
}

func TestHTTPRouteRedirectRule_RedirectBySchemeAndPort443(t *testing.T) {
	route := httpRouteObject("kiali-redirect",
		[]map[string]any{listenerSetParentRef("istio-redirect")},
		[]map[string]any{redirectRule("https", 443)},
	)

	assert.False(t, runHTTPRouteRedirectRule(t, nil, redirectListenerSet(), route).ContainsErrors())
}

func TestHTTPRouteRedirectRule_HTTPOnlyHostNeedsNoRedirect(t *testing.T) {
	// A plain HTTP host (no HTTPS listener) uses its port 80 listener to serve, not
	// to redirect, so no redirecting HTTPRoute is required.
	ls := listenerSetObject([]map[string]any{
		httpRedirectListener("istio", "plain.example.com"),
	})

	assert.False(t, runHTTPRouteRedirectRule(t, nil, ls).ContainsErrors())
}

func TestHTTPRouteRedirectRule_ExcludedWholeListenerSet(t *testing.T) {
	// Section wildcard silences every redirect section of the ListenerSet.
	exclude := []pkg.HTTPRouteRedirectExclude{{ListenerSet: "istio"}}

	assert.False(t, runHTTPRouteRedirectRule(t, exclude, redirectListenerSet()).ContainsErrors())
}

func TestHTTPRouteRedirectRule_ExcludedSingleSection(t *testing.T) {
	exclude := []pkg.HTTPRouteRedirectExclude{{ListenerSet: "istio", Section: "istio-redirect"}}

	assert.False(t, runHTTPRouteRedirectRule(t, exclude, redirectListenerSet()).ContainsErrors())
}

func TestHTTPRouteRedirectRule_ExcludedSectionKeepsOthersChecked(t *testing.T) {
	// Two redirect sections; excluding one must leave the other flagged.
	ls := listenerSetObject([]map[string]any{
		httpsListener("istio", "grafana.example.com"),
		httpRedirectListener("istio-redirect", "grafana.example.com"),
		httpsListener("api-proxy", "api.example.com"),
		httpRedirectListener("api-proxy-redirect", "api.example.com"),
	})

	exclude := []pkg.HTTPRouteRedirectExclude{{Section: "istio-redirect"}}
	errorList := runHTTPRouteRedirectRule(t, exclude, ls)
	found := errorList.GetErrors()
	require.Len(t, found, 1)
	assert.Equal(t, "api-proxy-redirect", found[0].ObjectValue)
}

const webRouteHeader = `apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: web-http
spec:
  parentRefs:
    - group: gateway.networking.k8s.io
      kind: ListenerSet
      name: web
      sectionName: web-http
  rules:
`

const webRedirectRules = `    - filters:
        - type: RequestRedirect
          requestRedirect: {scheme: https, statusCode: 301}
`

func TestHTTPRouteRedirectRule_ConditionalRedirectOrServingRules(t *testing.T) {
	const path = "templates/web.yaml"

	files := map[string]string{
		path: webListenerSetHeader + webHTTPSListener + webHTTPListener,
		"templates/route.yaml": webRouteHeader + "{{- if .Values.redirect }}\n" + webRedirectRules +
			"{{- else }}\n    - backendRefs: [{name: web, port: 8080}]\n{{- end }}\n",
	}

	for _, tc := range []struct {
		name     string
		redirect bool
	}{
		{"HTTPS redirect", true},
		{"serving route", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := renderedTemplateTextModule(t, files, map[string]any{"redirect": tc.redirect})
			sets := collectStoreObjectsByKind(mod, ListenerSetKind)
			require.Len(t, sets, 1)
			require.Len(t, listenerSetListeners(sets[0]), 2)
			require.Len(t, collectStoreObjectsByKind(mod, HTTPRouteKind), 1)

			errs := errors.NewLintRuleErrorsList()
			NewHTTPRouteRedirectRule(nil, mod, errs).Check(t.Context())
			found := errs.GetErrors()

			if tc.redirect {
				require.Empty(t, found, "the unrendered serving arm must not produce a finding")
				return
			}

			require.Len(t, found, 1, "the unrendered redirect arm must not satisfy the check")
			require.Equal(t, sets[0].Identity(), found[0].ObjectID)
			require.Equal(t, path, found[0].FilePath)
			require.Equal(t, "web-http", found[0].ObjectValue)
		})
	}
}

func TestHTTPRouteRedirectRule_RequiresMatchingHostname(t *testing.T) {
	const path = "templates/web.yaml"

	route := strings.Replace(webRouteHeader, "  rules:\n", "  hostnames: [{{ .Values.routeHost | quote }}]\n  rules:\n", 1)
	files := map[string]string{
		path:                   webListenerSetHeader + webHTTPSListener + webHTTPListener,
		"templates/route.yaml": route + webRedirectRules,
	}

	for _, tc := range []struct {
		name, host string
		wantCount  int
	}{
		{"exact match", "web.example.com", 0},
		{"wildcard match", "*.example.com", 0},
		{"disjoint hostname", "other.example.com", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mod := renderedTemplateTextModule(t, files, map[string]any{"routeHost": tc.host})
			sets := collectStoreObjectsByKind(mod, ListenerSetKind)
			routes := collectStoreObjectsByKind(mod, HTTPRouteKind)

			require.Len(t, sets, 1)
			require.Len(t, routes, 1)
			hostnames, ok, err := unstructured.NestedStringSlice(routes[0].Unstructured.Object, "spec", "hostnames")
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, []string{tc.host}, hostnames)

			errs := errors.NewLintRuleErrorsList()
			NewHTTPRouteRedirectRule(nil, mod, errs).Check(t.Context())
			findings := errs.GetErrors()
			require.Len(t, findings, tc.wantCount)

			if tc.wantCount > 0 {
				require.Equal(t, path, findings[0].FilePath)
				require.Equal(t, sets[0].Identity(), findings[0].ObjectID)
				require.Equal(t, "web-http", findings[0].ObjectValue)
			}
		})
	}
}

func TestHTTPRouteRedirectRule_IgnoresUnrenderedListenerSet(t *testing.T) {
	files := map[string]string{"templates/web.yaml": "{{ if .Values.expose }}\n" +
		webListenerSetHeader + webHTTPSListener + webHTTPListener + "{{ end }}\n"}
	mod := renderedTemplateTextModule(t, files, map[string]any{"expose": false})
	require.Empty(t, collectStoreObjectsByKind(mod, ListenerSetKind))

	errs := errors.NewLintRuleErrorsList()
	NewHTTPRouteRedirectRule(nil, mod, errs).Check(t.Context())
	require.Empty(t, errs.GetErrors())
}
