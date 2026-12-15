package hooks

import (
	"context"

	sdk "github.com/deckhouse/module-sdk/pkg"
	"github.com/deckhouse/module-sdk/pkg/registry"
)

type Workload struct {
	Status struct {
		Ready bool
		Phase string
	}
}

type View struct {
	Name    string
	Ready   bool `json:"isReady,omitempty"`
	Version string
}

var _ = registry.RegisterFunc(&sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{
	{Name: "workloads", Kind: "Workload", APIVersion: "example.org/v1", JqFilter: "{status:.status}"},
	{Name: "apps", Kind: "Deployment", JqFilter: "{name:.metadata.name, extra:.metadata.namespace}"},
	{Name: "jobs", Kind: "Job", JqFilter: "{version:.metadata.resourceVersion}"},
	{Name: "settings", Kind: "ConfigMap", NameSelector: &sdk.NameSelector{MatchNames: []string{"flags"}}, JqFilter: ".data"},
}}, read)

func read(_ context.Context, input *sdk.HookInput) error {
	for _, item := range input.Snapshots.Get("workloads") {
		var workload Workload
		if err := item.UnmarshalTo(&workload); err != nil {
			return err
		}
		println(workload.Status.Ready)
	}
	for _, item := range input.Snapshots.Get("apps") {
		var app View
		if err := item.UnmarshalTo(&app); err != nil {
			return err
		}
		println(app.Name, app.Ready)
	}
	for _, item := range input.Snapshots.Get("jobs") {
		var job View
		if err := item.UnmarshalTo(&job); err != nil {
			return err
		}
		println(job.Version)
	}
	for _, item := range input.Snapshots.Get("settings") {
		var flags map[string]string
		if err := item.UnmarshalTo(&flags); err != nil {
			return err
		}
		println(flags["enabled"])
	}
	return nil
}
