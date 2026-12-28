# Module Linter

A comprehensive linter for validating Deckhouse modules, ensuring compliance with best practices, standards, and technical requirements.

## Overview

The Module linter performs automated checks on Deckhouse modules to validate configuration files, documentation, licensing, accessibility settings, version requirements, and more. It helps maintain consistency and quality across all modules.

## Rules

The Module linter includes the following validation rules:

| Rule | Description | Configurable |
|------|-------------|--------------|
| [**has-changelog**](#has-changelog) | Validates that a non-empty `changelog.yaml` is carried | ✅ Yes |
| [**changelog-valid**](#changelog-valid) | Validates that `changelog.yaml` parses | ✅ Yes |
| [**has-package-labels**](#has-package-labels) | Validates the package labels of the release image | ✅ Yes |
| [**definition-file**](#definition-file) | Validates `module.yaml` structure, accessibility, and update sections | ✅ Yes |
| [**disable-confirmation**](#disable-confirmation) | Requires a warning before disabling a module that renders storage resources | ✅ Yes |
| [**oss**](#oss) | Validates open-source software attribution in `oss.yaml` | ✅ Yes |
| [**conversions**](#conversions) | Validates OpenAPI conversion files and documentation | ✅ Yes |
| [**helmignore**](#helmignore) | Validates `.helmignore` file presence and content | ✅ Yes |
| [**helmignore-coverage**](#helmignore-coverage) | Reports bundle-image files no `.helmignore` pattern excludes | ✅ Yes |
| [**license**](#license) | Validates license headers in source files | ✅ Yes |
| [**requirements**](#requirements) | Validates version requirements for features | ❌ No |
| [**package-yaml**](#package-yaml) | Validates `package.yaml` metadata and new requirements schema | ✅ Yes |
| [**legacy-release-file**](#legacy-release-file) | Checks for deprecated `release.yaml` file | ❌ No |
| [**enabled-script**](#enabled-script) | Warns about the deprecated `enabled` script mechanism | ❌ No |

"Configurable" means that this rule can be configured using the `.dmtlint.yaml` file, including customizing the rule's parameters and/or disabling the rule.

---

## Rule Details

### Has-changelog

Validates that a published image carries a `changelog.yaml` and that it is not empty.

**Purpose:** the changelog is what a release is described by. An image that ships without one publishes a release with nothing to show for it, and the gap is invisible until someone reads the release page.

**Checks:**

- ✅ `changelog.yaml` exists in the package root
- ✅ It is not zero bytes

**Scope:** `release` and `bundle` — the published images are where a changelog has to be, and the source tree is not checked for one. Whether it parses is checked by [changelog-valid](#changelog-valid), which runs in the same two scopes.

This is the only rule in either scope that reports a missing file at all, which is why it covers both the absent and the empty case.

A module built into the Deckhouse monorepo needs no exemption here: it publishes no images of its own — it rides the platform release, and its changes are described by the repo-level `CHANGELOG/` — so neither scope ever runs over it.

---

### Changelog-valid

Validates the `changelog.yaml` a published image ships.

**Purpose:** Deckhouse reads this file to render the release notes for a version. A file it cannot parse means the release lands with no notes at all, and nothing upstream of the registry catches it.

**Scope:** `release` and `bundle` — both published images carry `changelog.yaml`.

A missing `changelog.yaml` is not this rule's finding: [has-changelog](#has-changelog) owns both presence and emptiness, and this rule stays quiet when the file is absent — the same split [definition-file](#definition-file) and [package-yaml](#package-yaml) follow.

---

### Has-package-labels

Validates the config labels the release image (`<repo>/release:<tag>`) describes itself with.

**Checks:**

- ✅ `io.deckhouse.package.type` is `Module` — the label Deckhouse reads to tell a module from an application; applications are built and verified by d8, not by dmt
- ✅ `io.deckhouse.package.version` equals the tag the image was pulled by (the value `version.json` carries too)

**Scope:** `release` only. The source tree has no image metadata, so the rule never runs over it.

Both labels go into `werf.yaml`, the version from the same variable `version.json` is written from:

```yaml
image: release-channel-version
imageSpec:
  config:
    labels:
      io.deckhouse.package.type: Module
      io.deckhouse.package.version: '{{ env "MODULES_MODULE_TAG" }}'
```

---

### Definition file

Validates the `module.yaml` configuration file structure and content.

**Purpose:** Ensures the module's main configuration file is properly structured with valid metadata, accessibility settings for different editions and bundles, and correct version upgrade paths. This prevents deployment issues and maintains consistency across the Deckhouse platform.

**Checks:**
- ✅ File exists and is valid YAML
- ✅ Required fields are present:
  - `name` - Module name (max 64 characters)
  - `stage` - Module stage (required)
  - `descriptions.en` - English description (required)
- ✅ Optional fields are valid when present
- ✅ Accessibility configuration is correct
- ✅ Update section follows versioning rules
- ✅ `weight` must not be zero for critical modules
- ✅ `description` field is deprecated (use `descriptions.en` instead)
- ✅ `disable.messages` (localized `ru`/`en`) must define **both** `ru` and `en` — otherwise an **error**
- ✅ `disable.messages` on a module that allows Deckhouse `< 1.77` needs a `disable.message` fallback (or `requirements.deckhouse` pinned to `>= 1.77`) — otherwise an **error** (Deckhouse below 1.77 does not read `disable.messages`)
- ✅ `disable.message` on a module pinned to Deckhouse `>= 1.77` must be removed (only `disable.messages` is read there) — otherwise an **error**; a lone `disable.message` on `< 1.77` is the correct field, so no finding
- ✅ `disable.message` kept alongside `disable.messages` while the module still allows Deckhouse `< 1.77` — a **warning**: it is the `< 1.77` fallback and must be removed once `requirements.deckhouse` is pinned to `>= 1.77`

#### Stage Values

The `stage` field defines the module's lifecycle stage:

| Stage | Description |
|-------|-------------|
| `Experimental` | Early development, may have breaking changes |
| `Preview` | Feature complete but not production-ready |
| `General Availability` | Production-ready and stable |
| `Deprecated` | Scheduled for removal |

#### Accessibility Validation

The `accessibility` section controls which editions and bundles include the module.

**Valid Editions:**
- `ce` - Community Edition
- `fe` - Free Edition
- `ee` - Enterprise Edition
- `se` - Standard Edition
- `se-plus` - Standard Edition Plus
- `be` - Business Edition
- `cse` - Certified Security Edition
- `_default` - Default behavior override

**Valid Bundles:**
- `Minimal` - Minimal bundle
- `Managed` - Managed bundle
- `Default` - Default bundle

**Validation Rules:**
- `accessibility.editions` is required when `accessibility` is specified
- Each edition must have `available` (boolean) and can have `enabledInBundles` (array) fields
- `enabledInBundles` must contain only valid bundle names
- Edition names must be from the valid editions list

**Example:**
```yaml
# module.yaml
name: my-module
namespace: d8-my-module
weight: 100
stage: "General Availability"

descriptions:
  en: "My module provides functionality for..."
  ru: "Мой модуль обеспечивает функциональность для..."

accessibility:
  editions:
    _default:
      available: true
      enabledInBundles:
        - Minimal
        - Managed
        - Default
    ee:
      available: true
      enabledInBundles:
        - Minimal
        - Managed
        - Default
```

#### Update Validation

The `update` section defines version upgrade paths for the module.

**Validation Rules:**
- Both `from` and `to` fields must be populated
- `to` version must be greater than `from` version
- Versions must use `major.minor` format (no patch versions)
- Entries must be sorted: first by `from` version ascending, then by `to` version ascending
- No duplicate `to` versions with different `from` versions (use the earliest `from` version instead)

**Example:**
```yaml
# module.yaml
update:
  versions:
    - from: "1.16"
      to: "1.20"
    - from: "1.16"
      to: "1.25"
    - from: "1.17"
      to: "1.20"
    - from: "1.20"
      to: "1.25"
```

---

### Disable confirmation

By default, static linting reports one warning in `module.yaml` listing the rendered resources whose data may be lost when the module is disabled.

| API group | Resource kinds |
| --- | --- |
| Core | `PersistentVolume`, `PersistentVolumeClaim` |
| `objectbucket.io` | `ObjectBucket`, `ObjectBucketClaim` |
| `storage.deckhouse.io` | `Bucket`, `S3`, `S3Bucket` |
| `managed-services.deckhouse.io` | `Cassandra`, `Clickhouse`, `HiveMetastore`, `Kafka`, `Memcached`, `Opensearch`, `Postgres`, `PostgresDatabase`, `PostgresSnapshot`, `Rabbit`, `Starrocks`, `Valkey`, `S3`, `S3Bucket` |

Set `disable.confirmation` to `true` and describe the risk in `module.yaml`. For modules requiring Deckhouse 1.77 or later, use localized messages.

```yaml
disable:
  confirmation: true
  messages:
    en: "Disabling this module deletes the logs bucket. Back up the logs first."
    ru: "При отключении модуля бакет с логами будет удалён. Сначала сохраните копию логов."
```

For modules supporting earlier Deckhouse versions, provide `disable.message` as described in [definition-file](#definition-file).

If a resource can safely be deleted, exclude it by kind and name in `.dmtlint.yaml`. Other resources still require confirmation.

```yaml
linters-settings:
  module:
    exclude-rules:
      disable-confirmation:
        - kind: Postgres
          name: scratch
```

---

### OSS

Validates the `oss.yaml` file containing open-source software attribution.

**Purpose:** Ensures proper attribution of open-source software dependencies used in the module. This maintains license compliance, provides transparency about third-party components, and helps users understand the module's dependencies.

**Checks:**
- ✅ File exists in module root
- ✅ Valid YAML structure
- ✅ At least one project is described
- ✅ Each project has required fields:
  - `id` - Project identifier (must not be empty and must be unique within the file)
  - `version` or `versions` - Project version definition (must not be empty; may use any format used by the OSS project)
  - `name` - Project name (must not be empty)
  - `description` - Project description (must not be empty)
  - `link` - Valid project URL (must not be empty, must be valid URL)
  - `license` - Valid license identifier (must not be empty)
  - `logo` (optional) - Valid logo URL (must be valid URL if provided)
- ✅ A project may use `versions` instead of `version` when the component has several context-dependent versions. Each `versions[]` item must contain a non-empty `version` value.
- ✅ dmt checks version values for semver compatibility because semver is the most common format. If the OSS project uses another version format and the value is correct, ignore the warning. You can also suppress this specific warning per project via the `version-not-semver` exclude rule (see below).

**Error Messages:**
- `Module should have oss.yaml` - File is missing from module root
- `Invalid oss.yaml: <error>` - File exists but contains invalid YAML or structure
- `no projects described` - File exists but contains an empty list
- `id must not be empty` - Project entry is missing the `id` field
- `id must be unique; duplicate id "<id>" already used by project #<n>` - Project id is duplicated
- `version must not be empty. Please fill in the parameter and configure CI (werf files for module images) to use these setting.` - Project entry is missing the `version` field
- `version "<version>" is not semver-compatible; if this version is correct for the OSS project, ignore this warning: <error>` (Warning) - Version is provided but not in valid semantic versioning format
- `version and versions must not be used together` - Project entry contains both simple and conditional version definitions
- `versions[].version must not be empty. Please fill in the parameter and configure CI (werf files for module images) to use these setting.` - Conditional version entry is missing the `version` field
- `versions[].version "<version>" is not semver-compatible; if this version is correct for the OSS project, ignore this warning: <error>` (Warning) - Conditional version is provided but not in valid semantic versioning format
- `name must not be empty` - Project entry is missing the `name` field
- `description must not be empty` - Project entry is missing the `description` field
- `link must not be empty` - Project entry is missing the `link` field
- `link URL is malformed ("<url>")` - Link is provided but is not a valid URL
- `License must not be empty` - Project entry is missing the `license` field
- `project logo URL is malformed ("<url>")` - Logo is provided but is not a valid URL

**Example:**
```yaml
# oss.yaml
- id: nginx/nginx
  version: 1.25.3
  name: nginx
  description: High performance web server
  link: https://nginx.org/
  license: BSD-2-Clause
  logo: https://nginx.org/nginx.png

- id: prometheus/prometheus
  version: 2.48.0
  name: prometheus
  description: Monitoring system and time series database
  link: https://prometheus.io/
  license: Apache-2.0

- id: example-service
  name: Example service
  description: Example service used in module images
  link: https://github.com/example/example-service
  license: Apache-2.0
  versions:
    - condition:
        k8s: "1.31"
      name: version for k8s 1.31
      version: 1.2.1
    - condition:
        k8s: "1.32"
      name: version for k8s 1.32
      version: 1.2.2
```

**Excluding the semver warning per project:**

The `version "..." is not semver-compatible` / `versions[].version "..." is not semver-compatible` warnings can be disabled for specific projects (matched by their `oss.yaml` `id`) without disabling the whole OSS rule. Use the `version-not-semver` subrule under `exclude-rules.oss`:

```yaml
linters-settings:
  module:                       # linter name
    exclude-rules:
      oss:                      # rule name
        version-not-semver:     # subrule name
          - id: clickhouse      # oss.yaml id to exclude
```

With this configuration, the semver-compatibility warning will be skipped for the project whose `id` is `clickhouse`, while all other OSS validations (and the semver check for other projects) still run.

---

### Conversions

Validates OpenAPI conversion files for configuration version upgrades.

**Purpose:** Ensures smooth configuration migrations when module configurations change between versions. Each conversion must have clear, human-readable descriptions in multiple languages so users understand what changes are being applied during upgrades.

**Checks:**
- ✅ Conversion files in `openapi/conversions/` are valid
- ✅ Version files follow naming convention: `v2.yaml`, `v3.yaml`, etc. (starting from v2)
- ✅ Each conversion has human-readable descriptions (English and Russian)
- ✅ Version numbers are sequential (starting from 2)
- ✅ Descriptions are not empty
- ✅ Version in filename matches version in file content

**File Structure:**
```
openapi/
├── config-values.yaml          # Current config version (must have x-config-version)
└── conversions/
    ├── v2.yaml                 # Conversion to version 2 (first conversion)
    ├── v3.yaml                 # Conversion to version 3
    └── v4.yaml                 # Conversion to version 4
```

**Example:**
```yaml
# openapi/conversions/v2.yaml
version: 2
description:
  en: "Migrated legacy settings to new configuration structure"
  ru: "Перенесены устаревшие настройки в новую структуру конфигурации"
```

---

### Helmignore

Validates the `.helmignore` file in the module root.

**Purpose:** The `.helmignore` file prevents unnecessary files from being packaged in Helm charts, reducing chart size and improving performance.

**Checks:**
- ✅ File exists in module root
- ✅ File is not empty (contains at least one non-comment pattern)
- ✅ Patterns don't contain unquoted spaces
- ✅ Patterns are not too broad (`*` or `**`)
- ✅ Critical Helm files are NOT excluded:
  - `templates/` - Helm template directory
  - `Chart.yaml` - Helm chart metadata

**Example:**
```
# .helmignore - Safe patterns
*.md
docs/
tests/
.git/
.github/
hooks/
openapi/

# ❌ NEVER exclude these:
# templates/
# Chart.yaml
```

**Scope:** `static` only. Whether the patterns cover what the module actually ships is
checked by [helmignore-coverage](#helmignore-coverage) against the built image.

---

### Helmignore-coverage

Reports entries in the bundle image root that no `.helmignore` pattern excludes — files Helm would therefore pull into the chart.

**Purpose:** an uncovered non-chart file bloats every chart Helm packs from the module. This is the same check the `helmignore` rule used to run over the source tree, moved to the image: CI writes scratch files into a checkout, and each one read as an uncovered entry. The image holds only what werf's `includePaths` let through, so what it carries is what the module actually ships.

**Checks:**
- ✅ Every package-root entry is matched by a `.helmignore` pattern
- ✅ Chart material needs no pattern and is exempt — `templates/`, `charts/`, `monitoring/`, `Chart.yaml`, `values.yaml`, plus the build-generated `images_digests.json`, which exists in no source tree

Findings are reported at `warn`. Only the package root is walked, and only patterns the module wrote itself apply.

**Scope:** `bundle` only. It needs a packed tree; running it over a source tree would report the scratch files CI writes and the build never ships.

---

### License

Validates that source files contain proper license headers.

**Purpose:** Ensures all source code files include proper Apache 2.0 license headers, maintaining legal compliance and copyright attribution. This protects the project legally and ensures clarity about code licensing terms.

**Checks:**
- ✅ Go files (`.go`)
- ✅ Shell scripts (`.sh`)
- ✅ Python files (`.py`)
- ✅ Lua files (`.lua`)
- ✅ Executables (files without extension)

**Automatically Skipped:**
- Generated files (`zz_generated*.go`, `pb.go`)
- Files explicitly marked as generated in header comments. The linter detects
  generated headers using a case-insensitive pattern matching
  "generated … do not edit|modify".
- Documentation files (`docs/`, `.md`)
- Third-party code (`lib/python/`, `charts/helm_lib`)
- Configuration files (`Dockerfile`, `Makefile`)
- Empty files

> Note: If your project uses custom generators, ensure the header includes a
> clear marker like "Code generated by <tool>. DO NOT EDIT." or
> "This file was generated … Do not modify." so the linter can safely
> skip license checks for such files.

**Expected License Headers:**

### Apache License 2.0

```go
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
```

### Apache License 2.0 Modified

```go
/*
Copyright 2010 SomeAuthor
Copyright 2025 Flant JSC

Modifications made by Flant JSC as part of the Deckhouse project.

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
```

### Apache License 2.0 SPDX

```go
/*
Copyright (c) Flant JSC.
SPDX-License-Identifier: Apache-2.0
*/
```

### Deckhouse Platform Enterprise Edition

```go
/*
Copyright {{YEAR}} Flant JSC
Licensed under the Deckhouse Platform Enterprise Edition (EE) license. See https://github.com/deckhouse/deckhouse/blob/main/ee/LICENSE
*/
```

**Exclude Specific Files:**
```yaml
# .dmtlint.yaml
linters-settings:
  module:
    exclude-rules:
      license:
        files:
          - images/upmeter/stress.sh
          - images/simple-bridge/rootfs/bin/simple-bridge
        directories:
          - hooks/venv/
          - third-party/
```

---

### Requirements

Validates that modules declare minimum version requirements when using advanced features.

**Purpose:** Prevents runtime failures by ensuring modules explicitly declare minimum Deckhouse versions when using features that were introduced in specific versions. This helps users avoid deploying modules to incompatible Deckhouse installations and provides clear upgrade requirements.

**Automatic Detection:**
This rule automatically detects feature usage and ensures proper version constraints are declared in `module.yaml`.

#### Detected Features

| Feature | Min Deckhouse Version | Detection Criteria |
|---------|----------------------|-------------------|
| **Stage Field** | ≥ 1.68.0 | `stage` field present in `module.yaml` |
| **Go Hooks** | ≥ 1.68.0 | `go.mod` with `module-sdk` + `app.Run()` calls |
| **Module-SDK ≥ 0.3** | ≥ 1.71.0 | `module-sdk ≥ 0.3.0` in `go.mod` |
| **Optional Modules** | ≥ 1.73.0 | `!optional` flag in module requirements |

#### Module Weight

The `weight` field for non-critical modules is validated against the Deckhouse **1.72.0** boundary:

| Module supports | `weight` rule | Check |
|-----------------|---------------|-------|
| Deckhouse `< 1.72` (constraint lower bound below 1.72, e.g. `>= 1.68`) | **Required**, must be between **900 and 999** | `weight_required` |
| Deckhouse `>= 1.72` only (constraint lower bound `>= 1.72`) | Must be **removed** | `weight_deprecated` |

Rationale: on Deckhouse `< 1.72` the platform itself rejects an external module whose weight is outside 900–999 (`external module weight must be between 900 and 999`); from 1.72 the weight is assigned automatically for non-critical modules, so a leftover `weight` must be removed. `critical` modules are exempt from both checks — a critical module only needs a non-zero `weight` (see the [definition-file](#definition-file) rule). `weight_required` applies only when `requirements.deckhouse` is set.

**Validation:**
- ✅ Minimum version constraints are declared
- ✅ Version format is valid (semver)
- ✅ Constraint meets minimum required version
- ✅ Multiple features require compatible versions

**Example:**
```yaml
# module.yaml
name: my-module
namespace: d8-my-module
stage: "General Availability"  # Requires Deckhouse >= 1.68.0

requirements:
  deckhouse: ">= 1.68.0"       # Minimum version declared
  kubernetes: ">= 1.28.0"      # Optional: Kubernetes requirement
  modules:                      # Optional: Module dependencies
    monitoring-ping: ">= 1.0.0"
    optional-module: ">= 1.0.0 !optional"  # Optional module dependency (requires >= 1.73.0)
```

**Supported Constraint Formats:**
- `>= 1.68.0` - Greater than or equal to
- `> 1.68.0` - Greater than
- `= 1.68.0` - Exact version
- `>= 1.68.0, < 2.0.0` - Range

**Error Examples:**
```
❌ Module uses stage field but requirements.deckhouse is not specified
❌ requirements.deckhouse version should be >= 1.68.0 (found: >= 1.60.0)
❌ Invalid version constraint: "not-a-version"
❌ requirements [weight_required]: external module weight must be between 900 and 999 for non-critical modules that support Deckhouse < 1.72.0
❌ requirements [weight_deprecated]: weight must be removed for non-critical modules when Deckhouse >= 1.72.0
```

---

### Package YAML

Validates the optional `package.yaml` file in the module root.

**Purpose:** Ensures modules that use the new package requirements schema declare a compatible Deckhouse version and keep dependency constraints parseable as plain semantic version constraints. This prevents modules from publishing v2 package metadata that older Deckhouse versions cannot read.

**Checks:**
- ✅ If `package.yaml` exists, it must be valid YAML
- ✅ `apiVersion` is required
- ✅ `name` is required
- ✅ All non-empty version constraints must be parsed as-is by the semver library
- ✅ The new requirements schema requires `requirements.deckhouse.constraint >= 1.77.0`
- ✅ Old markers such as `!optional` are rejected when placed inside a new `constraint` field

**New Requirements Schema Detection:**
The rule treats `package.yaml` as using the new requirements schema when any of these fields are present:
- `requirements.kubernetes.constraint`
- `requirements.modules.mandatory`
- `requirements.modules.conditional`
- `requirements.modules.anyOf`

**Example:**
```yaml
# package.yaml
apiVersion: v2
name: stronghold

requirements:
  kubernetes:
    constraint: ">= 1.26"
  deckhouse:
    constraint: ">= 1.77.0"
  modules:
    mandatory:
      - name: cloud-provider-yandex
        constraint: ">= 1.5.0"
    conditional:
      - name: observability
        constraint: ">= 1.0.0"
    anyOf:
      - description: "One of the following cloud providers must be installed"
        modules:
          - name: cloud-provider-gcp
            constraint: ">= 1.5.0"
          - name: cloud-provider-aws
            constraint: ">= 2.0.0"

subscribe:
  apis:
    - autoscaling.k8s.io/v1/VerticalPodAutoscaler
  values:
    - module: stronghold
      value: .someValues.strField
```

**Error Examples:**
```
❌ package.yaml apiVersion is required
❌ Invalid package.yaml requirements.modules.conditional[0].constraint version constraint ">= 1.0.0 !optional"
❌ package.yaml requirements.deckhouse.constraint version range should start no lower than 1.77.0
```

---

### Legacy release file

Checks for the deprecated `release.yaml` file.

**Purpose:** Enforces the migration from the deprecated `release.yaml` format to the modern `version.json` format. This ensures modules use the current versioning standard and prevents confusion from having multiple version sources.

**Validation:**
- ✅ `release.yaml` should NOT exist
- ✅ Version info should be in `version.json` instead

**Migration:**
```bash
# Old (deprecated)
release.yaml

# New (required)
version.json
```

---

### Enabled script

Warns when a module ships a non-empty `enabled` file (the "enabled script").

**Purpose:** The enabled-script mechanism is deprecated. Modules must not decide their own enablement via an `enabled` script; this rule flags the leftover file so it can be removed.

**Validation:**
- ⚠️ A non-empty `enabled` file triggers a **warning** (an empty or absent file is fine)

**Migration:**
```bash
# Deprecated — remove the file
enabled
```

---

## Configuration

### Module-Level Settings

Configure the Module linter in `.dmtlint.yaml`:

```yaml
linters-settings:
  module:
    # Individual rule settings
    definition-file:
      disable: false              # Enable/disable definition file validation
    
    oss:
      disable: false              # Enable/disable OSS validation
    
    conversions:
      disable: false              # Enable/disable conversions validation
    
    helmignore:
      disable: false              # Enable/disable .helmignore validation
    
    # Exclusions
    exclude-rules:
      license:
        files:                    # Exclude specific files
          - images/upmeter/stress.sh
          - images/simple-bridge/rootfs/bin/simple-bridge
        directories:              # Exclude entire directories
          - hooks/venv/
          - third-party/
          - vendor/
      oss:
        version-not-semver:       # Skip semver warning for these oss.yaml ids
          - id: clickhouse
    
    # Overall impact level
    impact: error                 # Level: error | warning | info
```

---

## Common Issues

### ❌ Missing module.yaml

**Error:** `Module should have module.yaml`

**Solution:**
```bash
# Create module.yaml with required fields
cat > module.yaml << EOF
name: my-module
namespace: d8-my-module
weight: 100
EOF
```

### ❌ Invalid Accessibility Configuration

**Error:** `Accessibility edition 'xe' is not valid`

**Solution:** Use only valid edition names:
```yaml
accessibility:
  editions:
    ee:  # Valid: ee, ce, fe, se, se-plus, be, _default
      available: true
      enabledInBundles:
        - Default
```

### ❌ Missing License Header

**Error:** `License header not found or invalid`

**Solution:** Add the Apache 2.0 license header to the file, or exclude it:
```yaml
# .dmtlint.yaml
linters-settings:
  module:
    exclude-rules:
      license:
        files:
          - path/to/third-party-file.sh
```

### ❌ Version Requirement Not Met

**Error:** `Module uses stage field but requirements.deckhouse is not specified`

**Solution:** Add minimum version requirement:
```yaml
# module.yaml
stage: "General Availability"
requirements:
  deckhouse: ">= 1.68.0"
```

### ❌ package.yaml Uses New Requirements Without Deckhouse 1.77

**Error:** `package.yaml requirements.deckhouse.constraint version range should start no lower than 1.77.0`

**Solution:** Raise the package-level Deckhouse requirement:
```yaml
# package.yaml
apiVersion: v2
name: my-module
requirements:
  deckhouse:
    constraint: ">= 1.77.0"
  modules:
    mandatory:
      - name: dependency-module
        constraint: ">= 1.0.0"
```

### ❌ Update Versions Not Sorted

**Error:** `Update versions must be sorted`

**Solution:** Sort by `from` version, then by `to` version:
```yaml
# ✅ Correct order
update:
  versions:
    - from: "1.16"
      to: "1.20"
    - from: "1.16"
      to: "1.25"
    - from: "1.17"
      to: "1.20"
```
