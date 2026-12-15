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

package bootstrap

import (
	"bytes"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Marshal renders the declaration as rbac.yaml, with the reader's homework as a comment on top.
func Marshal(r Result) ([]byte, error) {
	var head strings.Builder

	head.WriteString("# The module RBAC declaration, read from the RBAC objects the module renders. Review it: every TODO is a\n")
	head.WriteString("# decision \"dmt lint\" reports; then run \"dmt lint --linter rbac --fix\" to bring the templates in line with it.\n")
	head.WriteString("# Objects rendered only under values other than the defaults are not here: lint with --values-file (or\n")
	head.WriteString("# --matrix) before the first --fix of the templates if the module has such templates, and declare them with when.\n")

	if len(r.Notes) > 0 {
		head.WriteString("#\n# Notes:\n")

		for _, n := range r.Notes {
			head.WriteString(commentLines("# - ", n))
		}
	}

	if len(r.Unmanaged) > 0 {
		head.WriteString("#\n# Not described by the declaration (stays hand-written, as it is):\n")

		for _, u := range r.Unmanaged {
			head.WriteString(commentLines("# - ", u))
		}
	}

	var body bytes.Buffer

	enc := yaml.NewEncoder(&body)
	enc.SetIndent(2)

	if err := enc.Encode(r.Decl); err != nil {
		return nil, fmt.Errorf("encode RBAC declaration: %w", err)
	}

	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("finish RBAC declaration: %w", err)
	}

	return []byte(head.String() + body.String()), nil
}

// commentLines writes a note as comment lines: a template condition quoted in it may span lines,
// and a line without # would be YAML.
func commentLines(prefix, text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	var b strings.Builder

	for i, line := range lines {
		if i == 0 {
			b.WriteString(prefix + line + "\n")
		} else {
			b.WriteString("#   " + line + "\n")
		}
	}

	return b.String()
}
