package hooks

import (
	"context"

	"k8s.io/utils/ptr"

	sdk "github.com/deckhouse/module-sdk/pkg"
	"github.com/deckhouse/module-sdk/pkg/registry"
)

var _ = registry.RegisterFunc(&sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{
	{Name: "flags", Kind: "ConfigMap", NameSelector: &sdk.NameSelector{MatchNames: []string{"a", "b"}}, JqFilter: ".data.enabled"},
	{Name: "other", Kind: "ConfigMap", NameSelector: &sdk.NameSelector{MatchNames: []string{"c"}}, JqFilter: ".data.enabled"},
	{Name: "differentKey", Kind: "ConfigMap", NameSelector: &sdk.NameSelector{MatchNames: []string{"a"}}, JqFilter: ".data.mode"},
	{Name: "passive", Kind: "ConfigMap", NameSelector: &sdk.NameSelector{MatchNames: []string{"a"}}, JqFilter: ".data.enabled", ExecuteHookOnEvents: ptr.To(false)},
}}, func(_ context.Context, input *sdk.HookInput) error {
	patch := map[string]any{"data": map[string]string{"enabled": "true"}}
	input.PatchCollector.PatchWithMerge(patch, "v1", "ConfigMap", "default", "a")
	return nil
})
