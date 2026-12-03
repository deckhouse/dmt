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
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	HostPathRuleName = "host-path"

	// writableRoot is the only filesystem a Deckhouse Engine node keeps writable data on:
	// the node boots from a read-only image.
	writableRoot = "/var"

	// moduleDataRoot holds the host data of every module, each in a directory named after
	// the module.
	moduleDataRoot = "/var/lib/deckhouse"
)

// volatileHostPaths lie outside /var and are still writable on a Deckhouse Engine node, none
// of them across a reboot: the kernel filesystems, the /run tmpfs (/var/run links to it), and
// the two /etc directories the node links into a tmpfs.
var volatileHostPaths = []string{
	"/proc",
	"/sys",
	"/dev",
	"/run",
	"/var/run",
	"/etc/kubernetes",
	"/etc/containerd",
}

// sharedHostPaths belong to the node's own components: kubelet, containerd and CNI. A module
// writes there as their client (a CSI driver registers with kubelet), so these directories
// are not module data and need not lie under moduleDataRoot.
var sharedHostPaths = []string{
	"/var/lib/kubelet",
	"/var/lib/containerd",
	"/var/lib/cni",
	"/var/log/pods",
	"/var/log/containers",
}

func NewHostPathRule(excludeRules []pkg.DirectoryRuleExclude, m pkg.Module,
	errorList *errors.LintRuleErrorsList) *HostPathRule {
	return &HostPathRule{
		RuleMeta: pkg.RuleMeta{
			Name: HostPathRuleName,
		},
		DirectoryRule: pkg.DirectoryRule{
			ExcludeRules: excludeRules,
		},
		module:    m,
		errorList: errorList.WithRule(HostPathRuleName),
	}
}

// HostPathRule keeps the hostPath volumes of a module usable on Deckhouse Engine nodes
// (NodeGroup systemType: DeckhouseEngine). Such a node boots from a read-only image and
// keeps writable data on /var only, so a pod that writes to the host anywhere else fails
// there. Inside /var the data of a module belongs to /var/lib/deckhouse/<module name>.
//
// A volume writes to the host when a container mounts it without readOnly, and also when
// its type is DirectoryOrCreate or FileOrCreate: kubelet creates a missing path itself.
// Read-only mounts of host paths are fine anywhere.
//
// Every finding is a warning while modules migrate. The rule is wired with the linter's
// impact, so making writes outside /var an error later is a change of this file alone.
type HostPathRule struct {
	pkg.RuleMeta
	pkg.DirectoryRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

var _ pkg.Rule = (*HostPathRule)(nil)

func (r *HostPathRule) Check(_ context.Context) {
	dataRoot := path.Join(moduleDataRoot, r.module.GetName())

	for _, object := range r.module.GetStorage() {
		r.checkObject(object, dataRoot)
	}
}

// checkObject checks the volumes of the pod the object runs on nodes. It stays a separate
// method rather than being inlined into Check: its early returns end the check for one
// object, not for the rule.
func (r *HostPathRule) checkObject(object storage.StoreObject, dataRoot string) {
	errorList := r.errorList.WithFilePath(object.ShortPath()).WithObjectID(object.Identity())

	pod := new(corev1.Pod)

	if isNodeStaticPodRequest(object) {
		manifest, _, _ := unstructured.NestedString(object.Unstructured.Object, "spec", "manifest")

		if err := yaml.Unmarshal([]byte(manifest), pod); err != nil {
			errorList.Warnf("Cannot read the pod of spec.manifest: %v", err)

			return
		}
	} else {
		podObject := podOf(object)
		if podObject == nil {
			return
		}

		// An object that does not convert is reported by the container linter already.
		if runtime.DefaultUnstructuredConverter.FromUnstructured(podObject, pod) != nil {
			return
		}
	}

	for i := range pod.Spec.Volumes {
		r.checkVolume(errorList, &pod.Spec, &pod.Spec.Volumes[i], dataRoot)
	}
}

// checkVolume reports a hostPath volume that writes to the host where a Deckhouse Engine
// node does not keep it: outside /var, or inside /var outside the module's data directory.
func (r *HostPathRule) checkVolume(errorList *errors.LintRuleErrorsList, spec *corev1.PodSpec,
	volume *corev1.Volume, dataRoot string) {
	if volume.HostPath == nil {
		return
	}

	hostPath := path.Clean(volume.HostPath.Path)
	if !path.IsAbs(hostPath) || inAnyDir(hostPath, volatileHostPaths) || !r.Enabled(hostPath) {
		return
	}

	readWrite := mountedReadWrite(spec, volume.Name)
	creates := volume.HostPath.Type != nil &&
		(*volume.HostPath.Type == corev1.HostPathDirectoryOrCreate || *volume.HostPath.Type == corev1.HostPathFileOrCreate)

	if !readWrite && !creates {
		return
	}

	write := fmt.Sprintf("mounts host path %q read-write", hostPath)

	if !readWrite {
		write = fmt.Sprintf("has type %s, so kubelet creates host path %q if it is missing", *volume.HostPath.Type, hostPath)
	}

	errorList = errorList.WithValue(hostPath)

	switch {
	case !inDir(hostPath, writableRoot) && readWrite:
		errorList.Warnf("Volume %q %s, but only /var is writable on a Deckhouse Engine node: keep the data under %q",
			volume.Name, write, dataRoot)
	case !inDir(hostPath, writableRoot):
		errorList.Warnf("Volume %q %s, but only /var is writable on a Deckhouse Engine node: use type %s if the path must exist",
			volume.Name, write, strings.TrimSuffix(string(*volume.HostPath.Type), "OrCreate"))
	case !inDir(hostPath, dataRoot) && !inAnyDir(hostPath, sharedHostPaths):
		errorList.Warnf("Volume %q %s, but a module keeps its data on the host under %q",
			volume.Name, write, dataRoot)
	}
}

// isNodeStaticPodRequest tells whether the object asks node-manager to run a static pod.
// The pod comes as a manifest string, put as is into the NodeConfig of every selected
// node, which only a Deckhouse Engine node is configured from.
func isNodeStaticPodRequest(object storage.StoreObject) bool {
	gvk := object.Unstructured.GroupVersionKind()

	return gvk.Group == "deckhouse.io" && gvk.Kind == "NodeStaticPodRequest"
}

// mountedReadWrite tells whether a container of the pod, an init one included, mounts the
// volume without readOnly.
func mountedReadWrite(spec *corev1.PodSpec, volume string) bool {
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for i := range containers {
			for _, mount := range containers[i].VolumeMounts {
				if mount.Name == volume && !mount.ReadOnly {
					return true
				}
			}
		}
	}

	return false
}

// inDir tells whether the clean absolute path p is dir itself or lies below it.
func inDir(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func inAnyDir(p string, dirs []string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return inDir(p, dir) })
}
