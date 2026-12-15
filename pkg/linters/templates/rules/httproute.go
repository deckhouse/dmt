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
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	linterrors "github.com/deckhouse/dmt/pkg/errors"
)

const (
	HTTPRouteRuleName = "httproute-rules"
	IngressKind       = "Ingress"
	HTTPRouteKind     = "HTTPRoute"
	ListenerSetKind   = "ListenerSet"
	AppLabelKey       = "app"
	gatewayAPIGroup   = "gateway.networking.k8s.io"

	// networkTeamHint is appended to every finding so module authors know who
	// can help with the Ingress -> Gateway API migration and review the change.
	networkTeamHint = "If you need help with the Gateway API migration or a review, reach out to the network team in #dev-network."
)

type HTTPRouteRule struct {
	pkg.RuleMeta
	pkg.KindRule

	module    pkg.Module
	errorList *linterrors.LintRuleErrorsList
}

func NewHTTPRouteRule(excludeRules []pkg.KindRuleExclude, m pkg.Module, errorList *linterrors.LintRuleErrorsList) *HTTPRouteRule {
	return &HTTPRouteRule{
		RuleMeta: pkg.RuleMeta{
			Name: HTTPRouteRuleName,
		},
		KindRule: pkg.KindRule{
			ExcludeRules: excludeRules,
		},
		module:    m,
		errorList: errorList.WithRule(HTTPRouteRuleName),
	}
}

var _ pkg.Rule = (*HTTPRouteRule)(nil)

func (r *HTTPRouteRule) Check(_ context.Context) {
	md := r.module

	routesByApp := make(map[string][]storage.StoreObject)

	for _, route := range collectStoreObjectsByKind(md, HTTPRouteKind) {
		if app := route.Unstructured.GetLabels()[AppLabelKey]; app != "" {
			routesByApp[app] = append(routesByApp[app], route)
		}
	}

	listenerSets := collectStoreObjectsByKind(md, ListenerSetKind)

	for _, object := range md.GetStorage() {
		if object.Unstructured.GetKind() != IngressKind {
			continue
		}

		name := object.Unstructured.GetName()
		if !r.Enabled(IngressKind, name) {
			continue
		}

		app := object.Unstructured.GetLabels()[AppLabelKey]
		r.checkRenderedCompanion(object, routesByApp[app], listenerSets)
	}
}

func collectStoreObjectsByKind(md pkg.Module, kind string) []storage.StoreObject {
	var objects []storage.StoreObject

	for _, object := range md.GetStorage() {
		if object.Unstructured.GetKind() == kind {
			objects = append(objects, object)
		}
	}

	return objects
}

// Report against the Ingress when there is no matching route, or against a
// matching route when none references a ListenerSet in the same render.
func (r *HTTPRouteRule) checkRenderedCompanion(ingress storage.StoreObject, routes, listenerSets []storage.StoreObject) {
	ingressName := ingress.Unstructured.GetName()
	if len(routes) == 0 {
		r.errorList.WithObjectID(ingress.Identity()).WithFilePath(ingress.GetPath()).Errorf(
			"Ingress %q ships in this module, but the corresponding Gateway API resources are missing: "+
				"no HTTPRoute with a matching %q=%q label was found. "+
				"Every Ingress must be accompanied by a Gateway API HTTPRoute (referencing a ListenerSet) so the module is ready for the Ingress -> Gateway API migration. %s",
			ingressName, AppLabelKey, ingress.Unstructured.GetLabels()[AppLabelKey], networkTeamHint,
		)

		return
	}

	var (
		invalid storage.StoreObject
		reason  error
	)

	for _, route := range routes {
		err := validateHTTPRouteParentRefs(route, listenerSets, r.module)
		if err == nil {
			return
		}

		if reason == nil || route.Identity() < invalid.Identity() {
			invalid, reason = route, err
		}
	}

	r.errorList.WithObjectID(invalid.Identity()).WithFilePath(invalid.GetPath()).Errorf(
		"HTTPRoute %q does not yet provide a valid Gateway API replacement for Ingress %q: %v. %s",
		invalid.Unstructured.GetName(), ingressName, reason, networkTeamHint,
	)
}

func validateHTTPRouteParentRefs(
	route storage.StoreObject,
	listenerSets []storage.StoreObject,
	m pkg.Module,
) error {
	parentRefs, found, err := unstructured.NestedSlice(route.Unstructured.Object, "spec", "parentRefs")
	if err != nil {
		return fmt.Errorf("cannot read spec.parentRefs: %w", err)
	}

	if !found || len(parentRefs) == 0 {
		return errors.New("spec.parentRefs is empty, so it does not reference a ListenerSet defined in the module templates")
	}

	routeNamespace := route.Unstructured.GetNamespace()
	for _, parent := range parentRefs {
		ref, ok := parseListenerSetParentRef(parent, routeNamespace, m)
		if !ok {
			continue
		}

		for _, listenerSet := range listenerSets {
			if listenerSet.Unstructured.GetName() == ref.name && renderedObjectNamespace(listenerSet.Unstructured.GetNamespace(), m) == ref.namespace {
				return nil
			}
		}
	}

	return errors.New("none of the spec.parentRefs reference a ListenerSet defined in the module templates")
}

type listenerSetRef struct {
	namespace, name, section string
}

func parseListenerSetParentRef(raw any, routeNamespace string, m pkg.Module) (listenerSetRef, bool) {
	parent, ok := raw.(map[string]any)
	if !ok {
		return listenerSetRef{}, false
	}

	name := mapString(parent, "name")
	if name == "" {
		return listenerSetRef{}, false
	}

	// Deckhouse accepts omitted kind and group for a ListenerSet reference,
	// but explicit values must identify that resource (an empty group is core).
	if kind, explicit := parent["kind"]; explicit && kind != ListenerSetKind {
		return listenerSetRef{}, false
	}

	if group, explicit := parent["group"]; explicit && group != gatewayAPIGroup {
		return listenerSetRef{}, false
	}

	namespace := routeNamespace
	if value, explicit := parent["namespace"]; explicit {
		namespace, ok = value.(string)
		if !ok || namespace == "" {
			return listenerSetRef{}, false
		}
	}

	return listenerSetRef{renderedObjectNamespace(namespace, m), name, mapString(parent, "sectionName")}, true
}

func renderedObjectNamespace(ns string, m pkg.Module) string {
	if ns == "" {
		return m.GetNamespace()
	}

	return ns
}
