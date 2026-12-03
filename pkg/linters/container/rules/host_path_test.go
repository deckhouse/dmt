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
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

// hostPathModule is the module name the tests run the rule for, so its data directory is
// /var/lib/deckhouse/my-module.
const hostPathModule = "my-module"

// daemonSetWithHostPath builds a DaemonSet with one hostPath volume. An empty hostType
// leaves the type unset; mount is "rw" or "ro" for a container mounting the volume, or
// empty for a volume no container mounts.
func daemonSetWithHostPath(hostPath, hostType, mount string) storage.StoreObject {
	source := map[string]any{"path": hostPath}
	if hostType != "" {
		source["type"] = hostType
	}

	container := map[string]any{"name": "agent", "image": "test:latest"}
	if mount != "" {
		container["volumeMounts"] = []any{
			map[string]any{"name": "host", "mountPath": "/host", "readOnly": mount == "ro"},
		}
	}

	return storage.StoreObject{Unstructured: unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "DaemonSet",
		"metadata":   map[string]any{"name": "agent", "namespace": "d8-test"},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"containers": []any{container},
			"volumes":    []any{map[string]any{"name": "host", "hostPath": source}},
		}}},
	}}}
}

func runHostPathRule(t *testing.T, excludes []pkg.DirectoryRuleExclude, objects ...storage.StoreObject) []pkg.LinterError {
	t.Helper()

	byIndex := map[storage.ResourceIndex]storage.StoreObject{}
	for _, o := range objects {
		byIndex[storage.GetResourceIndex(o)] = o
	}

	m := mocks.NewModuleMock(minimock.NewController(t))
	m.GetNameMock.Return(hostPathModule)
	m.GetStorageMock.Return(byIndex)

	errorList := errors.NewLintRuleErrorsList()
	NewHostPathRule(excludes, m, errorList).Check(t.Context())

	return errorList.GetErrors()
}

func TestHostPathRule(t *testing.T) {
	tests := []struct {
		name         string
		path         string
		hostType     string
		mount        string
		wantContains string // empty means no finding
	}{
		// outside /var
		{
			name:         "flags a read-write mount outside /var",
			path:         "/opt/agent",
			mount:        "rw",
			wantContains: `mounts host path "/opt/agent" read-write, but only /var is writable on a Deckhouse Engine node: keep the data under "/var/lib/deckhouse/my-module"`,
		},
		{
			name:         "flags DirectoryOrCreate outside /var even when mounted read-only",
			path:         "/etc/kubernetes-pki",
			hostType:     "DirectoryOrCreate",
			mount:        "ro",
			wantContains: `has type DirectoryOrCreate, so kubelet creates host path "/etc/kubernetes-pki" if it is missing, but only /var is writable on a Deckhouse Engine node: use type Directory if the path must exist`,
		},
		{
			name:         "suggests File for FileOrCreate",
			path:         "/etc/timezone",
			hostType:     "FileOrCreate",
			mount:        "ro",
			wantContains: "use type File if the path must exist",
		},
		{
			name:         "flags DirectoryOrCreate on a volume no container mounts: kubelet still creates it",
			path:         "/opt/agent",
			hostType:     "DirectoryOrCreate",
			wantContains: `kubelet creates host path "/opt/agent"`,
		},
		{
			name:     "accepts a read-only mount outside /var",
			path:     "/lib/modules",
			hostType: "Directory",
			mount:    "ro",
		},
		{
			name:  "accepts a volume no container mounts",
			path:  "/opt/agent",
			mount: "",
		},

		// writable outside /var
		{name: "accepts /proc", path: "/proc", mount: "rw"},
		{name: "accepts /sys below", path: "/sys/fs/bpf", hostType: "DirectoryOrCreate", mount: "rw"},
		{name: "accepts /dev below", path: "/dev/watchdog", hostType: "CharDevice", mount: "rw"},
		{name: "accepts the /run tmpfs", path: "/run/xtables.lock", hostType: "FileOrCreate", mount: "rw"},
		{name: "accepts /var/run, a link to /run", path: "/var/run/agent", hostType: "DirectoryOrCreate", mount: "rw"},
		{name: "accepts /etc/kubernetes, a link into a tmpfs", path: "/etc/kubernetes/", hostType: "DirectoryOrCreate", mount: "rw"},
		{name: "accepts /etc/containerd, a link into a tmpfs", path: "/etc/containerd/certs.d", mount: "rw"},

		// inside /var
		{name: "accepts the module data directory", path: "/var/lib/deckhouse/my-module", hostType: "DirectoryOrCreate", mount: "rw"},
		{name: "accepts below the module data directory", path: "/var/lib/deckhouse/my-module/agent/cache", mount: "rw"},
		{name: "accepts kubelet's directory", path: "/var/lib/kubelet/plugins_registry", hostType: "DirectoryOrCreate", mount: "rw"},
		{name: "accepts CNI state", path: "/var/lib/cni", mount: "rw"},
		{name: "accepts a read-only mount of another module's data", path: "/var/lib/deckhouse/other-module", hostType: "Directory", mount: "ro"},
		{
			name:         "flags a read-write mount in /var outside the module data directory",
			path:         "/var/lib/agent",
			mount:        "rw",
			wantContains: `mounts host path "/var/lib/agent" read-write, but a module keeps its data on the host under "/var/lib/deckhouse/my-module"`,
		},
		{
			name:         "flags creating a directory in /var outside the module data directory",
			path:         "/var/log/agent",
			hostType:     "DirectoryOrCreate",
			mount:        "ro",
			wantContains: `has type DirectoryOrCreate, so kubelet creates host path "/var/log/agent" if it is missing, but a module keeps its data on the host under "/var/lib/deckhouse/my-module"`,
		},
		{
			name:         "flags writing to the data directory of another module",
			path:         "/var/lib/deckhouse/other-module",
			mount:        "rw",
			wantContains: "a module keeps its data on the host under",
		},
		{
			name:         "does not take a longer name for the module data directory",
			path:         "/var/lib/deckhouse/my-module-cache",
			mount:        "rw",
			wantContains: "a module keeps its data on the host under",
		},
		{
			name:         "flags the deckhouse root itself",
			path:         "/var/lib/deckhouse",
			mount:        "rw",
			wantContains: "a module keeps its data on the host under",
		},
		{
			name:         "normalizes the path",
			path:         "/opt//agent/",
			mount:        "rw",
			wantContains: `host path "/opt/agent"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errs := runHostPathRule(t, nil, daemonSetWithHostPath(tt.path, tt.hostType, tt.mount))

			if tt.wantContains == "" {
				assert.Empty(t, errs)

				return
			}

			require.Len(t, errs, 1)
			assert.Contains(t, errs[0].Text, tt.wantContains)
			assert.Equal(t, pkg.Warn, errs[0].Level)
		})
	}
}

func TestHostPathRule_FindingDetails(t *testing.T) {
	errs := runHostPathRule(t, nil, daemonSetWithHostPath("/opt//agent/", "", "rw"))

	require.Len(t, errs, 1)
	assert.Equal(t, HostPathRuleName, errs[0].RuleID)
	assert.Equal(t, "/opt/agent", errs[0].ObjectValue)
	assert.Contains(t, errs[0].ObjectID, "agent")
	assert.Contains(t, errs[0].Text, `Volume "host"`)
}

// TestHostPathRule_Mounts verifies that any read-write mount makes the volume written, in
// whatever container, init ones included.
func TestHostPathRule_Mounts(t *testing.T) {
	tests := []struct {
		name      string
		doc       string
		wantCount int
	}{
		{
			name: "one read-write mount among read-only ones",
			doc: `
apiVersion: apps/v1
kind: Deployment
metadata: {name: app, namespace: d8-test}
spec:
  template:
    spec:
      containers:
      - {name: reader, image: test, volumeMounts: [{name: host, mountPath: /host, readOnly: true}]}
      - {name: writer, image: test, volumeMounts: [{name: host, mountPath: /host}]}
      volumes:
      - {name: host, hostPath: {path: /opt/agent}}
`,
			wantCount: 1,
		},
		{
			name: "an init container writes",
			doc: `
apiVersion: apps/v1
kind: Deployment
metadata: {name: app, namespace: d8-test}
spec:
  template:
    spec:
      initContainers:
      - {name: init, image: test, volumeMounts: [{name: host, mountPath: /host}]}
      containers:
      - {name: main, image: test, volumeMounts: [{name: host, mountPath: /host, readOnly: true}]}
      volumes:
      - {name: host, hostPath: {path: /opt/agent}}
`,
			wantCount: 1,
		},
		{
			name: "a mount of another volume does not count",
			doc: `
apiVersion: apps/v1
kind: Deployment
metadata: {name: app, namespace: d8-test}
spec:
  template:
    spec:
      containers:
      - name: main
        image: test
        volumeMounts:
        - {name: host, mountPath: /host, readOnly: true}
        - {name: scratch, mountPath: /tmp}
      volumes:
      - {name: host, hostPath: {path: /opt/agent}}
      - {name: scratch, emptyDir: {}}
`,
			wantCount: 0,
		},
		{
			name: "every pod controller is checked, a CronJob included",
			doc: `
apiVersion: batch/v1
kind: CronJob
metadata: {name: backup, namespace: d8-test}
spec:
  jobTemplate:
    spec:
      template:
        spec:
          containers:
          - {name: backup, image: test, volumeMounts: [{name: host, mountPath: /host}]}
          volumes:
          - {name: host, hostPath: {path: /opt/backup}}
`,
			wantCount: 1,
		},
		{
			name: "objects that run no pod are skipped",
			doc: `
apiVersion: v1
kind: ConfigMap
metadata: {name: config, namespace: d8-test}
data:
  volumes: "- {name: host, hostPath: {path: /opt/agent}}"
`,
			wantCount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Len(t, runHostPathRule(t, nil, object(t, tt.doc)), tt.wantCount)
		})
	}
}

func TestHostPathRule_NodeStaticPodRequest(t *testing.T) {
	const request = `
apiVersion: deckhouse.io/v1alpha1
kind: NodeStaticPodRequest
metadata: {name: registry-agent}
spec:
  manifest: |
    apiVersion: v1
    kind: Pod
    metadata: {name: registry-agent, namespace: d8-system}
    spec:
      containers:
      - name: agent
        image: test
        volumeMounts:
        - {name: store, mountPath: /store}
        - {name: tmpfs, mountPath: /registry.d}
      volumes:
      - {name: store, hostPath: {path: /opt/deckhouse/registry, type: DirectoryOrCreate}}
      - {name: tmpfs, hostPath: {path: /run/etc/containerd/registry.d, type: DirectoryOrCreate}}
`

	t.Run("checks the pod of the manifest", func(t *testing.T) {
		errs := runHostPathRule(t, nil, object(t, request))

		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Text, `mounts host path "/opt/deckhouse/registry" read-write`)
	})

	t.Run("skips the same kind in another group", func(t *testing.T) {
		other := object(t, request)
		other.Unstructured.SetAPIVersion("example.com/v1")

		assert.Empty(t, runHostPathRule(t, nil, other))
	})

	t.Run("reports a manifest it cannot read", func(t *testing.T) {
		broken := object(t, `
apiVersion: deckhouse.io/v1alpha1
kind: NodeStaticPodRequest
metadata: {name: broken}
spec:
  manifest: "spec: {volumes: 1}"
`)

		errs := runHostPathRule(t, nil, broken)

		require.Len(t, errs, 1)
		assert.Contains(t, errs[0].Text, "Cannot read the pod of spec.manifest")
	})
}

func TestHostPathRule_Excludes(t *testing.T) {
	objects := []storage.StoreObject{
		daemonSetWithHostPath("/opt/agent/cache", "", "rw"),
		object(t, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: other, namespace: d8-test}
spec:
  template:
    spec:
      containers:
      - {name: main, image: test, volumeMounts: [{name: host, mountPath: /host}]}
      volumes:
      - {name: host, hostPath: {path: /opt/agent-extra}}
`),
	}

	t.Run("excludes the directory and everything below it", func(t *testing.T) {
		errs := runHostPathRule(t, []pkg.DirectoryRuleExclude{"/opt/agent"}, objects...)

		require.Len(t, errs, 1)
		assert.Equal(t, "/opt/agent-extra", errs[0].ObjectValue)
	})

	t.Run("a trailing slash in the exclude makes no difference", func(t *testing.T) {
		errs := runHostPathRule(t, []pkg.DirectoryRuleExclude{"/opt/agent/"}, objects...)

		require.Len(t, errs, 1)
		assert.Equal(t, "/opt/agent-extra", errs[0].ObjectValue)
	})

	t.Run("an exclude of a deeper directory leaves the finding", func(t *testing.T) {
		errs := runHostPathRule(t, []pkg.DirectoryRuleExclude{"/opt/agent/cache/data"}, objects...)

		assert.Len(t, errs, 2)
	})
}
