# dmt end-to-end test framework

This package runs **dmt** against concrete module fixtures and asserts on the
structured findings it produces. Unlike the per-rule unit tests (which call a
single rule in isolation), each case here exercises config loading, the helm
render, and every linter together — the same path a user hits when running
`dmt lint <module>`.

Most cases run the full `dmt lint` pipeline. Cases can also run the
`dmt test conversions` testers by setting `kind: conversions` in
`expected.yaml`; their results are surfaced through the same matching machinery
under the linter ID `conversions`.

## How it works

Cases live under `testdata/<linter>/<case>/`, where `<linter>` is the name of
the linter the case primarily exercises. `TestE2E` (in `e2e_test.go`) treats
each linter folder as a parent subtest and every case inside it as a nested
subtest (e.g. `TestE2E/templates/vpa-pdb-absent`). A directory is a case when it
contains an `expected.yaml` file. For each case it:

1. copies the case's `module/` directory into an isolated temp dir (so the run
   is hermetic — no `.dmtlint.yaml` inherited from parent dirs, no artifacts
   written back into `testdata/`),
2. runs the lint `manager` (or, for `kind: conversions`, the conversions
   testers) against the copy,
3. matches the collected findings against the expectations in `expected.yaml`.

## Adding a case

Create a new directory under the relevant linter folder,
`testdata/<linter>/<your-case>/`:

```
testdata/<linter>/<your-case>/
├── expected.yaml          # the case specification
└── module/                # the Deckhouse module that gets linted
    ├── module.yaml
    ├── openapi/
    │   ├── values.yaml
    │   └── config-values.yaml
    └── templates/         # optional
        └── ...
```

A minimal lint-able module needs at least:

- `module.yaml` with `name` and `namespace` (or `Chart.yaml` + a `.namespace`
  file), and
- an `openapi/` directory containing `values.yaml` and `config-values.yaml`.

### `expected.yaml`

```yaml
description: >
  Human-readable summary of what this case verifies.
kind: lint              # "lint" (default) or "conversions"
module: module          # subdir to lint, defaults to "module"
expectClean: false      # assert the run produced zero findings
exhaustive: false       # assert there are NO findings beyond those listed
expectAbsent:             # rules that must not produce any matching findings
  - linter: container
    rule: object-namespace-labels
expect:
  - linter: container             # required, matched case-insensitively
    rule: env-variables-duplicates # optional
    level: error                   # optional: ignored | warn | error
    textContains: "same name"      # optional, case-sensitive substring
    count: 1                       # optional; 0/omitted means "at least one"
```

Matching semantics:

- `linter` is required and compared case-insensitively to the finding's linter ID.
- `rule`, `level` and `textContains` are optional filters; when present they all
  must match.
- `count` is the expected number of matching findings. `0` (or omitting it)
  means "at least one".
- `expectClean: true` asserts the module produced no findings at all.
- `expectAbsent` lists rules that must not produce any matching findings. `linter`
  is required; `rule`, `level` and `textContains` are optional filters using the
  same matching rules as `expect`.
- `exhaustive: true` asserts that every produced finding is matched by some
  entry in `expect` (use it to lock down the complete output of a fixture).

### Discovering the findings for a new fixture

The quickest way to author expectations is to temporarily set
`expectClean: true` in `expected.yaml` and run the case — the failure message
prints every finding the fixture produced, which you can then copy into
`expect`:

```bash
go test ./test/e2e/ -run 'TestE2E/<linter>/<your-case>' -v
```

## Current cases

| Case | Exercises |
|------|-----------|
| `container/bad-deployment` | container linter (labels, security context, probes, resources, image digest, duplicate env, seccomp) |
| `module/missing-metadata` | module linter (definition-file, helmignore) + documentation linter (readme) |
| `module/disable-message-on-supported-version` | module linter `definition-file` (error: `disable.message` on a module pinned to `>= 1.77` must be removed, use `disable.messages`) |
| `module/disable-messages-invalid` | module linter `definition-file` (errors: `disable.messages` without a `disable.message` fallback on `< 1.77`, and missing `ru`/`en`) |
| `module/disable-confirmation` | Requires a warning for an S3 bucket while excluding a specific Postgres instance |
| `module/disable-message-fallback` | module linter `definition-file` (warning: `disable.message` + `disable.messages` on a module still allowing `< 1.77` — drop the fallback on `>= 1.77`) |
| `no-cyrillic/in-template` | no-cyrillic linter (Cyrillic characters in a yaml file) |
| `no-cyrillic/skip-russian-files` | no-cyrillic linter skips Russian localized files (`*.ru.yml`, `*.ru.yaml`, `*.ru.json`, `doc-ru-*.yml`) while still reporting a regular Cyrillic template |
| `no-cyrillic/skip-filenames-extensions` | no-cyrillic linter skips every filename/path pattern (`doc-ru-*`, `*.ru.{yaml,yml,json,md,html}`, `*_RU.md`, `docs/site/_*`, `docs/documentation/_*`, `tools/spelling/*`, `openapi/conversions/*`, `module.yaml`, `i18n/*`, `ru.*`) and non-scanned extensions (`.txt`), reporting only one genuine Cyrillic template |
| `rbac/wildcards` | rbac linter (wildcards in a Role) |
| `rbac/contract-clean` | rbac linter `contract` (well-formed RBACv2 namespace and system capabilities pass; no rbac.yaml needed) |
| `rbac/contract-violations` | rbac linter `contract` (missing ru texts, missing capability marker, role with its own rules) |
| `rbac/contract-module-subsystems` | rbac linter `contract` (a system capability aggregates into a subsystem `module.yaml` does not declare; the finding names it, as `testing/rbacv2` in deckhouse does) |
| `rbac/contract-cluster-scoped-in-namespace-capability` | rbac linter `contract` (warning: cluster-scoped resource, scope read from a nested `crds/`, inside a namespace capability) |
| `rbac/coverage-missing-entry` | rbac linter `coverage` (CRD without an entry in rbac.yaml) |
| `rbac/coverage-fix-writes-stub` | rbac linter `coverage` with `--fix` (a stub is written and the fix succeeds; the stub is not a decision, the lint that follows reports it) |
| `rbac/coverage-todo` | rbac linter `coverage` (undecided `noAccess: "TODO"` stub; misspelled resource of a known group is a warning) |
| `rbac/coverage-without-rbac-yaml` | rbac linter `coverage` stays silent on a module without rbac.yaml |
| `rbac/sync-clean` | rbac linter `sync` (templates written from rbac.yaml render exactly the declaration and also pass placement, contract and coverage; renders `helm_lib_module_labels` from the vendored `deckhouse_lib_helm` chart) |
| `rbac/sync-hand-edited` | rbac linter `sync` (a rule added by hand to a declared capability, and a legacy role the declaration does not produce -- one finding per template) |
| `rbac/sync-fix-writes-missing-file` | rbac linter `sync` with `--fix` (a missing capability file the declaration produces is written from rbac.yaml and the finding is resolved) |
| `rbac/sync-fix-leaves-foreign-object` | rbac linter `sync` with `--fix` (a declared file that diverges and holds a ConfigMap written by hand: the finding names the ConfigMap, carries no fix, and the file stays) |
| `rbac/sync-module-role` | rbac linter `sync` (a role of the module outside the role model aggregates capabilities by a label of the module; one capability has an action of its own; the alias of the old name lives in `templates/rbacv2-compat/`) |
| `rbac/sync-template-does-not-render` | rbac linter `sync` (a template the render skips: the render's warning is the only finding, sync reports nothing for the objects its text holds) |
| `rbac/sync-excluded-object-not-written` | rbac linter `sync` (`exclude-rules.sync` names the two system capabilities the declaration produces, and their files do not exist: no finding, so `--fix` writes nothing there) |
| `rbac/sync-conditional-object-without-template` | rbac linter `sync` (an account declared under `when` whose existing template was emptied: no template holds it, and its objects are reported absent whatever the values) |
| `rbac/bootstrap-writes-declaration` | rbac linter `sync` with `--fix` on a module without rbac.yaml (the first declaration is written from the render) |
| `rbac/scheme-legacy-only` | rbac linter `contract` on a module with the pre-1.78 use/manage scheme only (one finding naming the migration script) |
| `rbac/scheme-legacy-with-declaration` | rbac linters `contract` and `sync` on a module that has rbac.yaml and still renders the legacy scheme (the legacy files are named) |
| `rbac/scheme-dual` | rbac linters on a module whose templates carry both schemes behind the version gate of `rbacv2-migrate-module.sh` (silent; the gated files get no fix) |
| `hooks/ingress` | hooks linter (Ingress without copy_custom_certificate hook) |
| `hooks/jq-filter` | Mandatory subscription and selector warnings even with `hooks.impact: ignored` |
| `hooks/jq-discovery` | Aliased registration in a nested Go module, imported configs and filters, unrelated registries and test files |
| `hooks/jq-unsafe` | Split declarations, empty selectors, volatile jq functions and unsafe metadata with `hooks.impact: error` |
| `hooks/jq-consumption` | Missing and unused JSON keys, partial status and data reads, version logging |
| `hooks/jq-feedback` | Duplicate subscriptions, feedback from writes and exclusions for unrelated targets or disabled events |
| `hooks/jq-valid` | Accepted age and version checks, complete status reads, serialized data, managed fields and count-only snapshots |
| `openapi/bilingual` | openapi linter (missing doc-ru- translation, missing CRD module label) |
| `images/werf` | images linter (werf fromImage not under base/) |
| `documentation/missing-readme` | documentation linter `readme` (no docs/README.md) |
| `documentation/cyrillic-in-english` | documentation linter `cyrillic-in-english` (Cyrillic in English docs) |
| `documentation/missing-russian` | documentation linter `bilingual` (English doc without a .ru.md counterpart) |

### conversions tester (`kind: conversions`)

| Case | Exercises |
|------|-----------|
| `conversions/passing` | conversion testcases that match the converter output (no errors) |
| `conversions/with-conversions` | conversions with multiple passing testcases incl. a no-op (no errors) |
| `conversions/failing` | a testcase whose expected result does not match the conversion output |
| `conversions/version-mismatch` | `x-config-version` does not match the latest conversion version |

### templates linter (comprehensive)

| Case | Rule(s) exercised |
|------|-------------------|
| `templates/service-port` | `service-port` (numeric Service target port) |
| `templates/vpa-pdb-absent` | `vpa` (no VPA), `pdb` (no PDB) for a controller |
| `templates/vpa-misconfigured` | `vpa` (updateMode `Auto`, missing `resourcePolicy.containerPolicies`) |
| `templates/pdb-mismatch` | `pdb` (PDB selector does not match controller pod labels) |
| `templates/pdb-helm-hook` | `pdb` (PDB carries helm hook annotations) |
| `templates/ingress-snippet` | `ingress-rules` (unguarded configuration-snippet error) |
| `templates/monitoring-missing-yaml` | `prometheus-rules` + `grafana-dashboards` (monitoring/ without templates/monitoring.yaml) |
| `templates/grafana-dashboard` | `grafana-dashboards` (deprecated panel type, missing prometheus datasource variable) |
| `templates/prometheus-promtool` | `prometheus-rules` (invalid PromQL via promtool) |
| `templates/kube-rbac-proxy` | `kube-rbac-proxy` (d8-* namespace without kube-rbac-proxy CA) |
| `templates/cluster-domain` | `cluster-domain` (hardcoded `cluster.local`) |
| `templates/certificate-gateway-issuer-forbidden` | `certificate-gateway-issuer` (Certificate under an unrendered Helm conditional pins `printf "letsencrypt-gateway-%s"`) |
| `templates/certificate-gateway-issuer-valid` | `certificate-gateway-issuer` (Certificates use the Gateway API helper or the conditional letsencrypt suffix) |
| `templates/certificate-gateway-issuer-disabled` | `certificate-gateway-issuer` excluded via `templates.exclude-rules` |
| `templates/vpa-resources-condition` | `vpa-resources-condition` (warn: VPA check inside `resources.requests`; the same check around the VPA object passes) |
| `templates/vpa-resources-condition-excluded` | `vpa-resources-condition` exclusion via `exclude-rules.vpa-resources-condition.files` |
| `templates/grantable-definition-name` | `grantable-definition-name` (warn: builtin kind under another name, kind of another module's CRD; own-CRD plural, `<plural>.<group>` and value-backed names pass) |
| `templates/grantable-definition-name-excluded` | `grantable-definition-name` exclusion via `exclude-rules.grantable-definition-name` |
| `templates/registry` | `registry` (global dockercfg without module override) |
| `templates/enabled-modules` | `enabled-modules` (deprecated `.Values.global.enabledModules | has`) |
| `templates/documentation-links` | `documentation-links` (warn: public link in a plain `.yaml` rules file, with the helper and the rename hint) |
| `templates/documentation-links-tpl` | `documentation-links` (public link in a `.tpl` rules file, no rename hint) |
| `templates/documentation-links-fallbacks` | `documentation-links` passes every supported fallback: helper, else of `publicDomainTemplate` (inline and block), `has "documentation"` (both spellings), `not`, `empty`, `and`/`or`, `else if`, nesting |
| `templates/documentation-links-mixed` | `documentation-links` (links next to valid fallbacks are still flagged, including the else of `and publicDomainTemplate <other>`) |
| `templates/documentation-links-dashboards` | `documentation-links` (`.json` dashboard flagged, `.tpl` dashboard with a fallback passes) |
| `templates/documentation-links-templates` | `documentation-links` (alert, propagated alert and dashboard resources in `templates/` flagged; ConfigMaps not scanned) |
| `templates/documentation-links-hostnames` | `documentation-links` (`http`, `www` and bare hosts flagged; longer hosts and links without a scheme not) |
| `templates/documentation-links-excluded` | `documentation-links` exclusion via `.dmtlint.yaml` `exclude-rules.documentation-links.files` |
| `templates/documentation-links-excluded-directory` | `documentation-links` exclusion via `exclude-rules.documentation-links.directories` |
| `templates/documentation-links-impact-error` | `documentation-links` raised to error via the global per-rule impact |
| `templates/documentation-links-impact-ignored` | `documentation-links` turned off via the global per-rule impact |

### manager (module creation)

These cases exercise how the lint pipeline handles templates that abort the helm
render. dmt renders offline and cannot reproduce all the cluster state a template
gates on, so it handles aborts two ways:

1. **Enabled dependencies.** Modules commonly gate rendering on
   `has "<module>" .Values.global.enabledModules`. dmt seeds `global.enabledModules`
   with a default set (see `internal/modules/values/global-openapi/values.yaml` ->
   `enabledModules` `x-dmt-default`: cert-manager, vertical-pod-autoscaler, the
   managed-services data stores, operator-postgres, ...), so a guard on any of those
   passes and the guarded resource renders and is linted normally.

2. **Tolerant per-template render.** For an abort dmt cannot satisfy — a `fail` on a
   module NOT in that default set, or a `required` on a value dmt never sets —
   `render.Render` localizes the abort to the offending manifest template,
   neutralizes just that one, and re-renders, so the remaining resources are still
   produced and linted. `NewModule` succeeds and each dropped template is reported as
   a single non-fatal `manager` **warning** (`template "..." failed to render and was
   skipped`) rather than the error-level `cannot create module` it used to fail with.
   An abort that cannot be localized to a droppable manifest template (a failing
   `_*.tpl` partial, a values/schema error) is a genuine render failure and still
   surfaces as an error-level `manager` `cannot create module`.

Every fixture ships a valid `service.yaml` whose numeric targetPort trips the
templates `service-port` rule, proving the chart was rendered AND object-linted.

| Case | Exercises |
|------|-----------|
| `manager/enabled-dependency-renders` | `has "operator-postgres"` guard passes because operator-postgres is a standard-enabled module → postgres.yaml renders (no drop, no warn); the Service is object-linted |
| `manager/helm-render-error-required` | `{{ required }}` (a mandatory value is missing) drops only that template through the same per-template path, with the same `manager` warn; the sibling Service still renders and is object-linted |

## Running

```bash
# all cases
go test ./test/e2e/

# every case for one linter
go test ./test/e2e/ -run 'TestE2E/templates' -v

# a single case, verbose
go test ./test/e2e/ -run 'TestE2E/templates/vpa-pdb-absent' -v
```
