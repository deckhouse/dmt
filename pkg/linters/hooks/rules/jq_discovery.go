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
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/deckhouse/dmt/internal/fsutils"
)

const registryPath = sdkPath + "/registry"

type sourcePackage struct {
	name          string
	paths         []string
	deps          []string
	registry, sdk bool
}

// Index import headers without loading unrelated Go bodies or running go list.
// A module may contain multiple nested Go modules and hook binaries.
func (r *JQFilterRule) indexGoSources(ctx context.Context, root string) map[string]*sourcePackage {
	packages := map[string]*sourcePackage{}
	byImport := map[string]string{}
	headers := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if err != nil {
			r.errors.WithFilePath(fsutils.Rel(root, path)).Errorf("cannot inspect Go sources: %v", err)
			return nil
		}

		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "testdata", "node_modules":
				if path != root {
					return filepath.SkipDir
				}
			}

			return nil
		}

		if !d.Type().IsRegular() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		f, err := os.Open(path)
		if err != nil {
			r.errors.WithFilePath(fsutils.Rel(root, path)).Errorf("cannot inspect Go imports: %v", err)
			return nil
		}
		defer f.Close()

		file, _ := parser.ParseFile(headers, path, f, parser.ImportsOnly|parser.SkipObjectResolution)
		if file == nil || file.Name == nil {
			return nil
		}

		dir := filepath.Dir(path)
		key := filepath.Join(dir, file.Name.Name)

		pkg := packages[key]
		if pkg == nil {
			pkg = &sourcePackage{name: localImportPath(root, dir)}

			packages[key] = pkg
			if pkg.name != "" {
				byImport[pkg.name] = key
			}
		}

		pkg.paths = append(pkg.paths, path)

		for _, imp := range file.Imports {
			name, _ := strconv.Unquote(imp.Path.Value)
			switch name {
			case sdkPath:
				pkg.sdk = true
			case registryPath:
				pkg.registry = true
			default:
				pkg.deps = append(pkg.deps, name)
			}
		}

		return nil
	})
	if err != nil && ctx.Err() == nil {
		r.errors.Errorf("cannot index Go sources: %v", err)
	}

	for _, pkg := range packages {
		local := pkg.deps[:0]
		for _, name := range pkg.deps {
			if key, ok := byImport[name]; ok {
				local = append(local, key)
			}
		}

		pkg.deps = local
	}

	return packages
}

// Resolve the function by package identity, including renamed and dot imports.
// Only the symbol matters here, the real generic signature is not required.
func newRegistryPackage() *types.Package {
	pkg := types.NewPackage(registryPath, "registry")
	sig := types.NewSignatureType(nil, nil, nil, nil, nil, false)
	pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, "RegisterFunc", sig))
	pkg.MarkComplete()

	return pkg
}

func (a *hookAnalysis) isRegistration(expr ast.Expr) bool {
	expr = a.resolve(expr)
	switch f := expr.(type) {
	case *ast.IndexExpr:
		expr = f.X
	case *ast.IndexListExpr:
		expr = f.X
	}

	var id *ast.Ident

	switch f := expr.(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	default:
		return false
	}

	fn, ok := a.info.Uses[id].(*types.Func)

	return ok && fn.Name() == "RegisterFunc" && fn.Pkg() != nil && fn.Pkg().Path() == registryPath
}
