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
	"fmt"
	"slices"
	"strings"
	"text/template/parse"
)

// Cache repeated include digests in Helm's per-execution Release map. The
// dependency check excludes readers of that map and caller-specific fields.
// Keep the original snapshot for branch instrumentation and axis analysis.
func (c *FileCache) memoizeChecksums() {
	type site struct {
		start, end int
		call       string
	}

	sites := make(map[int][]site)
	counts := make(map[string]int)

	for i, f := range c.snapshot.files {
		if !strings.HasPrefix(f.Name, "templates/") || !strings.HasSuffix(f.Name, ".yaml") || !bytes.Contains(f.Data, []byte("sha256sum")) {
			continue
		}

		tree := parse.New(f.Name)
		tree.Mode = parse.SkipFuncCheck

		if _, err := tree.Parse(string(f.Data), "{{", "}}", map[string]*parse.Tree{}); err != nil {
			return
		}

		// Only top-level actions have an unambiguous root context.
		for _, node := range tree.Root.Nodes {
			action, ok := node.(*parse.ActionNode)
			if !ok || !literalChecksum(action.Pipe.Cmds) {
				continue
			}

			cmds := action.Pipe.Cmds
			call := cmds[0].String()
			start, end := int(cmds[0].Position()), int(cmds[1].Position())+len("sha256sum")
			sites[i] = append(sites[i], site{start, end, call})
			counts[call]++
		}
	}

	keys := map[string]string{}
	cloned := false

	for i, actions := range sites {
		f := *c.snapshot.files[i]

		var out bytes.Buffer

		pos := 0

		for _, a := range actions {
			if counts[a.call] < 2 {
				continue
			}

			key := keys[a.call]
			if key == "" {
				key = fmt.Sprintf("__dmtChecksum%d", len(keys))
				keys[a.call] = key
			}

			// or short-circuits. Even an empty include has a nonempty digest.
			out.Write(f.Data[pos:a.start])
			fmt.Fprintf(&out, `or (get .Release %[1]q) (get (set .Release %[1]q (%[2]s)) %[1]q)`, key, f.Data[a.start:a.end])
			pos = a.end
		}

		if pos == 0 {
			continue
		}

		if !cloned {
			clone := *c.snapshot
			clone.files = slices.Clone(c.snapshot.files)
			c.snapshot = &clone
			cloned = true
		}

		out.Write(f.Data[pos:])
		f.Data = out.Bytes()
		c.snapshot.files[i] = &f
	}
}

func literalChecksum(cmds []*parse.CommandNode) bool {
	if len(cmds) < 2 || cmds[1].String() != "sha256sum" {
		return false
	}

	args := cmds[0].Args
	if len(args) != 3 || args[0].String() != "include" {
		return false
	}

	if _, ok := args[1].(*parse.StringNode); !ok {
		return false
	}

	list := commandArgs(args[2])
	if len(list) != 3 || list[0].String() != "list" || list[1].String() != "." {
		return false
	}

	_, ok := list[2].(*parse.StringNode)

	return ok
}
