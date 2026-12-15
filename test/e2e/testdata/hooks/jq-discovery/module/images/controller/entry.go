package controller

import (
	"context"
	"example.org/controller/config"
	sdk "github.com/deckhouse/module-sdk/pkg"
	reg "github.com/deckhouse/module-sdk/pkg/registry"
)

var _ = reg.RegisterFunc(config.Watch, func(context.Context, *sdk.HookInput) error { return nil })
