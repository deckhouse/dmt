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

package inventory

import (
	"os"
	"path/filepath"
	"strings"

	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/internal/modules"
	"github.com/deckhouse/dmt/internal/modules/render"
)

func (c *Collector) readScopes(root string) {
	for _, path := range fsutils.GetFiles(filepath.Join(root, "crds"), true, func(_, path string) bool {
		name := filepath.Base(path)
		return (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")) && !strings.HasSuffix(name, "-tests.yaml") && !strings.HasPrefix(name, "doc-ru-")
	}) {
		data, err := os.ReadFile(path)
		if err != nil {
			c.diagnostics["cannot read "+fsutils.Rel(root, path)] = true
			continue
		}

		for _, doc := range fsutils.SplitManifests(string(data)) {
			var crd fields
			if yaml.Unmarshal([]byte(doc), &crd) != nil {
				c.diagnostics["cannot parse "+fsutils.Rel(root, path)] = true
				continue
			}

			if crd["kind"] == "CustomResourceDefinition" {
				c.registerScope(crd)
			}
		}
	}
}

func (c *Collector) registerScope(crd fields) {
	spec := object(crd["spec"])
	group, _ := spec["group"].(string)
	kind, _ := object(spec["names"])["kind"].(string)

	scope, _ := spec["scope"].(string)
	if group != "" && kind != "" && (scope == "Cluster" || scope == "Namespaced") {
		c.scopes[group+"/"+kind] = scope
	}
}

func (c *Collector) reference(o render.Object) fields {
	ref := fields{"kind": o.GetKind(), "apiVersion": o.GetAPIVersion(), "name": o.GetName(), "namespace": c.namespaceFor(o)}
	if o.GetName() == "" && o.GetGenerateName() != "" {
		ref["generateName"] = o.GetGenerateName()
	}

	return ref
}

func (c *Collector) namespaceFor(o render.Object) any {
	if ns := o.GetNamespace(); ns != "" {
		return ns
	}

	gvk := o.GroupVersionKind()

	key := gvk.Group + "/" + gvk.Kind
	switch c.scopes[key] {
	case "Cluster":
		return ""
	case "Namespaced":
		return c.namespace
	}

	if scheme.Scheme.Recognizes(gvk) {
		if modules.IsClusterScopedKind(gvk.Kind) {
			return ""
		}

		return c.namespace
	}

	switch key {
	case "security.deckhouse.io/PodSecurityEventShipper", "deckhouse.io/PodMetric", "autoscaling.k8s.io/VerticalPodAutoscaler", "deckhouse.io/SecurityPolicyException", "deckhouse.io/DexAuthenticator",
		"gateway.networking.k8s.io/ListenerSet", "monitoring.coreos.com/PrometheusRule", "gateway.networking.k8s.io/HTTPRoute", "cilium.io/CiliumNetworkPolicy", "cert-manager.io/Certificate", "cert-manager.io/Issuer":
		return c.namespace
	case "snapshot.storage.k8s.io/VolumeSnapshotClass", "deckhouse.io/ValidationWebhook", "deckhouse.io/ConversionWebhook", "deckhouse.io/NodeGroupConfiguration", "deckhouse.io/ModuleSource", "deckhouse.io/PackageRepository",
		"security.deckhouse.io/ClusterSecurityEventShipper", "security.deckhouse.io/SecurityEventDefinition",
		"multitenancy.deckhouse.io/GrantableClusterResourceDefinition", "multitenancy.deckhouse.io/GrantableClusterResourceReference",
		"deckhouse.io/GrafanaDashboardDefinition", "observability.deckhouse.io/ClusterObservabilityPropagatedDashboard",
		"observability.deckhouse.io/ClusterObservabilityDashboard", "observability.deckhouse.io/ClusterObservabilityMetricsRulesGroup", "observability.deckhouse.io/ClusterObservabilityPropagatedMetricsRulesGroup", "cilium.io/CiliumClusterwideNetworkPolicy", "cert-manager.io/ClusterIssuer", "apiextensions.k8s.io/CustomResourceDefinition", "apiregistration.k8s.io/APIService":
		return ""
	}

	c.diagnostics["unknown scope for "+key] = true

	return nil
}
