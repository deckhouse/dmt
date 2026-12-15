package config

import (
	"example.org/controller/filters"
	sdk "github.com/deckhouse/module-sdk/pkg"
)

var Watch = sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{
	{Kind: "Job", Name: "jobs", JqFilter: filters.Created},
	{Kind: "Deployment", Name: "apps", JqFilter: filters.Name},
}}
