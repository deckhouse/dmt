package hooks

import (
	"context"

	sdk "github.com/deckhouse/module-sdk/pkg"
	"github.com/deckhouse/module-sdk/pkg/registry"
)

func init() {
	var missing sdk.KubernetesConfig
	missing.Name = "jobs"
	missing.Kind = "Job"
	empty := &sdk.NameSelector{}
	registry.RegisterFunc(&sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{
		missing,
		{Kind: "Secret", Name: "tokens", NameSelector: empty, JqFilter: ".data.token"},
		{Kind: "Deployment", Name: "clock", JqFilter: ".metadata.name | {name: ., t: now}"},
		{Kind: "Deployment", Name: "deleted", JqFilter: ".metadata.deletionTimestamp"},
		{Kind: "Deployment", Name: "times", JqFilter: ".metadata.managedFields[].time"},
		{Kind: "Deployment", Name: "metadata", JqFilter: ".metadata"},
		{Kind: "Deployment", Name: "blank", JqFilter: " "},
	}}, func(context.Context, *sdk.HookInput) error { return nil })
}
