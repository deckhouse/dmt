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

package render

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	gitignore "github.com/monochromegane/go-gitignore"
	"github.com/werf/nelm/v2/pkg/common"
	"helm.sh/helm/v3/pkg/ignore"
)

// Use the same file selection for Helm's in-memory chart and nelm's disk reload.
type chartReader struct{}

func (chartReader) LocateChart(_ context.Context, name string) (string, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return "", fmt.Errorf("resolve chart %q: %w", name, err)
	}

	return path, nil
}

func (chartReader) ReadChartFile(_ context.Context, path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read chart file %q: %w", path, err)
	}

	return data, nil
}

func (chartReader) ChartFileExists(_ context.Context, path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("check chart file %q: %w", path, err)
	}

	return true, nil
}

func (chartReader) ChartIsDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, fmt.Errorf("inspect chart path %q: %w", path, err)
	}

	return info.IsDir(), nil
}

func (chartReader) LoadChartDir(ctx context.Context, dir string) ([]*common.BufferedFile, error) {
	return LoadChartFiles(ctx, dir)
}

func runningInCI() bool {
	for _, key := range []string{"CI", "GITLAB_CI", "GITHUB_ACTIONS", "CI_JOB", "CI_JOB_ID"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
		case "", "false", "0":
			continue
		default:
			return true
		}
	}

	return false
}

// Git resolves nested rules, negations and tracked exceptions in a single pass.
// Restrict exclusions to .gitignore so global Git settings cannot hide files.
func gitExclusions(ctx context.Context, root string) (func(string, bool) bool, error) {
	// CI can generate chart inputs that are deliberately absent from Git.
	// Only .helmignore should exclude them from the build.
	if runningInCI() {
		return func(string, bool) bool { return false }, nil
	}

	cmd := exec.CommandContext(ctx, "git", "ls-files", "--others", "--ignored", "--exclude-per-directory=.gitignore", "--directory", "-z")
	cmd.Dir = root
	out, err := cmd.Output()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err == nil {
		ignored := make(map[string]bool)
		for path := range strings.SplitSeq(string(out), "\x00") {
			ignored[strings.TrimSuffix(path, "/")] = true
		}

		return func(path string, _ bool) bool { return ignored[path] }, nil
	}

	// Standalone module directories and installations without Git still support
	// the module's own .gitignore.
	data, err := os.ReadFile(filepath.Join(root, ".gitignore"))
	if errors.Is(err, os.ErrNotExist) {
		return func(string, bool) bool { return false }, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read .gitignore: %w", err)
	}
	// This matcher indexes the first character after the ! and / prefixes.
	// Git treats patterns without a remaining name as no-ops.
	var patterns bytes.Buffer

	for line := range bytes.Lines(data) {
		if len(bytes.TrimLeft(bytes.TrimSpace(line), "!/")) > 0 {
			patterns.Write(line)
		}
	}

	matcher := gitignore.NewGitIgnoreFromReader(root, &patterns)

	return func(path string, dir bool) bool {
		return matcher.Match(filepath.Join(root, path), dir)
	}, nil
}

var utf8bom = []byte{0xEF, 0xBB, 0xBF}

// LoadChartFiles reads local chart files for offline linting. Keep large files
// intact so templates can use .Files without an archive member size limit.
func LoadChartFiles(ctx context.Context, dir string) ([]*common.BufferedFile, error) {
	topdir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve chart directory %q: %w", dir, err)
	}

	excluded, err := gitExclusions(ctx, topdir)
	if err != nil {
		return nil, err
	}

	rules := ignore.Empty()

	ifile := filepath.Join(topdir, ignore.HelmIgnore)
	if _, err = os.Stat(ifile); err == nil {
		r, err := ignore.ParseFile(ifile)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", ifile, err)
		}

		rules = r
	}

	rules.AddDefaults()

	files := make([]*common.BufferedFile, 0)
	// Skip ignored entries before resolving symlinks. Follow the remaining
	// links (notably helm_lib) under their chart-relative names.
	var walk func(string) error

	walk = func(rel string) error {
		entries, err := os.ReadDir(filepath.Join(topdir, rel))
		if err != nil {
			return fmt.Errorf("read chart directory %q: %w", rel, err)
		}

		for _, entry := range entries {
			name := filepath.ToSlash(filepath.Join(rel, entry.Name()))
			if entry.Name() == ".git" || (name != "templates/"+imageStubFile && excluded(name, entry.IsDir())) {
				continue
			}

			path := filepath.Join(topdir, name)

			info, err := os.Stat(path)
			if err != nil {
				return fmt.Errorf("inspect chart entry %q: %w", name, err)
			}

			if rules.Ignore(name, info) {
				continue
			}

			if info.IsDir() {
				if err := walk(name); err != nil {
					return err
				}

				continue
			}

			if !info.Mode().IsRegular() {
				return fmt.Errorf("cannot load irregular file %s as it has file mode type bits set", path)
			}

			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("error reading %s: %w", name, err)
			}

			files = append(files, &common.BufferedFile{Name: name, Data: bytes.TrimPrefix(data, utf8bom)})
		}

		return nil
	}

	if err := walk(""); err != nil {
		return nil, err
	}

	return files, nil
}
