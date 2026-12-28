/*
Copyright 2025 Flant JSC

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

package pkg

type LinterError struct {
	// GlobalProfiles lists the local profiles that produced this finding.
	GlobalProfiles []string `json:",omitempty" yaml:",omitempty"`

	LinterID    string
	ModuleID    string
	RuleID      string
	ObjectID    string
	ObjectValue any
	Text        string
	FilePath    string
	LineNumber  int
	Level       Level

	// FixError is set when this finding carried an automatic fix that was run
	// under --fix but failed, or did only a part of the job (errors.FixNote).
	// The finding is still reported as unresolved.
	FixError error
}

type TestError struct {
	TestID   string
	ModuleID string
	Text     string
	Level    Level

	// Structured fields for domain-level error info.
	// The printer uses these to format output instead of parsing Text.
	TestName string // e.g., "should delete auth.password on 1 to 2"
	Got      string // actual conversion result (YAML)
	Expected string // expected conversion result (YAML)
}
