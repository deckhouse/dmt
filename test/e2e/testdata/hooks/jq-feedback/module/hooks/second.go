package hooks

import (
	"context"

	sdk "github.com/deckhouse/module-sdk/pkg"
	"github.com/deckhouse/module-sdk/pkg/registry"
)

var _ = registry.RegisterFunc(&sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{
	{Name: "same", Kind: "ConfigMap", APIVersion: "v1", NameSelector: &sdk.NameSelector{MatchNames: []string{"b", "a"}}, JqFilter: " .data.enabled "},
}}, func(context.Context, *sdk.HookInput) error { return nil })
