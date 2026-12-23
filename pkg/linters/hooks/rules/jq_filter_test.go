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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/itchyny/gojq"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestJQProjection(t *testing.T) {
	for _, filter := range []string{
		".metadata.managedFields", ".metadata.managedFields[].manager", ".metadata.managedFields[0].fieldsV1",
		".metadata | {managedFields}", ".metadata.managedFields | map(.manager)",
		".spec", ".spec.template.metadata.creationTimestamp", ".metadata.name",
		`{name: .metadata.name, namespace: .metadata.namespace, replicas: (.spec.replicas // 1)}`,
		`{spec, metadata: {labels: .metadata.labels, annotations: .metadata.annotations["example.org/key"]}}`,
		`.["metadata"]["name"]`, `.metadata | {name, namespace}`, `.spec.items[] | {name}`,
		`select(.metadata.labels.app == "test") | .spec`, `[.spec, .metadata.name]`,
		`"name=\(.metadata.name)"`,
	} {
		t.Run(filter, func(t *testing.T) { err := validateKindProjection(filter, ""); require.NoError(t, err) })
	}

	for _, filter := range []string{
		"", " ", ".", "..", ".metadata", ".metadata?", "{metadata}", "{spec, status}", ".status", ".data", "null", `".metadata.name"`,
		".metadata.resourceVersion", ".metadata.creationTimestamp", ".metadata.deletionTimestamp",
		".metadata.managedFields[].time", ".metadata.managedFields | map(.time)",
		".metadata.managedFields[] | .time", ".spec[.metadata.resourceVersion]", ".metadata.uid", ".metadata.generation", ".metadata[]", ".metadata | {name, generation}",
		`.metadata["resourceVersion"]`, `{name:.metadata.name, extra:.}`, `{spec, extra:.metadata}`,
		`.spec, .metadata.resourceVersion`, `.metadata[.spec.key]`, `.metadata.name // .status`,
		`select(.metadata.name)`, `select(.metadata.uid) | .spec`, `.spec = .spec`, `.spec[`,
		`"\(.metadata.uid)"`, `. as $all | .spec | $all`,
	} {
		t.Run(filter, func(t *testing.T) { err := validateKindProjection(filter, ""); require.Error(t, err) })
	}
}

func TestJQFilterRule(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "hooks", "batch", "internal")
	require.NoError(t, os.MkdirAll(dir, 0755))

	for name, src := range map[string]string{
		"filter.go": `package hooks
const filter = ".metadata." + "name"
var stable = ".spec"
`,
		"hook.go": `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
type subscription = sdk.KubernetesConfig
var _ = registry.RegisterFunc(&sdk.HookConfig{
 Kubernetes: []sdk.KubernetesConfig{
  {Kind:"Deployment"},
  {Kind:"Deployment", JqFilter:filter},
  {Kind:"Deployment", JqFilter:stable},
  {Kind:"Deployment", JqFilter:".metadata.resourceVersion"},
 },
}, handler)
var sub = subscription{Kind:"Deployment", JqFilter:" "}
func config(dynamic string) {
 local := ".spec"
 _ = sdk.KubernetesConfig{JqFilter:local}
 _ = &sdk.ApplicationKubernetesConfig{JqFilter:dynamic}
}
`,
		"legacy.go": `package hooks
import "github.com/flant/addon-operator/pkg/module_manager/go_hook"
var legacy = []go_hook.KubernetesConfig{{Kind:"Deployment"}}
`,
		"hook_test.go": "ignored",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0600))
	}

	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetPathMock.Return(root)

	for _, impact := range []pkg.Level{pkg.Error, pkg.Warn, pkg.Ignored} {
		errs := errors.NewLintRuleErrorsList()
		NewJQFilterRule(m, errs.WithMaxLevel(&impact)).Check(t.Context())
		found := errs.GetErrors()
		require.Len(t, found, 4, "%+v", found)

		for i, line := range []int{7, 10, 13, 17} {
			require.Equal(t, line, found[i].LineNumber)
			require.Equal(t, "hooks/batch/internal/hook.go", found[i].FilePath)
			require.Equal(t, JQFilterRuleName, found[i].RuleID)
			require.Contains(t, found[i].Text, []string{"requires JqFilter", "resourceVersion", "non-empty", "cannot verify"}[i])
			require.Equal(t, pkg.Error, found[i].Level)
		}
	}
}

func TestProjectionScope(t *testing.T) {
	for _, tc := range []struct {
		kind, filter string
		valid        bool
	}{
		{"Deployment", "(.metadata.generation // .metadata.resourceVersion) == .status.observedGeneration", false},
		{"Node", ".spec", false}, {"Node", ".spec.taints", true}, {"Node", ".metadata.labels", true}, {"Node", ".metadata.annotations", false},
		{"Node", `{os: .status.nodeInfo.osImage, kernel: .status.nodeInfo.kernelVersion, zone: .metadata.labels["zone"]}`, true},
		{"Node", ".status", false}, {"Node", ".status[]", false}, {"Node", ".metadata.managedFields", true},
		{"Secret", `.data["tls.crt"]`, true}, {"Secret", `.data | .token`, true},
		{"Secret", `{data:.data}`, false}, {"Secret", `.data[]`, false}, {"Secret", `.data[.metadata.name]`, false},
		{"Secret", `{config:.data[.metadata.annotations["example.org/cluster"]]}`, true},
		{"ConfigMap", `.data[.metadata.labels.region]`, true},
		{"Secret", `.data[.metadata.annotations[]]`, false},
		{"Secret", `.data[.metadata.annotations.cluster[]]`, false},
		{"Secret", `.data[.metadata.annotations[.metadata.name]]`, false},
		{"Secret", `.data[.metadata.annotations.cluster:]`, false},
		{"Secret", `.data[.metadata.annotations.cluster, .metadata.labels.region]`, false},
		{"Secret", `.data[.metadata.resourceVersion]`, false},
		{"Secret", `(.data // {}) | with_entries(select(.key | IN("username","password")))`, true},
		{"Secret", `(.data // {}) | with_entries(select(.key=="username"))`, true},
		{"Secret", `(.data // {}) | with_entries(select(.key!="username"))`, false},
		{"Secret", `.data // {}`, false}, {"StorageClass", ".allowVolumeExpansion", true},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			err := validateKindProjection(tc.filter, tc.kind)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestJQStability(t *testing.T) {
	for _, filter := range []string{".metadata.resourceVersion", "{v:.metadata.generation}", "{t:.metadata.deletionTimestamp}"} {
		q, err := gojq.Parse(filter)
		require.NoError(t, err)
		code, err := gojq.Compile(q)
		require.NoError(t, err)
		require.ErrorContains(t, checkStability(q, code, stableInputs{}), "snapshot changes")
	}

	for _, filter := range []string{"repeat(1)", ".spec | range(10000000)", ".spec[]"} {
		q, err := gojq.Parse(filter)
		require.NoError(t, err)
		require.False(t, probeable(q))
	}
}

func TestImportedFiltersAndSelectors(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "hooks", "go")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "internal"), 0755))

	for name, src := range map[string]string{
		"register.go": registrationSource,
		"go.mod":      "module hooks\n",
		"internal/filters.go": `package internal
const Name = ".metadata." + "name"
const Unsafe = ".metadata.generation"
`,
		"hook.go": `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import shared "hooks/internal"
import "fmt"
const key="token"
var token=fmt.Sprintf(".data.%s",key)
var bindings=[]sdk.KubernetesConfig{
 {Kind:"Secret",JqFilter:token,NameSelector:&sdk.NameSelector{MatchNames:[]string{"test"}}},
 {Kind:"Pod",JqFilter:shared.Name,LabelSelector:&metav1.LabelSelector{MatchLabels:map[string]string{"app":"foo"}}},
 {Kind:"ConfigMap",JqFilter:shared.Name,NamespaceSelector:&sdk.NamespaceSelector{NameSelector:&sdk.NameSelector{MatchNames:[]string{"ns"}}}},
 {Kind:"Pod",JqFilter:shared.Name,FieldSelector:&sdk.FieldSelector{MatchExpressions:[]sdk.FieldSelectorRequirement{{Field:"metadata.name",Value:"pod"}}}},
 {Kind:"Secret",JqFilter:shared.Name,NameSelector:nil},
 {Kind:"ConfigMap",JqFilter:shared.Name,NamespaceSelector:&sdk.NamespaceSelector{NameSelector:&sdk.NameSelector{MatchNames:[]string{}}}},
 {Kind:"Pod",JqFilter:shared.Name,LabelSelector:&metav1.LabelSelector{}},
 {Kind:"Node",JqFilter:shared.Name},
 {Kind:"Deployment",JqFilter:shared.Unsafe},
}
var app=sdk.ApplicationKubernetesConfig{Kind:"Secret",JqFilter:token}
func dynamic(arg string){ _=sdk.KubernetesConfig{JqFilter:fmt.Sprintf(".data.%s",arg)} }
`,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(src), 0600))
	}

	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetPathMock.Return(root)

	errs := errors.NewLintRuleErrorsList()
	NewJQFilterRule(m, errs).Check(t.Context())
	found := errs.GetErrors()
	require.Len(t, found, 6, "%+v", found)

	for i, want := range []string{"Secret subscription", "ConfigMap subscription", "Pod subscription", "entire cluster", "generation", "cannot verify"} {
		require.Contains(t, found[i].Text, want)
		require.Equal(t, i == 3, found[i].Level == pkg.Warn)
	}
}

func TestDeletionTimestampProjection(t *testing.T) {
	for _, filter := range []string{
		`{name:.metadata.name, isDeleted:.metadata.deletionTimestamp != null} | select(.name | startswith("data-"))`,
		`.metadata.deletionTimestamp == null`,
		`null != .metadata["deletionTimestamp"]`,
		`.metadata | {active: .deletionTimestamp == null}`,
		`select(.metadata.deletionTimestamp == null) | .spec.storageClassName`,
	} {
		err := validateKindProjection(filter, "PersistentVolumeClaim")
		require.NoError(t, err, filter)
	}

	for _, filter := range []string{
		`{isDeleted:.metadata.deletionTimestamp != null, date:.metadata.deletionTimestamp}`,
		`.metadata.deletionTimestamp // ""`,
		`.metadata.deletionTimestamp != "yesterday"`,
		`.metadata.creationTimestamp != null`,
		`.metadata.resourceVersion == null`,
		`.metadata.managedFields[].time != null`,
		`.deletionTimestamp != null`,
	} {
		err := validateKindProjection(filter, "PersistentVolumeClaim")
		require.Error(t, err, filter)
	}
}

const registrationSource = `package hooks
import r "github.com/deckhouse/module-sdk/pkg/registry"
import sdk "github.com/deckhouse/module-sdk/pkg"
var _ = r.RegisterFunc(&sdk.HookConfig{Kubernetes:bindings}, handler)
`

func TestNodeAndStorageClassSubscriptions(t *testing.T) {
	const src = `package hooks
import "github.com/deckhouse/module-sdk/pkg"
import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
const nodeFilter = "{name:.metadata.name, instance:.metadata.labels.instance}"
var bindings=[]pkg.KubernetesConfig{
 {Kind:"Node", LabelSelector:&metav1.LabelSelector{MatchLabels:map[string]string{"node-role.kubernetes.io/master":""}}, JqFilter:nodeFilter},
 {Kind:"Node", LabelSelector:&metav1.LabelSelector{MatchLabels:map[string]string{"node.deckhouse.io/etcd-arbiter":""}}, JqFilter:nodeFilter},
 {Kind:"StorageClass", JqFilter:"{name:.metadata.name}"},
 {Kind:"Node", JqFilter:"{name:.metadata.name, labels:.metadata.labels}"},
 {Kind:"Node", NameSelector:&pkg.NameSelector{MatchNames:[]string{"node"}}, JqFilter:".metadata.labels"},
 {Kind:"Node", LabelSelector:&metav1.LabelSelector{MatchLabels:map[string]string{}}, JqFilter:nodeFilter},
 {Kind:"Pod", LabelSelector:&metav1.LabelSelector{MatchLabels:map[string]string{}}, JqFilter:".metadata.name"},
 {Kind:"StorageClass"},
}`

	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, "hooks"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "hooks", "register.go"), []byte(registrationSource), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "hooks", "selectors.go"), []byte(src), 0600))
	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetPathMock.Return(root)

	errs := errors.NewLintRuleErrorsList()
	NewJQFilterRule(m, errs.WithMaxLevel(new(pkg.Ignored))).Check(t.Context())
	found := errs.GetErrors()
	require.Len(t, found, 5, "%+v", found)

	for i, want := range []string{"all labels", "all labels", "entire cluster", "Pod subscription requires", "requires JqFilter"} {
		require.Equal(t, 9+i, found[i].LineNumber)
		require.Contains(t, found[i].Text, want)
		require.Equal(t, i < 3, found[i].Level == pkg.Warn)
	}
}

func runHookSource(t *testing.T, src string) []pkg.LinterError {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "cmd", "controller", "pkg")
	require.NoError(t, os.MkdirAll(dir, 0755))

	if !strings.Contains(src, "registry.RegisterFunc") {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "register.go"), []byte(registrationSource), 0600))
	}

	require.NoError(t, os.WriteFile(filepath.Join(dir, "hook.go"), []byte(src), 0600))
	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetPathMock.Return(root)

	errs := errors.NewLintRuleErrorsList()
	NewJQFilterRule(m, errs).Check(t.Context())

	return errs.GetErrors()
}

func TestSubscriptionConstruction(t *testing.T) {
	rows := runHookSource(t, `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
func configs()[]sdk.KubernetesConfig{
 var missing sdk.KubernetesConfig
 missing.Name="nodes"
 missing.Kind="Node"
 valid:=sdk.KubernetesConfig{}
 valid.Kind="Deployment"
 valid.JqFilter=".metadata.name"
 empty:=&sdk.NameSelector{}
 token:=sdk.KubernetesConfig{Kind:"Secret",NameSelector:empty,JqFilter:".data.token"}
 unstable:=new(sdk.KubernetesConfig)
 unstable.Kind="Deployment"
 unstable.JqFilter=".spec | now"
 return []sdk.KubernetesConfig{missing,valid,token,*unstable}
}`)
	require.Len(t, rows, 4, "%+v", rows)

	for i, msg := range []string{"requires JqFilter", "entire cluster", "Secret subscription requires", "non-deterministic"} {
		require.Contains(t, rows[i].Text, msg)
	}
}

func TestSubscriptionDuplicates(t *testing.T) {
	rows := runHookSource(t, `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
var bindings=[]sdk.KubernetesConfig{
 {Kind:"Secret", Name:"one", JqFilter:".data.key", NameSelector:&sdk.NameSelector{MatchNames:[]string{"a","b"}}},
 {Kind:"Secret", Name:"two", APIVersion:"v1", JqFilter:" .data.key ", NameSelector:&sdk.NameSelector{MatchNames:[]string{"b","a"}}},
 {Kind:"Secret", Name:"b", JqFilter:".data.key", NameSelector:&sdk.NameSelector{MatchNames:[]string{"b"}}},
 {Kind:"Secret", Name:"other", JqFilter:".data.other", NameSelector:&sdk.NameSelector{MatchNames:[]string{"a","b"}}},
}`)
	require.Len(t, rows, 1, "%+v", rows)
	require.Contains(t, rows[0].Text, "duplicate Secret")
	require.Contains(t, rows[0].Text, "cmd/controller/pkg/hook.go:4")
	require.Equal(t, pkg.Warn, rows[0].Level)
}

func TestSnapshotUsage(t *testing.T) {
	src := `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import patch "github.com/deckhouse/module-sdk/pkg/object-patch"
type View struct { Name string; Ready bool ` + "\x60json:\"isReady,omitempty\"\x60" + ` }
const key="workloads"
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"Deployment",Name:key,JqFilter:"{Name:.metadata.name, extra:.metadata.namespace}"},
}},handle)
func handle(input *sdk.HookInput){
 rows,_:=patch.UnmarshalToStruct[View](input.Snapshots,key)
 for _,row:=range rows {println(row.Name,row.Ready)}
}`
	for _, body := range []string{
		`rows,_:=patch.UnmarshalToStruct[View](input.Snapshots,key)
 for _,row:=range rows {println(row.Name,row.Ready)}`,
		`for _,s:=range input.Snapshots.Get(key){ var row View; s.UnmarshalTo(&row); println(row.Name,row.Ready) }`,
		`for row,err:=range patch.SnapshotIter[View](input.Snapshots.Get(key)){ println(err,row.Name,row.Ready) }`,
	} {
		prefix, _, _ := strings.Cut(src, "rows,_:=")
		got := runHookSource(t, prefix+body+"\n}")
		require.Len(t, got, 2, "%+v", got)
		require.Contains(t, got[0].Text, "extra")
		require.Contains(t, got[1].Text, "isReady")
	}

	prefix, _, _ := strings.Cut(src, "rows,_:=")
	require.Empty(t, runHookSource(t, prefix+`for _,s:=range input.Snapshots.Get(key){ row:=new(View); s.UnmarshalTo(row); println(row.Name); consume(*row) }}`))
	require.Empty(t, runHookSource(t, strings.Replace(src, "extra:.metadata.namespace", "isReady:.status.ready", 1)))
}

func TestHookFeedback(t *testing.T) {
	src := `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"ConfigMap",Name:"cm",NameSelector:&sdk.NameSelector{MatchNames:[]string{"one"}},JqFilter:"{enabled:.data.enabled}"},
}},func(input *sdk.HookInput){
 patch:=map[string]any{"data":map[string]string{"enabled":"1"}}
 input.PatchCollector.PatchWithMerge(patch,"v1","ConfigMap","ns","one")
})`
	for _, call := range []string{`PatchWithMerge(patch`, `PatchWithJSON([]map[string]any{{"op":"replace","path":"/data/enabled","value":"1"}}`, `PatchWithJQ(".data.enabled = true"`} {
		got := runHookSource(t, strings.Replace(src, "PatchWithMerge(patch", call, 1))
		require.Len(t, got, 1, "%+v", got)
		require.Contains(t, got[0].Text, "feedback loop")
		require.Equal(t, pkg.Warn, got[0].Level)
	}

	for old, repl := range map[string]string{
		`PatchWithMerge(patch`: `PatchWithJSON([]map[string]any{{"op":"test","path":"/data/enabled","value":"1"}}`,
		`"ns","one"`:           `"ns","two"`,
		`"enabled":"1"`:        `"unrelated":"1"`,
		`Name:"cm"`:            `Name:"cm", ExecuteHookOnEvents:ptr.To(false)`,
	} {
		require.Empty(t, runHookSource(t, strings.Replace(src, old, repl, 1)))
	}
}

func TestRealHookProjections(t *testing.T) {
	for _, filter := range []string{
		`if .data.names then (.data.names | fromjson) else [] end`,
		`{zone:(.data.zone // empty | @base64d), phase:.status.phase, count:(.spec.count // -1)}`,
		`if any(.spec.initContainers[]?; .name=="injector") then .metadata.namespace else "" end`,
		`{kind:.kind,apiVersion:.apiVersion,refs:[(.metadata.ownerReferences // [])[] | {kind, name, uid}]}`,
		`{ready:.status.observedGeneration == .metadata.generation, deleted:(.metadata | has("deletionTimestamp"))}`,
		`first(.subjects[]? | select(.kind=="ServiceAccount") | .name) // ""`,
		`[(.webhooks // [])[] | .name]`, `.parameters.userSecretName`, `.metadata.finalizers // []`,
		`.metadata.labels | keys[] | select(startswith("role"))`,
		`.spec | {now:.now, value:"now"}`,
	} {
		err := validateKindProjection(filter, "Node")
		require.NoError(t, err, filter)
	}

	for _, filter := range []string{
		`.spec | {time:now}`, `.spec | "time=\(now)"`, `.metadata.name | env`,
		`if .spec.enabled then .data else .metadata.name end`,
		`if .spec.enabled then .metadata.name end`,
		`.metadata.ownerReferences // []`, `.metadata.generation == 1`,
		`any(.data[]; .key)`, `.metadata | has("resourceVersion")`,
	} {
		err := validateKindProjection(filter, "")
		require.Error(t, err, filter)
	}
}

func TestFactoryFilters(t *testing.T) {
	src := `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "fmt"
func binding(path string) sdk.KubernetesConfig{
 return sdk.KubernetesConfig{Kind:"Deployment",JqFilter:fmt.Sprintf("{name:.metadata.labels[%q], value: %s}", "app",path)}
}
var first=binding(".metadata.name")
var second=binding(".spec.replicas")
`
	require.Empty(t, runHookSource(t, src))
	rows := runHookSource(t, strings.Replace(src, ".spec.replicas", ".metadata.resourceVersion", 1))
	require.Len(t, rows, 1)
	require.Contains(t, rows[0].Text, "resourceVersion")
}

func TestConditionalSubscriptionInitialization(t *testing.T) {
	rows := runHookSource(t, `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
func configs(enabled bool){
 var good sdk.KubernetesConfig
 good=sdk.KubernetesConfig{Kind:"Deployment",JqFilter:".spec.replicas"}
 var conditional sdk.KubernetesConfig
 if enabled {conditional.JqFilter=".metadata.name"}
 var empty *sdk.NameSelector
 _=sdk.KubernetesConfig{Kind:"Secret",NameSelector:empty,JqFilter:".data.key"}
 _=sdk.KubernetesConfig{Kind:"Pod",NameSelector:new(sdk.NameSelector),JqFilter:".spec.nodeName"}
}`)
	require.Len(t, rows, 3, "%+v", rows)
	require.Contains(t, rows[0].Text, "cannot verify")
	require.Contains(t, rows[1].Text, "Secret subscription requires")
	require.Contains(t, rows[2].Text, "Pod subscription requires")
}

func TestDiscoverSDKRegistrations(t *testing.T) {
	root := t.TempDir()
	for path, src := range map[string]string{
		"cmd/operator/go.mod": "module example.org/operator\n",
		"cmd/operator/main.go": `package main
import r "github.com/deckhouse/module-sdk/pkg/registry"
import "example.org/operator/config"
var _=r.RegisterFunc(config.Build(),handler)`,
		"cmd/operator/config/config.go": `package config
import sdk "github.com/deckhouse/module-sdk/pkg"
func Build() sdk.HookConfig{return sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{{Kind:"Deployment"}}}}`,
		"entry.go": `package main
import . "github.com/deckhouse/module-sdk/pkg/registry"
import sdk "github.com/deckhouse/module-sdk/pkg"
var _=RegisterFunc[sdk.HookConfig,*sdk.HookInput](sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{{Kind:"Deployment"}}},handler)`,
		"hooks/unregistered.go": `package unused
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import legacy "github.com/flant/addon-operator/sdk"
var _=registry.Registry()
var _=legacy.RegisterFunc(sdk.KubernetesConfig{}, handler)`,
		"vendor/lib/ignored.go": registrationSource,
		"testdata/ignored.go":   registrationSource,
		"unrelated/broken.go":   "package unrelated\nfunc broken(",
	} {
		file := filepath.Join(root, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0755))
		require.NoError(t, os.WriteFile(file, []byte(src), 0600))
	}

	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetPathMock.Return(root)

	errs := errors.NewLintRuleErrorsList()
	NewJQFilterRule(m, errs).Check(t.Context())
	got := errs.GetErrors()
	require.Len(t, got, 2, "%+v", got)
	require.ElementsMatch(t, []string{"cmd/operator/config/config.go", "entry.go"}, []string{got[0].FilePath, got[1].FilePath})
}

func TestFilterConsumption(t *testing.T) {
	const (
		source = `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import patch "github.com/deckhouse/module-sdk/pkg/object-patch"
type View struct { UID string; Generation int; Data map[string]string; Name string }
func (v View) ready()bool{return v.Generation>0}
func helper(v View)string{return v.UID}
func exists(input *sdk.HookInput)bool{return len(input.Snapshots.Get("other"))>0}
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"Deployment",Name:"items",JqFilter:FILTER},
}},func(input *sdk.HookInput){BODY})
`
		decode = `rows,_:=patch.UnmarshalToStruct[View](input.Snapshots,"items"); row:=rows[0]; `
		data   = `var values map[string]string; input.Snapshots.Get("items")[0].UnmarshalTo(&values); `
	)
	for _, tc := range []struct {
		filter, body, want string
	}{
		{"{uid:.metadata.uid,generation:(.metadata.generation // 0)}", decode + "println(helper(row),row.ready())", ""},
		{"{name:.metadata.name,uid:.metadata.uid}", decode + "println(row.Name)", "unsafe .metadata.uid"},
		{"{generation:.metadata.generation,created:.metadata.creationTimestamp}", decode + "println(row.Generation)", "creationTimestamp"},
		{"{uid:.metadata.uid,version:.metadata.resourceVersion}", decode + "println(row.UID)", "resourceVersion"},
		{"{uid:(.metadata.uid // .metadata.resourceVersion)}", decode + "println(row.UID)", "unsafe"},
		{"{}", `println(len(input.Snapshots.Get("items")))`, ""},
		{"{}", `println(exists(input))`, "select explicit"},
		{"{}", `println(len(input.Snapshots.Get("items"))); ` + decode + "println(row.Name)", "select explicit"},
		{".data", data + "for k:=range values {println(k)}", ""},
		{".data", data + `println(values["only"])`, ".data keys"},
		{"{data}", decode + `println(row.Data["only"])`, "output"},
		{"{data}", decode + `for k:=range row.Data {println(k)}`, ""},
		{"{data}", decode + `d:=row.Data;println(len(d))`, ""},
		{"{data:.data,ts:.metadata.deletionTimestamp}", decode + `for k:=range row.Data {println(k)}`, "deletionTimestamp"},
	} {
		t.Run(tc.filter, func(t *testing.T) {
			src := strings.NewReplacer("FILTER", "`"+tc.filter+"`", "BODY", tc.body).Replace(source)

			got := runHookSource(t, src)
			if tc.want == "" {
				require.Empty(t, got)
				return
			}

			require.NotEmpty(t, got)
			require.Equal(t, pkg.Error, got[0].Level)
			require.Contains(t, got[0].Text, tc.want)
		})
	}
}

func TestOfflineAndPassiveSubscriptions(t *testing.T) {
	got := runHookSource(t, `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import shared "example.org/shared"
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"Deployment",Name:"external",JqFilter:shared.Filter},
 {Kind:"Pod",Name:"passive",JqFilter:".spec.nodeName",ExecuteHookOnEvents:ptr.To(false)},
 {Kind:"Pod",Name:"active",JqFilter:".metadata.name",ExecuteHookOnEvents:ptr.To(true)},
 {Kind:"Pod",Name:"unknown",JqFilter:".spec.containers",ExecuteHookOnEvents:invert(false)},
}},handler)`)
	require.Len(t, got, 4, "%+v", got)
	require.Contains(t, got[0].Text, "cannot verify imported")
	require.Contains(t, got[1].Text, "event triggers disabled")

	for i, level := range []pkg.Level{pkg.Warn, pkg.Warn, pkg.Error, pkg.Error} {
		require.Equal(t, level, got[i].Level)
	}
}

func validateKindProjection(filter, kind string) error {
	q, err := parseProjection(filter)
	if err != nil {
		return err
	}

	_, err = validateQuery(q, kind, nil)

	return err
}

func TestEvidenceForExceptionalProjections(t *testing.T) {
	const source = `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import patch "github.com/deckhouse/module-sdk/pkg/object-patch"
import yaml "sigs.k8s.io/yaml"
import client "sigs.k8s.io/controller-runtime/pkg/client"
type Status struct { Ready bool; Phase string; Ignored string ` + "\x60json:\"-\"\x60" + ` }
type View struct { Name string; Created int; Version string; Status Status; Data map[string]string }
func equal(current Status)bool{return current.Ready && current.Phase=="ok"}
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"Demo",Name:"items",JqFilter:FILTER},
}},func(input *sdk.HookInput){
 rows,_:=patch.UnmarshalToStruct[View](input.Snapshots,"items")
 row:=rows[0]
 var live struct{ResourceVersion string}
 BODY
})
`

	for _, tc := range []struct {
		filter, body string
		valid        bool
	}{
		{"{created:.metadata.creationTimestamp}", "if row.Created<10{return}", true},
		{"{created:.metadata.creationTimestamp}", "row.Created=10", false},
		{"{created:.metadata.creationTimestamp}", "println(live.ResourceVersion)", false},
		{"{created:.metadata.creationTimestamp,bad:.metadata.deletionTimestamp}", "println(row.Created)", false},
		{"{version:.metadata.resourceVersion}", "if row.Version!=live.ResourceVersion{return}", true},
		{"{version:.metadata.resourceVersion}", "println(row.Version)", false},
		{"{version:.metadata.resourceVersion}", "cl.Delete(ctx,live,client.Preconditions{ResourceVersion:&row.Version})", true},
		{"{version:.metadata.resourceVersion}", "cl.Delete(ctx,live,client.Preconditions{ResourceVersion:&live.ResourceVersion})", false},
		{"{version:.metadata.resourceVersion}", `if row.Version==""{return}`, false},
		{"{version:.metadata.resourceVersion}", "if live.ResourceVersion!=row.Version{println(row.Version)}", false},
		{"{version:.metadata.resourceVersion,ts:.metadata.creationTimestamp}", "if live.ResourceVersion!=row.Version{return}", false},
		{"{status:.status}", "println(equal(row.Status))", true},
		{"{status:.status}", "println(row.Status.Ready,row.Status.Phase)", true},
		{"{status:.status}", "println(row.Status.Ready)", false},
		{"{status:.status}", `println(row.Status.Ready);row.Status.Phase="ok"`, false},
		{"{data}", `println(row.Data["a"]);yaml.Marshal(row.Data)`, true},
		{"{data}", `println(row.Data["a"]);yaml.Marshal(row.Name)`, false},
	} {
		t.Run(tc.filter+tc.body, func(t *testing.T) {
			src := strings.NewReplacer("FILTER", "`"+tc.filter+"`", "BODY", tc.body).Replace(source)

			rows := runHookSource(t, src)
			if tc.valid {
				require.Empty(t, rows)
				return
			}

			require.NotEmpty(t, rows)
			require.Equal(t, pkg.Error, rows[0].Level)
		})
	}
}

func TestImportedStatusComparison(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "views"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.org/operator\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "entry.go"), []byte(`package main
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import "example.org/operator/views"
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"Demo",Name:"items",JqFilter:"{status:.status}"},
}},views.Run)`), 0600))

	for _, extra := range []string{"", "NewField string"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "views", "view.go"), []byte(`package views
import sdk "github.com/deckhouse/module-sdk/pkg"
type Status struct{Phase string;Ready bool;`+extra+`}
type View struct{Status Status}
func compare(s Status)bool{return s.Ready && s.Phase=="ok"}
func Run(input *sdk.HookInput){
 var row View
 input.Snapshots.Get("items")[0].UnmarshalTo(&row)
 println(compare(row.Status))
}`), 0600))
		m := mocks.NewModuleMock(minimock.NewController(t))
		m.GetPathMock.Return(root)

		errs := errors.NewLintRuleErrorsList()
		NewJQFilterRule(m, errs).Check(t.Context())

		if extra == "" {
			require.Empty(t, errs.GetErrors())
		} else {
			require.Len(t, errs.GetErrors(), 1)
			require.Equal(t, pkg.Error, errs.GetErrors()[0].Level)
		}
	}
}

func TestKubernetesSnapshotHelpers(t *testing.T) {
	const source = `package hooks
import sdk "github.com/deckhouse/module-sdk/pkg"
import "github.com/deckhouse/module-sdk/pkg/registry"
import patch "github.com/deckhouse/module-sdk/pkg/object-patch"
import v1 "k8s.io/api/core/v1"
func inspect(obj v1.Secret) {
 var other v1.Secret
 BODY
}
var _=registry.RegisterFunc(&sdk.HookConfig{Kubernetes:[]sdk.KubernetesConfig{
 {Kind:"Secret",Name:"items",JqFilter:FILTER,NameSelector:&sdk.NameSelector{MatchNames:[]string{"remote"}}},
}},func(input *sdk.HookInput){
 for row,err:=range patch.SnapshotIter[v1.Secret](input.Snapshots.Get("items")){
  if err==nil { inspect(row) }
 }
})
`

	const created = `{metadata:{name:.metadata.name,creationTimestamp:.metadata.creationTimestamp}}`
	for _, tc := range []struct {
		filter, body string
		valid        bool
	}{
		{created, "println(obj.GetCreationTimestamp())", true},
		{created, "println(obj.CreationTimestamp)", true},
		{created, "println(obj.ObjectMeta.CreationTimestamp)", true},
		{created, "println(other.GetCreationTimestamp())", false},
		{created, "obj.CreationTimestamp=other.CreationTimestamp", false},
		{`{metadata:{creationTimestamp:.metadata.creationTimestamp,bad:.metadata.deletionTimestamp}}`, "println(obj.GetCreationTimestamp())", false},
		{`{metadata:{creationTimestamp:.metadata.creationTimestamp,bad:.metadata.resourceVersion}}`, "println(obj.GetCreationTimestamp())", false},
		{`{metadata:{creationTimestamp:.metadata.creationTimestamp,bad:.data}}`, "println(obj.GetCreationTimestamp())", false},
		{`{data:(.data // {})}`, `key:=obj.GetAnnotations()["example.org/cluster"]; println(obj.Data[key])`, true},
		{`{data:.data}`, `println(obj.Data["fixed"])`, false},
		{`{data:.data}`, `println(other.Data[obj.GetName()])`, false},
	} {
		t.Run(tc.filter+tc.body, func(t *testing.T) {
			rows := runHookSource(t, strings.NewReplacer("FILTER", "`"+tc.filter+"`", "BODY", tc.body).Replace(source))
			if tc.valid {
				require.Empty(t, rows)
			} else {
				require.NotEmpty(t, rows)
			}
		})
	}
}
