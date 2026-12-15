package main

import (
	"context"

	"github.com/deckhouse/module-sdk/pkg"
	reg "github.com/deckhouse/module-sdk/pkg/registry"
)

var _ = reg.RegisterFunc(&inventory, func(context.Context, *pkg.HookInput) error { return nil })

var inventory = pkg.HookConfig{
	Kubernetes: []pkg.KubernetesConfig{
		{Kind: "Node", Name: "nodes"},
		{Kind: "Namespace", Name: "namespaces", JqFilter: ".metadata.resourceVersion"},
		{Kind: "Pod", Name: "pods", JqFilter: "{name: .metadata.name, managers: .metadata.managedFields}"},
	},
}
