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
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	HTTPRouteRedirectRuleName = "httproute-redirect"

	requestRedirectFilterType = "RequestRedirect"
	httpsScheme               = "https"
)

// HTTPRouteRedirectRule checks that each rendered ListenerSet's port 80 HTTP
// section for a host also served over HTTPS has a rendered HTTPRoute that
// targets that section, matches its hostname, and redirects it to HTTPS.
type HTTPRouteRedirectRule struct {
	pkg.RuleMeta

	excludeRules []pkg.HTTPRouteRedirectExclude
	module       pkg.Module
	errorList    *errors.LintRuleErrorsList
}

func NewHTTPRouteRedirectRule(excludeRules []pkg.HTTPRouteRedirectExclude, m pkg.Module, errorList *errors.LintRuleErrorsList) *HTTPRouteRedirectRule {
	return &HTTPRouteRedirectRule{
		RuleMeta: pkg.RuleMeta{
			Name: HTTPRouteRedirectRuleName,
		},
		excludeRules: excludeRules,
		module:       m,
		errorList:    errorList.WithRule(HTTPRouteRedirectRuleName),
	}
}

var _ pkg.Rule = (*HTTPRouteRedirectRule)(nil)

// enabled reports whether the (ListenerSet, section) pair is still checked, i.e.
// not silenced by any exclusion rule.
func (r *HTTPRouteRedirectRule) enabled(listenerSet, section string) bool {
	for i := range r.excludeRules {
		if !r.excludeRules[i].Enabled(listenerSet, section) {
			return false
		}
	}

	return true
}

func (r *HTTPRouteRedirectRule) Check(_ context.Context) {
	listenerSets := collectStoreObjectsByKind(r.module, ListenerSetKind)
	redirected := renderedHTTPSRedirectSections(r.module)
	reported := make(map[listenerSetRef]bool)

	for _, ls := range listenerSets {
		lsName := ls.Unstructured.GetName()
		lsNamespace := renderedObjectNamespace(ls.Unstructured.GetNamespace(), r.module)
		listeners := listenerSetListeners(ls)
		httpsHosts := httpsHostnames(listeners)

		for _, l := range listeners {
			// An HTTP-only host serves traffic itself and needs no redirect route.
			if !l.isHTTPRedirect() || !httpsHosts[l.hostname] || l.name == "" {
				continue
			}

			key := listenerSetRef{lsNamespace, lsName, l.name}
			if reported[key] || !r.enabled(lsName, l.name) {
				continue
			}

			if slices.ContainsFunc(redirected[key], func(hostname string) bool { return redirectHostnamesOverlap(l.hostname, hostname) }) {
				continue
			}

			reported[key] = true

			r.errorList.WithObjectID(ls.Identity()).
				WithFilePath(ls.GetPath()).
				WithValue(l.name).
				Errorf(
					"ListenerSet %q section %q is an HTTP (port 80) redirect listener for host %q, but no HTTPRoute redirects it to HTTPS; "+
						"add an HTTPRoute whose parentRef targets this ListenerSet section (name: %q, sectionName: %q), "+
						"whose hostnames match the listener, and which has a RequestRedirect filter to HTTPS (scheme: https).",
					lsName, l.name, l.hostname, lsName, l.name,
				)
		}
	}
}

// An omitted hostname matches any host. A wildcard covers a DNS suffix,
// including a more specific wildcard, but not the suffix's apex name.
func redirectHostnamesOverlap(a, b string) bool {
	return a == "" || b == "" || a == b ||
		strings.HasPrefix(a, "*.") && strings.HasSuffix(b, a[1:]) ||
		strings.HasPrefix(b, "*.") && strings.HasSuffix(a, b[1:])
}

func renderedHTTPSRedirectSections(m pkg.Module) map[listenerSetRef][]string {
	sections := make(map[listenerSetRef][]string)

	for _, route := range collectStoreObjectsByKind(m, HTTPRouteKind) {
		if !httpRouteHasHTTPSRedirect(route) {
			continue
		}

		hostnames, _, err := unstructured.NestedStringSlice(route.Unstructured.Object, "spec", "hostnames")
		if err != nil {
			continue
		}

		if len(hostnames) == 0 {
			hostnames = []string{""}
		}

		routeNamespace := route.Unstructured.GetNamespace()

		refs, _, _ := unstructured.NestedSlice(route.Unstructured.Object, "spec", "parentRefs")
		for _, ref := range refs {
			key, ok := parseListenerSetParentRef(ref, routeNamespace, m)
			if ok && key.section != "" {
				sections[key] = append(sections[key], hostnames...)
			}
		}
	}

	return sections
}

// httpRouteHasHTTPSRedirect reports whether the route has a rule with a
// RequestRedirect filter that redirects to HTTPS, i.e. sets scheme https. A filter
// that only sets port 443 does not: per the Gateway API spec an empty scheme keeps
// the scheme of the request, so a plain-HTTP request is sent to http://host:443/.
func httpRouteHasHTTPSRedirect(route storage.StoreObject) bool {
	rules, found, err := unstructured.NestedSlice(route.Unstructured.Object, "spec", "rules")
	if err != nil || !found {
		return false
	}

	for _, rule := range rules {
		ruleMap, ok := rule.(map[string]any)
		if !ok {
			continue
		}

		filters, ok := ruleMap["filters"].([]any)
		if !ok {
			continue
		}

		for _, filter := range filters {
			filterMap, ok := filter.(map[string]any)
			if !ok {
				continue
			}

			if mapString(filterMap, "type") != requestRedirectFilterType {
				continue
			}

			redirect, ok := filterMap["requestRedirect"].(map[string]any)
			if !ok {
				continue
			}

			if strings.EqualFold(mapString(redirect, "scheme"), httpsScheme) {
				return true
			}
		}
	}

	return false
}
