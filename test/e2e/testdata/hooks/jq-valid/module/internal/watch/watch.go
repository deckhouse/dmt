package hooks

import (
	"context"
	"encoding/json"
	"time"

	batch "k8s.io/api/batch/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	sdk "github.com/deckhouse/module-sdk/pkg"
	"github.com/deckhouse/module-sdk/pkg/registry"
)

type Status struct {
	Ready bool
	Phase string
}

type Workload struct{ Status Status }

type Job struct {
	Name       string
	UID        string
	Generation int64
	Created    time.Time
	Version    string
}

type Secret struct{ Data map[string][]byte }

var _ = registry.RegisterFunc(&sdk.HookConfig{Kubernetes: []sdk.KubernetesConfig{
	{
		Kind: "Job",
		Name: "jobs",
		NamespaceSelector: &sdk.NamespaceSelector{
			NameSelector: &sdk.NameSelector{MatchNames: []string{"default"}},
		},
		JqFilter: `{
            name: .metadata.name,
            uid: .metadata.uid,
            generation: .metadata.generation,
            created: .metadata.creationTimestamp,
            version: .metadata.resourceVersion
        }`,
	},
	{Kind: "Workload", APIVersion: "example.org/v1", Name: "workloads", JqFilter: "{status:.status}"},
	{Kind: "Secret", Name: "cert", NameSelector: &sdk.NameSelector{MatchNames: []string{"cert"}}, JqFilter: "{data}"},
	{Kind: "StorageClass", Name: "classes", JqFilter: "{}"},
	{Kind: "Deployment", Name: "owners", JqFilter: "{owners:.metadata.managedFields,deleted:(.metadata.deletionTimestamp != null)}"},
}}, handle)

func ready(s Status) bool { return s.Ready && s.Phase == "Complete" }

func handle(ctx context.Context, input *sdk.HookInput) error {
	if len(input.Snapshots.Get("classes")) == 0 {
		return nil
	}
	for _, item := range input.Snapshots.Get("cert") {
		var secret Secret
		if err := item.UnmarshalTo(&secret); err != nil {
			return err
		}
		if _, err := json.Marshal(secret.Data); err != nil {
			return err
		}
	}
	for _, item := range input.Snapshots.Get("workloads") {
		var workload Workload
		if err := item.UnmarshalTo(&workload); err != nil {
			return err
		}
		if !ready(workload.Status) {
			return nil
		}
	}
	for _, item := range input.Snapshots.Get("jobs") {
		var job Job
		if err := item.UnmarshalTo(&job); err != nil {
			return err
		}
		if job.Created.After(time.Now()) {
			continue
		}

		live := &batch.Job{}
		cl := input.DC.MustGetK8sClient()
		if err := cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: job.Name}, live); err != nil {
			return err
		}
		if string(live.UID) != job.UID || live.Generation != job.Generation || live.ResourceVersion != job.Version {
			continue
		}
		println(live.Name)
	}
	return nil
}
