# Render Command

Render Deckhouse module templates to disk, exactly as `dmt` renders them internally while linting.

## Overview

`dmt render` discovers every module under a given path (including subdirectories) and renders each module's `templates/` directory using values generated from the module's OpenAPI schemas. It is useful for inspecting the manifests a module actually produces, for diffing changes between revisions, and for feeding rendered output into other tooling.

A directory is treated as a renderable module only when it contains a `templates/` directory. Directories that ship a `module.yaml` but no `templates/` (for example, CRD definitions that merely share the name) are skipped.

On Linux, `make build` defaults to the release setting `CGO_ENABLED=0` to
reduce the executable pages resident during rendering. Use
`make build CGO_ENABLED=1` when other commands need libc DNS or user
lookups. Direct `go build`, race builds and Taskfile settings are unchanged.

## Usage

```bash
dmt render [module-path] [flags]
```

- `module-path` (optional): directory to scan for modules. Defaults to the current directory (`.`).

### Flags

| Flag | Short | Description |
|------|-------|-------------|
| `--output` | `-o` | Directory to write the rendered output into. Created if absent; a `rendered` subdirectory is created inside it. When omitted, each module is rendered into a `rendered/` directory at its own root. |

## Values

Values are generated from each module's OpenAPI schemas, the same way `dmt` generates values while linting:

- `openapi/config-values.yaml`
- `openapi/values.yaml`

Global values are taken from the surrounding Deckhouse repository root when one is found above the module (a directory that ships `global-hooks/openapi/config-values.yaml` and `global-hooks/openapi/values.yaml` alongside a `modules/` directory). Otherwise, the embedded defaults are used.

## Module-local global profiles

For modules with [global profiles](../../README.md#module-local-global-profiles)
in `.dmt/global-values/`, each edition gets a `default` render plus one
render per profile. For example, adding `.dmt/global-values/minimal.yaml`
to a single-edition module produces these directories.

```text
rendered/default/default/templates/
rendered/default/minimal/templates/
```

With `--matrix`, profile variants use IDs such as `default-global-minimal`
and `matrix-0001-global-minimal` alongside the existing variants.
Without profiles, the usual output layout below stays unchanged.

## Editions

When a module ships edition-specific values schemas following the `openapi/values_<edition>.yaml` convention, the output is split per edition. The base `openapi/values.yaml` is always rendered as the `default` edition.

For example, a module with `openapi/values.yaml`, `openapi/values_ce.yaml`, and `openapi/values_ee.yaml` produces `default`, `ce`, and `ee` editions.

## Output Layout

### Per-module mode (default)

Without `--output`, each module is rendered into a `rendered/` directory at the module root. The directory is recreated on every run.

Without edition-specific schemas:

```
my-module/
└── rendered/
    └── templates/
        └── ...           # rendered manifests
```

With edition-specific schemas:

```
my-module/
└── rendered/
    ├── default/          # from openapi/values.yaml
    │   └── templates/...
    ├── ce/               # from openapi/values_ce.yaml
    │   └── templates/...
    └── ee/               # from openapi/values_ee.yaml
        └── templates/...
```

### Shared-output mode (`--output`)

With `--output <dir>`, all modules are rendered into a shared tree under `<dir>/rendered/<module-name>/<edition>/`. The module name is taken from the module's `module.yaml` (falling back to `Chart.yaml`, then the directory name). Each module's subtree is recreated on every run, and the `default` edition is always present.

```
<output>/
└── rendered/
    └── my-module/
        ├── default/
        │   └── templates/...
        └── ce/
            └── templates/...
```

## Examples

```bash
# Render every module under the current directory, in-place
dmt render

# Render every module under ./modules
dmt render ./modules

# Render a single module
dmt render ./modules/my-module

# Render all modules into a shared output directory
dmt render ./modules --output ./build

# Increase verbosity to see which modules are rendered or skipped
dmt render ./modules --log-level debug
```

## Notes

- Empty rendered files (whitespace only) are omitted from the output.
- If no modules are found under the path, `dmt render` prints a warning and exits successfully.
- If one or more modules fail to render, the command logs each failure and exits with a non-zero status after attempting all modules.

## Rendering variants

```sh
dmt render ./modules --matrix --matrix-limit 20 --scenarios ./scenarios.yaml -o ./build
```

With `--matrix`, manifests go to
`<output>/rendered/<module>/<edition>/<variant>/templates/` or
`<module>/rendered/<edition>/<variant>/templates/` without `-o`. An empty
variant can produce no files. The edition's `coverage.json` lists attempted
variant IDs and branch outcomes. Automatic candidates with identical merged
inputs share a directory. Automatic `web` combinations can also reuse the
corresponding default combination if the templates cannot read the one
changed value, `global.modules.publicDomainTemplate`. The named `web` render
still runs. Look up a skipped ID in the report's `reused` map
to find the ID of the actual attempt. For each confirmed outcome, `thenVariant`
or `elseVariant` points to the first variant that reached it. Treat the output as sensitive because
rendered manifests can include Secret data.

The [inventory reference](../inventory/README.md) describes the shared
matrix limit, scenarios and `--require-coverage`. These three flags require
`--matrix` on this command. A template failure in matrix mode fails the
variant and sets a nonzero exit status after processing the other variants.

### Collecting inventory in the same run

```sh
dmt render ./modules/021-cni-cilium --matrix --inventory --matrix-limit 100000 -o ./build
```

`--inventory` requires `--matrix`. It collects all sections of
[`dmt inventory`](../inventory/README.md) under `inventory/`, omitting empty sections.
The render matrix writes `coverage.json` under `rendered/`. Each `inventory.json`
includes its own `coverage` report, alert documentation and access summary.
Unless you set `--matrix-limit`, inventory can try up to 100 extra inputs per
edition. Only inputs that increase coverage appear as `target-adaptive-*` in
the inventory. The YAML matrix keeps its regular budget.
Inventory may need
additional inputs that have no separate YAML directory. The limit applies
to each plan and does not force a Cartesian sweep.

The inventory workers feed the YAML writer when the manifest inputs form
an ordered subset and each first branch witness is retained. The renderer
checks for direct reads of image digests and calls to image helpers. For
supported pod image substitutions, it preserves the ordinary offline digest in
checksums and in published YAML while recording the logical image names
in inventory. DMT verifies image call sites and checksum uses for each chart.
Equivalent inventory inputs can reuse a previous successful result before
Helm runs. Every input required by the YAML plan still renders, and inventory
keeps the original source IDs. No additional flag is needed.
If the plans diverge or the image handling cannot be verified, DMT renders
the manifests separately in the same command.

### Skipping unused axes

Before building a matrix, the manifest renderer checks which module fields
templates can read. An independent field that cannot affect the output
keeps its first schema choice throughout the automatic sweep. This preserves
the shape of the values tree. Explicit scenarios, built-in profiles and
branch-directed inputs still apply their own overrides. Inventory keeps
all axes because its collectors can inspect the input values directly.

The optional `excludedAxes` field in `coverage.json` lists module-relative
paths as arrays of keys. A literal key containing a dot remains one element.
Combinations eliminated at this stage have no attempt or `reused` entry.
The surviving combinations keep their original numbers when representable,
so IDs may have gaps and may exceed the matrix limit. The limit counts
candidates. Freed slots can cover more combinations on a limited run.

The analysis checks local helper definitions and treats reading a whole
object as reading its descendants. It skips pruning when it cannot resolve
dynamic access, when a values validation schema can depend on the input,
or when the helper library is unfamiliar. The reviewed Deckhouse library
is identified by the digest of its chart metadata and templates.

### Reusing independent templates

During `dmt render --matrix`, each edition caches up to 8 MiB of complete
manifest files. During an automatic sweep of a deterministic chart, each
independent template uses only its own varying inputs. For direct boolean
conditions, `not`, and `eq` or `ne` with a string literal, the key includes
the outcome and the reads in the active branch. A missing or ambiguous
input keeps both branches. A value used outside the condition still
participates in the key.

Each profile starts with a fresh cache. Each file retains up to 64 results
within 512 KiB, or a single larger result within the shared budget. In a
parallel batch only the first worker renders each distinct file input.
The writer combines results in plan order and retries independently if
a required result failed. When all outputs are available, the main Helm
render can be skipped. Coverage still has its own probe. These optimizations
preserve the chosen Cartesian or pairwise plan and all its output IDs.

Outside this sweep small files can reuse the two most recent distinct
inputs within the shared budget. A separate cache keeps up to 256 recently used documents across
variants, with a 1 MiB budget for JSON keys and YAML text combined.
Entries over 64 KiB bypass this second cache. The planner follows named
includes, records the values and capabilities each file reads and checks them on
every variant. On a hit the main render skips that file and the writer
restores its YAML, including the original document order. The coverage probe skips
isolated manifests with no branches or calls to instrumented helpers.
Files referenced by path stay available to Helm. For verified root-context
includes, Helm can reuse their exact rendered text within a single execution,
including whitespace used by checksums.
Charts eligible for coverage reuse can render up to six variants concurrently.
Other charts use at most three. Both limits respect `GOMAXPROCS`. A single
writer publishes results in plan order while Helm processes the next batch.
It buffers at most one waiting variant and finishes before the coverage
report is published. During this command the CLI uses a Go
GC target of 70 percent to collect short-lived trees earlier. An explicit
`GOGC` setting takes precedence. Inventory still receives the full objects
from Helm.

When a chart has stable inputs and cannot inspect the release map or caller
name, repeated top-level checksums of the same helper with a literal list
argument share a digest within one Helm execution. Each variant starts fresh.

The coverage tracker also checks which inputs can still reveal new outcomes.
It tracks each independent top-level condition together with its nested
guards and collections. When successful probes have already checked every
group of inputs without adding evidence, the next variant can skip the
probe even if it combines those groups differently. A helper can participate
only when every traced call is an unconditional top-level include and the
tracker can resolve the root context. Unknown predicates and unresolved
helper branches keep the full probe enabled. The tracker resets its keys on
new evidence and stores at most 256 digests per edition. The main render
still checks each distinct variant.

For the reviewed Deckhouse library, both renders skip parsing a helper
file when no manifest can reach any definition in it. A changed library,
other subcharts or templated monitoring assets disable this optimization.
For cacheable monitoring templates, each profile starts with one render
so parallel workers can reuse large dashboards and rules immediately.

Files included by path, templates using time or random functions and files
with unresolved dependencies stay in Helm. Shared mutations or dynamic
template execution can disable reuse for the entire chart. The Deckhouse
monitoring and label helpers have additional checks against reviewed source
digests. Changing the helper implementations or adding templated monitoring
assets can disable this optimization.
