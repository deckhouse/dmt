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

package rules

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"strings"

	"k8s.io/utils/ptr"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	IngressRuleName = "ingress"
)

type HookRule struct {
	pkg.RuleMeta
	pkg.BoolRule

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

func NewHookRule(cfg *pkg.HooksLinterConfig,
	m pkg.Module, errorList *errors.LintRuleErrorsList) *HookRule {
	return &HookRule{
		RuleMeta: pkg.RuleMeta{
			Name: IngressRuleName,
		},
		BoolRule: pkg.BoolRule{
			Exclude: cfg.IngressRuleSettings.Disable,
		},
		module:    m,
		errorList: errorList.WithRule(IngressRuleName),
	}
}

var _ pkg.Rule = (*HookRule)(nil)

func (r *HookRule) Check(_ context.Context) {
	for _, object := range r.module.GetStorage() {
		if kind := object.Unstructured.GetKind(); kind == "Ingress" || kind == "HTTPRoute" {
			r.checkHooks(object.GetPath(), kind)
		}
	}
}
func (r *HookRule) checkHooks(path, kind string) {
	errorList := r.errorList.WithFilePath(path)

	const (
		copyCustomCertificateImport = `"github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate"`
	)

	if !r.Enabled() {
		errorList = errorList.WithMaxLevel(ptr.To(pkg.Ignored))
	}

	hooksDir := filepath.Join(r.module.GetPath(), "hooks")

	files := fsutils.GetFiles(hooksDir, false, filterCopyCustomCertificateHook)
	if len(files) > 0 {
		return
	}

	var imports = make(map[string]struct{})

	for _, hookPath := range fsutils.GetFiles(hooksDir, false, filterGoHooks) {
		p, err := getImports(hookPath)
		if err != nil {
			continue
		}

		maps.Copy(imports, p)
	}

	if _, ok := imports[copyCustomCertificateImport]; !ok {
		errorList.Errorf("%s resource exists but module does not have copy_custom_certificate hook", kind)
	}
}

func filterCopyCustomCertificateHook(rootPath, path string) bool {
	path = fsutils.Rel(rootPath, path)
	filename := filepath.Base(path)

	if filename == "copy_custom_certificate.go" ||
		filename == "copy_custom_certificate.py" {
		return true
	}

	return false
}

func filterGoHooks(rootPath, path string) bool {
	path = fsutils.Rel(rootPath, path)
	filename := filepath.Base(path)

	if strings.HasSuffix(filename, "test.go") {
		return false
	}

	if strings.HasSuffix(filename, ".go") {
		return true
	}

	return false
}

func getImports(filename string) (map[string]struct{}, error) {
	fSet := token.NewFileSet()

	astFile, err := parser.ParseFile(fSet, filename, nil, parser.ImportsOnly)
	if err != nil {
		return nil, fmt.Errorf("parse imports in %q: %w", filename, err)
	}

	var imports = make(map[string]struct{})

	for _, s := range astFile.Imports {
		imports[s.Path.Value] = struct{}{}
	}

	return imports, nil
}
