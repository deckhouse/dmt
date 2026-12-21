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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
	"github.com/deckhouse/dmt/pkg/linters/rbac/rules/rbaccontract"
	"github.com/deckhouse/dmt/pkg/linters/rbac/rules/rbacyaml"
)

const (
	ContractRuleName = "contract"

	// rbacv2TemplatesDir is the directory whose rendered ClusterRoles the contract applies to --
	// the same population the platform test in deckhouse/testing/rbacv2 walks. The compatibility
	// aliases in templates/rbacv2-compat/ keep the pre-1.78 names on purpose and are outside it.
	rbacv2TemplatesDir = "templates/rbacv2/"

	// dictRoleName is a standalone helper role bound by the handle_dict_bindings hook; it lives
	// outside the role/capability framework and carries no kind/scope labels.
	dictRoleName = "d8:dict"
)

var (
	aggregateLabelRe = regexp.MustCompile(`^rbac\.deckhouse\.io/aggregate-to-([a-z0-9-]+)-as$`)

	roleNameRe = map[string]*regexp.Regexp{
		"system":    regexp.MustCompile(`^d8:system:([a-z]+)$`),
		"subsystem": regexp.MustCompile(`^d8:subsystem:([a-z0-9-]+):([a-z]+)$`),
		"namespace": regexp.MustCompile(`^d8:namespace:([a-z]+)$`),
		"project":   regexp.MustCompile(`^d8:project:([a-z]+)$`),
	}

	capabilityNamePrefix = map[string]string{
		"system":    rbaccontract.SystemCapabilityPrefix,
		"subsystem": "d8:subsystem-capability:",
		"namespace": rbaccontract.NamespaceCapabilityPrefix,
		"project":   "d8:project-capability:",
	}

	// validScopes follows roleNameRe: one table decides which scopes exist.
	validScopes = []string{"namespace", "project", "subsystem", "system"}
)

// ContractRule checks the rendered RBACv2 ClusterRoles of a module against the platform's label
// and naming contract -- the first part of deckhouse/testing/rbacv2/rbacv2_templates_validation_test.go,
// and the module.yaml subsystems of TestRBACv2ModuleSubsystemsValidation in
// rbacv2_legacy_aliases_test.go -- so that a module outside the platform repository is held to the
// same contract. It works on rendered objects, not template text, and needs no rbac.yaml.
//
// One extension holds for a module outside the deckhouse tree only: a subsystem of the module's
// own, declared in module.yaml and backed by its rendered d8:subsystem:<name>:<level> roles. The
// platform test keeps the closed list of the eight DKP subsystems for an in-tree module.
//
// One check is new here: a cluster-scoped resource inside a namespace capability. Such a rule
// grants nothing through the RoleBinding the capability is bound with. It is reported as a
// warning: three in-tree modules carry such rules today, and it becomes an error once they are
// fixed. The scope of a resource is known from the module's CRDs or from its rbac.yaml entry;
// a resource the run knows nothing about is not judged.
//
// What stays in the platform test on purpose: the levels of sensitive capabilities and the
// closure of aggregation across two modules (rbacv2_capability_levels_test.go), and the global
// uniqueness of the capability marker -- a rule sees one module.
type ContractRule struct {
	pkg.RuleMeta
	pkg.KindRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

var _ pkg.Rule = (*ContractRule)(nil)

func NewContractRule(excludeRules []pkg.KindRuleExclude, m pkg.Module, errorList *errors.LintRuleErrorsList) *ContractRule {
	return &ContractRule{
		RuleMeta:  pkg.RuleMeta{Name: ContractRuleName},
		KindRule:  pkg.KindRule{ExcludeRules: excludeRules},
		module:    m,
		errorList: errorList.WithRule(ContractRuleName),
	}
}

func (r *ContractRule) Check(ctx context.Context) {
	scopes := r.resourceScopes(ctx)

	// A module.yaml that does not parse is the module linter's finding, and gives none.
	meta, metaErr := readModuleMetadata(r.module.GetPath())
	if metaErr != nil {
		meta = moduleMetadata{}
	}

	own, unrendered := splitSubsystems(meta.Subsystems, renderedSubsystems(r.module))

	for _, s := range unrendered {
		if replacement, ok := rbaccontract.ReplacementOf(s); ok {
			r.errorList.WithFilePath("module.yaml").
				Errorf("module.yaml subsystems: %q is a subsystem of the legacy scheme, which the role model replaced with %q; declare the module's subsystem of the role model (%s)",
					s, replacement, strings.Join(rbaccontract.Subsystems, ", "))

			continue
		}

		r.errorList.WithFilePath("module.yaml").
			Errorf("module.yaml subsystems: %q is not a subsystem of the role model (%s), and the module renders no d8:subsystem:%s:<level> role for it; a subsystem of the module's own needs its roles",
				s, strings.Join(rbaccontract.Subsystems, ", "), s)
	}

	// Sorted for a deterministic order of findings across runs and render variants.
	objects := make([]storage.StoreObject, 0)

	for _, object := range r.module.GetStorage() {
		if object.Unstructured.GetKind() != "ClusterRole" || !strings.HasPrefix(object.ShortPath(), rbacv2TemplatesDir) {
			continue
		}

		if !r.Enabled(object.Unstructured.GetKind(), object.Unstructured.GetName()) {
			continue
		}

		objects = append(objects, object)
	}

	sort.Slice(objects, func(i, j int) bool { return objects[i].Unstructured.GetName() < objects[j].Unstructured.GetName() })

	if metaErr == nil {
		r.checkModuleSubsystems(objects, meta.Subsystems, own)
	}

	// Two capabilities with one marker are indistinguishable to the console and to everything that
	// selects a capability by it.
	markers := map[string]string{}

	for _, object := range objects {
		marker := object.Unstructured.GetLabels()[rbaccontract.LabelCapability]
		if marker == "" {
			continue
		}

		if first, dup := markers[marker]; dup {
			r.errorList.WithObjectID(object.Identity()).WithFilePath(object.ShortPath()).
				Errorf("capability marker %q is also carried by %s; every capability of the module needs its own", marker, first)

			continue
		}

		markers[marker] = object.Unstructured.GetName()
	}

	for _, object := range objects {
		errorList := r.errorList.WithObjectID(object.Identity()).WithFilePath(object.ShortPath())

		role := new(rbacv1.ClusterRole)
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Unstructured.UnstructuredContent(), role); err != nil {
			errorList.Errorf("cannot convert the object to a ClusterRole: %v", err)
			continue
		}

		// An object of the scheme before 1.78 is not held to the contract check by check -- every
		// one of them would fail, and the finding that matters is "migrate". A module that serves
		// both models renders the legacy object only when the values say the cluster is below 1.78
		// (rbacv2-migrate-module.sh gates the template), and that is not a finding at all.
		if kind := role.Labels[rbaccontract.LabelKind]; rbaccontract.IsLegacyKind(kind) {
			if !templateHasGate(r.module.GetPath(), object.ShortPath()) {
				errorList.Errorf("ClusterRole %q is of the legacy RBACv2 scheme (%s: %s, the manage/use model before DKP 1.78); migrate the module with rbacv2-migrate-module.sh from modules/140-user-authz/docs/internal/ of the deckhouse repository, or describe it in %s and run `%s`",
					role.Name, rbaccontract.LabelKind, kind, rbacyaml.Filename, FixCommand)
			}

			continue
		}

		checkContract(role, r.module.GetName(), own, scopes, errorList)
	}
}

// checkModuleSubsystems holds the module.yaml subsystems to the lineages the module's system
// capabilities carry, as TestRBACv2ModuleSubsystemsValidation in deckhouse/testing/rbacv2 does: the
// documentation and the console read module.yaml, the aggregation controller reads the labels, and
// nothing else ties the two together. The two sets must be equal, the system lineage left out. A
// module that renders no system capability is not judged, as the platform test skips a module
// without manage templates.
//
// Each side leaves out what another finding already names: a module.yaml subsystem that is neither
// the platform's nor the module's own (unrendered, or of the legacy scheme), the namespace and project
// lineages (a system capability must not carry them, checkCapability), and a lineage that is no
// subsystem of either (an unknown lineage, the legacy ones among them). A subsystem of the module's
// own is compared as any other.
func (r *ContractRule) checkModuleSubsystems(objects []storage.StoreObject, declared []string, own map[string]bool) {
	isSubsystem := func(name string) bool {
		if name == rbaccontract.LineageNamespace || name == rbaccontract.LineageProject {
			return false
		}

		return rbaccontract.IsSubsystem(name) || own[name]
	}

	carried := map[string]bool{}
	capabilities := 0

	for _, object := range objects {
		labels := object.Unstructured.GetLabels()
		if labels[rbaccontract.LabelKind] != rbaccontract.KindCapability || labels[rbaccontract.LabelScope] != "system" {
			continue
		}

		capabilities++

		for key := range labels {
			if m := aggregateLabelRe.FindStringSubmatch(key); m != nil && m[1] != rbaccontract.LineageSystem && isSubsystem(m[1]) {
				carried[m[1]] = true
			}
		}
	}

	if capabilities == 0 {
		return
	}

	known := map[string]bool{}

	for _, s := range declared {
		if isSubsystem(s) {
			known[s] = true
		}
	}

	var missing, extra []string

	for _, s := range slices.Sorted(maps.Keys(carried)) {
		if !known[s] {
			missing = append(missing, s)
		}
	}

	for _, s := range slices.Sorted(maps.Keys(known)) {
		if !carried[s] {
			extra = append(extra, s)
		}
	}

	if len(missing) == 0 && len(extra) == 0 {
		return
	}

	var advice []string

	if len(missing) > 0 {
		advice = append(advice, fmt.Sprintf("declare %s in module.yaml subsystems", strings.Join(missing, ", ")))
	}

	if len(extra) > 0 {
		pronoun := "it"
		if len(extra) > 1 {
			pronoun = "them"
		}

		advice = append(advice, fmt.Sprintf("aggregate the system capabilities into %s (with %s, `%s` does) or remove %s from module.yaml subsystems",
			strings.Join(extra, ", "), rbacyaml.Filename, FixCommand, pronoun))
	}

	r.errorList.WithFilePath("module.yaml").
		Errorf("module.yaml subsystems: declares [%s], but the system capabilities aggregate into [%s]; the two must be the same set, as testing/rbacv2 in deckhouse requires (the documentation and the console read module.yaml, the aggregation controller the labels): %s",
			strings.Join(slices.Sorted(maps.Keys(known)), ", "), strings.Join(slices.Sorted(maps.Keys(carried)), ", "), strings.Join(advice, "; "))
}

// splitSubsystems sorts the non-platform subsystems of module.yaml into those the render backs with
// roles (own: a module may ship a subsystem of its own, with its d8:subsystem:<name>:<level> roles
// and the capabilities that aggregate into it) and the rest (unrendered, sorted and without
// duplicates: a typo, or a subsystem with no role to aggregate into). A subsystem of the legacy
// scheme is never the module's own, even when the render holds a role for it: the role model
// replaced it with one of its own subsystems.
func splitSubsystems(declared []string, rendered map[string]bool) (map[string]bool, []string) {
	own := map[string]bool{}

	var unrendered []string

	for _, s := range declared {
		_, legacy := rbaccontract.ReplacementOf(s)

		switch {
		case rbaccontract.IsSubsystem(s):
		case rendered[s] && !legacy:
			own[s] = true
		default:
			unrendered = append(unrendered, s)
		}
	}

	slices.Sort(unrendered)

	return own, slices.Compact(unrendered)
}

// renderedSubsystems are the subsystems the module renders a d8:subsystem:<name>:<level> ClusterRole
// for, labelled as the module's own.
func renderedSubsystems(m pkg.Module) map[string]bool {
	rendered := map[string]bool{}

	for _, object := range m.GetStorage() {
		if object.Unstructured.GetKind() != "ClusterRole" || object.Unstructured.GetLabels()[rbaccontract.LabelModule] != m.GetName() {
			continue
		}

		if match := roleNameRe["subsystem"].FindStringSubmatch(object.Unstructured.GetName()); match != nil {
			rendered[match[1]] = true
		}
	}

	return rendered
}

// knownSubsystems keeps the module.yaml subsystems the role model or the module's render backs, in
// module.yaml order: the list the declaration is validated against and the objects are derived from.
// An unrendered one is reported by the contract rule and must not reach a generated label.
func knownSubsystems(m pkg.Module, declared []string) []string {
	own, _ := splitSubsystems(declared, renderedSubsystems(m))

	known := make([]string, 0, len(declared))
	for _, s := range declared {
		if rbaccontract.IsSubsystem(s) || own[s] {
			known = append(known, s)
		}
	}

	return known
}

// replacedBy names the subsystem of the role model that replaced a lineage of the legacy scheme, as
// the tail of a finding; empty for any other lineage.
func replacedBy(lineage string) string {
	if replacement, ok := rbaccontract.ReplacementOf(lineage); ok {
		return fmt.Sprintf("; the role model replaced it with %q", replacement)
	}

	return ""
}

// lineageLevels returns the levels of a lineage: one of the role model's, or a subsystem of the
// module's own, which has the levels of every subsystem. Nil for a lineage neither knows.
func lineageLevels(lineage string, own map[string]bool) []string {
	if levels := rbaccontract.LevelsOf(lineage); levels != nil {
		return levels
	}

	if own[lineage] {
		return rbaccontract.SystemLevels
	}

	return nil
}

// resourceScopes collects what this run knows about resource scopes: the module's CRDs and the
// entries of its rbac.yaml. A resource missing from the map is not judged.
func (r *ContractRule) resourceScopes(ctx context.Context) rbacyaml.CRDScopes {
	scopes := make(rbacyaml.CRDScopes)

	// A document that does not parse is reported by coverage; the others still give their scope.
	crds := sourceCRDs(ctx, r.module.GetPath())
	for _, crd := range crds {
		scopes[crd.Key()] = crd.Scope
	}

	if decl, err := rbacyaml.Load(r.module.GetPath()); err == nil {
		for _, res := range decl.Resources {
			if res.Scope != "" && !res.IsWildcard() && !res.IsSubresource() {
				if _, fromCRD := scopes[res.Key()]; !fromCRD {
					scopes[res.Key()] = res.Scope
				}
			}
		}
	}

	return scopes
}

// checkContract applies the contract to one rendered ClusterRole. The checks and their messages
// follow the platform test so that both give the same verdict on a module.
func checkContract(role *rbacv1.ClusterRole, module string, own map[string]bool, scopes rbacyaml.CRDScopes, errorList *errors.LintRuleErrorsList) {
	name := role.Name
	labels := role.Labels
	annotations := role.Annotations

	if !strings.HasPrefix(name, "d8:") {
		errorList.Errorf("name %q must start with the d8: prefix", name)
	}

	// The platform test cannot know which module a role or capability belongs to; dmt does (spec
	// 005 R21). Helpers outside the framework (no kind label, such as d8:dict) are not judged.
	if got, framework := labels[rbaccontract.LabelModule], labels[rbaccontract.LabelKind] != ""; framework && got != module {
		errorList.Errorf("label %s must be the module name %q, got %q", rbaccontract.LabelModule, module, got)
	}

	for _, key := range rbaccontract.I18nAnnotations {
		if annotations[key] == "" {
			errorList.Errorf("missing the %s annotation: every RBACv2 role and capability carries localized en/ru title and description", key)
		}
	}

	if name == dictRoleName {
		return
	}

	kind := labels[rbaccontract.LabelKind]
	scope := labels[rbaccontract.LabelScope]

	if kind != rbaccontract.KindRole && kind != rbaccontract.KindCapability {
		errorList.Errorf("label %s must be %q or %q, got %q", rbaccontract.LabelKind, rbaccontract.KindRole, rbaccontract.KindCapability, kind)
		return
	}

	if !slices.Contains(validScopes, scope) {
		errorList.Errorf("label %s must be one of %s, got %q", rbaccontract.LabelScope, strings.Join(validScopes, "/"), scope)
		return
	}

	switch kind {
	case rbaccontract.KindRole:
		checkRole(role, scope, own, errorList)
	case rbaccontract.KindCapability:
		checkCapability(role, scope, scopes, errorList)
	}

	// Aggregation labels: the lineage must exist and the level must be one of that lineage (R29).
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		m := aggregateLabelRe.FindStringSubmatch(key)
		if m == nil {
			continue
		}

		lineage, level := m[1], labels[key]

		levels := lineageLevels(lineage, own)
		if levels == nil {
			errorList.Errorf("aggregation label %q targets unknown lineage %q%s", key, lineage, replacedBy(lineage))
			continue
		}

		if !slices.Contains(levels, level) {
			errorList.Errorf("aggregation label %q has invalid level %q; the %s lineage has %s", key, level, lineage, strings.Join(levels, ", "))
		}
	}

	if _, ok := labels[rbaccontract.LabelDelegatable]; ok {
		if kind != rbaccontract.KindRole || (scope != "namespace" && scope != "project") {
			errorList.Errorf("label %s is only allowed on namespace/project roles", rbaccontract.LabelDelegatable)
		}
	}
}

func checkRole(role *rbacv1.ClusterRole, scope string, own map[string]bool, errorList *errors.LintRuleErrorsList) {
	name, labels := role.Name, role.Labels

	re := roleNameRe[scope]

	m := re.FindStringSubmatch(name)
	if m == nil {
		errorList.Errorf("role name %q does not match the %s-scope pattern %s", name, scope, re)
		return
	}

	// Subsystem roles carry the system lineage's levels; LevelsOf keys subsystems by name.
	lineage := scope
	if scope == "subsystem" {
		lineage = rbaccontract.LineageSystem
	}

	level := m[len(m)-1]
	if levels := rbaccontract.LevelsOf(lineage); !slices.Contains(levels, level) {
		errorList.Errorf("role name %q has invalid level %q; the %s lineage has %s", name, level, lineage, strings.Join(levels, ", "))
	}

	if scope == "subsystem" {
		if !rbaccontract.IsSubsystem(m[1]) && !own[m[1]] {
			errorList.Errorf("role name %q references unknown subsystem %q; a subsystem of the module's own is declared in module.yaml subsystems", name, m[1])
		}

		if got := labels["rbac.deckhouse.io/subsystem"]; got != m[1] {
			errorList.Errorf("label rbac.deckhouse.io/subsystem %q does not match the subsystem %q from the role name", got, m[1])
		}
	}

	if scope == "system" || scope == "subsystem" {
		if useRole := labels[rbaccontract.LabelUseRole]; !slices.Contains(rbaccontract.NamespaceLevels, useRole) {
			errorList.Errorf("label %s must carry a valid level, got %q", rbaccontract.LabelUseRole, useRole)
		}
	}

	if len(role.Rules) > 0 {
		errorList.Errorf("role %q must not define its own rules; move them into a capability", name)
	}

	if role.AggregationRule == nil || len(role.AggregationRule.ClusterRoleSelectors) == 0 {
		errorList.Errorf("role %q must define aggregationRule.clusterRoleSelectors", name)
		return
	}

	for _, selector := range role.AggregationRule.ClusterRoleSelectors {
		for _, key := range slices.Sorted(maps.Keys(selector.MatchLabels)) {
			value := selector.MatchLabels[key]

			m := aggregateLabelRe.FindStringSubmatch(key)
			if m == nil {
				errorList.Errorf("role %q aggregation selector uses non-aggregation label %q", name, key)
				continue
			}

			levels := lineageLevels(m[1], own)
			if levels == nil {
				errorList.Errorf("role %q aggregation selector targets unknown lineage %q%s", name, m[1], replacedBy(m[1]))
			} else if !slices.Contains(levels, value) {
				errorList.Errorf("role %q aggregation selector has invalid level %q", name, value)
			}
		}

		// A use capability of the scheme before DKP 1.78 gives rules in a namespace. A system or
		// subsystem role is bound cluster-wide, so a selector of it that took such a capability by its
		// aggregation label would give these rules in every namespace.
		if (scope == "system" || scope == "subsystem") && !excludesKind(selector, rbaccontract.KindLegacyUse) {
			errorList.Errorf("role %q aggregation selector must leave out %s %q with a NotIn expression", name, rbaccontract.LabelKind, rbaccontract.KindLegacyUse)
		}
	}
}

// excludesKind reports whether a selector leaves out the objects of the given rbac.deckhouse.io/kind
// with a NotIn expression.
func excludesKind(selector metav1.LabelSelector, kind string) bool {
	for _, expression := range selector.MatchExpressions {
		if expression.Key == rbaccontract.LabelKind && expression.Operator == metav1.LabelSelectorOpNotIn && slices.Contains(expression.Values, kind) {
			return true
		}
	}

	return false
}

func checkCapability(role *rbacv1.ClusterRole, scope string, scopes rbacyaml.CRDScopes, errorList *errors.LintRuleErrorsList) {
	name, labels := role.Name, role.Labels

	if prefix := capabilityNamePrefix[scope]; !strings.HasPrefix(name, prefix) {
		errorList.Errorf("capability name %q must start with %q for scope %q", name, prefix, scope)
	}

	if len(role.Rules) == 0 {
		errorList.Errorf("capability %q must define rules", name)
	}

	// A capability is what users are granted; nothing else checks its wildcards (the wildcards
	// rule reads a ServiceAccount's templates only). resources: ["*"] stays possible for a group
	// whose resources are not known statically; rbac.yaml asks for a reason there.
	for _, rule := range role.Rules {
		if slices.Contains(rule.Verbs, "*") {
			errorList.Errorf("capability %q grants verb \"*\" on %s; list the verbs", name, strings.Join(append(append([]string{}, rule.APIGroups...), rule.Resources...), ", "))
		}

		if slices.Contains(rule.APIGroups, "*") {
			errorList.Errorf("capability %q grants on every API group (apiGroups: [\"*\"]); name the groups", name)
		}
	}

	if role.AggregationRule != nil {
		errorList.Errorf("capability %q must not define aggregationRule", name)
	}

	var aggregates bool

	for key := range labels {
		if aggregateLabelRe.MatchString(key) {
			aggregates = true
			break
		}
	}

	if !aggregates {
		errorList.Errorf("capability %q does not aggregate into any role (no aggregate-to-*-as labels)", name)
	}

	// A system capability aggregates into the system lineage and the subsystems. testing/rbacv2 in
	// deckhouse takes every other lineage it carries for a module.yaml subsystem, and the namespace
	// and project lineages are none: the module.yaml comparison leaves them out, and this is their
	// one finding.
	if scope == rbaccontract.LineageSystem {
		var lineages, keys []string

		for _, lineage := range []string{rbaccontract.LineageNamespace, rbaccontract.LineageProject} {
			key := rbaccontract.AggregationLabelPrefix + lineage + rbaccontract.AggregationLabelSuffix
			if _, ok := labels[key]; ok {
				lineages = append(lineages, lineage)
				keys = append(keys, key)
			}
		}

		switch len(lineages) {
		case 1:
			errorList.Errorf("capability %q is a system capability and must not aggregate into the %s lineage: remove the %s label",
				name, lineages[0], keys[0])
		case 2:
			errorList.Errorf("capability %q is a system capability and must not aggregate into the %s lineages: remove the %s labels",
				name, strings.Join(lineages, " and "), strings.Join(keys, " and "))
		}
	}

	marker := labels[rbaccontract.LabelCapability]

	switch {
	case marker == "":
		errorList.Errorf("capability %q must carry the %s label", name, rbaccontract.LabelCapability)
	case len(validation.IsValidLabelValue(marker)) > 0:
		errorList.Errorf("capability %q has invalid %s label value %q", name, rbaccontract.LabelCapability, marker)
	}

	// A namespace capability is granted through a RoleBinding; a cluster-scoped resource in it
	// grants nothing. Warn for now (D8): three in-tree modules carry such rules.
	if scope == "namespace" {
		warned := map[string]struct{}{}

		for _, rule := range role.Rules {
			for _, group := range rule.APIGroups {
				for _, resource := range rule.Resources {
					if _, done := warned[group+"/"+resource]; done {
						continue
					}

					warned[group+"/"+resource] = struct{}{}

					scope := scopes[group+"/"+resource]
					if scope == "" {
						scope, _ = rbacyaml.WellKnownScope(group, resource)
					}

					if scope == rbacyaml.ScopeCluster {
						errorList.Warnf("capability %q grants %s/%s, a cluster-scoped resource, in a namespace capability: bound through a RoleBinding the rule grants nothing; move it to a system capability", name, group, resource)
					}
				}
			}
		}
	}
}
