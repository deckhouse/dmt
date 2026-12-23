# Hooks Linter

> [!NOTE]
> During the migration, DMT reports all `hooks` errors as warnings. They do
> not fail `dmt lint`, even with `impact: error`. The `jq-filter` rule remains
> mandatory. The severity descriptions below document normal enforcement.

## Overview

DMT checks the snapshots retained by Go hooks registered with the Deckhouse
module SDK. It also checks whether modules rendering an Ingress or HTTPRoute
include the hook for copying custom certificates.

## Rules

| Rule | Description | Configurable | Default |
|------|-------------|--------------|---------|
| [jq-filter](#jq-filter) | Requires a narrow snapshot for each module SDK Kubernetes subscription | ❌ | mandatory |
| [ingress](#ingress) | Checks for a `copy_custom_certificate` hook in modules with an Ingress or HTTPRoute | ✅ | enabled |

"Configurable" means that this rule can be configured using the `.dmtlint.yaml` file, including customizing the rule's parameters and/or disabling the rule.

## Rule Details

### jq-filter

Every SDK Kubernetes subscription needs a `JqFilter`. The filter determines what the
operator keeps in the snapshot. Include fields the handler reads **and** fields
whose changes should trigger it. An omitted filter can retain the entire object,
including credentials in a Secret.

**This rule is mandatory.** Setting `hooks.impact: ignored` or disabling `ingress`
leaves `jq-filter` active. During migration, all findings from this linter appear
as warnings. Keep warnings visible in CI to see which subscriptions need work.

[Field reference](#field-reference) · [Examples](#choosing-a-projection) ·
[Selectors](#subscription-scope) · [Diagnostics](#diagnostics) ·
[Analysis limits](#what-dmt-can-verify) · [Migration](#migration-checklist)

#### Field reference

The table describes the filter result. DMT checks the subscription scope separately.
“Conditional” means that DMT also inspects the Go handler or the surrounding jq expression.

| Input | Result | Guidance |
|---|---|---|
| Missing, blank or invalid jq | Rejected | Supply a valid expression for every binding, including passive watches. |
| `.`, `.metadata`, `{metadata}` | Rejected | Project the specific fields needed by the hook. |
| `{}` | Conditional | Use for a count or existence check with `len(input.Snapshots.Get(name))`. Decoding the same snapshot requires a meaningful projection. |
| `.spec` | Allowed except on Node | DMT can suggest individual fields when the handler reads only a subset. For Node, select paths such as `.spec.taints`. |
| `.status` | Conditional | A complete status requires a resolvable Go struct and reads of every exported top-level JSON field. Otherwise select individual paths. |
| `.data`, `.parameters` | Conditional | Select fixed keys. For `.data`, a named annotation or label can also supply the key. A full map can be justified by iteration, dynamic keys, counting entries, copying or serialization. |
| `.metadata.name`, `.metadata.namespace`, `.metadata.labels`, `.metadata.annotations`, `.metadata.finalizers` | Allowed with Node restrictions | All Node labels produce a warning. Node annotations require specific keys. |
| `.metadata.managedFields` | Allowed | The array may contain timestamps. Explicit extraction of `.metadata.managedFields[].time` fails. |
| `.metadata.ownerReferences`, `.webhooks`, `.subjects` | Conditional | Select fields of individual entries or compute the list length. |
| `.metadata.uid`, `.metadata.generation` | Conditional | Keep identity or generation when the handler uses it. DMT warns when it cannot establish use. |
| `.metadata.creationTimestamp` | Conditional | Project a named output that the handler reads, for example to calculate age or sort jobs. |
| `.metadata.deletionTimestamp` | Flag only | Compare with `null`. Returning the timestamp fails even if the same filter also returns a flag. |
| `.metadata.resourceVersion` | Concurrency check only | Guard against stale writes or deletes. Logging the version or checking that it is nonempty is insufficient. |
| Other supported top-level fields | Allowed | `kind`, `apiVersion`, `type`, `allowVolumeExpansion`, `provisioner`, `volumeBindingMode`, `reclaimPolicy`. |

#### Choosing a projection

The following examples use patterns found in module hooks. Go snippets show the
relevant parts of a binding or handler.

**Keep the output shape compatible with the decoder.** A Secret reader that needs
one certificate can keep a single key. This example preserves the nested `data`
map expected by a handler that reads `secret.Data["tls.crt"]`.

```go
Kubernetes: []pkg.KubernetesConfig{
    {
        Name:         "certificate",
        APIVersion:   "v1",
        Kind:         "Secret",
        NameSelector: &pkg.NameSelector{MatchNames: []string{"web-tls"}},
        JqFilter:     `{data: {"tls.crt": .data["tls.crt"]}}`,
    },
},
```

A handler decoding a custom struct can instead use
`{name: .metadata.name, cert: .data["tls.crt"]}`. Match its fields or JSON tags
to `name` and `cert`. Returning a bare string changes what `UnmarshalTo` receives.

**Choose keys according to the operation.** For a ConfigMap with two known
settings, keep only the keys the handler reads. This expression returns a map
for a handler decoding directly into `map[string]string`.

```jq
(.data // {}) | with_entries(select(.key | IN("consoleLogo", "consoleName")))
```

A negative condition such as `.key != "unused"` would retain every new key.
If the hook only needs the names of Secret keys, omit the values entirely.

```jq
{keys: ((.data // {}) | keys)}
```

If a Secret stores a kubeconfig under the cluster ID recorded in an annotation,
select just that entry. This assumes the annotation is present.

```jq
{kubeconfig: .data[.metadata.annotations["networking.istio.io/cluster"]]}
```

Handlers that decode a Kubernetes Secret and look up `secret.Data[clusterID]`
in Go can retain `{data: .data}`. DMT follows the snapshot into local helpers
even when the Kubernetes package is unavailable during offline analysis.

A hook may check `secret.Data["cni"]` and then call `yaml.Marshal(secret.Data)`.
The second operation consumes the whole map. Keep `{data: .data}` when the
downstream consumer needs every entry. DMT recognizes common JSON and YAML
`Marshal` calls. Check the destination before forwarding Secret contents.

**Distinguish existence checks from change triggers.** A hook that only needs
to know whether any StorageClass exists can use `JqFilter: "{}"` with this check.

```go
if len(input.Snapshots.Get("classes")) == 0 {
    return nil
}
```

A hook that re-reads a ModuleConfig through the Kubernetes API may still need
updates to its settings to trigger a run. Keep the relevant settings in the
snapshot, even if the handler gets the actual values from a separate API call.

```jq
{policy: .spec.settings.denyVulnerableImages}
```

**Track deletion and readiness as booleans.** A PVC has no top-level
`.deletionTimestamp`. Use the metadata path and decode `isDeleted` into a Go
`bool`. Update any handler logic that previously checked a timestamp pointer.

```jq
{name: .metadata.name, storageClassName: .spec.storageClassName,
 isDeleted: (.metadata.deletionTimestamp != null)}
```

DMT also recognizes `.metadata.deletionTimestamp == null` and a key presence
check with `has("deletionTimestamp")`. A key set to `null` is still present.
For a controller that compares generations for equality, project the comparison.

```jq
{observed: (.metadata.generation == .status.observedGeneration)}
```

If a Deployment rollout check also compares replica counts, keep those inputs.
This example assumes the controller checks generation equality.

```jq
{observed: (.metadata.generation == .status.observedGeneration),
 updated: .status.updatedReplicas, replicas: .status.replicas}
```

If the handler checks `ObservedGeneration >= Generation`, preserve that comparison.
Project both numbers as named fields and read them in Go. DMT needs the handler
to verify the use of the raw generation value.

For a custom resource, `{status: .status}` can be appropriate when a comparison
helper reads every field in the decoded status type. If the struct contains
`Ready` and `Phase` and only `Ready` is read, select `{ready: .status.ready}`.
DMT checks the local Go type. The cluster schema can contain additional fields.

**Preserve age and concurrency checks.** A garbage collector may need
`{created: .metadata.creationTimestamp}` to enforce a minimum age. Read
`Created` in the handler and calculate age there. Using `now` in the filter
would let the result change independently of the object.

When decoding a Kubernetes object, keep its metadata structure with
`{metadata: {creationTimestamp: .metadata.creationTimestamp}}`. DMT recognizes
`obj.GetCreationTimestamp()`, `obj.CreationTimestamp` and
`obj.ObjectMeta.CreationTimestamp` on the decoded snapshot.

For a Secret cleanup hook, keep `uid` and `version` if they protect against
deleting a replacement or a modified object. Given a snapshot decoded from
`{uid: .metadata.uid, version: .metadata.resourceVersion}`, compare it with
a freshly fetched object and pass preconditions to the API server.

```go
if current.UID != snapshot.UID || current.ResourceVersion != snapshot.Version {
    return nil
}
return cl.Delete(ctx, current, client.Preconditions{
    UID:             &snapshot.UID,
    ResourceVersion: &snapshot.Version,
})
```

Here `snapshot.UID` has type `types.UID` and `snapshot.Version` is a string.
DMT recognizes a `!=` version comparison followed by an early `return`, `break` or
`continue`, and a snapshot version passed directly in controller-runtime
`client.Preconditions` to `Delete`. The server-side precondition protects the
interval between reading and deleting the object.

**Project list entries and predicates.** These examples show supported forms
of `first`, `any`, `all`, `keys` and `to_entries`.

| Goal | jq expression |
|---|---|
| Keep owner identity | `[(.metadata.ownerReferences // [])[] \| {kind, name, uid}]` |
| List webhook names | `[(.webhooks // [])[] \| .name]` |
| Find the first ServiceAccount | `first(.subjects[]? \| select(.kind == "ServiceAccount") \| .name) // ""` |
| Check for an init container | `any(.spec.initContainers[]?; .name == "injector")` |
| Check all containers | `all(.spec.containers[]?; .image != "")` |
| Collect Node role label names | `[.metadata.labels \| keys[] \| select(startswith("node-role.kubernetes.io/"))]` |
| Collect Node label names for a particular value | `[.metadata.labels \| to_entries[] \| select(.value == "enabled") \| .key]` |

#### Subscription scope

A selector limits which objects the operator watches. A filter limits how much
of each object it retains. Check both when reviewing a high-volume subscription.

| Watch | Behavior without selectors |
|---|---|
| Module Secret, ConfigMap or Pod | Requires a name, namespace, label or field selector. A passive Pod watch with `ExecuteHookOnEvents` explicitly false receives a size warning instead. |
| Application Secret, ConfigMap or Pod | Application hooks already run in a single namespace. |
| Node, Namespace or PersistentVolume | Warns about a cluster-wide watch. A Node filter returning every label gets one label warning in place of the scope warning. |
| StorageClass | Can list all classes. A filter is still required. |

An empty `&pkg.NameSelector{}`, an empty `MatchNames` list or an empty
`MatchLabels` map imposes no restriction. A label with an empty value, such as
`map[string]string{"node-role.kubernetes.io/master": ""}`, **does** restrict
the watch. For user-defined Node selectors the handler may need every label.
For an inventory hook with known keys, select just the relevant fields.

```jq
{name: .metadata.name, os: .status.nodeInfo.osImage,
 kernel: .status.nodeInfo.kernelVersion,
 zone: .metadata.labels["topology.kubernetes.io/zone"]}
```

#### Diagnostics

The level column shows normal enforcement after migration. During migration,
both levels appear as `warn`. DMT can report a scope issue and a filter issue
on the same subscription.

| Message fragment | Level | What to check |
|---|---|---|
| `requires JqFilter`, `expected a non-empty projection` | Error | Supply a filter even when the config is assembled through field assignments. |
| `invalid JqFilter` | Error | Check jq syntax, unsupported operations and the named output field. Fix the first failure and run DMT again. |
| `unsafe .metadata`, `unsupported top-level field` | Error | Check the field path and the [conditions for metadata](#field-reference). |
| `cannot verify JqFilter` | Error | Use a literal, a constant or a statically resolvable initializer. Check every factory call. |
| `cannot verify imported JqFilter` | Warning | Inspect the imported definition at the pinned revision. DMT runs offline. |
| `requires a name, namespace, label or field selector` | Error | Check the selector type and whether its contents are empty. |
| `watches the entire cluster`, `includes all labels` | Warning | Check the size of the snapshot and whether a narrower watch works. |
| `handler reads`, `no direct handler reads`, `cannot confirm` | Warning | Compare emitted keys, JSON tags and fields needed solely as triggers. |
| `duplicate` | Warning | Compare both registrations, including their event and synchronization settings. |
| `possible hook feedback loop` | Warning | Check whether the hook patches a watched field and converges after the first write. |

**Mismatched keys.** A filter returning `{name: .metadata.name, extra: .metadata.namespace}`
and a handler reading `Name` and `Ready` with JSON tag `isReady` can produce two
warnings. DMT sees an unread `extra` and a missing `isReady`. For a resource
with a boolean `.status.ready`, use `{name: .metadata.name, isReady: .status.ready}`
if the namespace is unnecessary as a trigger.

**Duplicate watches.** Two ConfigMap watches named `flags` and `settings` with
`MatchNames` of `["a","b"]` and `["b","a"]` and the same `.data.enabled` filter
match. DMT compares the SDK config type, API version (default `v1`), kind,
static selectors and normalized jq within a module. It points to the first
registration. A different handler or queue may justify keeping both.

**Feedback loops.** A hook watching `.data.enabled` on ConfigMap `flags` and
issuing the following patch can trigger itself.

```go
patch := map[string]any{"data": map[string]string{"enabled": "true"}}
input.PatchCollector.PatchWithMerge(patch, "v1", "ConfigMap", "default", "flags")
```

Skip the write if the value is already correct. A guard may still leave a
warning because DMT checks overlapping paths. It recognizes direct merge,
JSON Patch and jq assignment calls, skips JSON `test` operations and disabled
event handlers, and excludes known name or namespace mismatches. It cannot
prove an infinite loop or trace cycles through multiple hooks.

#### What DMT can verify

DMT scans Go imports across the module for calls to
`github.com/deckhouse/module-sdk/pkg/registry.RegisterFunc`, including renamed
and dot imports. It checks SDK `KubernetesConfig` and `ApplicationKubernetesConfig`
declarations in registration packages and their local dependencies. This may
include unused configs. Legacy addon-operator registrations using `FilterFunc`
are outside this rule. DMT skips Go test files, symlinks, `.git/`, `node_modules/`,
`testdata/` and `vendor/`.

DMT uses the nearest `go.mod` to resolve local imports. It follows constants,
simple initializers and straight-line field assignments on configs constructed
with literals, `var` or `new`. It can expand constant `fmt.Sprintf` formats with
`%s`, `%q` and `%%` at direct calls to private factories.

```go
func binding(path string) pkg.KubernetesConfig {
    return pkg.KubernetesConfig{
        Kind:     "Deployment",
        Name:     "replicas",
        JqFilter: fmt.Sprintf("{replicas: %s}", path),
    }
}

var replicas = binding(".spec.replicas")
```

Changing the call to `binding(".metadata.resourceVersion")` still subjects that
path to the concurrency check. Conditional assignments, repeated writes and
runtime arguments can prevent verification. DMT does not execute Go code or
download dependencies. Kind-specific checks require a known kind. Selectors
returned by functions can still be empty at runtime.

DMT follows `Snapshots.Get` with `UnmarshalTo`, `UnmarshalToStruct`, `SnapshotIter`,
JSON tags and literal map keys. It visits each resolved function body once per
subscription. Indirect reads can be inferred from decoded types and reachable
helpers. Passing an entire object to another function can suppress unused-field
warnings. The analysis cannot follow every alias, runtime branch or external call.

**Patterns that still fail validation**

| Pattern | Reason | Alternative |
|---|---|---|
| `{name: .metadata.name, extra: .}` | A nested field retains the entire resource. | Remove `extra` or project specific fields. |
| `select(.metadata.name == "web")` | A matching object passes through intact. | Use a name selector and project the required fields. |
| `.spec \| now` or `{name: .metadata.name, t: now}` | The output depends on the clock. | Compute elapsed time in the handler. |
| `.metadata[.spec.key]` | The metadata key is unknown at lint time. | Use explicit allowed keys. |
| `. as $all \| .spec \| $all` | The binding can retain the original input. | Express the projection with direct paths. |

DMT rejects `now`, `env`, `$ENV`, `input` and `inputs` even inside a pipe or
object. It also evaluates bounded single-result projections against two synthetic
resources. The probe varies versions, generations and timestamps while keeping
approved inputs and `managedFields` fixed. When both evaluations succeed, the
outputs must match. Iterators and complex expressions receive static analysis only.

#### Migration checklist

1. Run `dmt lint ./my-module --linter hooks` with warnings visible. Start with missing filters and unrestricted watches.
2. List the fields the handler decodes, the keys it forwards and the changes that must trigger it. Preserve identity, age and concurrency checks.
3. Change the jq output and Go decoder together. Test object creation, updates, deletion and an unrelated metadata-only update.
4. For hooks that write resources, run the handler again on the patched state and verify that it makes no further changes.
5. Rerun DMT after each fix. A filter can have several problems and validation can stop at the first one. Review remaining warnings before restoring normal enforcement.

See the [end-to-end fixtures](../../../test/e2e/testdata/hooks/) for complete
module layouts and [rule tests](rules/jq_filter_test.go) for individual expressions.

### ingress

**Purpose:** Requires the `copy_custom_certificate` hook when a module renders an Ingress or HTTPRoute. The rule does not inspect TLS fields.

**What it checks:**

1. Looks for Ingress and HTTPRoute objects in the render. A ListenerSet on its own does not trigger the check. Unrendered branches are unverified; use `--values-file` to select the configuration you want to check.
2. Searches under `hooks/` for `copy_custom_certificate.go`, `copy_custom_certificate.py`, or a non-test Go file importing `github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate`. `.helmignore` does not exclude hook implementations. The check verifies the filename or import, not hook registration.

**Why it matters:**

Ingress resources with custom TLS certificates require special handling to ensure certificates are properly propagated to the ingress controller. Without the copy_custom_certificate hook, custom certificates won't be processed correctly, leading to TLS configuration failures.

**Examples:**

❌ **Incorrect** - Module with Ingress but no certificate hook:

```
my-module/
├── openapi/
│   └── config-values.yaml
├── templates/
│   └── ingress.yaml          # Contains Ingress resource
└── hooks/
    └── other-hook.go          # No copy_custom_certificate implementation
```

**Error:**
```
Ingress resource exists but module does not have copy_custom_certificate hook
```

✅ **Correct** - Dedicated copy_custom_certificate hook:

```
my-module/
├── openapi/
│   └── config-values.yaml
├── templates/
│   └── ingress.yaml
└── hooks/
    ├── copy_custom_certificate.go    # Dedicated hook file
    └── other-hook.go
```

✅ **Correct** - Using the library import:

```go
// hooks/setup.go
package hooks

import (
    "github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate"
    // ... other imports
)

func init() {
    // Register the copy_custom_certificate hook
    copy_custom_certificate.RegisterHook()
}
```

**Configuration:**
```yaml
# .dmtlint.yaml
linters-settings:
  hooks:
    ingress:
      disable: false  # Enable/disable the ingress rule
```

To disable this rule:
```yaml
# .dmtlint.yaml
linters-settings:
  hooks:
    ingress:
      disable: true
```

## Configuration

The Hooks linter can be configured at both the module level and for individual rules.

### Module-Level Settings

The impact level applies to `ingress` only. During migration, both `error` and `warn` report warnings.
```yaml
# .dmtlint.yaml
linters-settings:
  hooks:
    impact: error  # Options: error, warn, ignored
```

**Impact levels after migration**
- `error`: Violations fail the validation and return a non-zero exit code
- `warn`: Violations are reported but don't fail the validation
- `ignored`: The ingress rule is disabled

### Rule-Level Settings

The ingress rule can also be disabled individually.
```yaml
# .dmtlint.yaml
linters-settings:
  hooks:
    impact: error
    ingress:
      disable: false  # true to disable this specific rule
```

### Complete Configuration Example
```yaml
# .dmtlint.yaml
linters-settings:
  hooks:
    # Impact level for ingress
    impact: error
    
    # Rule-specific settings
    ingress:
      disable: false
```

### Configuration in Module Directory

You can also place a `.dmtlint.yaml` configuration file directly in your module directory for module-specific settings:
```yaml
# modules/my-module/.dmtlint.yaml
linters-settings:
  hooks:
    impact: warn  # More lenient for this specific module
    ingress:
      disable: false
```

## Common Issues

### Issue: False positive when using alternative certificate management

**Symptom:**
```
Error: Ingress resource exists but module does not have copy_custom_certificate hook
```

**Cause:** Your module has Ingress resources but uses a different mechanism for certificate management, or the certificates are managed externally.

**Solutions:**

1. **If you need custom certificate support:** Add the copy_custom_certificate hook:

   ```bash
   # Create the hook file
   touch modules/my-module/hooks/copy_custom_certificate.go
   ```

   ```go
   // hooks/copy_custom_certificate.go
   package hooks

   import (
       "github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate"
   )

   func init() {
       copy_custom_certificate.RegisterHook()
   }
   ```

2. **If your Ingress doesn't need custom certificates:** Disable the rule for this module:

   ```yaml
   # modules/my-module/.dmtlint.yaml
   linters-settings:
     hooks:
       ingress:
         disable: true
   ```

### Issue: Hook present but not detected

**Symptom:** You have implemented the copy_custom_certificate hook but the linter still reports an error.

**Cause:** The hook file is not named correctly or the import statement is not in the expected format.

**Solutions:**

1. **Check hook filename:** Ensure the file is named exactly `copy_custom_certificate.go` or `copy_custom_certificate.py`

2. **Verify import statement format:** The import must be exactly:
   ```go
   "github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate"
   ```

3. **Check hook location:** The hook file must be in the `hooks/` directory:
   ```
   modules/my-module/hooks/copy_custom_certificate.go
   ```

### Issue: Multiple hook files with the same functionality

**Symptom:** You have both `copy_custom_certificate.go` and other hooks importing the library.

**Cause:** Redundant implementations can cause confusion and maintenance issues.

**Solution:** Choose one approach:

**Option 1** - Dedicated file (recommended for simplicity):
```
hooks/
└── copy_custom_certificate.go
```

**Option 2** - Import in existing hook (recommended when combining with other functionality):
```go
// hooks/ingress_setup.go
import (
    "github.com/deckhouse/deckhouse/go_lib/hooks/copy_custom_certificate"
    // other imports...
)
```
