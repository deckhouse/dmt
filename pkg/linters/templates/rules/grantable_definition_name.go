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
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	GrantableDefinitionNameRuleName = "grantable-definition-name"

	grantableDefinitionKind  = "GrantableClusterResourceDefinition"
	grantableDefinitionGroup = "multitenancy.deckhouse.io"

	// valueBackedNameMaxLength keeps the name of a value-backed definition a DNS label.
	valueBackedNameMaxLength = 63
)

// valueBackedNameRe is the lowercase kebab-case a value-backed definition is named in.
var valueBackedNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// builtinClusterResourcePlurals maps "<group>/<Kind>" of cluster-scoped resources that no module
// CRD defines to their plural. The core group is the empty string, so its keys start with "/".
// Gateway API and external-snapshotter kinds are CRDs, but their names are fixed upstream, so they
// are listed here rather than reported as unverifiable.
var builtinClusterResourcePlurals = map[string]string{
	"/Namespace":        "namespaces",
	"/Node":             "nodes",
	"/PersistentVolume": "persistentvolumes",

	"admissionregistration.k8s.io/MutatingAdmissionPolicy":          "mutatingadmissionpolicies",
	"admissionregistration.k8s.io/MutatingAdmissionPolicyBinding":   "mutatingadmissionpolicybindings",
	"admissionregistration.k8s.io/MutatingWebhookConfiguration":     "mutatingwebhookconfigurations",
	"admissionregistration.k8s.io/ValidatingAdmissionPolicy":        "validatingadmissionpolicies",
	"admissionregistration.k8s.io/ValidatingAdmissionPolicyBinding": "validatingadmissionpolicybindings",
	"admissionregistration.k8s.io/ValidatingWebhookConfiguration":   "validatingwebhookconfigurations",
	"apiextensions.k8s.io/CustomResourceDefinition":                 "customresourcedefinitions",
	"apiregistration.k8s.io/APIService":                             "apiservices",
	"certificates.k8s.io/CertificateSigningRequest":                 "certificatesigningrequests",
	"flowcontrol.apiserver.k8s.io/FlowSchema":                       "flowschemas",
	"flowcontrol.apiserver.k8s.io/PriorityLevelConfiguration":       "prioritylevelconfigurations",
	"gateway.networking.k8s.io/GatewayClass":                        "gatewayclasses",
	"networking.k8s.io/IPAddress":                                   "ipaddresses",
	"networking.k8s.io/IngressClass":                                "ingressclasses",
	"networking.k8s.io/ServiceCIDR":                                 "servicecidrs",
	"node.k8s.io/RuntimeClass":                                      "runtimeclasses",
	"rbac.authorization.k8s.io/ClusterRole":                         "clusterroles",
	"rbac.authorization.k8s.io/ClusterRoleBinding":                  "clusterrolebindings",
	"resource.k8s.io/DeviceClass":                                   "deviceclasses",
	"scheduling.k8s.io/PriorityClass":                               "priorityclasses",
	"snapshot.storage.k8s.io/VolumeSnapshotClass":                   "volumesnapshotclasses",
	"snapshot.storage.k8s.io/VolumeSnapshotContent":                 "volumesnapshotcontents",
	"storage.k8s.io/CSIDriver":                                      "csidrivers",
	"storage.k8s.io/CSINode":                                        "csinodes",
	"storage.k8s.io/StorageClass":                                   "storageclasses",
	"storage.k8s.io/VolumeAttachment":                               "volumeattachments",
	"storage.k8s.io/VolumeAttributesClass":                          "volumeattributesclasses",
}

// GrantableDefinitionNameRule checks that a GrantableClusterResourceDefinition is named after the
// resource it grants (spec.grantedResource): its plural, or "<plural>.<apiGroup>" -- the CRD naming
// -- when the plural alone collides with a resource of another group. A built-in resource takes only
// the short plural; a CRD of the module whose plural a built-in resource takes, only the qualified
// one; any other CRD of the module, either. ClusterResourceGrantPolicy, AvailableClusterResource and
// the references address the definition by that name, so a definition named otherwise reads as a
// different resource. A value-backed definition has no resource to be named after: its name has to
// be lowercase kebab-case and not the plural of a cluster resource.
type GrantableDefinitionNameRule struct {
	pkg.RuleMeta
	pkg.StringRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewGrantableDefinitionNameRule(excludeRules []pkg.StringRuleExclude,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *GrantableDefinitionNameRule {
	return &GrantableDefinitionNameRule{
		RuleMeta: pkg.RuleMeta{
			Name: GrantableDefinitionNameRuleName,
		},
		StringRule: pkg.StringRule{
			ExcludeRules: excludeRules,
		},
		module:    m,
		errorList: errorList.WithRule(GrantableDefinitionNameRuleName),
	}
}

var _ pkg.Rule = (*GrantableDefinitionNameRule)(nil)

func (r *GrantableDefinitionNameRule) Check(_ context.Context) {
	var ownPlurals map[string]string // read on the first definition: most modules ship none

	for _, object := range r.module.GetStorage() {
		u := object.Unstructured
		if u.GetKind() != grantableDefinitionKind || u.GroupVersionKind().Group != grantableDefinitionGroup {
			continue
		}

		if !r.Enabled(u.GetName()) {
			continue
		}

		if ownPlurals == nil {
			ownPlurals = r.moduleCRDPlurals()
		}

		r.checkObject(object.Identity(), object.GetPath(), &u, ownPlurals)
	}
}

// builtinPluralOwners maps the plural of every built-in resource to its "<group>/<Kind>": a
// definition of another resource whose short name would read as one of these must carry its group.
var builtinPluralOwners = func() map[string]string {
	out := make(map[string]string, len(builtinClusterResourcePlurals))
	for key, plural := range builtinClusterResourcePlurals {
		out[plural] = key
	}

	return out
}()

// checkObject validates one definition against the plurals of the module's own CRDs.
func (r *GrantableDefinitionNameRule) checkObject(objectID, path string, u *unstructured.Unstructured, ownPlurals map[string]string) {
	name := u.GetName()

	kind, _, _ := unstructured.NestedString(u.Object, "spec", "grantedResource", "kind")
	if kind == "" {
		r.checkValueBacked(objectID, path, name, ownPlurals)

		return
	}

	group, _, _ := unstructured.NestedString(u.Object, "spec", "grantedResource", "apiGroup")
	key := group + "/" + kind

	errorList := r.errorList.WithObjectID(objectID).WithFilePath(path).WithValue(key)

	// A built-in resource owns its plural: the short form is the only one.
	if plural, ok := builtinClusterResourcePlurals[key]; ok {
		if name != plural {
			errorList.Errorf("Module %q: GrantableClusterResourceDefinition %q must be named %q: %s is a built-in "+
				"resource, its plural is unambiguous and takes no group suffix", r.module.GetName(), name, plural, key)
		}

		return
	}

	plural, ok := ownPlurals[key]
	if !ok {
		errorList.Warnf("Module %q: the name of GrantableClusterResourceDefinition %q cannot be verified: "+
			"%s is neither a CRD of the module nor a known Kubernetes resource, so its plural is unknown. "+
			"The name must be the plural of the granted resource", r.module.GetName(), name, key)

		return
	}

	qualified := plural + "." + group

	// The plural of the module's CRD is taken by a built-in resource: only the qualified form is unambiguous.
	if owner, clash := builtinPluralOwners[plural]; clash {
		if name != qualified {
			errorList.Errorf("Module %q: GrantableClusterResourceDefinition %q must be named %q: the plural %q of %s "+
				"is taken by the built-in resource %s, so the name must carry the group",
				r.module.GetName(), name, qualified, plural, key, owner)
		}

		return
	}

	// The qualified form stays valid: a collision with another module's resource is invisible here.
	if name != plural && name != qualified {
		errorList.Errorf("Module %q: GrantableClusterResourceDefinition %q must be named after the plural of %s: "+
			"expected %q, or %q if %q collides with a resource of another group",
			r.module.GetName(), name, key, plural, qualified, plural)
	}
}

// checkValueBacked validates a definition whose grantable names are values of a field, not objects
// of a resource: lowercase kebab-case, and not the plural of a cluster resource it would read as.
func (r *GrantableDefinitionNameRule) checkValueBacked(objectID, path, name string, ownPlurals map[string]string) {
	errorList := r.errorList.WithObjectID(objectID).WithFilePath(path)

	if len(name) > valueBackedNameMaxLength || !valueBackedNameRe.MatchString(name) {
		errorList.Errorf("Module %q: value-backed GrantableClusterResourceDefinition %q must be named in lowercase "+
			"kebab-case of at most %d characters", r.module.GetName(), name, valueBackedNameMaxLength)

		return
	}

	owner, clash := builtinPluralOwners[name]
	if !clash {
		for _, key := range slices.Sorted(maps.Keys(ownPlurals)) {
			if ownPlurals[key] == name {
				owner, clash = key, true

				break
			}
		}
	}

	if clash {
		errorList.WithValue(owner).Errorf("Module %q: value-backed GrantableClusterResourceDefinition %q must not be "+
			"named after the plural of the cluster resource %s: the name would read as that resource",
			r.module.GetName(), name, owner)
	}
}

// crdNamesDocument is the part of a CustomResourceDefinition the rule reads.
type crdNamesDocument struct {
	Kind string `json:"kind"`
	Spec struct {
		Group string `json:"group"`
		Names struct {
			Kind   string `json:"kind"`
			Plural string `json:"plural"`
		} `json:"names"`
	} `json:"spec"`
}

// moduleCRDPlurals returns the plurals of the CRDs the module defines, keyed by "<group>/<Kind>":
// the files under crds/ at any depth and the CRDs among the rendered objects. A document that does
// not parse is skipped: its kind then falls through to the unverifiable warning, and the openapi
// linter reports the broken CRD itself.
func (r *GrantableDefinitionNameRule) moduleCRDPlurals() map[string]string {
	out := map[string]string{}

	add := func(crd *crdNamesDocument) {
		if crd.Kind == "CustomResourceDefinition" && crd.Spec.Names.Kind != "" && crd.Spec.Names.Plural != "" {
			out[crd.Spec.Group+"/"+crd.Spec.Names.Kind] = crd.Spec.Names.Plural
		}
	}

	if modulePath := r.module.GetPath(); modulePath != "" {
		crdsPath := filepath.Join(modulePath, "crds")
		if fsutils.IsDir(crdsPath) {
			for _, file := range fsutils.GetFiles(crdsPath, true, fsutils.FilterFileByExtensions(".yaml", ".yml")) {
				if strings.HasPrefix(filepath.Base(file), "doc-ru-") {
					continue
				}

				data, err := os.ReadFile(file)
				if err != nil {
					continue
				}

				for _, doc := range fsutils.SplitManifests(string(data)) {
					var crd crdNamesDocument
					if err := yaml.Unmarshal([]byte(doc), &crd); err != nil {
						continue
					}

					add(&crd)
				}
			}
		}
	}

	for _, object := range r.module.GetStorage() {
		if object.Unstructured.GetKind() != "CustomResourceDefinition" {
			continue
		}

		var crd crdNamesDocument

		crd.Kind = "CustomResourceDefinition"
		crd.Spec.Group, _, _ = unstructured.NestedString(object.Unstructured.Object, "spec", "group")
		crd.Spec.Names.Kind, _, _ = unstructured.NestedString(object.Unstructured.Object, "spec", "names", "kind")
		crd.Spec.Names.Plural, _, _ = unstructured.NestedString(object.Unstructured.Object, "spec", "names", "plural")

		add(&crd)
	}

	return out
}
