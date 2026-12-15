package legacy

import (
	sdk "github.com/deckhouse/module-sdk/pkg"
	"github.com/deckhouse/module-sdk/pkg/registry"
)

var _ = registry.Registry()

type localRegistry struct{}

func (localRegistry) RegisterFunc(sdk.HookConfig, any) bool { return true }

var _ = localRegistry{}.RegisterFunc(sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{{Kind: "Job"}}}, nil)
