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

package render

// ExtraAPIVersions are the API versions dmt adds on top of Helm's defaults so
// templates gating on them (VPA, cert-manager, Gateway API, SecurityPolicyException,
// multitenancy-manager grantable cluster resources)
// render offline. Pass the result to Render via Options.ExtraAPIVersions.
func ExtraAPIVersions() []string {
	return []string{
		"autoscaling.k8s.io/v1/VerticalPodAutoscaler",
		"cert-manager.io/v1",
		"deckhouse.io/v1alpha1/SecurityPolicyException",
		"gateway.networking.k8s.io/v1/Gateway",
		"gateway.networking.k8s.io/v1/HTTPRoute",
		"gateway.networking.k8s.io/v1/ListenerSet",
		"multitenancy.deckhouse.io/v1alpha1/GrantableClusterResourceDefinition",
		"multitenancy.deckhouse.io/v1alpha1/GrantableClusterResourceReference",
	}
}
