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

// Package bootstrap writes the first rbac.yaml of a module from the RBAC objects it renders today:
// the declaration a person would have transcribed from the templates by hand, with a note wherever
// a decision is still theirs. It is the entry point of an existing module into the declaration;
// from then on rbac.yaml is the source and the templates follow it.
package bootstrap

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/deckhouse/dmt/pkg/linters/rbac/rules/rbaccontract"
	"github.com/deckhouse/dmt/pkg/linters/rbac/rules/rbacyaml"
)

// Object is one rendered RBAC object or ServiceAccount.
type Object struct {
	Kind, Name, Namespace string
	// Path is the template the object came from, relative to the module root.
	Path        string
	Labels      map[string]string
	Annotations map[string]string
	Rules       []rbacv1.PolicyRule
	RoleRef     rbacv1.RoleRef
	Subjects    []rbacv1.Subject
	Automount   *bool
	// Undeclarable are the fields of a ServiceAccount the declaration cannot carry
	// (imagePullSecrets, secrets): the account is declared, and the fix of its template waits until
	// they leave it.
	Undeclarable []string
	// Aggregated marks a ClusterRole with an aggregationRule: its rules belong to the aggregation
	// controller, and the declaration has no place for the selectors.
	Aggregated bool

	// The template blocks around the object, from its template's text (TemplateDocs, Locate):
	// When is the condition it renders under, Unmanageable why the declaration cannot carry that,
	// Partial that a block opens inside it. Located is false when the text did not tell.
	When         string
	Unmanageable string
	Partial      bool
	Located      bool
	// Library marks an object its template renders through an include of a named template
	// (helm_lib): the library owns it, unless sync owns it by class.
	Library bool
	// LibraryFile marks an object whose template also holds a document a library renders: the
	// generator writes the whole file, so it can never rewrite it.
	LibraryFile bool
}

// Input is what the render says about the module.
type Input struct {
	Module, Namespace string
	// Subsystems are the module.yaml subsystems. The declaration sets none of its own: a note
	// proposes the module.yaml change when the rendered system capabilities aggregate into a
	// different set.
	Subsystems []string
	Objects    []Object
	// CRDs maps group/plural to scope for the CRDs under crds/.
	CRDs map[string]string
	// Partial are the objects (Kind/namespace/name) some render variants did not render: under
	// --matrix, the objects under a condition. The declaration has no `when` for them yet.
	Partial []string
	// Variants names, per object (Kind/namespace/name), the render variants that rendered it.
	Variants map[string]string
	// Unrendered are the RBAC objects the template text holds that no render showed: under a
	// condition false for the linter's values. The declaration does not hold them.
	Unrendered []string
	// PlacementAccepts reports whether the placement rule, with its exclusions, accepts an object of
	// the kind and name in the namespace when it renders from the template path. A RoleBinding of
	// bindRoles keeps the name the module gave it where the rule accepts it. Nil accepts none: every
	// such binding gets the name the rule wants.
	PlacementAccepts func(path, kind, name, namespace string) bool
	// LeftAsIs maps an object the declaration produces (its generated identity: Kind/name, or
	// namespace/Kind/name) to the template the fix of the templates leaves as it is, because the
	// lint finds a case there the declaration does not close. A rename in such a file waits for
	// that case, and its note says so instead of promising the new name.
	LeftAsIs map[string]string
}

// Result is the declaration with the reader's homework.
type Result struct {
	Decl *rbacyaml.Declaration
	// Notes are decisions the reader must check: scopes the linter could not tell, grants kept as
	// TODO, objects the generator will name differently.
	Notes []string
	// Unmanaged are the RBAC objects the declaration cannot describe; they stay hand-written.
	Unmanaged []string
}

var capabilityRe = regexp.MustCompile(`^d8:(namespace|system)-capability:([a-z0-9-]+):([a-z0-9_]+)$`)

type resourceAcc struct {
	namespace, system, legacy map[string]map[string]struct{}
}

func newAcc() *resourceAcc {
	return &resourceAcc{namespace: map[string]map[string]struct{}{}, system: map[string]map[string]struct{}{}, legacy: map[string]map[string]struct{}{}}
}

func addVerbs(into map[string]map[string]struct{}, level string, verbs []string) {
	if into[level] == nil {
		into[level] = map[string]struct{}{}
	}

	for _, v := range verbs {
		into[level][v] = struct{}{}
	}
}

func sortedLevels(m map[string]map[string]struct{}) map[string][]string {
	if len(m) == 0 {
		return nil
	}

	out := make(map[string][]string, len(m))

	for level, verbs := range m {
		list := make([]string, 0, len(verbs))
		for v := range verbs {
			list = append(list, v)
		}

		sort.Strings(list)
		out[level] = list
	}

	return out
}

type builder struct {
	in  Input
	res map[[2]string]*resourceAcc
	// restricted collects, per resource, the grants limited to resourceNames: the format cannot
	// keep that limit on a capability, and widening a grant is not the importer's call, so they are
	// left out of the levels and named in a note. Keyed by resource only for the note; the verbs of
	// one level never widen another's.
	restricted map[[2]string][]string
	texts      map[string]rbacyaml.Capability
	lineages   map[string]struct{}
	used       map[string]struct{}
	notes      []string
	unmanaged  []string
	decl       *rbacyaml.Declaration
	// unmanagedIDs are the objects left hand-written; account the objects imported with an
	// account, which carry its app label.
	unmanagedIDs map[string]bool
	account      map[string]bool
	// partialIDs are the objects some render variants did not render (Input.Partial); current the
	// objects imported with the account being read.
	partialIDs map[string]bool
	current    []Object
	// partialKept are the objects kept hand-written because only some variants rendered them.
	partialKept []Object
	// conditionalKeys are the resources a capability or a legacy role grants under a condition, or
	// only in some render variants, with why.
	conditionalKeys map[[2]string][]string
	// prometheusFolded is set once the note on folding several scrape Roles is written.
	prometheusFolded bool
}

func (b *builder) notef(format string, args ...any) {
	b.notes = append(b.notes, fmt.Sprintf(format, args...))
}

// unmanage leaves the object hand-written, once, with the first reason: it is handled, and no later
// pass names it again.
func (b *builder) unmanage(o Object, why string) {
	if b.unmanagedIDs[o.identity()] {
		return
	}

	b.unmanagedIDs[o.identity()] = true
	b.unmanaged = append(b.unmanaged, fmt.Sprintf("%s (%s): %s", o.identity(), o.Path, why))
	b.mark(o)
}

func (b *builder) mark(o Object) { b.used[o.identity()] = struct{}{} }

func (b *builder) isUsed(o Object) bool { _, ok := b.used[o.identity()]; return ok }

func (b *builder) ns(o Object) string {
	if o.Namespace == "" {
		return b.in.Namespace
	}

	return o.Namespace
}

func (b *builder) rename(kind, from, to string) {
	b.renameBecause(kind, from, to, "")
}

// renameBecause notes a rename with the reason the object cannot keep its name, when there is one.
func (b *builder) renameBecause(kind, from, to, why string) {
	if from == to {
		return
	}

	if why != "" {
		why = ": " + why
	}

	if path, ok := b.in.LeftAsIs[b.producedID(kind, to)]; ok {
		b.notef("%s %s keeps its name for now: the declaration names it %s, but --fix leaves %s as it is until what \"dmt lint\" reports on that file is resolved%s", kind, from, to, path, why)
		return
	}

	b.notef("%s %s will be named %s by --fix%s", kind, from, to, why)
}

// keptName is the name field of an object the declaration writes into file that is named name today
// and that the declaration would name derived: "" for the derived name, or name. The object keeps its
// name where the placement rule, with its exclusions, accepts it in that file, or refuses the derived
// name as well -- a rename would gain nothing, and a note says so. Otherwise --fix renames it, and the
// note says why. namespace is the object's, "" for a cluster-scoped one; outside the module namespace
// the notes name the object namespace/name.
func (b *builder) keptName(file, kind, namespace, name, derived string) string {
	if name == derived {
		return ""
	}

	shown := func(n string) string {
		if namespace != "" && namespace != b.in.Namespace {
			return namespace + "/" + n
		}

		return n
	}

	switch {
	case b.placementAccepts(file, kind, name, namespace):
		return name
	case b.in.PlacementAccepts == nil:
		b.rename(kind, shown(name), shown(derived))
	case !b.placementAccepts(file, kind, derived, namespace):
		b.notef("%s %s keeps its name: the placement rule refuses it in %s, and the name the declaration would give it (%s) as well -- exclude it from the placement rule, or rename it in the template as the rule wants", kind, shown(name), file, derived)

		return name
	default:
		b.renameBecause(kind, shown(name), shown(derived), "the placement rule refuses "+name+" in "+file)
	}

	return ""
}

// accountFile is the template the declaration writes an account's objects to.
func accountFile(path string) string {
	if path == "" {
		return "templates/rbac-for-us.yaml"
	}

	return "templates/" + path + "/rbac-for-us.yaml"
}

// AccountFieldAdvice says how a ServiceAccount loses a field the declaration cannot carry while its
// pods keep working.
func AccountFieldAdvice(field string) string {
	if field == "imagePullSecrets" {
		return "set them in the pod spec of the workloads that run as the account (where Deckhouse modules set deckhouse-registry) and remove them from the account"
	}

	return "remove the list from the account if its pods do not rely on it"
}

// producedID is the identity the generator gives the object a rename names: to is its name, or
// namespace/name for an object outside the module namespace.
func (b *builder) producedID(kind, to string) string {
	if kind == "ClusterRole" || kind == "ClusterRoleBinding" {
		return kind + "/" + to
	}

	if ns, name, ok := strings.Cut(to, "/"); ok {
		return ns + "/" + kind + "/" + name
	}

	return b.in.Namespace + "/" + kind + "/" + to
}

func (o Object) identity() string {
	if o.Namespace != "" {
		return o.Namespace + "/" + o.Kind + "/" + o.Name
	}

	return o.Kind + "/" + o.Name
}

// Build derives the declaration.
func Build(in Input) Result {
	// The lint path fills Objects from a map; the notes and the unmanaged list go into the file
	// header in this order, so it is fixed here rather than at every caller.
	in.Objects = slices.Clone(in.Objects)
	sort.SliceStable(in.Objects, func(i, j int) bool {
		return in.Objects[i].identity() < in.Objects[j].identity()
	})

	b := &builder{in: in, unmanagedIDs: map[string]bool{}, account: map[string]bool{}, partialIDs: map[string]bool{}, conditionalKeys: map[[2]string][]string{}, res: map[[2]string]*resourceAcc{}, restricted: map[[2]string][]string{}, texts: map[string]rbacyaml.Capability{}, lineages: map[string]struct{}{}, used: map[string]struct{}{},
		decl: &rbacyaml.Declaration{APIVersion: rbacyaml.APIVersionV1Alpha1}}

	for _, p := range in.Partial {
		b.partialIDs[p] = true
	}

	for _, u := range in.Unrendered {
		b.notef("%s is in the templates but did not render with the linter's values, so this declaration does not hold it -- add it (with its `when`), or lint with --values-file values that render it, before --fix rewrites the templates", u)
	}

	b.templateBlocks()
	b.capabilitiesAndLegacy()
	b.serviceAccounts()
	b.otherBindings()
	b.decl.PrometheusAccess = b.decl.PrometheusAccess.Sorted()
	b.leftovers()
	b.resources()
	b.dropped()
	b.sharedWithDeclared()

	return Result{Decl: b.decl, Notes: b.notes, Unmanaged: b.unmanaged}
}

// generatedModuleConfigVerbs are the verbs of the moduleconfigs rule the generator adds itself to
// the system view and edit capabilities, on the module's own ModuleConfig only.
var generatedModuleConfigVerbs = map[string][]string{
	"view": {"get", "list", "watch"},
	"edit": {"create", "update", "patch", "delete"},
}

// scopeTODO is the scope bootstrap writes for an external resource whose scope it cannot know.
// A Cluster-scoped resource cannot keep namespace levels: the text says so, since the entry the
// person decides on may hold them.
const scopeTODO = "TODO: Namespaced or Cluster (Cluster drops the namespace levels)"

// wildcardGrant reports whether any rule grants "*" verbs or API groups, which the declaration
// refuses at every level.
func wildcardGrant(rules []rbacv1.PolicyRule) bool {
	for _, r := range rules {
		if slices.Contains(r.Verbs, "*") || slices.Contains(r.APIGroups, "*") {
			return true
		}
	}

	return false
}

func (b *builder) addRules(sectionName, level string, rules []rbacv1.PolicyRule, systemCapability bool) {
	for _, r := range rules {
		if len(r.NonResourceURLs) > 0 {
			b.notef("%s/%s: a nonResourceURLs rule (%s) has no place in resources[]; keep it in a ServiceAccount's clusterRules", sectionName, level, strings.Join(r.NonResourceURLs, ", "))
			continue
		}

		groups := r.APIGroups
		if len(groups) == 0 {
			groups = []string{""}
		}

		for _, g := range groups {
			for _, rs := range r.Resources {
				if systemCapability && g == "deckhouse.io" && rs == "moduleconfigs" && len(r.ResourceNames) > 0 {
					// The generator adds the module's own ModuleConfig rule to view and edit; that one
					// is not imported. Another one limited to names -- at another level, on another
					// module's config, with other verbs -- the format cannot hold and is named instead
					// of dropped. A grant on every ModuleConfig (no resourceNames, as the deckhouse
					// module has) is an ordinary resource entry.
					own := slices.Equal(r.ResourceNames, []string{b.in.Module})
					if want, conventional := generatedModuleConfigVerbs[rbaccontract.CapabilityAction(level)]; !own || !conventional || !subset(r.Verbs, want) {
						b.notef("system/%s: a moduleconfigs rule the declaration does not produce (%s on %v) is not carried over; the format has no place for it", level, strings.Join(r.Verbs, ","), r.ResourceNames)
					}

					continue
				}

				key := [2]string{g, rs}

				if b.res[key] == nil {
					b.res[key] = newAcc()
				}

				if len(r.ResourceNames) > 0 {
					b.restricted[key] = append(b.restricted[key], fmt.Sprintf("%s/%s: %s on %v", sectionName, level, strings.Join(r.Verbs, ","), r.ResourceNames))
					continue
				}

				switch sectionName {
				case rbaccontract.LineageNamespace:
					addVerbs(b.res[key].namespace, level, r.Verbs)
				case rbaccontract.LineageSystem:
					addVerbs(b.res[key].system, level, r.Verbs)
				default:
					addVerbs(b.res[key].legacy, level, r.Verbs)
				}
			}
		}
	}
}

// templateBlocks keeps out what the declaration cannot describe because of the template around
// it: an object in a range, a with or a define, one rendered by a named template of a library, a
// role without rules. A block inside an object is noted: its rules depend on the values.
func (b *builder) templateBlocks() {
	for _, o := range b.in.Objects {
		switch {
		// A legacy role or a capability is sync's whatever renders it (ADR, classes 1 and 2): one a
		// library renders is imported (review of #479, finding 32).
		case o.Unmanageable != "" && (!o.Library || !b.ownedByClass(o)):
			b.unmanage(o, o.Unmanageable)
			b.mark(o)
		case o.LibraryFile && !b.ownedByClass(o):
			b.unmanage(o, "shares "+o.Path+" with objects a helm_lib include renders; --fix writes the whole file, so it stays hand-written")
			b.mark(o)
		case (b.ownClusterRole(o) || o.Kind == "Role") && len(o.Rules) == 0:
			b.unmanage(o, "has no rules with these values; the declaration writes no role without them")
			b.mark(o)
		case o.Partial:
			b.notef("%s %s (%s) has a template block inside it: part of it depends on the values, and the declaration holds what rendered with the linter's values -- put `when` on the rules the block gates", o.Kind, o.Name, o.Path)
		case !o.Located && o.Path != "":
			b.notef("%s %s (%s) was not found in the text of its template, so whether it renders under a condition is unknown; the declaration writes it unconditionally -- add `when` if the template has one", o.Kind, o.Name, o.Path)
		}
	}
}

// ownedByClass reports whether sync owns the object by its class rather than by its name: a
// legacy role (the access-level annotation) or a capability (the kind label).
func (b *builder) ownedByClass(o Object) bool {
	return o.Kind == "ClusterRole" && (o.Annotations[rbaccontract.AccessLevelAnnotation] != "" || o.Labels[rbaccontract.LabelKind] == rbaccontract.KindCapability)
}

// conditional records a capability or a legacy role under a condition against the resources it
// grants: resources[] have no `when`, so the rewritten role would render -- and aggregate into
// user roles -- for every value. The entries get a TODO reason, a decision the run stays red for
// (review of #479, finding 33).
func (b *builder) conditional(o Object) {
	if o.When == "" {
		return
	}

	for _, r := range o.Rules {
		groups := r.APIGroups
		if len(groups) == 0 {
			groups = []string{""}
		}

		for _, g := range groups {
			for _, rs := range r.Resources {
				key := [2]string{g, rs}
				msg := fmt.Sprintf("ClusterRole %s renders under `%s`", o.Name, o.When)

				if !slices.Contains(b.conditionalKeys[key], msg) {
					b.conditionalKeys[key] = append(b.conditionalKeys[key], msg)
				}
			}
		}
	}
}

// conditionalReason puts the conditions of the roles granting a resource in front of its reason.
func conditionalReason(conditions []string, reason string) string {
	todo := "TODO: " + strings.Join(conditions, "; ") + "; resources[] have no `when`, so the rewritten role would render for every value -- decide, then write the reason"
	if reason == "" {
		return todo
	}

	return todo + "; " + strings.TrimPrefix(reason, "TODO: ")
}

func (b *builder) capabilitiesAndLegacy() {
	for _, o := range b.in.Objects {
		if o.Kind != "ClusterRole" || b.isUsed(o) {
			continue
		}

		if level := o.Annotations[rbaccontract.AccessLevelAnnotation]; level != "" {
			if wildcardGrant(o.Rules) {
				why := "grants \"*\" verbs or API groups, which the declaration refuses at every level; the fix of " + o.Path + " removes it"
				if level == "SuperAdmin" {
					why += " -- user-authz does not aggregate SuperAdmin, so the role grants nothing today"
				}

				b.unmanage(o, why)
				b.mark(o)

				continue
			}

			if len(o.Rules) == 0 {
				b.notef("ClusterRole %s (legacy %s) has no rules and grants nothing; the declaration writes no empty legacy role, so the fix drops it", o.Name, level)
			}

			b.rename("ClusterRole", o.Name, rbaccontract.LegacyRolePrefix+b.in.Module+":"+rbaccontract.LegacyKebab(level))
			b.addRules("legacy", level, o.Rules, false)
			b.conditional(o)
			b.partialGrant(o)
			b.mark(o)

			continue
		}

		switch o.Labels[rbaccontract.LabelKind] {
		case rbaccontract.KindCapability:
			m := capabilityRe.FindStringSubmatch(o.Name)
			if m == nil || m[2] != b.in.Module {
				b.unmanage(o, "a capability the declaration cannot produce (not d8:<namespace|system>-capability:"+b.in.Module+":<action>)")
				b.mark(o)

				continue
			}

			lineage, action := m[1], m[3]
			level := rbaccontract.LevelOfAction(action)

			// A capability with an action of its own is granted under its action; the level it
			// aggregates into goes into its capabilities entry.
			var entry rbacyaml.Capability

			if !slices.Contains(rbaccontract.LevelsOf(lineage), level) {
				aggregated, why := aggregatedLevel(o.Labels, lineage)
				if why != "" {
					b.unmanage(o, why)
					b.mark(o)

					continue
				}

				entry.Level, level = aggregated, action
			}

			if wildcardGrant(o.Rules) {
				b.unmanage(o, "grants \"*\" verbs or API groups, which the declaration refuses at every level; list them in the template before the declaration can describe it")
				b.mark(o)

				continue
			}

			b.addRules(lineage, level, o.Rules, lineage == rbaccontract.LineageSystem)
			b.conditional(o)
			b.partialGrant(o)
			b.mark(o)

			if lineage == rbaccontract.LineageSystem {
				for key := range o.Labels {
					if strings.HasPrefix(key, rbaccontract.AggregationLabelPrefix) && strings.HasSuffix(key, rbaccontract.AggregationLabelSuffix) {
						b.lineages[strings.TrimSuffix(strings.TrimPrefix(key, rbaccontract.AggregationLabelPrefix), rbaccontract.AggregationLabelSuffix)] = struct{}{}
					}
				}
			}

			entry.Labels = moduleOwnLabels(o.Labels)

			if !rbaccontract.IsConventionalAction(action) {
				entry.Title = rbacyaml.LocalizedText{EN: o.Annotations[rbaccontract.AnnotationTitleEN], RU: o.Annotations[rbaccontract.AnnotationTitleRU]}
				entry.Description = rbacyaml.LocalizedText{EN: o.Annotations[rbaccontract.AnnotationDescriptionEN], RU: o.Annotations[rbaccontract.AnnotationDescriptionRU]}
			}

			if entry.Level != "" || len(entry.Labels) > 0 || entry.HasTexts() {
				b.texts[lineage+"."+action] = entry
			}
		case rbaccontract.KindRole:
			b.unmanage(o, "a role of the role model")
			b.mark(o)
		case rbaccontract.KindLegacyUse, rbaccontract.KindLegacyManage:
			b.unmanage(o, "a capability of the RBACv2 scheme before DKP 1.78; run rbacv2-migrate-module.sh first")
			b.mark(o)
		}
	}
}

// aggregatedLevel returns the one level a capability with an action of its own aggregates into, or
// why the declaration cannot say it: no level, several, or one the lineage does not have.
func aggregatedLevel(labels map[string]string, lineage string) (string, string) {
	levels := map[string]struct{}{}

	for key, value := range labels {
		if strings.HasPrefix(key, rbaccontract.AggregationLabelPrefix) && strings.HasSuffix(key, rbaccontract.AggregationLabelSuffix) {
			levels[value] = struct{}{}
		}
	}

	switch {
	case len(levels) == 0:
		return "", "a capability with an action of its own that aggregates into no level"
	case len(levels) > 1:
		return "", fmt.Sprintf("a capability with an action of its own that aggregates into several levels (%s); the declaration gives it one", strings.Join(slices.Sorted(maps.Keys(levels)), ", "))
	}

	level := slices.Collect(maps.Keys(levels))[0]

	if !slices.Contains(rbaccontract.LevelsOf(lineage), level) {
		return "", fmt.Sprintf("a capability that aggregates into %s level %q, which the lineage does not have", lineage, level)
	}

	return level, ""
}

// moduleOwnLabels returns the labels of a capability that neither the role model nor
// helm_lib_module_labels writes: labels of the module, which its capabilities entry carries.
func moduleOwnLabels(labels map[string]string) map[string]string {
	var out map[string]string

	for key, value := range labels {
		if strings.HasPrefix(key, "rbac.deckhouse.io/") || key == rbaccontract.LabelHeritage || key == rbaccontract.LabelModule {
			continue
		}

		if out == nil {
			out = map[string]string{}
		}

		out[key] = value
	}

	return out
}

func (b *builder) byKind(kind string) []Object {
	out := make([]Object, 0, len(b.in.Objects))

	for _, o := range b.in.Objects {
		if o.Kind == kind {
			out = append(out, o)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].identity() < out[j].identity() })

	return out
}

func (b *builder) clusterRole(name string) (Object, bool) {
	for _, o := range b.in.Objects {
		if o.Kind == "ClusterRole" && o.Name == name {
			return o, true
		}
	}

	return Object{}, false
}

func (b *builder) role(ns, name string) (Object, bool) {
	for _, o := range b.in.Objects {
		if o.Kind == "Role" && o.Name == name && b.ns(o) == ns {
			return o, true
		}
	}

	return Object{}, false
}

// ownClusterRole reports whether the ClusterRole is the module's own plain one: labelled with the
// module, neither a capability nor a role of the model nor a legacy role.
func (b *builder) ownClusterRole(o Object) bool {
	return o.Kind == "ClusterRole" && !o.Aggregated && o.Labels[rbaccontract.LabelModule] == b.in.Module && o.Labels[rbaccontract.LabelKind] == "" && o.Annotations[rbaccontract.AccessLevelAnnotation] == ""
}

// bindingsOf lists every binding of the ClusterRole: ClusterRoleBindings and RoleBindings that
// refer to it (review of #479, finding 53).
func (b *builder) bindingsOf(name string) []Object {
	out := make([]Object, 0, len(b.in.Objects))

	for _, o := range b.in.Objects {
		if (o.Kind == "ClusterRoleBinding" || (o.Kind == "RoleBinding" && o.RoleRef.Kind == "ClusterRole")) && o.RoleRef.Name == name {
			out = append(out, o)
		}
	}

	return out
}

// roleBindingsOf lists the RoleBindings of a Role.
func (b *builder) roleBindingsOf(namespace, name string) []Object {
	out := make([]Object, 0, len(b.in.Objects))

	for _, o := range b.in.Objects {
		if o.Kind == "RoleBinding" && o.RoleRef.Kind == "Role" && o.RoleRef.Name == name && b.ns(o) == namespace {
			out = append(out, o)
		}
	}

	return out
}

func subjectsAreOnly(o Object, saName, saNS string) bool {
	if len(o.Subjects) == 0 {
		return false
	}

	for _, s := range o.Subjects {
		if s.Kind != "ServiceAccount" || s.Name != saName || (s.Namespace != "" && s.Namespace != saNS) {
			return false
		}
	}

	return true
}

var pathRe = regexp.MustCompile(`^templates/(?:(.*)/)?rbac-for-us\.yaml$`)

// componentDir is the path of an account that renders from another template than rbac-for-us.yaml:
// the component directory of templates/<dir>/<file>, as for templates/<dir>/rbac-for-us.yaml, so its
// objects stay in their directory. The placement rule names an account of a directory after it only
// in rbac-for-us.yaml, and the generator refuses a path the account is not named after (or one of a
// module in default or kube-system), which would refuse the whole declaration: such an account, and
// one at the root of templates/, goes to templates/rbac-for-us.yaml.
func (b *builder) componentDir(sa Object) string {
	dir := templateDir(sa.Path)
	if dir == "" || b.in.Namespace == "default" || b.in.Namespace == "kube-system" {
		return ""
	}

	named := strings.ReplaceAll(dir, "/", "-")
	if sa.Name == named || (sa.Name == b.in.Module+"-"+named && rbaccontract.IsDeckhouseNamespace(b.in.Namespace)) {
		return dir
	}

	return ""
}

func (b *builder) serviceAccounts() {
	for _, sa := range b.byKind("ServiceAccount") {
		if b.isUsed(sa) {
			continue
		}

		if b.ns(sa) != b.in.Namespace {
			b.unmanage(sa, "outside the module namespace")
			b.markAccount(sa)

			continue
		}

		e := rbacyaml.ServiceAccount{Name: sa.Name}
		b.current = nil

		if m := pathRe.FindStringSubmatch(sa.Path); m != nil {
			e.Path = m[1]

			// The generator refuses such an account (README, limits): it stays hand-written with
			// what binds it, rather than making the whole declaration refused (finding 49).
			if e.Path != "" && (b.in.Namespace == "default" || b.in.Namespace == "kube-system") {
				b.setAsideAccount(sa, fmt.Sprintf("in %s the placement rule wants the account named %q, which the declaration does not accept yet (a known limitation)", b.in.Namespace, "d8-"+b.in.Module+"-"+strings.ReplaceAll(e.Path, "/", "-")))

				continue
			}
		} else {
			e.Path = b.componentDir(sa)

			target := "templates/rbac-for-us.yaml"
			if e.Path != "" {
				target = "templates/" + e.Path + "/rbac-for-us.yaml"
			}

			b.notef("ServiceAccount %s lives in %s; the declaration keeps accounts in templates/[<path>/]rbac-for-us.yaml and --fix will write it to %s", sa.Name, sa.Path, target)
		}

		e.Labels = copyLabels(sa.Labels)

		if sa.Automount == nil || *sa.Automount {
			yes := true
			e.AutomountToken = &yes

			b.notef("ServiceAccount %s mounted its token (automountServiceAccountToken unset or true); kept as true -- set false once its pods mount the token themselves", sa.Name)
		}

		for _, field := range sa.Undeclarable {
			b.notef("ServiceAccount %s has %s, which the declaration cannot carry: --fix leaves %s as it is until then -- %s", sa.Name, field, sa.Path, AccountFieldAdvice(field))
		}

		e.Annotations = copyAnnotations(sa.Annotations)
		e.When = sa.When

		b.markAccount(sa)

		clusterName := "d8:" + b.in.Module + ":" + sa.Name

		// The roles and bindings of the account carry one set of annotations in the format; the
		// first object's set is kept and a differing one is noted.
		var (
			rbacFrom string
			apart    []string
		)

		keep := func(o Object) {
			if o.When != sa.When {
				apart = append(apart, fmt.Sprintf("%s %s renders under `%s`", o.Kind, o.Name, orAlways(o.When)))
			}

			if !maps.Equal(copyLabels(o.Labels), e.Labels) {
				b.notef("%s %s carries labels other than ServiceAccount %s; the account's objects share its labels, so the fix writes those", o.Kind, o.Name, sa.Name)
			}

			switch {
			case rbacFrom == "":
				rbacFrom = o.Kind + " " + o.Name
				e.RBACAnnotations = copyAnnotations(o.Annotations)
			case !maps.Equal(e.RBACAnnotations, copyAnnotations(o.Annotations)):
				b.notef("%s %s carries annotations other than %s; the account's roles and bindings share one set (rbacAnnotations), the set of %s is kept", o.Kind, o.Name, rbacFrom, rbacFrom)
			}
		}

		for _, crb := range b.byKind("ClusterRoleBinding") {
			if b.isUsed(crb) || !subjectsAreOnly(crb, sa.Name, b.in.Namespace) {
				continue
			}

			cr, found := b.clusterRole(crb.RoleRef.Name)
			exclusive := found && !b.isUsed(cr) && b.ownClusterRole(cr) && len(b.bindingsOf(cr.Name)) == 1

			switch {
			case exclusive && cr.Name == clusterName && e.ClusterRules == nil:
				e.ClusterRules = policyRules(cr.Rules)
				e.ClusterRoleBindingName = b.keptName(accountFile(e.Path), "ClusterRoleBinding", "", crb.Name, clusterName)
			case exclusive:
				extra := rbacyaml.ExtraClusterRole{Name: strings.TrimPrefix(cr.Name, clusterName+":"), Rules: policyRules(cr.Rules)}
				if !strings.HasPrefix(cr.Name, clusterName+":") && !strings.HasPrefix(cr.Name, "d8:") {
					b.rename("ClusterRole", cr.Name, extra.FullName(b.in.Module, sa.Name))
				}

				extra.BindingName = b.keptName(accountFile(e.Path), "ClusterRoleBinding", "", crb.Name, extra.FullName(b.in.Module, sa.Name))
				e.ExtraClusterRoles = append(e.ExtraClusterRoles, extra)
			case slices.ContainsFunc(e.BindClusterRoles, func(r rbacyaml.ClusterRoleRef) bool { return r.Name == crb.RoleRef.Name }):
				// A second binding of the same account to the same role grants nothing more, and the
				// generator writes one binding per role: it folds into the first.
				first := e.BindClusterRoles[slices.IndexFunc(e.BindClusterRoles, func(r rbacyaml.ClusterRoleRef) bool { return r.Name == crb.RoleRef.Name })]
				b.notef("ClusterRoleBinding %s binds %s to %s again; it folds into %s", crb.Name, sa.Name, crb.RoleRef.Name, first.BindingNameOf(b.in.Module, sa.Name))
			default:
				ref := rbacyaml.ClusterRoleRef{Name: crb.RoleRef.Name}
				ref.BindingName = b.keptName(accountFile(e.Path), "ClusterRoleBinding", "", crb.Name, ref.BindingNameOf(b.in.Module, sa.Name))
				e.BindClusterRoles = append(e.BindClusterRoles, ref)
			}

			if exclusive {
				keep(cr)
				b.markAccount(cr)
			}

			keep(crb)
			b.markAccount(crb)
		}

		for _, rb := range b.byKind("RoleBinding") {
			if b.isUsed(rb) || !subjectsAreOnly(rb, sa.Name, b.in.Namespace) {
				continue
			}

			// A Role of the module and its binding in rbac-to-us.yaml grant access to the module, to its
			// own account as to anyone: an access entry keeps both in that file under their names
			// (registry-packages-proxy's access-to-registry-packages-proxy-from-http), where the
			// account's namespaceRules would move them to its rbac-for-us.yaml.
			if b.accessToUs(rb) {
				continue
			}

			// A Role another binding also uses is not the account's own (finding 53).
			if role, ok := b.role(b.ns(rb), rb.RoleRef.Name); ok && !b.isUsed(role) && b.ns(rb) == b.in.Namespace && e.NamespaceRules == nil && rb.RoleRef.Kind == "Role" && len(b.roleBindingsOf(b.ns(rb), role.Name)) == 1 {
				e.NamespaceRules = policyRules(role.Rules)

				derived, _ := e.NamespaceRoleNames(b.in.Module)
				e.RoleName = b.keptName(accountFile(e.Path), "Role", b.in.Namespace, role.Name, derived)

				_, derived = e.NamespaceRoleNames(b.in.Module)
				e.RoleBindingName = b.keptName(accountFile(e.Path), "RoleBinding", b.in.Namespace, rb.Name, derived)

				keep(role)
				b.markAccount(role)
			} else if rb.RoleRef.Kind != "Role" {
				// bindRoles binds Roles; the format has no RoleBinding to a ClusterRole, and turning it
				// into one to a Role of that name would bind nothing (Kubernetes accepts a binding to a
				// Role that does not exist).
				b.unmanage(rb, "a RoleBinding to the ClusterRole "+rb.RoleRef.Name+", which bindRoles cannot express")
			} else if ns := b.ns(rb); slices.ContainsFunc(e.BindRoles, func(r rbacyaml.RoleRef) bool { return r.Refers(ns, rb.RoleRef.Name) }) {
				b.notef("RoleBinding %s/%s binds %s to the Role %s again; it folds into one", ns, rb.Name, sa.Name, rb.RoleRef.Name)
			} else {
				e.BindRoles = append(e.BindRoles, b.foreignBinding(rb, e.Path, sa.Name))
			}

			if rb.RoleRef.Kind == "Role" {
				keep(rb)
			}

			b.markAccount(rb)
		}

		// Unbound ClusterRoles of the module in the account's file: roles shipped for others to
		// bind (an aggregated apiserver's requester). They travel with the account, unbound.
		for _, cr := range b.byKind("ClusterRole") {
			if b.isUsed(cr) || !b.ownClusterRole(cr) || cr.Path != sa.Path || len(b.bindingsOf(cr.Name)) != 0 {
				continue
			}

			no := false
			extra := rbacyaml.ExtraClusterRole{Name: strings.TrimPrefix(cr.Name, clusterName+":"), Rules: policyRules(cr.Rules), Bind: &no}

			if !strings.HasPrefix(cr.Name, clusterName+":") && !strings.HasPrefix(cr.Name, "d8:") {
				b.rename("ClusterRole", cr.Name, extra.FullName(b.in.Module, sa.Name))
			}

			e.ExtraClusterRoles = append(e.ExtraClusterRoles, extra)

			keep(cr)
			b.markAccount(cr)
		}

		// The declaration puts every object of an account under the account's condition; a role or
		// a binding under another one is a decision for a person.
		if len(apart) > 0 {
			e.When = fmt.Sprintf("TODO: the account renders under `%s`, but %s; the declaration puts all of them under one condition", orAlways(sa.When), strings.Join(apart, ", "))
		}

		if n := len(e.ExtraClusterRoles); n > 1 {
			b.notef("ServiceAccount %s has %d ClusterRoles of its own besides d8:%s:%s; they are kept separate as extraClusterRoles -- merge them into clusterRules if nothing binds them separately", sa.Name, n, b.in.Module, sa.Name)
		}

		// An account and its objects share its `when`: what renders only under some values leaves a
		// TODO for its condition, so the run stays red until someone writes it (finding 41).
		var partial []string

		for _, o := range b.current {
			if b.partial(o) && o.When == "" {
				partial = append(partial, o.Kind+" "+o.Name)
			}
		}

		// Objects that render in other variants than the account share no condition with it: the
		// declaration's one `when` for the account cannot hold them (review of #479, finding 52).
		var apartFromAccount []string

		for _, o := range b.current {
			if o.identity() != sa.identity() && b.variantsOf(o) != b.variantsOf(sa) {
				apartFromAccount = append(apartFromAccount, o.Kind+" "+o.Name)
			}
		}

		switch {
		case strings.HasPrefix(e.When, "TODO"):
			// A decision is already asked for the account's condition.
		case len(apartFromAccount) > 0:
			e.When = "TODO: " + strings.Join(apartFromAccount, ", ") + " render in other variants than ServiceAccount " + sa.Name + ", so no single `when` holds for the account's objects -- keep them hand-written, or split the account"
		case len(partial) > 0 && b.partial(sa):
			e.When = "TODO: " + strings.Join(partial, ", ") + " render only under some of the linted values; write the condition they render under"
		case len(partial) > 0:
			// The account itself renders always: narrowing its `when` would take it away (finding 51).
			e.When = "TODO: " + strings.Join(partial, ", ") + " render only under some of the linted values, the account always; the declaration puts them under one `when` -- keep them hand-written, or decide that they share one condition"
		}

		b.decl.ServiceAccounts = append(b.decl.ServiceAccounts, e)
	}
}

// movedEntry notes an object of an access entry that lives in another template than the one the entry
// writes it to, under name. Under the name it has, --fix moves no object between templates: it is moved
// by hand. Under a new name, --fix writes the new one there (the rename note says why), and the lint
// then asks to delete the old one.
func (b *builder) movedEntry(o Object, file, name string) {
	if o.Path == "" || o.Path == file {
		return
	}

	if name == o.Name {
		b.notef("%s %s lives in %s; the access entry keeps it under its name in %s -- move it there by hand: --fix moves no object between templates", o.Kind, o.Name, o.Path, file)
		return
	}

	b.notef("%s %s lives in %s; the access entry writes it to %s as %s, and the lint then asks to delete the old one", o.Kind, o.Name, o.Path, file, name)
}

// accessToUs reports whether a RoleBinding and the Role of the module namespace it binds both live in
// an rbac-to-us.yaml: access to the module, which otherBindings makes an access entry of whoever the
// subject is.
func (b *builder) accessToUs(rb Object) bool {
	if rb.RoleRef.Kind != "Role" || b.ns(rb) != b.in.Namespace || !isRBACToUs(rb.Path) {
		return false
	}

	role, ok := b.role(b.in.Namespace, rb.RoleRef.Name)

	return ok && isRBACToUs(role.Path)
}

// isRBACToUs reports whether the template is templates/rbac-to-us.yaml or the one of a component.
func isRBACToUs(path string) bool {
	return path == "templates/rbac-to-us.yaml" || componentOf(path, "rbac-to-us.yaml") != ""
}

// otherBindings turns bindings to subjects other than the module's accounts into access entries
// and the Prometheus scrape access.
func (b *builder) otherBindings() {
	for _, crb := range b.byKind("ClusterRoleBinding") {
		if b.isUsed(crb) {
			continue
		}

		cr, found := b.clusterRole(crb.RoleRef.Name)
		if !found || !b.ownClusterRole(cr) || b.isUsed(cr) {
			b.unmanage(crb, fmt.Sprintf("binds %s, which is not a plain ClusterRole of this module the declaration describes", crb.RoleRef.Name))
			continue
		}

		// A ClusterRole several bindings use is no single entry's own (finding 53).
		if len(b.bindingsOf(cr.Name)) != 1 {
			b.unmanage(crb, fmt.Sprintf("binds %s, which other bindings use too; it stays hand-written with them", crb.RoleRef.Name))
			continue
		}

		if b.unmanagePartial(cr, crb) {
			continue
		}

		entry := rbacyaml.Access{Name: strings.TrimPrefix(cr.Name, "d8:"+b.in.Module+":"), Path: componentOf(cr.Path, "rbac-for-us.yaml"), When: accessWhen(cr, crb),
			Labels: b.sharedLabels(cr, crb), Annotations: b.sharedAnnotations(cr, crb), Subjects: subjects(crb.Subjects), ClusterRules: policyRules(cr.Rules)}
		file := accountFile(entry.Path)

		role, _ := entry.ObjectNames(b.in.Module)
		entry.RoleName = b.keptName(file, "ClusterRole", "", cr.Name, role)

		role, _ = entry.ObjectNames(b.in.Module)
		entry.BindingName = b.keptName(file, "ClusterRoleBinding", "", crb.Name, role)

		role, binding := entry.ObjectNames(b.in.Module)
		b.movedEntry(cr, file, role)
		b.movedEntry(crb, file, binding)

		b.decl.Access = append(b.decl.Access, entry)
		b.mark(cr)
		b.mark(crb)
	}

	for _, rb := range b.byKind("RoleBinding") {
		if b.isUsed(rb) {
			continue
		}

		role, ok := b.role(b.ns(rb), rb.RoleRef.Name)
		if ok && !b.isUsed(role) && rb.RoleRef.Kind == "Role" && len(b.roleBindingsOf(b.ns(rb), role.Name)) != 1 {
			b.unmanage(rb, fmt.Sprintf("binds the Role %s, which other bindings use too; it stays hand-written with them", role.Name))
			continue
		}

		if !ok || b.isUsed(role) || b.ns(rb) != b.in.Namespace || rb.RoleRef.Kind != "Role" {
			b.unmanage(rb, fmt.Sprintf("binds %s/%s outside the module's own Roles", rb.RoleRef.Kind, rb.RoleRef.Name))
			continue
		}

		if b.unmanagePartial(role, rb) || b.prometheus(role, rb) {
			continue
		}

		path := componentOf(role.Path, "rbac-to-us.yaml")
		name := role.Name

		// The entry name is what follows the placement prefix: access-to-<directory>- in a
		// component file, access-to-<module>- (with or without the directory) at the root.
		for _, prefix := range []string{
			"access-to-" + b.in.Module + "-" + strings.ReplaceAll(path, "/", "-") + "-",
			"access-to-" + strings.ReplaceAll(path, "/", "-") + "-",
			"access-to-" + b.in.Module + "-",
		} {
			if trimmed, ok := strings.CutPrefix(name, prefix); ok && trimmed != "" && (path != "" || prefix == "access-to-"+b.in.Module+"-") {
				name = trimmed
				break
			}
		}

		entry := rbacyaml.Access{Name: name, Path: path, When: accessWhen(role, rb),
			Labels: b.sharedLabels(role, rb), Annotations: b.sharedAnnotations(role, rb), Subjects: subjects(rb.Subjects), NamespaceRules: policyRules(role.Rules)}

		file := "templates/rbac-to-us.yaml"
		if path != "" {
			file = "templates/" + path + "/rbac-to-us.yaml"
		}

		derived, _ := entry.ObjectNames(b.in.Module)
		entry.RoleName = b.keptName(file, "Role", b.in.Namespace, role.Name, derived)

		derived, _ = entry.ObjectNames(b.in.Module)
		entry.BindingName = b.keptName(file, "RoleBinding", b.in.Namespace, rb.Name, derived)

		roleName, bindingName := entry.ObjectNames(b.in.Module)
		b.movedEntry(role, file, roleName)
		b.movedEntry(rb, file, bindingName)

		b.decl.Access = append(b.decl.Access, entry)
		b.mark(role)
		b.mark(rb)
	}
}

// prometheus recognizes the scrape access: a Role of <kind>/prometheus-metrics rules bound to the
// scraper. Each such Role becomes a prometheusAccess entry with the name and in the component
// directory it has; one whose name an entry cannot express folds into the entry of
// access-to-<module> at the root, as do several of that name.
func (b *builder) prometheus(role, rb Object) bool {
	scraper := false

	for _, s := range rb.Subjects {
		if s.Name == "d8-monitoring:scraper" || (s.Kind == "ServiceAccount" && s.Name == "prometheus" && s.Namespace == "d8-monitoring") {
			scraper = true
		}
	}

	if !scraper || len(role.Rules) == 0 {
		return false
	}

	// prometheusAccess writes `get` on the named workloads' prometheus-metrics and nothing else; a
	// Role that grants other verbs, other groups or every workload is an access entry, or stays
	// hand-written, rather than be narrowed.
	for _, r := range role.Rules {
		if len(r.NonResourceURLs) > 0 || len(r.ResourceNames) == 0 || !slices.Equal(r.APIGroups, []string{"apps"}) || !slices.Equal(r.Verbs, []string{"get"}) {
			return false
		}

		for _, res := range r.Resources {
			switch res {
			case "deployments/prometheus-metrics", "daemonsets/prometheus-metrics", "statefulsets/prometheus-metrics":
			default:
				return false
			}
		}
	}

	place, why := b.prometheusPlace(role)
	if why != "" {
		b.notef("Role %s keeps no name of its own in prometheusAccess: %s; it folds into access-to-%s in templates/rbac-to-us.yaml", role.Name, why, b.in.Module)
	}

	i := slices.IndexFunc(b.decl.PrometheusAccess, func(pa rbacyaml.PrometheusAccess) bool {
		return pa.Path == place.Path && pa.Name == place.Name
	})

	// A binding keeps its name beside a Role that keeps its own; one that folds with its Role takes the
	// entry's.
	bindingKept := false

	if i < 0 {
		place.When, place.Labels, place.Annotations = rb.When, b.sharedLabels(role, rb), b.sharedAnnotations(role, rb)

		if why == "" {
			place.BindingName = b.keptName(place.File(), "RoleBinding", b.in.Namespace, rb.Name, place.RoleName(b.in.Module))
			bindingKept = true
		}

		b.decl.PrometheusAccess = append(b.decl.PrometheusAccess, place)
		i = len(b.decl.PrometheusAccess) - 1

		if !rb.Located {
			b.notef("prometheusAccess: the template of RoleBinding %s could not be read, so whether it gated the scraper binding is unknown; add `when: .Values.global.enabledModules | has \"prometheus\"` if it did", rb.Name)
		}
	} else if !b.prometheusFolded {
		b.prometheusFolded = true
		b.notef("several Prometheus access Roles fold into one prometheusAccess (Role access-to-%s)", b.in.Module)
	}

	pa := &b.decl.PrometheusAccess[i]

	if rb.When != pa.When && !strings.HasPrefix(pa.When, "TODO") {
		pa.When = fmt.Sprintf("TODO: the scraper bindings render under different conditions (`%s`, `%s`); prometheusAccess has one", orAlways(pa.When), orAlways(rb.When))
	}

	if role.When != "" {
		b.notef("Role %s renders under `%s`; prometheusAccess writes the Role unconditionally and gates only the binding", role.Name, role.When)
	}

	for _, r := range role.Rules {
		for _, res := range r.Resources {
			switch strings.TrimSuffix(res, "/prometheus-metrics") {
			case "deployments":
				pa.Deployments = append(pa.Deployments, r.ResourceNames...)
			case "daemonsets":
				pa.DaemonSets = append(pa.DaemonSets, r.ResourceNames...)
			case "statefulsets":
				pa.StatefulSets = append(pa.StatefulSets, r.ResourceNames...)
			}
		}
	}

	sort.Strings(pa.Deployments)
	sort.Strings(pa.DaemonSets)
	sort.Strings(pa.StatefulSets)

	b.rename("Role", role.Name, pa.RoleName(b.in.Module))

	if !bindingKept {
		b.rename("RoleBinding", rb.Name, pa.BindingNameOf(b.in.Module))
	}

	for _, o := range []Object{role, rb} {
		if o.Path != "" && o.Path != pa.File() {
			b.notef("%s %s lives in %s; prometheusAccess keeps it in %s and --fix will write it there", o.Kind, o.Name, o.Path, pa.File())
		}
	}

	b.mark(role)
	b.mark(rb)

	return true
}

// prometheusPlace returns the prometheusAccess entry that keeps the scrape Role's name: path and name
// for access-to-<directory>-<name> of templates/<directory>/, name for access-to-<module>-<name>, neither
// for access-to-<module>. The directory is the one of the Role's template, else the root. A name no
// entry can express -- one the placement rule refuses -- gets the entry of access-to-<module> and the
// reason. The binding's name is the caller's: an entry carries it apart.
func (b *builder) prometheusPlace(role Object) (rbacyaml.PrometheusAccess, string) {
	candidates := []string{""}
	if dir := templateDir(role.Path); dir != "" {
		candidates = []string{dir, ""}
	}

	for _, path := range candidates {
		if path == "" && role.Name == "access-to-"+b.in.Module {
			return rbacyaml.PrometheusAccess{}, ""
		}

		prefix := "access-to-" + b.in.Module + "-"
		if path != "" {
			prefix = "access-to-" + strings.ReplaceAll(path, "/", "-") + "-"
		}

		name, ok := strings.CutPrefix(role.Name, prefix)
		if !ok || name == "" {
			continue
		}

		// The name is the one the placement rule wants in the entry's file, in the module namespace
		// the entry writes to: nothing else to ask it.
		if place := (rbacyaml.PrometheusAccess{Path: path, Name: name}); place.RoleName(b.in.Module) == role.Name {
			return place, ""
		}
	}

	if dir := templateDir(role.Path); dir != "" {
		return rbacyaml.PrometheusAccess{}, fmt.Sprintf("the placement rule names a scrape Role access-to-%s-<name> in templates/%s/rbac-to-us.yaml and access-to-%s[-<name>] in templates/rbac-to-us.yaml", strings.ReplaceAll(dir, "/", "-"), dir, b.in.Module)
	}

	return rbacyaml.PrometheusAccess{}, fmt.Sprintf("the placement rule names a scrape Role access-to-%s[-<name>] in templates/rbac-to-us.yaml", b.in.Module)
}

// templateDir returns the component directory of templates/<dir>/<file>: the directories of a
// template under templates/, when each is a name a declaration path accepts; "" for a template at
// the root.
func templateDir(path string) string {
	rest, ok := strings.CutPrefix(path, "templates/")
	if !ok {
		return ""
	}

	slash := strings.LastIndex(rest, "/")
	if slash <= 0 {
		return ""
	}

	dir := rest[:slash]

	for _, segment := range strings.Split(dir, "/") {
		if len(validation.IsDNS1123Label(segment)) > 0 {
			return ""
		}
	}

	return dir
}

// foreignBinding is the bindRoles entry of an account's RoleBinding to a Role of another namespace;
// the binding keeps its name as keptName says.
func (b *builder) foreignBinding(rb Object, path, account string) rbacyaml.RoleRef {
	ref := rbacyaml.RoleRef{Namespace: b.ns(rb), Name: rb.RoleRef.Name}
	derived := rbaccontract.AccountForeignBindingName(b.in.Module, path, account, ref.Namespace, ref.Name)
	ref.BindingName = b.keptName(accountFile(path), "RoleBinding", ref.Namespace, rb.Name, derived)

	return ref
}

// placementAccepts asks the placement rule, with its exclusions, about an object the declaration
// would write under a name the module already has. Without the question answered every name is
// derived, as the placement rule wants it.
func (b *builder) placementAccepts(path, kind, name, namespace string) bool {
	return b.in.PlacementAccepts != nil && b.in.PlacementAccepts(path, kind, name, namespace)
}

func (b *builder) leftovers() {
	for _, o := range b.in.Objects {
		if b.isUsed(o) {
			continue
		}

		switch o.Kind {
		case "ClusterRole":
			b.unmanage(o, "bound to nothing the declaration describes")
		case "Role":
			b.unmanage(o, b.unboundRoleWhy(o))
		case "ClusterRoleBinding", "RoleBinding", "ServiceAccount":
			b.unmanage(o, "not described")
		}
	}
}

// unboundRoleWhy says why a Role stays hand-written. A Role an account binds with bindRoles is one
// the declaration names and does not write; in a template the declaration writes it keeps the fix
// off that file (dry run on security-events-manager, 2026-10-09).
func (b *builder) unboundRoleWhy(o Object) string {
	ref := rbacyaml.RoleRef{Namespace: b.ns(o), Name: o.Name}

	var accounts []string

	for _, sa := range b.decl.ServiceAccounts {
		if slices.ContainsFunc(sa.BindRoles, func(r rbacyaml.RoleRef) bool { return r.Refers(ref.Namespace, ref.Name) }) {
			accounts = append(accounts, sa.Name)
		}
	}

	if len(accounts) == 0 {
		return "bound to nothing the declaration describes"
	}

	why := "bindRoles of " + strings.Join(accounts, ", ") + " binds it, and the declaration names the Role without writing it"

	for _, path := range b.in.LeftAsIs {
		if path == o.Path {
			return why + " -- move it to a template the declaration does not write: --fix leaves " + o.Path + " as it is while the Role is there"
		}
	}

	return why
}

func (b *builder) resources() {
	keys := make([][2]string, 0, len(b.res))
	for k := range b.res {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}

		return keys[i][1] < keys[j][1]
	})

	for _, k := range keys {
		group, resource := k[0], k[1]
		acc := b.res[k]
		e := rbacyaml.Resource{Group: group, Resource: resource}

		base := resource
		if i := strings.IndexByte(base, '/'); i >= 0 {
			base = base[:i]
		}

		scope, fromCRD := b.in.CRDs[group+"/"+base]

		switch {
		case fromCRD:
			// The CRD in crds/ is the source of the scope (ADR); writing it out would be a second
			// copy that validation has to keep in step. A CRD that only an edition overlay ships
			// is the one case where a lint of the base directory asks for scope: the author adds
			// it then, as the validation message says.
		case resource == "*":
			e.Scope, scope = rbacyaml.ScopeCluster, rbacyaml.ScopeCluster
			e.Reason = "TODO: the templates grant the whole group; say why the resource names are not known statically"
		default:
			if s, ok := rbacyaml.WellKnownScope(group, base); ok {
				scope = s
			} else {
				// A TODO value, not only a note: the run that writes the file keeps its finding, and
				// the declaration does not validate until a person fills it.
				scope = scopeTODO
			}

			if !strings.Contains(resource, "/") {
				e.Scope = scope
			}
		}

		if len(acc.namespace) > 0 && scope == rbacyaml.ScopeCluster {
			b.notef("%s/%s: cluster-scoped, yet granted in a namespace capability -- the rule granted nothing through a RoleBinding and is dropped from namespace", group, resource)

			acc.namespace = map[string]map[string]struct{}{}
		}

		if len(acc.system) > 0 && scope == rbacyaml.ScopeNamespaced && e.Reason == "" {
			e.Reason = "TODO: a namespaced resource granted cluster-wide, as the templates did; confirm or move it to namespace"
		}

		if conditions := b.conditionalKeys[k]; len(conditions) > 0 {
			e.Reason = conditionalReason(conditions, e.Reason)
		}

		e.Namespace, e.System, e.Legacy = sortedLevels(acc.namespace), sortedLevels(acc.system), sortedLevels(acc.legacy)

		// A grant limited to resourceNames is never widened to every object, at any level: it
		// stays out of the entry and is named for the author. When nothing else grants the
		// resource, the entry is left undecided and coverage keeps the run red until it is.
		if restricted := b.restricted[k]; len(restricted) > 0 {
			sort.Strings(restricted)

			if !e.HasLevels() {
				e = rbacyaml.Resource{Group: group, Resource: resource, Scope: e.Scope,
					NoAccess: "TODO: the templates limited this grant to specific resourceNames, which the format cannot express; grant the levels to every object or keep denying"}
				b.notef("%s/%s: every grant carried resourceNames; left as noAccess TODO instead of widening it to every object (%s)", group, resource, strings.Join(restricted, "; "))
			} else {
				b.notef("%s/%s: grants limited to resourceNames are not carried over, the format would grant them on every object: %s", group, resource, strings.Join(restricted, "; "))
			}
		}

		if !e.HasLevels() && e.NoAccess == "" {
			continue
		}

		b.decl.Resources = append(b.decl.Resources, e)
	}

	crdKeys := make([]string, 0, len(b.in.CRDs))
	for k := range b.in.CRDs {
		crdKeys = append(crdKeys, k)
	}

	sort.Strings(crdKeys)

	for _, k := range crdKeys {
		group, plural, _ := strings.Cut(k, "/")
		declared := false

		for _, r := range b.decl.Resources {
			if r.Group == group && r.Resource == plural {
				declared = true
			}
		}

		if !declared {
			// No scope: the CRD in crds/ carries it, as for every CRD-backed entry above.
			b.decl.Resources = append(b.decl.Resources, rbacyaml.Resource{Group: group, Resource: plural,
				NoAccess: "TODO: no user-facing access in the templates today; grant levels or say why users get none"})
		}
	}

	b.noteSubsystems()

	if len(b.texts) > 0 {
		b.decl.Capabilities = b.texts
	}
}

// noteSubsystems proposes the module.yaml change when the subsystems the rendered system
// capabilities aggregate into differ from those module.yaml declares. The declaration sets no
// subsystems: the system capabilities aggregate into those of module.yaml only, which the platform
// test (testing/rbacv2 in deckhouse) holds equal to the lineages they carry, and contract reports
// the difference until one side follows the other.
//
// It proposes only what contract accepts in module.yaml: a subsystem of the role model, or one of
// the module's own (b.in.Subsystems holds those of module.yaml the render backs). A lineage of the
// legacy scheme is proposed as the subsystem that replaced it; the system, namespace and project
// lineages and an unknown one are not, as contract reports the label itself.
func (b *builder) noteSubsystems() {
	var carried []string

	for l := range b.lineages {
		if s, ok := b.carriedSubsystem(l); ok && !slices.Contains(carried, s) {
			carried = append(carried, s)
		}
	}

	if len(carried) == 0 {
		return
	}

	sort.Strings(carried)

	declared := slices.Clone(b.in.Subsystems)
	sort.Strings(declared)
	declared = slices.Compact(declared)

	if slices.Equal(carried, declared) {
		return
	}

	var missing, extra []string

	for _, s := range carried {
		if !slices.Contains(declared, s) {
			missing = append(missing, s)
		}
	}

	for _, s := range declared {
		if !slices.Contains(carried, s) {
			extra = append(extra, s)
		}
	}

	var change []string
	if len(missing) > 0 {
		change = append(change, "declare "+strings.Join(missing, ", ")+" in module.yaml subsystems")
	}

	if len(extra) > 0 {
		pronoun := "it"
		if len(extra) > 1 {
			pronoun = "them"
		}

		change = append(change, "remove "+strings.Join(extra, ", ")+" from module.yaml subsystems if the module is not part of "+pronoun)
	}

	b.notef("the system capabilities aggregate into the subsystems [%s] and module.yaml declares [%s]: %s. The declaration takes the subsystems from module.yaml only, so the --fix of the templates follows module.yaml, and contract reports the difference until the two agree",
		strings.Join(carried, ", "), strings.Join(declared, ", "), strings.Join(change, "; "))
}

// carriedSubsystem maps a lineage a system capability carries to the module.yaml subsystem it stands
// for: a subsystem of the role model or of the module's own is itself, and a lineage of the legacy
// scheme is the subsystem that replaced it, as the unknown-lineage finding of contract and the
// subsystems finding of rbac.yaml name it. False for the system, namespace and project lineages and
// for an unknown one, which module.yaml cannot declare.
func (b *builder) carriedSubsystem(lineage string) (string, bool) {
	if replacement, ok := rbaccontract.ReplacementOf(lineage); ok {
		return replacement, true
	}

	switch lineage {
	case rbaccontract.LineageSystem, rbaccontract.LineageNamespace, rbaccontract.LineageProject:
		return "", false
	}

	if rbaccontract.IsSubsystem(lineage) || slices.Contains(b.in.Subsystems, lineage) {
		return lineage, true
	}

	return "", false
}

// componentOf returns the component directory of templates/<component>/<file>, "" for the root file
// or any other template.
func componentOf(path, file string) string {
	rest, ok := strings.CutPrefix(path, "templates/")
	if !ok || !strings.HasSuffix(rest, "/"+file) {
		return ""
	}

	return strings.TrimSuffix(rest, "/"+file)
}

func policyRules(rules []rbacv1.PolicyRule) []rbacyaml.PolicyRule {
	out := make([]rbacyaml.PolicyRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, rbacyaml.PolicyRule{APIGroups: r.APIGroups, Resources: r.Resources, ResourceNames: r.ResourceNames, NonResourceURLs: r.NonResourceURLs, Verbs: r.Verbs})
	}

	return out
}

func subjects(list []rbacv1.Subject) []rbacyaml.Subject {
	out := make([]rbacyaml.Subject, 0, len(list))
	for _, s := range list {
		out = append(out, rbacyaml.Subject{Kind: s.Kind, Name: s.Name, Namespace: s.Namespace})
	}

	return out
}

// subset reports whether every item of a is in b.
func subset(a, b []string) bool {
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}

	return true
}

// markAccount marks an object imported with an account: it carries the account's app label.
func (b *builder) markAccount(o Object) {
	b.mark(o)
	b.account[o.identity()] = true
	b.current = append(b.current, o)
}

// variantsOf names the render variants that rendered the object; empty without --matrix.
func (b *builder) variantsOf(o Object) string {
	return b.in.Variants[o.Kind+"/"+o.Namespace+"/"+o.Name]
}

// partial reports whether some render variants did not render the object.
func (b *builder) partial(o Object) bool {
	return b.partialIDs[o.Kind+"/"+o.Namespace+"/"+o.Name]
}

// partialGrant records a capability or a legacy role only some render variants rendered against
// the resources it grants: resources[] have no `when`, and the rewritten role would render for
// every value, so the entries get a TODO reason the run stays red for (review of #479, finding 41).
func (b *builder) partialGrant(o Object) {
	// A condition read from the template is handled by conditional.
	if !b.partial(o) || o.When != "" {
		return
	}

	msg := fmt.Sprintf("ClusterRole %s renders only under some of the linted values", o.Name)

	for _, r := range o.Rules {
		groups := r.APIGroups
		if len(groups) == 0 {
			groups = []string{""}
		}

		for _, g := range groups {
			for _, rs := range r.Resources {
				key := [2]string{g, rs}
				if !slices.Contains(b.conditionalKeys[key], msg) {
					b.conditionalKeys[key] = append(b.conditionalKeys[key], msg)
				}
			}
		}
	}
}

// unmanagePartial keeps hand-written what renders only under some of the linted values where the
// declaration has no `when` for it: written unconditionally, it would grant for every value
// (review of #479, finding 41).
func (b *builder) unmanagePartial(objects ...Object) bool {
	for _, o := range objects {
		// A condition read from the template is in the declaration.
		if !b.partial(o) || o.When != "" {
			continue
		}

		for _, p := range objects {
			b.unmanage(p, "renders only under some of the linted values, and the declaration has no `when` for it here")
			b.mark(p)
			b.partialKept = append(b.partialKept, p)
		}

		return true
	}

	return false
}

// dropped notes, per object the declaration describes, what a rewrite drops without the
// format saying so: labels and annotations it has no field for (review of #479, finding 40).
func (b *builder) dropped() {
	for _, o := range b.in.Objects {
		id := o.identity()
		if !b.isUsed(o) || b.unmanagedIDs[id] {
			continue
		}

		// Accounts, access entries and the scrape access carry their labels and annotations; a
		// capability carries the generator's and its capabilities entry's labels, a legacy role
		// only the generator's.
		if !b.ownedByClass(o) {
			continue
		}

		var lost []string

		capability := o.Labels[rbaccontract.LabelKind] == rbaccontract.KindCapability

		for _, k := range slices.Sorted(maps.Keys(o.Labels)) {
			if capability || k == rbaccontract.LabelHeritage || k == rbaccontract.LabelModule || strings.HasPrefix(k, "rbac.deckhouse.io/") || (k == "app" && b.account[id]) {
				continue
			}

			lost = append(lost, "label "+k)
		}

		for _, k := range slices.Sorted(maps.Keys(o.Annotations)) {
			if strings.HasPrefix(k, "meta.helm.sh/") || strings.HasPrefix(k, "rbac.deckhouse.io/") || k == rbaccontract.AccessLevelAnnotation || slices.Contains(rbaccontract.I18nAnnotations, k) {
				continue
			}

			lost = append(lost, "annotation "+k)
		}

		if len(lost) > 0 {
			b.notef("%s %s (%s) carries what the format does not describe (%s); the fix drops it", o.Kind, o.Name, o.Path, strings.Join(lost, ", "))
		}
	}
}

// sharedWithDeclared notes a partially rendered object kept hand-written in a file the declaration
// writes objects into: the file stays a lint finding without a fix while it holds the object
// (review of #479, finding 48).
func (b *builder) sharedWithDeclared() {
	for _, kept := range b.partialKept {
		for _, o := range b.in.Objects {
			if o.Path == kept.Path && b.isUsed(o) && !b.unmanagedIDs[o.identity()] {
				b.notef("%s %s stays hand-written in %s, which the declaration also writes: move it to the rbac-for-us.yaml of another component directory (the placement rule accepts it in any): until then %s gets no fix", kept.Kind, kept.Name, kept.Path, kept.Path)

				break
			}
		}
	}
}

// setAsideAccount keeps an account hand-written with the bindings that bind only it and the
// module's own roles only they bind.
func (b *builder) setAsideAccount(sa Object, why string) {
	b.unmanage(sa, why)
	b.mark(sa)

	for _, kind := range []string{"ClusterRoleBinding", "RoleBinding"} {
		for _, binding := range b.byKind(kind) {
			if b.isUsed(binding) || !subjectsAreOnly(binding, sa.Name, b.ns(sa)) {
				continue
			}

			b.unmanage(binding, "binds "+sa.Name+", which stays hand-written")
			b.mark(binding)

			if binding.RoleRef.Kind == "ClusterRole" {
				if cr, ok := b.clusterRole(binding.RoleRef.Name); ok && !b.isUsed(cr) && b.ownClusterRole(cr) && len(b.bindingsOf(cr.Name)) == 1 {
					b.unmanage(cr, "bound only to "+sa.Name+", which stays hand-written")
					b.mark(cr)
				}
			} else if role, ok := b.role(b.ns(binding), binding.RoleRef.Name); ok && !b.isUsed(role) && len(b.roleBindingsOf(b.ns(binding), role.Name)) == 1 {
				b.unmanage(role, "bound to "+sa.Name+", which stays hand-written")
				b.mark(role)
			}
		}
	}
}

// copyAnnotations returns the annotations a declaration can carry: Helm's own meta.helm.sh keys
// are stamped at install time and the rbac.deckhouse.io keys are the generator's.
func copyAnnotations(in map[string]string) map[string]string {
	var out map[string]string

	for k, v := range in {
		if strings.HasPrefix(k, "meta.helm.sh/") || strings.HasPrefix(k, "rbac.deckhouse.io/") {
			continue
		}

		if out == nil {
			out = make(map[string]string, len(in))
		}

		out[k] = v
	}

	return out
}

// orAlways names an empty condition in a note.
func orAlways(when string) string {
	if when == "" {
		return "no condition"
	}

	return when
}

// accessWhen is the condition of an access entry: its role and its binding render together, or
// the entry holds a decision for a person.
func accessWhen(role, binding Object) string {
	if role.When == binding.When {
		return binding.When
	}

	return fmt.Sprintf("TODO: %s %s renders under `%s`, %s %s under `%s`; the access entry has one condition", role.Kind, role.Name, orAlways(role.When), binding.Kind, binding.Name, orAlways(binding.When))
}

// copyLabels returns the labels a declaration carries: helm_lib_module_labels writes heritage and
// module on every object itself.
func copyLabels(in map[string]string) map[string]string {
	var out map[string]string

	for k, v := range in {
		if k == rbaccontract.LabelHeritage || k == rbaccontract.LabelModule {
			continue
		}

		if out == nil {
			out = make(map[string]string, len(in))
		}

		out[k] = v
	}

	return out
}

// sharedLabels are the labels of an entry whose role and binding the declaration writes with one
// set; the binding's set is kept, and a role with another is noted.
func (b *builder) sharedLabels(role, binding Object) map[string]string {
	labels := copyLabels(binding.Labels)
	if !maps.Equal(labels, copyLabels(role.Labels)) {
		b.notef("%s %s and %s %s carry different labels; the entry has one set, the binding's is kept", role.Kind, role.Name, binding.Kind, binding.Name)
	}

	return labels
}

// sharedAnnotations is sharedLabels for annotations.
func (b *builder) sharedAnnotations(role, binding Object) map[string]string {
	annotations := copyAnnotations(binding.Annotations)
	if !maps.Equal(annotations, copyAnnotations(role.Annotations)) {
		b.notef("%s %s and %s %s carry different annotations; the entry has one set, the binding's is kept", role.Kind, role.Name, binding.Kind, binding.Name)
	}

	return annotations
}
