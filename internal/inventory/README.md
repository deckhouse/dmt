# Module inventory

```sh
dmt inventory ./modules -o ./build
dmt inventory ./modules --only alerts,rbac --format json -o ./build
dmt inventory ./modules --only images -o ./build
dmt inventory ./my-module --scenarios ./scenarios.yaml --require-coverage
```

To also publish YAML, use [`dmt render --matrix --inventory`](../rendercmd/README.md#collecting-inventory-in-the-same-run).

Inventory runs the [render matrix](../rendercmd/README.md#rendering-variants)
directly. It leaves `rendered/` intact. Only modules with `templates/` are
included. Runtime resources created exclusively by hooks and controllers
are outside this offline analysis.

## Automatic inventory projection

```sh
dmt inventory ./modules -o ./build
```

DMT selects a strategy for each module edition. It checks which schema
axes can affect a manifest, including reads through local helpers and
checksum includes. It keeps the union of inputs needed across the chart
and the collector, including the effective Kubernetes version used for
image indexing. For simple YAML with quoted scalar substitutions, changes
confined to top-level data, stringData or binaryData can be ignored.
Unknown reads, unreviewed helper code or dynamic rule assets prevent
projection. The original matrix also runs for custom scenarios, strict
coverage checks and the combined manifest writer.

When a smaller Cartesian product fits the budget, DMT renders the entire
chart for each representative input. This preserves RBAC aggregation,
name conflict checks, image tracing and alert collection across manifests.
It also renders the built-in profiles and branch-directed inputs. If the
budget runs out during targeting, or a render or coverage probe fails,
DMT discards those observations and retries the ordinary matrix with a
fresh collector.

Look for `strategy: projected-cartesian` in `coverage.json`. The
`projection.inventory` and `projection.templates` entries describe
varying axes and tuple counts per profile. Actual renders are listed
under `attempts`. Source lists use representative `projected-*` IDs.
The report only attributes coverage to executed inputs. It does not
certify every possible YAML configuration.

DMT applies the same dependency rules to every module. It recognizes
local conditions in payloads, selected uncollected spec fields and
literal blocks, and follows checksum consumers. A read in a resource
name, image, policy or other collected field keeps the corresponding
axis. Unrecognized consumers retain their transitive dependencies.

`projection.inputs` maps each representative ID to zero-based choice
indices in the order of `projection.inventory.axes`. Other choices
rotate deterministically to exercise additional branches. The hidden
`--projected` option requires a reduced plan for one module edition.

## Output

With `-o ./build`, open `build/inventory/index.json` to find reports for the
current run. Each entry has a module, edition, status and relative paths to
`<module>/<edition>/inventory.json` and `coverage.json`. Without `-o`, each
module gets its own `inventory/index.json` and `inventory/<edition>/`.
The index separates collection status from `branchCoverage`, which includes
`status`, `hitOutcomes` and `totalOutcomes` for the edition. Failed
variants result in a partial report and nonzero exit status. Check the index
before consuming reports from a reused output directory.

JSON is the supported format. Use `--only` with a comma-separated selection
of the following sections. By default all sections are included.

| Section | Contents |
| --- | --- |
| `resources` | API version, kind, name and namespace. Empty namespace means cluster scope. Null means scope is unknown. Generated names retain their prefix. |
| `alerts` | Alert rules from Prometheus and Observability. Identical definitions share sources. Rules found only in monitoring files have `referenceOnly` set. |
| `rbac` | Roles, bindings, subjects, references, access levels and aggregation selectors. The accompanying `aggregatedRoles` array resolves transitive selectors and reports cycles. |
| `webInterfaces` | Ingress and HTTPRoute endpoints, including APIs. The web profile uses `%s.dmt.invalid` and stores the substituted part as `publicDomainName`. |
| `networkPolicies` | Kubernetes NetworkPolicy and Cilium policies with their original specs. |
| `securityPolicyExceptions` | Deckhouse SecurityPolicyException resources with the rendered `spec`, including nested allowances and their `description` and `descriptionRu` when present. |
| `persistentVolumes` | PersistentVolume and PersistentVolumeClaim specs, StatefulSet claim templates, ephemeral claim templates and PVC references in Pods and workload controllers. |
| `images` | Workload reference, container name and type, logical image name and owner, or a literal image reference. |

For nested claims, `kind`, `name` and `namespace` identify the workload.
Each row has a `volumeName` and either a `persistentVolumeClaim` reference
(with `claimName` and optional `readOnly`) or a `volumeClaimTemplate`
containing the claim spec. The `ephemeral` flag marks templates from Pod
volumes. References are included even when the claim is created elsewhere.

Records include template files and variant IDs in `sources`. For alerts,
`deckhouse-alerts` identifies the separate reference pass using the module's
`tools/helm_generate/runners/alert_templates/template_values` fixture in a
Deckhouse checkout. This pass only evaluates alert rules and their helpers.

With `-o` and alerts selected, Deckhouse modules with reference rules also
produce `inventory/deckhouse-alerts.json`. This documentation catalog uses
the default render edition, product edition metadata, `severity_level` and
documentation annotations such as `d8_doc_description`. The per-edition
`alerts` section retains variants and sources for investigating differences.
For standalone modules the catalog combines the observed alert definitions
from all OpenAPI editions, including inline Prometheus rules. It prefers a
module-relative monitoring file as the source. The product `edition` remains
empty because a standalone module has no Deckhouse product directory.
Identical documentation entries appear once.

To compare the catalog against the CE module entries in a Deckhouse checkout,
run the following from the DMT repository root.

```sh
DMT_DECKHOUSE_ROOT=/path/to/deckhouse go test ./internal/inventorycmd -run TestDeckhouseAlerts -count=1
```

The shared output also contains `inventory/user-authz.json` when RBAC is
selected. It groups contributions by access level and subtracts inherited
verbs. When a module's annotated role contributes to a different level,
`sourceAccessLevel` records its original level. The shared summary resolves selectors across modules only for the
same edition and named profile. Matrix and targeted variant IDs are local
to each module. Per-edition reports only resolve roles supplied by that
module. These reports describe rendered rules, not access in a live cluster.

Web records carry `classification` set to `ui`, `api` or `unknown`. Scenario
overrides accept an exact hostname or domain substitution, in that order.
Known Deckhouse domain substitutions provide defaults. Mixed-purpose hosts
such as Dex remain unknown unless explicitly classified.

### Image references

Image tracing is enabled for inventory runs that select `images`. DMT
indexes synthetic digests from the module and common helpers, including
computed arguments and direct references to `global.modulesImages.digests`.
The trace stays in the temporary chart. The report retains `imageModule`
and `imageName` for mapped references, `image` for literal references, and
`unresolved: true` for missing or unrecognized placeholders.

DMT inspects `containers`, `initContainers` and `ephemeralContainers` in
Pods, Deployments, DaemonSets, StatefulSets, ReplicaSets, ReplicationControllers,
Jobs and CronJobs. To find the workloads using an image, run

```sh
jq '.images[] | select(.imageName == "kubeRbacProxy") |
    {kind, namespace, name, container, containerType}' build/inventory/*/*/inventory.json
```

## Matrix options

Both `dmt inventory` and `dmt render --matrix` accept the same flags.
They use a fixed seed for generated OpenAPI values. Templates that use
time or random functions directly can still produce different results.

- `--matrix-limit` defaults to 100 automatic candidates per edition, including
  the default. Five built-in profiles and explicit scenarios run in addition
  to this budget. The web profile sets a placeholder domain. The prometheus
  and observability profiles enable their respective monitoring APIs.
  The cluster profile exercises admission policies, monitoring, HTTPS and
  module v2. The minimal profile omits DMT's additional APIs and disables
  bootstrapping flags and global HTTPS.
- `--scenarios` loads a YAML document. Only the name is required per scenario.
  Optional module and edition filters match exactly. Values are relative to
  `.Values`. Maps merge recursively, lists are replaced, and dotted paths
  in `delete` are removed after the merge. API versions extend Helm capabilities.
  Set `omitDefaultAPIs: true` to omit the API extensions supplied by DMT.
  Helm's own built-in API versions are still available.
- `--require-coverage` returns a nonzero exit status for incomplete or unknown
  coverage, even when every render succeeded. In this case the collection
  status stays `ok` and `branchCoverage.status` identifies the coverage gap.

```yaml
scenarios:
  - name: external
    module: my-module
    edition: default
    values:
      myModule:
        enabled: true
      global:
        modules:
          publicDomainTemplate: "%s.example.org"
    webInterfaces:
      console: ui
      api.example.org: api
    delete: [myModule.internal]
    apiVersions: [example.org/v1/Widget]
```

The planner keeps the Cartesian product when it fits, falling back to
bounded pairwise sampling. Within the selected schema combinations, it
varies boolean flags first, then other scalar choices, then object and list
examples. Numeric matrix IDs identify the original combinations and may
appear out of order. Explicit scenarios and built-in profiles always run.
Property names containing dots are distinct from nested properties.
When an example explicitly selects a scalar or null for a parent, the
planner skips its child properties for that combination.

The limit is shared across profiles. For example, ten schema combinations
and nine profiles need 90 automatic slots plus the default, with extra
space for branch-directed candidates. When the complete Cartesian product
across all profiles fits, only the remaining slots are used for targets. Check `strategy` in `coverage.json`.
A `pairwise` sweep samples combinations, and a `-limited` suffix means
the budget may truncate the sweep across profiles. Even a Cartesian sweep
only enumerates the finite choices discovered in the schema.

After applying overrides, automatic candidates with identical values, ordered
API version lists (including defaults) and web mappings share one render.
The planner checks the module subtree before copying shared profile data.
Named profiles keep their own renders. The limit applies before deduplication. In `coverage.json`, `reused` maps each skipped ID to the ID
in `attempts` that supplied its result. Inventory sources use that ID.
Two inputs can produce identical YAML but exercise different branches.
DMT still renders both. Time and random functions are evaluated once per
retained input. A complete branch report does not stop manifest collection.

The ordinary inventory matrix keeps every input axis, including fields read only by collectors.
For charts with proven dependencies it can reuse the objects from independent
templates across variants. The cache keeps one result per eligible file up to
a combined 1 MiB of serialized JSON. Image tracing runs for each rendered input. Identical ClusterRoles from the same file share immutable data
while role aggregation uses each variant's own set of roles.

For deterministic charts without dynamic rule templates, DMT can reuse
a successful automatic input when the changed values are invisible to
both Helm and inventory. Within a built-in profile it also caches
independent manifests by their input axes. Files referenced by other
templates and callers of image helpers stay available to Helm.
Named scenarios and branch-directed inputs still run individually.

DMT renders up to eight independent inputs concurrently per edition
when inventory reuse is available, six for other charts eligible for
coverage reuse, and four otherwise. All limits
respect `GOMAXPROCS`. Charts with unbundled TypeScript or JavaScript entry points
run sequentially because nelm can install dependencies in the chart directory. Set `GOMAXPROCS=1` for sequential execution on a constrained
machine. Collection and branch attribution follow plan order. The planner
waits for pending results before choosing each branch-directed input.

Each chart snapshot can unpack a single helper-only Helm archive in memory
once and reuse its files across inputs. Other dependencies use the normal
nelm loader. Repeated static YAML reads can reuse the parsed source during
snapshot preparation. Each template call still receives a fresh map.

The planner reserves part of a capped budget for uncovered
branches, including comparisons, array emptiness, membership in enabled
modules and schema-defined arrays, key presence and nested boolean guards. Inspect `coverage.json` for the
strategy, attempts, and `coverage.branches` with file, position and both
outcomes of each `if`, `with` and `range`. For ranges the outcomes correspond
to nonempty and empty input. Each confirmed outcome has a `thenVariant`
or `elseVariant` with the first successful variant ID that exercised it.
To inspect its manifests, run `dmt render --matrix` with the same options.

Coverage uses a separate instrumented copy of the module templates.
After a successful strict render, the probe executes the templates again
to record branch outcomes. It discards top-level manifest text before
resource decoding while preserving the text returned by file includes.
Subchart internals are excluded. Dynamic `tpl` can make coverage unknown.
Direct calls to named local helpers carry the trace even for scalar
arguments. Dynamically selected helpers can leave branches unconfirmed. Exercising both outcomes does not enumerate every possible
resource name or every combination of conditions.
