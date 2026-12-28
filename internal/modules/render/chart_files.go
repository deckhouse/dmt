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
	"slices"
	"strings"

	gitignore "github.com/monochromegane/go-gitignore"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/loader/archive"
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

func (chartReader) ReadChartFile(ctx context.Context, path string) ([]byte, error) {
	if path == valuesURI {
		input, ok := ctx.Value(valuesKey{}).(*PreparedValues)
		if !ok {
			return nil, errors.New("missing prepared values")
		}

		return input.data, nil
	}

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
	if snapshot, ok := ctx.Value(snapshotKey{}).(*Snapshot); ok && snapshot.dir == dir {
		storage := make([]common.BufferedFile, len(snapshot.files))

		files := make([]*common.BufferedFile, len(snapshot.files))
		for i, file := range snapshot.files {
			// The loader may rewrite file names. Contents are read-only.
			storage[i] = *file
			files[i] = &storage[i]
		}

		return files, nil
	}

	return LoadChartFiles(ctx, dir)
}

// Snapshot fixes the input files of one strict matrix chart. Values and
// capabilities remain per-render. Rule probes with extra templates use the
// normal disk reader instead of this snapshot.
type Snapshot struct {
	dir   string
	trace bool
	files []*common.BufferedFile
}

// NeedsSerialRender guards nelm's on-disk dependency installation for
// unbundled TypeScript charts, including unpacked dependencies.
func (s *Snapshot) NeedsSerialRender() bool {
	for _, file := range s.files {
		for _, entry := range common.ChartTSEntryPoints {
			prefix, ok := strings.CutSuffix(file.Name, common.ChartTSSourceDir+entry)
			if ok && (prefix == "" || strings.HasPrefix(prefix, "charts/")) {
				if !slices.ContainsFunc(s.files, func(other *common.BufferedFile) bool { return other.Name == prefix+common.ChartTSBundleFile }) {
					return true
				}
			}
		}
	}

	return false
}

type snapshotKey struct{}

func Prepare(ctx context.Context, dir string, trace bool) (*Snapshot, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve chart: %w", err)
	}

	cleanup, err := injectImageStub(abs, trace)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	files, err := LoadChartFiles(ctx, abs)
	if err != nil {
		return nil, err
	}

	prepareStaticYAML(files)
	files = expandHelpers(files)

	return &Snapshot{dir: abs, trace: trace, files: files}, nil
}

// expandHelpers runs nelm's archive loader once per snapshot. Only expand a
// single dependency made up of helper templates and documentation. Multiple
// dependencies, runtime files, signatures and malformed archives stay on
// nelm's normal path. Never write archive entries to the filesystem.
func expandHelpers(files []*common.BufferedFile) []*common.BufferedFile {
	index := -1

	for i, f := range files {
		name, ok := strings.CutPrefix(f.Name, "charts/")
		if !ok {
			continue
		}

		if index >= 0 || strings.Contains(name, "/") || !strings.HasSuffix(name, ".tgz") || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			return files
		}

		index = i
	}

	if index < 0 {
		return files
	}

	archiveFile := files[index]

	entries, err := archive.LoadArchiveFiles(bytes.NewReader(archiveFile.Data))
	if err != nil || len(entries) == 0 || len(entries) > 1024 {
		return files
	}
	// Bound the amount retained for the lifetime of the matrix. Use an
	// ordinary directory name so nelm selects the unpacked subchart loader.
	budget := 2 << 20

	for _, entry := range entries {
		switch entry.Name {
		case "Chart.yaml", "LICENSE", "README.md":
		default:
			if !strings.HasPrefix(entry.Name, "templates/_") || !strings.HasSuffix(entry.Name, ".tpl") {
				return files
			}
		}

		budget -= cap(entry.Data)
		if budget < 0 {
			return files
		}
	}

	prefix := archiveFile.Name + ".unpacked/"
	result := make([]*common.BufferedFile, 0, len(files)-1+len(entries))

	result = append(result, files[:index]...)
	for _, entry := range entries {
		result = append(result, &common.BufferedFile{Name: prefix + entry.Name, Data: entry.Data})
	}

	return append(result, files[index+1:]...)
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
	return loadChartFiles(ctx, dir, false)
}

// CopyChart snapshots the filtered chart before generating any matrix output.
// This keeps the image stub out of the source tree and prevents earlier
// variants from becoming visible via .Files on subsequent renders.
func CopyChart(ctx context.Context, dir, dest string) error {
	files, err := loadChartFiles(ctx, dir, true)
	if err != nil {
		return err
	}

	for _, f := range files {
		if f.Name == ".gitignore" || f.Name == ".helmignore" {
			continue
		}

		if !filepath.IsLocal(f.Name) {
			return fmt.Errorf("invalid chart path %q", f.Name)
		}

		path := filepath.Join(dest, f.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return fmt.Errorf("create chart directory: %w", err)
		}

		if err := os.WriteFile(path, f.Data, 0600); err != nil {
			return fmt.Errorf("copy chart file: %w", err)
		}
	}

	return nil
}

func loadChartFiles(ctx context.Context, dir string, skipOutput bool) ([]*common.BufferedFile, error) {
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
			if name == ".dmt" || skipOutput && (name == "rendered" || name == "inventory") {
				continue
			}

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
