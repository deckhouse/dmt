> [!NOTE]
> This repository is a read-only mirror. dmt is developed in an internal repository;
> its `main` branch and release tags are mirrored here automatically.

<div align="center">

# 🛠️ DMT - Deckhouse Module Tool

**The Swiss Knife for Deckhouse Module Development**

[![GitHub Release](https://img.shields.io/github/v/release/deckhouse/dmt)](https://github.com/deckhouse/dmt/releases)

[Features](#-features) •
[Installation](#-installation) •
[Quick Start](#-quick-start) •
[Documentation](#-documentation) •
[Contributing](#-contributing)

</div>

---

## 📖 Overview

**DMT** (Deckhouse Module Tool) is a comprehensive command-line tool designed to streamline the development, testing, and maintenance of [Deckhouse Kubernetes Platform](https://deckhouse.io/) modules. It provides powerful linting capabilities, project bootstrapping, and validation tools to ensure your modules meet quality standards.

### Why DMT?

- ✅ **Quality Assurance**: Comprehensive linting with 9 specialized linters
- 🚀 **Fast Development**: Bootstrap new modules in seconds
- 🔧 **Configurable**: Fine-tune linting rules per project
- 🎯 **CI/CD Ready**: Perfect for automated pipelines

---

## 🎯 Features

### 🔍 Advanced Module Linting

DMT includes **9 specialized linters** to validate different aspects of your Deckhouse modules:

| Linter | Purpose | Key Checks |
|--------|---------|------------|
| [**Container**](/pkg/linters/container/README.md) | Container configuration validation | Duplicate names, env vars, security contexts, probes, resource limits, mount-points |
| [**Documentation**](/pkg/linters/docs/README.md) | Documentation quality | README presence, bilingual support, no cyrillic in English docs, markdown style |
| [**Hooks**](/pkg/linters/hooks/README.md) | Hook validation | Hook syntax, ingress configurations |
| [**Images**](/pkg/linters/images/README.md) | Image build instructions | Dockerfile best practices, werf configuration |
| [**Module**](/pkg/linters/module/README.md) | Module structure | module.yaml format, OpenAPI conversions, oss.yaml, license files |
| [**NoCyrillic**](/pkg/linters/no-cyrillic/README.md) | Character encoding | Cyrillic characters in code/config files |
| [**OpenAPI**](/pkg/linters/openapi/README.md) | OpenAPI schemas | Schema validation, CRD definitions, naming conventions |
| [**RBAC**](/pkg/linters/rbac/README.md) | Security policies | Role bindings, service accounts, wildcards |
| [**Templates**](/pkg/linters/templates/README.md) | Kubernetes templates | VPA/PDB settings, Prometheus rules, Grafana dashboards, service ports, mount-points, Ingress/Gateway API enablement, deprecated annotations, documentation links, VPA-independent resources, grantable cluster resource names |

### 🚀 Module Bootstrapping

Quickly scaffold new Deckhouse modules with best practices:

- **GitHub/GitLab** CI/CD integration
- Pre-configured project structure
- Template customization
- Automated setup for common patterns

### ⚙️ Flexible Configuration

- **Per-module config**: Override rules for specific needs
- **Impact levels**: Control severity (error/warn)
- **Exclusion rules**: Skip checks for specific resources

---

## 🧰 Commands

| Command | Purpose | Documentation |
|---------|---------|---------------|
| `lint` | Lint Deckhouse modules with the specialized linters | [Command Line Options](#lint-command) |
| `bootstrap` | Scaffold a new Deckhouse module | [Command Line Options](#bootstrap-command) |
| `inventory` | Collect module resources and metadata | [internal/inventory/README.md](/internal/inventory/README.md) |
| `render` | Render module templates to disk | [internal/rendercmd/README.md](/internal/rendercmd/README.md) |
| `test` | Run module testers (`conversions`, `templates`) | [internal/test/README.md](/internal/test/README.md) |

---

## 📦 Installation

### Method 1: Install Script (Recommended)

Quick one-line installation for Linux and macOS:

```bash
sh -c "$(curl -fsSL https://raw.githubusercontent.com/deckhouse/dmt/main/tools/install.sh)"
```

<details>
<summary>Alternative installation commands</summary>

**Using wget:**
```bash
sh -c "$(wget -qO- https://raw.githubusercontent.com/deckhouse/dmt/main/tools/install.sh)"
```

**Install specific version:**
```bash
sh -c "$(curl -fsSL https://raw.githubusercontent.com/deckhouse/dmt/main/tools/install.sh)" "" --version v0.1.98
```

**Install to custom directory:**
```bash
sh -c "$(curl -fsSL https://raw.githubusercontent.com/deckhouse/dmt/main/tools/install.sh)" "" --install-dir ~/bin
```

See [installation guide](/tools/README.md) for more options.
</details>

### Method 2: Download Binary

Download the latest release for your platform from the [releases page](https://github.com/deckhouse/dmt/releases).

**Supported Platforms:**
- Linux (amd64, arm64)
- macOS (amd64, arm64)
- Windows (amd64)

### Method 3: Go Install

If you have Go installed (requires Go 1.25+):

```bash
go install github.com/deckhouse/dmt/cmd/dmt@latest
```

> **Note**: Ensure `~/go/bin` is in your PATH after installation.

### Method 4: Using trdl

[trdl](https://github.com/werf/trdl) is a tool release delivery system that provides automatic updates and channel management:

```bash
# Install from stable channel
trdl use dmt stable

# Or install from alpha channel for latest features
trdl use dmt alpha
```

**Benefits:**
- Automatic updates
- Channel-based releases (stable, alpha)
- Cross-platform support
- Version management

> **Note**: Requires [trdl](https://github.com/werf/trdl) to be installed first.

### Verify Installation

```bash
dmt --version
```

---

## 🚀 Quick Start

### Lint Your Modules

**Lint a single module:**
```bash
dmt lint /path/to/your-module
```

**Lint multiple modules:**
```bash
dmt lint /path/to/modules/
```

**Lint specific directories:**
```bash
dmt lint ./module-1 ./module-2 ./module-3
```

**Example directory structure:**
```
/path/to/modules/
├── 001-module-one/
├── 002-module-two/
└── 003-module-three/
```

### Bootstrap a New Module

**Create a new module with GitHub CI/CD:**
```bash
dmt bootstrap my-awesome-module
```

**Create with GitLab CI/CD:**
```bash
dmt bootstrap my-module --pipeline gitlab
```

**Specify target directory:**
```bash
dmt bootstrap my-module --directory ./modules/my-module
```

**Use custom template:**
```bash
dmt bootstrap my-module --repository-url https://github.com/myorg/template/archive/main.zip
```

> **Note**: Module names must be in kebab-case (e.g., `my-module-name`)

---

## 📚 Documentation

### Configuration

DMT can be configured using a `.dmtlint.yaml` file in your project root.

#### Configuration

```yaml
linters-settings:
  container:
    impact: error
    exclude-rules:
      # Exclude specific resources from checks
      security-context:
        - kind: Deployment
          name: legacy-app
          container: main
      
      resources:
        - kind: DaemonSet
          name: node-exporter
  
  images:
    impact: warn
    exclude-rules:
      skip-image-file-path-prefix:
        - images/special-case/
      # Skip files and directories in the patches rule
      patches:
        directories:
          - images/app/ui/.yarn
        files:
          - images/app/patches/legacy.patch
  
  documentation:
    impact: error
  
  templates:
    impact: error
    exclude-rules:
      vpa-absent:
        - kind: Deployment
          name: one-off-job
      mount-points:
        - /host
        - /etc/iscsi
        - /certs
      # Exclude specific Ingresses and template paths from ingress-rules
      ingress:
        - kind: Ingress
          name: legacy-api
      ingress-paths:
        files:
          - templates/legacy-ingress.yaml
        directories:
          - templates/legacy

  container:
    impact: error
    exclude-rules:
      mount-points:
        - /host
        - /var/lib/kubelet
```

#### Per-scope settings

`linters-settings` configures the source tree. The two images a published module
consists of are configured separately, under `remote`: they carry different files
and are linted by different rules, so each gets its own section.

```yaml
linters-settings:      # dmt lint <dir>
  openapi:
    impact: error

remote:
  bundle:              # dmt lint remote <repo>:<tag>
    documentation:
      rules:
        readme:
          impact: warn
  release:             # ... the same command, <repo>/release:<tag>
    module:
      rules:
        changelog-valid:
          impact: error
```

A `remote` section has the same shape as `global.linters-settings` — a linter
`impact` and per-rule impacts. `exclude-rules` are not read there.

The sections are independent: nothing from `linters-settings` or `global` reaches
a remote scope, and a section left out means the built-in severities rather than
the ones the source tree happens to be tuned to.

### Rule: mount-points

The `mount-points` rule validates that volume mounts in pod controllers match the declarations in `mount-points.yaml` files (and vice versa). It runs in two directions:

- **Container linter** (`templates → mount-points.yaml`): warns when a `volumeMount.mountPath` in a Deployment/DaemonSet/StatefulSet is not declared in any `mount-points.yaml`.
- **Templates linter** (`mount-points.yaml → templates`): warns when a dir or file declared in `mount-points.yaml` is not used as a mountPath in any pod controller.

**Built-in excluded paths:** `/sys`, `/dev`, `/proc` are always skipped — these Linux system paths are available on every host and do not need to be declared.

**Module-specific exclusions:** host paths specific to a module (e.g. `/host`, `/etc/iscsi` for CSI drivers) can be excluded via `.dmtlint.yaml`:

```yaml
linters-settings:
  templates:
    excludeRules:
      mount-points:
        - /host
        - /etc/multipath
        - /etc/iscsi
        - /run/iscsid
        - /certs
        - /csi
  container:
    excludeRules:
      mount-points:
        - /host
        - /var/lib/kubelet
```

### Command Line Options

#### Lint Command

```bash
dmt lint [directories...] [flags]
```

Local lint checks one configuration by default. With `--matrix`, DMT runs source checks once,
renders up to 100 schema inputs (Cartesian when the product fits, otherwise
a bounded pairwise sample), and tries built-in profiles and targeted inputs
for missing template outcomes. It checks each distinct rendered object set,
including changes in values that follow identical template branches.

For remaining gaps, DMT tries up to 100 negative inputs, including unknown
string enum values, empty values and missing required keys. Each input can
cover only its target outcome. DMT verifies a direct Helm `fail` by replaying
the input against an instrumented chart. Resource linters receive only
the regular renders.

The coverage total excludes structurally impossible outcomes, such as an
empty `range` inside an `if` that requires the same collection to be nonempty.
A final `matrix-coverage` warning groups unreachable outcomes, failed attempts
and remaining gaps by module, file and reason. Even with complete coverage,
DMT reports unreachable outcomes with a suggested action. `Not reached` describes this run only.
These warnings do not fail lint. Findings from the rendered resources still
use their configured severity.

**Flags:**
- `--matrix` enables the local lint matrix.
- `--matrix-limit N` with `--matrix` sets an explicit input budget and disables adaptive profiles, targeted inputs and negative checks. Module-local global profiles still run.
- `--values-file, -f` supplies value overrides.
- `--linter`: Run specific linter only
- `--hide-warnings`: Hide warning-level issues
- `--abs-path`: Show absolute paths in output
- `--show-ignored`: Display ignored issues
- `--log-level`: Set logging verbosity (debug, info, warn, error)

**Examples:**
```bash
# Enable matrix linting with adaptive coverage checks
dmt lint ./modules --matrix

# Check up to 20 configurations per module
dmt lint ./modules --matrix --matrix-limit 20

# Run only container linter
dmt lint ./my-module --linter container

# Hide warnings
dmt lint ./my-module --hide-warnings

# Use custom values
dmt lint ./my-module --values-file custom-values.yaml

# Debug mode
dmt lint ./my-module --log-level debug
```

##### Module-local global profiles

Add YAML files under `.dmt/global-values/` in a module to test templates against
different cluster configurations. Both `dmt lint` and `dmt render` discover them
automatically. Each module uses only its own files.

```yaml
# .dmt/global-values/multitenancy.yaml
global:
  enabledModules:
    - multitenancy-manager
```

```yaml
# .dmt/global-values/minimal.yaml
global:
  enabledModules: []
```

With these files, `dmt lint .` checks the default render and two independent
profiles. DMT applies each profile to a fresh copy of the generated values
after any lint overrides from `-f`. Mappings merge recursively. Lists and
scalars replace existing values, including `[]`, `false`, `0` and `""`.
With `--matrix`, each profile gets the module's schema combinations up to
`--matrix-limit`. A failed profile render fails the check. Repeated findings
list the affected profiles together.

Use one YAML document per file with only a top-level `global` mapping.
DMT reads regular `.yaml` and `.yml` files in filename order, ignoring
subdirectories and other extensions. The filename stem must be unique,
start with an ASCII letter or digit and contain up to 96 letters, digits,
underscores or hyphens. The name `default` is reserved. Omit the directory
if you have no profiles. An empty directory or invalid profile is an error.

#### Lint Remote Command

```bash
dmt lint remote <repo>:<tag> [flags]
```

Lints the published images instead of a directory: the bundle at `<repo>:<tag>`
and the release at `<repo>/release:<tag>`.

**Flags:**
- `--login` / `--password`: Registry credentials

Credentials are resolved in this order: the flags, then the `DMT_REGISTRY_LOGIN` /
`DMT_REGISTRY_PASSWORD` environment variables, then the Docker config
(`~/.docker/config.json`), then anonymous access. Each field falls back on its own, so
the login can come from a flag and the password from a secret. In CI prefer the
environment variables — a password passed as a flag shows up in the process list and
in the job log.

The `lint` flags are inherited, so `--linter`, `--hide-warnings`, `--show-ignored` and
`--log-level` apply here too.

**Example:**
```bash
dmt lint remote registry.example.com/my-module:v0.0.1

# Lint only the module linter in both published images
dmt lint remote registry.example.com/my-module:v0.0.1 --linter module

# CI: credentials from the environment
DMT_REGISTRY_LOGIN=license-token DMT_REGISTRY_PASSWORD="$REGISTRY_TOKEN" \
  dmt lint remote registry.example.com/my-module:v0.0.1
```

#### Bootstrap Command

```bash
dmt bootstrap <module-name> [flags]
```

**Flags:**
- `--pipeline, -p`: CI/CD platform (`github` or `gitlab`, default: `github`)
- `--directory, -d`: Target directory (default: current directory)
- `--repository-url, -r`: Custom template repository URL

**Examples:**
```bash
# GitHub project
dmt bootstrap awesome-module --pipeline github

# GitLab project in specific directory
dmt bootstrap my-module -p gitlab -d ./modules/my-module

# Custom template
dmt bootstrap my-module -r https://example.com/template.zip
```

#### Render Command

Renders each module's `templates/` directory using values generated from its OpenAPI schemas. See [internal/rendercmd/README.md](/internal/rendercmd/README.md) for the full output layout and edition handling.

```bash
dmt render [module-path] [flags]
```

**Flags:**
- `--output, -o` sets the parent directory for `rendered/` and, when requested, `inventory/`. By default, DMT writes to each module root.
- `--matrix` renders schema variants and built-in profiles and writes `coverage.json` for each edition.

The following flags require `--matrix`.

- `--matrix-limit` sets the automatic variant budget per edition (default 100, including the default render). Built-in profiles and named scenarios run separately.
- `--scenarios` loads named overrides from a YAML file.
- `--require-coverage` fails on unknown coverage or any unconfirmed reachable branch outcome.
- `--inventory` also collects all inventory sections.

Check `strategy` in `coverage.json` to see whether DMT used Cartesian enumeration or pairwise sampling. A `-limited` suffix means the budget may truncate the sweep across profiles.

**Examples:**
```bash
# Render every module under the current directory, in-place
dmt render

# Render every module under ./modules
dmt render ./modules

# Render all modules into a shared output directory
dmt render ./modules --output ./build

# Inspect OpenAPI variants and template branch coverage
dmt render ./modules --matrix --matrix-limit 20 -o ./build

# Write both manifests and inventory reports
dmt render ./modules --matrix --inventory -o ./build
```

#### Inventory Command

Collect resources, alerts, RBAC, web endpoints, network policies and container images across
variants. Each `inventory.json` includes render coverage, alert documentation
when collecting alerts, and computed access levels when collecting RBAC.
By default, inventory tries up to 100 extra inputs to cover missing branches.
Setting `--matrix-limit` explicitly disables this extra pass.
See `incomplete.json` next to `index.json` for the locations and reasons of missing branch outcomes.
For standalone inventory, DMT can reduce the matrix to the inputs
that affect the collected data. See [the inventory reference](/internal/inventory/README.md)
for eligibility, output fields, scenario files and coverage limitations.

```bash
dmt inventory ./modules -o ./build
dmt inventory ./modules --only alerts,rbac -o ./build
```

#### Test Command

Runs module testers. See [internal/test/README.md](/internal/test/README.md) for testcase formats and snapshot details.

```bash
dmt test <subcommand> [module-path] [flags]
```

**Subcommands:**
- `conversions`: Validate OpenAPI configuration conversions against declared versions and testcases
- `templates`: Render module templates and compare against committed golden snapshots

**Flags:**
- `--update` (`templates` only): Regenerate golden snapshots instead of comparing against them

**Examples:**
```bash
# Validate conversions for all modules
dmt test conversions

# Compare templates against snapshots for a single module
dmt test templates ./modules/my-module

# Refresh snapshots after intentional template changes
dmt test templates ./modules/my-module --update
```

---

## 🤝 Contributing

We welcome contributions! Here's how you can help:

1. **Report Bugs**: Open an issue describing the problem
2. **Suggest Features**: Share your ideas for improvements
3. **Submit PRs**: Fix bugs or add features
4. **Improve Docs**: Help make documentation better

### Development Guidelines

- Follow Go best practices and idioms
- Add tests for new features
- Update documentation
- Run `make lint` before committing
- Use conventional commit messages

---

## 🔗 Links

- **Website**: [deckhouse.io](https://deckhouse.io/)
- **Issues**: [Report a bug or request a feature](https://github.com/deckhouse/dmt/issues)
- **Releases**: [Download binaries](https://github.com/deckhouse/dmt/releases)
- **Documentation**: [Deckhouse Documentation](https://deckhouse.io/documentation/)

---

## 🌟 Support

If you find DMT helpful, please consider:
- ⭐ Starring the repository
- 🐛 Reporting bugs
- 💡 Suggesting features
- 📖 Contributing to documentation
- 🔀 Submitting pull requests
