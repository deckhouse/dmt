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

package render

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"text/template/parse"
)

// OfflineDigest is the common placeholder used by the untraced image stub.
const OfflineDigest = "sha256:d478cd82cb6a604e3a27383daf93637326d402570b2f3bec835d1f84c9ed0acc"

// ShareManifests prepares a private inventory chart. Return nil for any
// chart whose image effects we cannot account for in both outputs.
func (c *FileCache) ShareManifests(plain *Snapshot) *FileCache {
	if !c.CanReuseProbes() || !c.snapshot.trace || !plain.canMemoizeIncludes() {
		return nil
	}

	// IndexImages only rewrites the global digests. Both modes are
	// equivalent when neither that subtree nor image helpers are used.
	usage := axisUsage{key: "global", noImages: true, unused: [][]string{{"modulesImages", "digests"}}}
	if plain.checkUsage(&usage) && len(usage.unused) == 1 {
		return plain.NewFileCache()
	}

	usage = axisUsage{key: "global", unused: [][]string{{"modulesImages", "digests"}}}
	if !plain.checkUsage(&usage) || len(usage.unused) == 0 || !c.snapshot.shareImages() {
		return nil
	}

	cache := plain.NewFileCache()
	cache.restoreImages = true

	return cache
}

// ForEncoding skips already serialized files and restores ordinary image
// references on private copies. Neither inventory nor cached objects change.
func (p *FilePlan) ForEncoding(objects []Object, images ImageIndex) []Object {
	if p == nil {
		return objects
	}

	skip := map[string]bool{}

	for i, hit := range p.hits {
		if hit != nil {
			skip[p.cache.snapshot.files[p.cache.files[i].index].Name] = true
		}
	}

	out := make([]Object, 0, len(objects))
	for _, obj := range objects {
		if skip[obj.FilePath] {
			continue
		}

		if p.cache.restoreImages {
			obj = ordinaryImages(obj, images)
		}

		out = append(out, obj)
	}

	return out
}

func ordinaryImages(obj Object, images ImageIndex) Object {
	if _, ok := obj.Object["spec"]; !ok {
		return obj
	}

	spec, _ := obj.Object["spec"].(map[string]any)
	template, _ := spec["template"].(map[string]any)

	pod, _ := template["spec"].(map[string]any)
	copied := false

	for _, key := range []string{"containers", "initContainers"} {
		containers, _ := pod[key].([]any)
		for i, v := range containers {
			container, _ := v.(map[string]any)

			ref, _ := container["image"].(string)
			if j := strings.LastIndexByte(ref, '@'); j >= 0 {
				if _, ok := images[ref[j+1:]]; ok {
					if !copied {
						obj.Unstructured = obj.DeepCopy()
						pod = obj.Object["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
						copied = true
					}

					pod[key].([]any)[i].(map[string]any)["image"] = ref[:j+1] + OfflineDigest
				}
			}
		}
	}

	return obj
}

// Named helpers can emit an entire workload both directly and as input
// to sha256sum. The latter must see the ordinary offline digest.
const offlineInclude = `{{- define "__dmt_offline_include" -}}
{{- $release := (index . 0).Release -}}
{{- $_ := set $release "dmtOffline" true -}}
{{- include (index . 1) (index . 2) -}}
{{- $_ := unset $release "dmtOffline" -}}
{{- end -}}`

var (
	imageLine = regexp.MustCompile(`^ *(image:|value:|#[^{}]*) +\{\{ *include "(helm_lib_module_(?:common_)?image)" +\(list +(?:\.|\$context) +"[a-zA-Z0-9._-]+"(?: +"[a-zA-Z0-9._-]+")? *\) *\}\} *$`)
	hashCall  = regexp.MustCompile(`include ("[A-Za-z0-9_.-]+") +(\(list +\. +"[A-Za-z0-9_.-]+" *\)) *\| *sha256sum`)
)

// Only share charts whose image calls are standalone scalar substitutions.
// Unknown expressions, direct digests and opaque helper consumers use the
// ordinary separate manifest pipeline.
func (s *Snapshot) shareImages() bool {
	if !s.verifiedImageCalls() {
		return false
	}

	files := slices.Clone(s.files)
	for i, original := range files {
		f := *original
		if !strings.HasPrefix(f.Name, "templates/") {
			continue
		}

		if f.Name == "templates/"+imageTraceFile {
			stub := bytes.ReplaceAll(imageStubTemplate, []byte("helm_lib_module_"), []byte("__dmt_plain_"))
			trace := bytes.Replace(f.Data, []byte(`{{- $digest -}}`), []byte(`{{- if get $ctx.Release "dmtOffline" -}}`+OfflineDigest+`{{- else -}}{{- $digest -}}{{- end -}}`), 1)
			f.Data = append(append(stub, offlineInclude...), trace...)
			files[i] = &f

			continue
		}

		text := string(f.Data)
		if strings.Contains(text, "__dmt_") {
			return false
		}

		lines := strings.Split(text, "\n")
		for j, line := range lines {
			if strings.Contains(line, "helm_lib_module_image") || strings.Contains(line, "helm_lib_module_common_image") {
				m := imageLine.FindStringSubmatch(line)
				if m == nil {
					return false
				}

				if m[1] != "image:" {
					lines[j] = strings.Replace(line, m[2], strings.Replace(m[2], "helm_lib_module_", "__dmt_plain_", 1), 1)
				}
			}

			if strings.Contains(line, "sha256sum") {
				lines[j] = hashCall.ReplaceAllString(line, `include "__dmt_offline_include" (list . $1 $2) | sha256sum`)
			}
		}

		f.Data = []byte(strings.Join(lines, "\n"))
		files[i] = &f
	}

	s.files = files

	return true
}

// Verify the exact call sites before editing any source. A tracked digest
// can only be restored at an image field in a pod template. A helper that
// emits such a template may be rendered directly or hashed as a whole.
func (s *Snapshot) verifiedImageCalls() bool {
	images := map[string]bool{}
	opaque := map[string]bool{}

	for _, f := range s.files {
		if !strings.HasPrefix(f.Name, "templates/") || f.Name == "templates/"+imageTraceFile {
			continue
		}

		src := string(f.Data)
		t := parse.New(f.Name)
		t.Mode = parse.SkipFuncCheck

		trees := map[string]*parse.Tree{}
		if _, err := t.Parse(src, "{{", "}}", trees); err != nil {
			return false
		}

		hashes := 0

		for name, tr := range trees {
			visitCalls(tr.Root, func(call string, cmd *parse.CommandNode) {
				prefix := src[:cmd.Position()]
				rest, _, _ := strings.Cut(src[cmd.Position():], "\n")

				if call == "helm_lib_module_image" || call == "helm_lib_module_common_image" {
					images[name] = true
					line := lastLine(prefix) + rest

					match := imageLine.FindStringSubmatch(line)
					if match == nil || match[1] == "image:" && !podImage(document(prefix), line) {
						opaque[name] = true
					}

					return
				}

				if loc := hashCall.FindStringIndex(rest); loc != nil && loc[0] == 0 {
					hashes++
					return
				}

				before := lastLine(prefix)
				if !strings.HasPrefix(name, "templates/") || (before != "{{- " && before != "{{ ") || strings.Contains(rest, "|") || !strings.HasSuffix(rest, "}}") || strings.Count(rest, "}}") != 1 {
					opaque[call] = true
				}
			})
		}

		if hashes != len(hashCall.FindAllStringIndex(src, -1)) {
			return false
		}
	}

	for name := range images {
		if opaque[name] {
			return false
		}
	}

	return len(images) > 0
}

func podImage(prefix, line string) bool {
	if !strings.HasPrefix(line, "        image:") || !workload(prefix) {
		return false
	}
	// Walk back to the nearest enclosing YAML keys. Allow list items and
	// template controls between an image and its container list.
	lines := strings.Split(prefix, "\n")
	depth := 6

	for i := len(lines) - 2; i >= 0; i-- {
		line := lines[i]

		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "{{") || strings.HasPrefix(trim, "#") {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent > depth || indent == depth && strings.HasPrefix(trim, "- ") {
			continue
		}

		if indent != depth {
			return false
		}

		switch depth {
		case 6:
			if trim != "containers:" && trim != "initContainers:" {
				return false
			}
		case 4, 0:
			if trim != "spec:" {
				return false
			}
		case 2:
			if trim != "template:" {
				return false
			}
		}

		if depth == 0 {
			return true
		}

		depth -= 2
	}

	return false
}
