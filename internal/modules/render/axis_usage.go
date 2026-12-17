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

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"text/template/parse"

	"sigs.k8s.io/yaml"
)

// UnusedAxes reports module-relative fields that cannot affect a manifest.
// Every root and every local definition is checked, even if unreachable.
// Unknown code disables this optimization for the entire snapshot.
func (s *Snapshot) UnusedAxes(moduleKey string, paths [][]string) [][]string {
	if s == nil || s.trace || moduleKey == "" || moduleKey == "global" || len(paths) == 0 {
		return nil
	}

	u := axisUsage{key: moduleKey}

	u.unused = slices.DeleteFunc(slices.Clone(paths), func(path []string) bool { return len(path) == 0 })
	if !s.checkUsage(&u) || len(u.unused) == 0 {
		return nil
	}

	return u.unused
}

// CanReuseWebProfile checks the sole value changed by the built-in web
// profile. The reviewed library entry points do not read this field.
func (s *Snapshot) CanReuseWebProfile() bool {
	u := axisUsage{key: "global", unused: [][]string{{"modules", "publicDomainTemplate"}}}
	return s.checkUsage(&u) && len(u.unused) == 1
}

// Cached helper output must be independent of the calling template.
func (s *Snapshot) canMemoizeIncludes() bool {
	return s.checkUsage(&axisUsage{memoize: true})
}

func (s *Snapshot) checkUsage(u *axisUsage) bool {
	if s == nil || s.trace {
		return false
	}

	u.local = map[string]bool{}

	var (
		roots   []*parse.ListNode
		library []string
	)

	for _, f := range s.files {
		switch {
		case f.Name == "Chart.yaml":
			var meta struct {
				Dependencies []any `json:"dependencies"`
			}
			if yaml.Unmarshal(f.Data, &meta) != nil || len(meta.Dependencies) > 0 {
				return false
			}
		case f.Name == "templates/"+imageStubFile && bytes.Equal(f.Data, imageStubTemplate):
			// The injected image helpers use only .Values.global and fixed digests.
		case strings.HasPrefix(f.Name, "templates/"):
			t := parse.New(f.Name)
			t.Mode = parse.SkipFuncCheck

			trees := map[string]*parse.Tree{}
			if _, err := t.Parse(string(f.Data), "{{", "}}", trees); err != nil {
				return false
			}

			for name, tree := range trees {
				if name != f.Name {
					if strings.Contains(name, "/") || strings.HasPrefix(strings.TrimLeft(name, "_"), "helm_lib_") || u.local[name] {
						return false
					}

					u.local[name] = true
				}

				roots = append(roots, tree.Root)
			}
		case strings.HasPrefix(f.Name, "charts/helm_lib/templates/") || f.Name == "charts/helm_lib/Chart.yaml":
			library = append(library, fmt.Sprintf("%s:%x\n", f.Name, sha256.Sum256(f.Data)))
		case f.Name == "charts/helm_lib/LICENSE" || f.Name == "charts/helm_lib/README.md":
		case strings.HasPrefix(f.Name, "charts/"), strings.HasPrefix(f.Name, "ts/"), strings.HasPrefix(f.Name, ".werf"),
			strings.HasSuffix(f.Name, ".tpl"), f.Name == "requirements.yaml", f.Name == "values.schema.json", f.Name == "patches.yaml":
			return false
		}
	}

	if len(library) > 0 {
		// The reviewed helm_lib helpers below have indirect reads
		// through module names and can run tpl on external .tpl assets.
		// Pin their transitive implementations and reject those assets above.
		digest := libraryDigest(library)
		if !knownLibrary(digest) {
			return false
		}

		// These additional analysis contracts are pinned to 1.72.49.
		u.perTemplate = u.perTemplate && digest == helmLib17249
		u.library = true
		u.read([]string{"highAvailability"}, "")
		u.read([]string{"nodeSelector"}, "")
		u.read([]string{"tolerations"}, "")
	}

	for _, root := range roots {
		if !u.walk(root, false) {
			return false
		}
	}

	return true
}

const helmLib17249 = "a963226f8cb0105737db6e1593c4cf5e825acc673d5f620254d16686fef5b308"

func libraryDigest(library []string) string {
	slices.Sort(library)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(library, ""))))
}

func reviewedLibrary(library []string) bool { return knownLibrary(libraryDigest(library)) }

func knownLibrary(digest string) bool {
	switch digest {
	case "7ed1d48240906df2762dab6eaf250c238dd7b0783f97a47f309daec43839ddc3", // 1.72.31
		helmLib17249:
		return true
	}

	return false
}

type axisUsage struct {
	perTemplate bool
	key         string
	local       map[string]bool
	library     bool
	memoize     bool
	noImages    bool
	unused      [][]string
}

// A read of a map consumes its entire subtree, except a key replaced
// unconditionally on a private copy before the map escapes.
func (u *axisUsage) read(path []string, overwritten string) {
	u.unused = slices.DeleteFunc(u.unused, func(p []string) bool {
		n := min(len(path), len(p))
		if !slices.Equal(path[:n], p[:n]) {
			return false
		}

		return overwritten == "" || len(p) != len(path)+1 || p[n] != overwritten
	})
}

func (u *axisUsage) field(path []string) bool {
	if len(path) == 0 || path[0] == "Subcharts" {
		return false
	}

	if u.memoize && (path[0] == "Release" || path[0] == "Template") {
		return false
	}

	if path[0] == "Values" {
		if len(path) < 2 {
			return false
		}

		if valuesMethod(path[1]) {
			return false
		}

		if path[1] == u.key {
			u.read(path[2:], "")
		}
	}

	return true
}

// Inside with/range the expression supplying dot is already accounted for.
// Neither the full root nor .Values may escape into arbitrary expressions.
func (u *axisUsage) walk(node parse.Node, scoped bool) bool {
	switch n := node.(type) {
	case *parse.ListNode:
		if n != nil {
			return u.all(n.Nodes, scoped)
		}
	case *parse.IfNode:
		return u.walk(n.Pipe, scoped) && u.walk(n.List, scoped) && u.walk(n.ElseList, scoped)
	case *parse.WithNode:
		return u.walk(n.Pipe, scoped) && u.walk(n.List, true) && u.walk(n.ElseList, scoped)
	case *parse.RangeNode:
		return u.walk(n.Pipe, scoped) && u.walk(n.List, true) && u.walk(n.ElseList, scoped)
	case *parse.ActionNode:
		// A local helper may receive (list . ...); only element zero may
		// contain the root. Keep that alias subject to the same field checks.
		if n.Pipe.String() == "$context := index . 0" {
			return !u.memoize || !scoped
		}

		return u.walk(n.Pipe, scoped)
	case *parse.PipeNode:
		if u.memoize {
			for _, decl := range n.Decl {
				if decl.Ident[0] == "$context" || decl.Ident[0] == "$" {
					return false
				}
			}
		}

		for i, c := range n.Cmds {
			// A pipeline supplies an extra final argument. Never apply
			// the direct-call contracts below to that form.
			if i > 0 {
				if !u.all(c.Args, scoped) {
					return false
				}

				continue
			}

			if !u.walk(c, scoped) {
				return false
			}
		}
	case *parse.CommandNode:
		return u.command(n, scoped)
	case *parse.DotNode:
		return scoped
	case *parse.VariableNode:
		if n.Ident[0] == "$" || n.Ident[0] == "$context" {
			return u.field(n.Ident[1:])
		}
	case *parse.FieldNode:
		return u.field(n.Ident)
	case *parse.IdentifierNode:
		switch n.Ident {
		case "fail", "append", "tuple", "b64enc", "trim", "trimSuffix", "toString":
			return true
		}

		var d dependencies
		d.function(n.Ident, "")

		return !d.dynamic && !d.writes
	case *parse.NumberNode, *parse.TextNode, *parse.StringNode, *parse.BoolNode, *parse.NilNode:
	default:
		return false
	}

	return true
}

func (u *axisUsage) all(nodes []parse.Node, scoped bool) bool {
	for _, n := range nodes {
		if !u.walk(n, scoped) {
			return false
		}
	}

	return true
}

func (u *axisUsage) command(c *parse.CommandNode, scoped bool) bool {
	args := c.Args

	fn, ok := args[0].(*parse.IdentifierNode)
	if !ok {
		return u.all(args, scoped)
	}

	switch fn.Ident {
	case "include":
		return len(args) == 3 && u.include(args[1], args[2], scoped)
	case "printf":
		// Arbitrary formats can expose per-render addresses via %p.
		if len(args) < 2 {
			return false
		}

		format, ok := args[1].(*parse.StringNode)

		return ok && !strings.Contains(strings.ReplaceAll(format.Text, "%s", ""), "%") && u.all(args[2:], scoped)
	case "index":
		if len(args) == 3 && args[1].String() == "." && args[2].String() == "1" {
			return true
		}
	case "dig":
		field, ok := args[len(args)-1].(*parse.FieldNode)
		if len(args) < 4 || !ok || len(field.Ident) != 2 || field.Ident[0] != "Values" {
			return false
		}

		if field.Ident[1] != u.key {
			return u.all(args[1:], scoped)
		}

		path := make([]string, 0, len(args)-3)
		for _, arg := range args[1 : len(args)-2] {
			key, ok := arg.(*parse.StringNode)
			if !ok {
				return false
			}

			path = append(path, key.Text)
		}

		u.read(path, "")

		return u.walk(args[len(args)-2], scoped)
	case "set":
		if len(args) != 4 || !copiedMap(args[1]) {
			return false
		}

		key, ok := args[2].(*parse.StringNode)
		if !ok {
			return false
		}

		copyArg := commandArgs(args[1])[1]

		p, ok := copyArg.(*parse.PipeNode)
		if !ok || len(p.Cmds) != 2 || p.Cmds[1].String() != "default dict" || len(p.Cmds[0].Args) != 1 {
			return false
		}

		field, ok := p.Cmds[0].Args[0].(*parse.FieldNode)
		if !ok || len(field.Ident) < 3 || field.Ident[0] != "Values" || valuesMethod(field.Ident[1]) {
			return false
		}

		if field.Ident[1] == u.key {
			u.read(field.Ident[2:], key.Text)
		}

		return u.walk(args[3], scoped)
	}

	return u.all(args, scoped)
}

func (u *axisUsage) include(name, arg parse.Node, scoped bool) bool {
	local := false

	if id, ok := name.(*parse.StringNode); ok {
		if u.noImages && strings.HasPrefix(id.Text, "helm_lib_module_") && strings.Contains(id.Text, "image") {
			return false
		}

		local = u.local[id.Text]
		// The wrapper emits an image call. It may be analyzed for module
		// reads but cannot be treated as an image-free cache hit.
		known := axisLibraryHelper(id.Text)
		if u.perTemplate {
			switch id.Text {
			case "helm_lib_module_init_container_iptables_wrapper", "helm_lib_module_ephemeral_storage_logs_with_extra":
				known = true
			}
		}

		if !local && (!u.library || !known) {
			return false
		}
	} else {
		// Checksum includes of other manifests use a fixed relative path.
		parts := commandArgs(name)
		if len(parts) != 3 || parts[0].String() != "print" || (parts[1].String() != "$.Template.BasePath" && parts[1].String() != "$context.Template.BasePath") {
			return false
		}

		if u.memoize {
			want := "."
			if parts[1].String() == "$context.Template.BasePath" {
				want = "$context"
			}

			if scoped || arg.String() != want {
				return false
			}
		}

		suffix, ok := parts[2].(*parse.StringNode)
		if !ok || !strings.HasPrefix(suffix.Text, "/") {
			return false
		}
	}

	args := commandArgs(arg)
	if len(args) >= 2 && (args[0].String() == "list" || args[0].String() == "tuple") {
		if !u.all(args[2:], scoped) {
			return false
		}

		arg = args[1]
	}

	switch arg.String() {
	case ".", "$", "$context":
		return !u.memoize || !local || !scoped
	}

	return (!u.memoize || !local) && u.walk(arg, scoped)
}

// Only the reviewed entry points may receive a full Helm context.
func axisLibraryHelper(name string) bool {
	switch strings.TrimPrefix(name, "helm_lib_") {
	case "container_kube_rbac_proxy_resources", "deployment_on_master_strategy_and_replicas_for_ha",
		"get_api_version_by_kind", "grafana_dashboard_definitions", "is_ha_to_value", "kind_exists",
		"kube_rbac_proxy_ca_certificate", "module_common_image", "module_image", "module_labels",
		"module_container_security_context_pss_restricted_flexible",
		"module_container_security_context_read_only_root_filesystem_capabilities_drop_all",
		"module_container_security_context_read_only_root_filesystem_capabilities_drop_all_and_add",
		"module_container_security_context_run_as_user_deckhouse_pss_restricted",
		"module_ephemeral_storage_only_logs", "module_pod_security_context_run_as_user_deckhouse",
		"module_pod_security_context_run_as_user_deckhouse_with_writable_fs", "module_pod_security_context_run_as_user_root",
		"node_selector", "pod_anti_affinity_for_ha", "prevent_ds_eviction_annotation", "priority_class",
		"prometheus_rules", "resources_management_pod_resources", "resources_management_vpa_spec",
		"tolerations", "vpa_kube_rbac_proxy_resources":
		return strings.HasPrefix(name, "helm_lib_")
	}

	return false
}
