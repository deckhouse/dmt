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

package modules

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/go-openapi/spec"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/modules/values"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/internal/werf"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/config"
	"github.com/deckhouse/dmt/pkg/config/global"
	dmtErrors "github.com/deckhouse/dmt/pkg/errors"
)

const (
	ChartConfigFilename  = "Chart.yaml"
	ModuleConfigFilename = "module.yaml"
)

// Compile-time check to ensure Module implements pkg.Module interface
var _ pkg.Module = (*Module)(nil)

// objectStorePool recycles UnstructuredObjectStores across module renders. In
// --matrix mode a module set expands to thousands of variants rendered one
// after another; reusing a store — and the map buckets it has already grown —
// instead of allocating a fresh one per render cuts allocation churn and peak
// memory. A store is borrowed in NewModule (rendered strictly into it) and
// handed back by Module.Release once the module has been linted.
var objectStorePool = sync.Pool{
	New: func() any { return storage.NewUnstructuredObjectStore() },
}

type Module struct {
	name        string
	namespace   string
	path        string
	chart       *chart.Chart
	objectStore *storage.UnstructuredObjectStore
	werfFile    string
	values      map[string]any
	image       *pkg.Image

	linterConfig *pkg.LintersSettings
}

type ModuleList []*Module

type ModuleYaml struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type ChartYaml struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (m *Module) String() string {
	return fmt.Sprintf("{Name: %s, Namespace: %s, Path: %s}", m.name, m.namespace, m.path)
}

func (m *Module) GetName() string {
	if m == nil {
		return ""
	}

	return m.name
}

func (m *Module) GetNamespace() string {
	if m == nil {
		return ""
	}

	return m.namespace
}

func (m *Module) GetPath() string {
	if m == nil {
		return ""
	}

	return m.path
}

func (m *Module) GetImage() *pkg.Image {
	if m == nil {
		return nil
	}

	return m.image
}

// WithImage attaches the registry metadata of the image a remote module was unpacked
// from, for the rules that check what the files cannot show.
func (m *Module) WithImage(image *pkg.Image) *Module {
	m.image = image

	return m
}

func (m *Module) GetChart() *chart.Chart {
	if m == nil {
		return nil
	}

	return m.chart
}

func (m *Module) GetMetadata() *chart.Metadata {
	if m.chart == nil || m.chart.Metadata == nil {
		return nil
	}

	return m.chart.Metadata
}

func (m *Module) GetObjectStore() *storage.UnstructuredObjectStore {
	if m == nil {
		return nil
	}

	return m.objectStore
}

func (m *Module) GetStorage() map[storage.ResourceIndex]storage.StoreObject {
	if m == nil || m.objectStore == nil {
		return nil
	}

	return m.objectStore.Storage
}

// Release returns the module's rendered object store to the shared pool and
// detaches it from the module. Call it once the module has been fully linted;
// the module (and any object obtained from its store) must not be used
// afterwards. Safe to call more than once and on a nil module.
func (m *Module) Release() {
	if m == nil || m.objectStore == nil {
		return
	}

	m.objectStore.Reset()
	objectStorePool.Put(m.objectStore)
	m.objectStore = nil
}

func (m *Module) GetWerfFile() string {
	if m == nil {
		return ""
	}

	return m.werfFile
}

func (m *Module) GetModuleConfig() *pkg.LintersSettings {
	if m == nil {
		return nil
	}

	return m.linterConfig
}

func (m *Module) GetValues() map[string]any {
	if m == nil {
		return nil
	}

	return m.values
}

// remapLinterSettings converts configuration settings from the config package format
// to the pkg package format, mapping both rule-level configurations and exclusion rules
// across all linter domains (Container, Image, NoCyrillic, OpenAPI, Templates, RBAC, Hooks, Module).
func remapLinterSettings(configSettings *config.LintersSettings, globalConfig *global.Linters) *pkg.LintersSettings {
	linterSettings := &pkg.LintersSettings{}

	// Step 1: Configure linter-level impact settings
	mapLinterLevels(linterSettings, configSettings)

	// Step 2: Configure individual rule impact settings
	mapRuleSettings(linterSettings, configSettings, globalConfig)

	// Step 3: Map exclusion rules and additional settings
	mapExclusionRulesAndSettings(linterSettings, configSettings)

	return linterSettings
}

// mapLinterLevels sets the impact level for each linter domain
func mapLinterLevels(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	linterSettings.Container.SetLevel(configSettings.Container.Impact)
	linterSettings.Image.SetLevel(configSettings.Images.Impact)
	linterSettings.NoCyrillic.SetLevel(configSettings.NoCyrillic.Impact)
	linterSettings.OpenAPI.SetLevel(configSettings.OpenAPI.Impact)
	linterSettings.Templates.SetLevel(configSettings.Templates.Impact)
	linterSettings.RBAC.SetLevel(configSettings.Rbac.Impact)
	linterSettings.Hooks.SetLevel(configSettings.Hooks.Impact)
	linterSettings.Module.SetLevel(configSettings.Module.Impact)
	linterSettings.Documentation.SetLevel(configSettings.Documentation.Impact)
}

// mapRuleSettings configures individual rules with their specific impact levels
func mapRuleSettings(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	// Container rules (uses global rule config + local fallback)
	mapContainerRules(linterSettings, configSettings, globalConfig)

	// Image rules (uses global rule config + local fallback)
	mapImageRules(linterSettings, configSettings, globalConfig)

	// Documentation rules (uses global rule config + local fallback)
	mapDocumentationRules(linterSettings, configSettings, globalConfig)

	// Module rules (uses global rule config + local fallback)
	mapModuleRules(linterSettings, configSettings, globalConfig)

	// Templates rules (uses global rule config + local fallback)
	mapTemplatesRules(linterSettings, configSettings, globalConfig)

	// OpenAPI rules (uses global rule config + local fallback)
	mapOpenAPIRules(linterSettings, configSettings, globalConfig)

	// RBAC declaration rules (uses global rule config + local fallback); the four original rbac
	// rules keep the linter level (see mapSimpleLinterRules)
	mapRBACRules(linterSettings, configSettings, globalConfig)

	// Other linter rules (use local linter-level impact)
	mapSimpleLinterRules(linterSettings, configSettings)
}

// mapRBACRules configures the per-rule levels of the rbac rules added for the module RBAC
// declaration. As for every dmt linter, a per-rule level is read from the root configuration only
// and wins over the linter's impact; a rule the root leaves unset falls back to the linter's impact
// -- the module's, if it sets one -- but never above warn, the level these rules start at.
func mapRBACRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	// The declaration rules are new to every tree: a module without rbac.yaml sees only contract,
	// and the platform tree still carries six dead rbac.yaml files of an older shape and rules the
	// contract flags. They therefore start at warn wherever nothing sets them -- like the style
	// rules of the documentation linter -- and are raised to error per tree in its root
	// .dmtlint.yaml once its modules are clean. The linter-level impact is intentionally not the
	// fallback: impact: error on rbac means the four original rules, as it always did.
	fallback := pkg.Warn.String()
	if impact := configSettings.Rbac.Impact; impact != "" && pkg.ParseStringToLevel(impact) < pkg.Warn {
		fallback = impact
	}

	linterSettings.RBAC.Rules.CoverageRule.SetLevel(globalConfig.Rbac.Rules.CoverageRule.Impact, fallback)
	linterSettings.RBAC.Rules.SyncRule.SetLevel(globalConfig.Rbac.Rules.SyncRule.Impact, fallback)
	linterSettings.RBAC.Rules.ContractRule.SetLevel(globalConfig.Rbac.Rules.ContractRule.Impact, fallback)
}

// mapContainerRules configures Container linter rules
func mapContainerRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	linterSettings.Container.Rules.RecommendedLabelsRule.SetLevel(
		globalConfig.Container.Rules.RecommendedLabelsRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.NamespaceLabelsRule.SetLevel(
		globalConfig.Container.Rules.NamespaceLabelsRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.APIVersionRule.SetLevel(
		globalConfig.Container.Rules.APIVersionRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.PriorityClassRule.SetLevel(
		globalConfig.Container.Rules.PriorityClassRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.DNSPolicyRule.SetLevel(
		globalConfig.Container.Rules.DNSPolicyRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ControllerSecurityContextRule.SetLevel(
		globalConfig.Container.Rules.ControllerSecurityContextRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.NewRevisionHistoryLimitRule.SetLevel(
		globalConfig.Container.Rules.NewRevisionHistoryLimitRule.Impact,
		configSettings.Container.Impact,
	)

	// Container-specific rules
	linterSettings.Container.Rules.NameDuplicatesRule.SetLevel(
		globalConfig.Container.Rules.NameDuplicatesRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ReadOnlyRootFilesystemRule.SetLevel(
		globalConfig.Container.Rules.ReadOnlyRootFilesystemRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.NoNewPrivilegesRule.SetLevel(
		globalConfig.Container.Rules.NoNewPrivilegesRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.SeccompProfileRule.SetLevel(
		globalConfig.Container.Rules.SeccompProfileRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.HostNetworkPortsRule.SetLevel(
		globalConfig.Container.Rules.HostNetworkPortsRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.EnvVariablesDuplicatesRule.SetLevel(
		globalConfig.Container.Rules.EnvVariablesDuplicatesRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ImageDigestRule.SetLevel(
		globalConfig.Container.Rules.ImageDigestRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ImagePullPolicyRule.SetLevel(
		globalConfig.Container.Rules.ImagePullPolicyRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ResourcesRule.SetLevel(
		globalConfig.Container.Rules.ResourcesRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ContainerSecurityContextRule.SetLevel(
		globalConfig.Container.Rules.ContainerSecurityContextRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.PortsRule.SetLevel(
		globalConfig.Container.Rules.PortsRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.LivenessRule.SetLevel(
		globalConfig.Container.Rules.LivenessRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.ReadinessRule.SetLevel(
		globalConfig.Container.Rules.ReadinessRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.MountPointsRule.SetLevel(
		globalConfig.Container.Rules.MountPointsRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.PodSecurityStandardsRule.SetLevel(
		globalConfig.Container.Rules.PodSecurityStandardsRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.SPEDescriptionRule.SetLevel(
		globalConfig.Container.Rules.SPEDescriptionRule.Impact,
		configSettings.Container.Impact,
	)
	linterSettings.Container.Rules.SPESchemaRule.SetLevel(
		globalConfig.Container.Rules.SPESchemaRule.Impact,
		configSettings.Container.Impact,
	)
	// security-policy-exception-unused defaults to warn: a component behind a feature
	// flag may not render with default values, leaving its SPE unreferenced.
	linterSettings.Container.Rules.SPEUnusedRule.SetLevel(
		globalConfig.Container.Rules.SPEUnusedRule.Impact,
		pkg.Warn.String(),
	)
	// sys-cgroup-mount defaults to warn: a container that mounts /sys but not
	// /sys/fs/cgroup only breaks on a hardened (read-only) containerd such as the
	// CSE edition, so a missing cgroup mount is a portability warning rather than
	// an error. A per-rule impact in config still overrides this default. warn is
	// passed explicitly because the container linter fallback impact
	// (configSettings.Container.Impact) defaults to "error".
	linterSettings.Container.Rules.SysCgroupMountRule.SetLevel(
		globalConfig.Container.Rules.SysCgroupMountRule.Impact,
		pkg.Warn.String(),
	)
	// host-path reports warnings only while modules migrate to Deckhouse Engine, and still
	// takes the linter fallback impact: once writes outside /var become errors, the rule
	// emits them as such and nothing changes here.
	linterSettings.Container.Rules.HostPathRule.SetLevel(
		globalConfig.Container.Rules.HostPathRule.Impact,
		configSettings.Container.Impact,
	)
}

// mapImageRules configures Image linter rules
func mapImageRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	rules := &linterSettings.Image.Rules
	globalRules := &globalConfig.Images.Rules
	fallbackImpact := configSettings.Images.Impact

	rules.DistrolessRule.SetLevel(globalRules.DistrolessRule.Impact, fallbackImpact)
	rules.ImageRule.SetLevel(globalRules.ImageRule.Impact, fallbackImpact)
	rules.PatchesRule.SetLevel(globalRules.PatchesRule.Impact, fallbackImpact)
	rules.WerfRule.SetLevel(globalRules.WerfRule.Impact, fallbackImpact)
}

func mapDocumentationRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	rules := &linterSettings.Documentation.Rules
	globalRules := &globalConfig.Documentation.Rules
	fallbackImpact := configSettings.Documentation.Impact

	rules.BilingualRule.SetLevel(globalRules.BilingualRule.Impact, fallbackImpact)
	rules.ReadmeRule.SetLevel(globalRules.ReadmeRule.Impact, fallbackImpact)
	rules.CyrillicInEnglishRule.SetLevel(globalRules.NoCyrillicExcludeRules.Impact, fallbackImpact)
	rules.NoLangKeyRule.SetLevel(globalRules.NoLangKeyRule.Impact, fallbackImpact)
	// markdownlint defaults to warn (non-fatal) rather than error. Unlike the
	// other documentation rules, the linter-level impact (fallbackImpact) is
	// intentionally NOT used as the fallback here — only an explicit rule-level
	// markdownlint impact overrides the warn default.
	rules.MarkdownlintRule.SetLevel(globalRules.MarkdownlintRule.Impact, pkg.Warn.String())
	// size, like markdownlint, defaults to warn (non-fatal): the linter-level
	// impact (fallbackImpact) is intentionally NOT used as the fallback here, so
	// only an explicit rule-level size impact overrides the warn default.
	rules.SizeRule.SetLevel(globalRules.SizeRule.Impact, pkg.Warn.String())
	// front-matter is a correctness check (a broken front matter aborts the docs
	// render), so it defaults to error via fallbackImpact — unlike the style/soft
	// markdownlint and size rules above. A per-rule impact in config still overrides.
	rules.FrontMatterRule.SetLevel(globalRules.FrontMatterRule.Impact, fallbackImpact)
}

func mapModuleRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	rules := &linterSettings.Module.Rules
	globalRules := &globalConfig.Module.Rules
	fallbackImpact := configSettings.Module.Impact

	rules.DefinitionFileRule.SetLevel(globalRules.DefinitionFileRule.Impact, fallbackImpact)
	rules.DisableConfirmationRule.SetLevel(globalRules.DisableConfirmationRule.Impact, pkg.Warn.String())
	rules.OSSRule.SetLevel(globalRules.OSSRule.Impact, fallbackImpact)
	rules.ConversionRule.SetLevel(globalRules.ConversionRule.Impact, fallbackImpact)
	rules.HelmignoreRule.SetLevel(globalRules.HelmignoreRule.Impact, fallbackImpact)
	rules.LicenseRule.SetLevel(globalRules.LicenseRule.Impact, fallbackImpact)
	rules.RequarementsRule.SetLevel(globalRules.RequarementsRule.Impact, fallbackImpact)
	rules.PackageYAMLRule.SetLevel(globalRules.PackageYAMLRule.Impact, fallbackImpact)
	rules.ModulePackageConsistencyRule.SetLevel(globalRules.ModulePackageConsistencyRule.Impact, fallbackImpact)
	rules.LegacyReleaseFileRule.SetLevel(globalRules.LegacyReleaseFileRule.Impact, fallbackImpact)
	rules.EnabledScriptRule.SetLevel(globalRules.EnabledScriptRule.Impact, fallbackImpact)
	rules.HelmignoreCoverageRule.SetLevel(globalRules.HelmignoreCoverageRule.Impact, fallbackImpact)
	rules.HasChangelogRule.SetLevel(globalRules.HasChangelogRule.Impact, fallbackImpact)
	rules.ChangelogValidRule.SetLevel(globalRules.ChangelogValidRule.Impact, fallbackImpact)
	rules.HasPackageLabelsRule.SetLevel(globalRules.HasPackageLabelsRule.Impact, fallbackImpact)
}

// mapTemplatesRules configures Templates linter rules
func mapTemplatesRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	rules := &linterSettings.Templates.Rules
	globalRules := &globalConfig.Templates.Rules
	fallbackImpact := configSettings.Templates.Impact

	rules.VPARule.SetLevel(globalRules.VPARule.Impact, fallbackImpact)
	rules.PDBRule.SetLevel(globalRules.PDBRule.Impact, fallbackImpact)
	rules.IngressRule.SetLevel(globalRules.IngressRule.Impact, fallbackImpact)
	rules.HTTPRouteRule.SetLevel(globalRules.HTTPRouteRule.Impact, fallbackImpact)
	rules.PrometheusRule.SetLevel(globalRules.PrometheusRule.Impact, fallbackImpact)
	rules.GrafanaRule.SetLevel(globalRules.GrafanaRule.Impact, fallbackImpact)
	rules.KubeRBACProxyRule.SetLevel(globalRules.KubeRBACProxyRule.Impact, fallbackImpact)
	rules.ServicePortRule.SetLevel(globalRules.ServicePortRule.Impact, fallbackImpact)
	rules.ClusterDomainRule.SetLevel(globalRules.ClusterDomainRule.Impact, fallbackImpact)
	rules.RegistryRule.SetLevel(globalRules.RegistryRule.Impact, fallbackImpact)
	rules.EnabledModulesRule.SetLevel(globalRules.EnabledModulesRule.Impact, fallbackImpact)

	// crd-enabled-modules defaults to warn: the "-crd" tokens still resolve via a
	// backward-compatibility shim, so a deprecated reference is a warning rather than
	// an error. A per-rule impact in config still overrides this default. warn is
	// passed explicitly because the linter fallback impact defaults to "error".
	rules.CRDEnabledModulesRule.SetLevel(globalRules.CRDEnabledModulesRule.Impact, pkg.Warn.String())

	rules.MountPointsRule.SetLevel(globalRules.MountPointsRule.Impact, fallbackImpact)
	rules.WebhookConfigurationRule.SetLevel(globalRules.WebhookConfigurationRule.Impact, fallbackImpact)
	rules.AlertGroupingAnnotationsRule.SetLevel(globalRules.AlertGroupingAnnotationsRule.Impact, pkg.Warn.String())
	rules.HelmRenderRule.SetLevel(globalRules.HelmRenderRule.Impact, fallbackImpact)
	rules.OpenAPIValuesQuoteRule.SetLevel(globalRules.OpenAPIValuesQuoteRule.Impact, fallbackImpact)
	rules.SchemaValidationRule.SetLevel(globalRules.SchemaValidationRule.Impact, fallbackImpact)
	rules.DeprecatedHTTPRouteAnnotationsRule.SetLevel(globalRules.DeprecatedHTTPRouteAnnotationsRule.Impact, fallbackImpact)
	rules.DocumentationLinksRule.SetLevel(globalRules.DocumentationLinksRule.Impact, pkg.Warn.String())
	rules.IngressEnablementRule.SetLevel(globalRules.IngressEnablementRule.Impact, fallbackImpact)
	rules.GatewayEnablementRule.SetLevel(globalRules.GatewayEnablementRule.Impact, fallbackImpact)
	rules.HTTPSCertificateReuseRule.SetLevel(globalRules.HTTPSCertificateReuseRule.Impact, fallbackImpact)
	rules.ListenerSetRedirectRule.SetLevel(globalRules.ListenerSetRedirectRule.Impact, fallbackImpact)
	rules.HTTPRouteRedirectRule.SetLevel(globalRules.HTTPRouteRedirectRule.Impact, fallbackImpact)
	rules.CertificateGatewayIssuerRule.SetLevel(globalRules.CertificateGatewayIssuerRule.Impact, fallbackImpact)
	// warn by default: deckhouse still has ~100 such conditions to remove first.
	rules.VPAResourcesConditionRule.SetLevel(globalRules.VPAResourcesConditionRule.Impact, pkg.Warn.String())
	// warn by default: the rule is new, and modules shipping a misnamed definition need a release to rename it.
	rules.GrantableDefinitionNameRule.SetLevel(globalRules.GrantableDefinitionNameRule.Impact, pkg.Warn.String())
}

// mapOpenAPIRules configures OpenAPI linter rules
func mapOpenAPIRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings, globalConfig *global.Linters) {
	rules := &linterSettings.OpenAPI.Rules
	globalRules := &globalConfig.OpenAPI.Rules
	fallbackImpact := configSettings.OpenAPI.Impact

	rules.BilingualRule.SetLevel(globalRules.BilingualRule.Impact, fallbackImpact)
	// doc-ru-yaml is a correctness check (a syntactically broken translation file
	// aborts the docs render), so it defaults to error via fallbackImpact, matching
	// the base-file YAML validation. A per-rule impact in config still overrides.
	rules.DocRuYAMLRule.SetLevel(globalRules.DocRuYAMLRule.Impact, fallbackImpact)
	// deckhouse-validations is a correctness check (a malformed x-deckhouse-validations
	// block or a non-compiling CEL expression fails module-config validation at
	// runtime), so it defaults to error via fallbackImpact. Its findings are emitted
	// at warn for now (explicit .Warnf) during the migration period; flipping them to
	// .Errorf later needs no wiring change. A per-rule impact in config still overrides.
	rules.DeckhouseValidationsRule.SetLevel(globalRules.DeckhouseValidationsRule.Impact, fallbackImpact)
}

// mapSimpleLinterRules configures rules that use linter-level impact without global overrides
func mapSimpleLinterRules(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	// NoCyrillic rules
	linterSettings.NoCyrillic.Rules.NoCyrillicRule.SetLevel("", configSettings.NoCyrillic.Impact)

	// OpenAPI rules
	openAPIImpact := configSettings.OpenAPI.Impact
	linterSettings.OpenAPI.Rules.EnumRule.SetLevel("", openAPIImpact)
	linterSettings.OpenAPI.Rules.HARule.SetLevel("", openAPIImpact)
	linterSettings.OpenAPI.Rules.CRDsRule.SetLevel("", openAPIImpact)
	linterSettings.OpenAPI.Rules.KeysRule.SetLevel("", openAPIImpact)

	// RBAC rules
	rbacImpact := configSettings.Rbac.Impact
	rbac := &linterSettings.RBAC.Rules
	rbac.UserAuthRule.SetLevel("", rbacImpact)
	rbac.BindingRule.SetLevel("", rbacImpact)
	rbac.PlacementRule.SetLevel("", rbacImpact)
	rbac.WildcardsRule.SetLevel("", rbacImpact)

	// Hooks rules
	linterSettings.Hooks.Rules.HooksRule.SetLevel("", configSettings.Hooks.Impact)
}

// mapExclusionRulesAndSettings maps exclusion rules and additional linter settings
func mapExclusionRulesAndSettings(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	mapContainerExclusions(linterSettings, configSettings)
	mapImageExclusionsAndSettings(linterSettings, configSettings)
	mapNoCyrillicExclusions(linterSettings, configSettings)
	mapOpenAPIExclusions(linterSettings, configSettings)
	mapTemplatesExclusionsAndSettings(linterSettings, configSettings)
	mapRBACExclusions(linterSettings, configSettings)
	mapHooksSettings(linterSettings, configSettings)
	mapModuleExclusionsAndSettings(linterSettings, configSettings)
	// no excluded rules - mapDocumentationExclusionsAndSettings(linterSettings, configSettings)
}

// mapContainerExclusions maps Container linter exclusion rules
func mapContainerExclusions(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	excludes := &linterSettings.Container.ExcludeRules
	configExcludes := &configSettings.Container.ExcludeRules

	excludes.ControllerSecurityContext = configExcludes.ControllerSecurityContext.Get()
	excludes.NamespaceLabelsRule = configExcludes.NamespaceLabelsRule.Get()
	excludes.DNSPolicy = configExcludes.DNSPolicy.Get()
	excludes.PriorityClass = configExcludes.PriorityClass.Get()
	excludes.HostNetworkPorts = configExcludes.HostNetworkPorts.Get()
	excludes.Ports = configExcludes.Ports.Get()
	excludes.ReadOnlyRootFilesystem = configExcludes.ReadOnlyRootFilesystem.Get()
	excludes.ImageDigest = configExcludes.ImageDigest.Get()
	excludes.Resources = configExcludes.Resources.Get()
	excludes.SecurityContext = configExcludes.SecurityContext.Get()
	excludes.Liveness = configExcludes.Liveness.Get()
	excludes.Readiness = configExcludes.Readiness.Get()
	excludes.SeccompProfile = configExcludes.SeccompProfile.Get()
	excludes.NoNewPrivileges = configExcludes.NoNewPrivileges.Get()
	excludes.SysCgroupMount = configExcludes.SysCgroupMount.Get()
	excludes.Description = pkg.StringRuleExcludeList(configExcludes.Description)
	excludes.MountPoints = pkg.StringRuleExcludeList(configExcludes.MountPoints)
	excludes.HostPath = pkg.DirectoryRuleExcludeList(configExcludes.HostPath)
	excludes.SecurityPolicyExceptionUnused = pkg.StringRuleExcludeList(configExcludes.SecurityPolicyExceptionUnused)
}

// mapImageExclusionsAndSettings maps Image linter exclusions and additional settings
func mapImageExclusionsAndSettings(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	// Exclusion rules
	excludes := &linterSettings.Image.ExcludeRules
	configExcludes := &configSettings.Images.ExcludeRules
	excludes.SkipImageFilePathPrefix = pkg.PrefixRuleExcludeList(configExcludes.SkipImageFilePathPrefix)
	excludes.SkipDistrolessFilePathPrefix = pkg.PrefixRuleExcludeList(configExcludes.SkipDistrolessFilePathPrefix)
	excludes.Patches.Files = pkg.StringRuleExcludeList(configExcludes.Patches.Files)
	excludes.Patches.Directories = pkg.DirectoryRuleExcludeList(configExcludes.Patches.Directories)

	// Additional settings
	linterSettings.Image.Patches.Disable = configSettings.Images.Patches.Disable
	linterSettings.Image.Werf.Disable = configSettings.Images.Werf.Disable
}

// mapNoCyrillicExclusions maps NoCyrillic linter exclusion rules
func mapNoCyrillicExclusions(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	excludes := &linterSettings.NoCyrillic.ExcludeRules
	configExcludes := &configSettings.NoCyrillic.NoCyrillicExcludeRules

	excludes.Files = pkg.StringRuleExcludeList(configExcludes.Files)
	excludes.Directories = pkg.DirectoryRuleExcludeList(configExcludes.Directories)
}

// mapOpenAPIExclusions maps OpenAPI linter exclusion rules
func mapOpenAPIExclusions(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	excludes := &linterSettings.OpenAPI.ExcludeRules
	configExcludes := &configSettings.OpenAPI.OpenAPIExcludeRules

	excludes.KeyBannedNames = configExcludes.KeyBannedNames
	excludes.EnumFileExcludes = configExcludes.EnumFileExcludes
	excludes.HAAbsoluteKeysExcludes = pkg.StringRuleExcludeList(configExcludes.HAAbsoluteKeysExcludes)
	excludes.CRDNamesExcludes = pkg.StringRuleExcludeList(configExcludes.CRDNamesExcludes)
}

// mapTemplatesExclusionsAndSettings maps Templates linter exclusions and settings
func mapTemplatesExclusionsAndSettings(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	// Exclusion rules
	excludes := &linterSettings.Templates.ExcludeRules
	configExcludes := &configSettings.Templates.ExcludeRules
	excludes.VPAAbsent = configExcludes.VPAAbsent.Get()
	excludes.PDBAbsent = configExcludes.PDBAbsent.Get()
	excludes.ServicePort = configExcludes.ServicePort.Get()
	excludes.KubeRBACProxy = pkg.StringRuleExcludeList(configExcludes.KubeRBACProxy)
	excludes.Ingress = configExcludes.Ingress.Get()
	excludes.IngressPaths.Files = pkg.StringRuleExcludeList(configExcludes.IngressPaths.Files)
	excludes.IngressPaths.Directories = pkg.DirectoryRuleExcludeList(configExcludes.IngressPaths.Directories)
	excludes.HTTPRoute = configExcludes.HTTPRoute.Get()
	excludes.CertificateGatewayIssuer = configExcludes.CertificateGatewayIssuer.Get()
	excludes.EnabledModules.Files = pkg.StringRuleExcludeList(configExcludes.EnabledModules.Files)
	excludes.EnabledModules.Directories = pkg.DirectoryRuleExcludeList(configExcludes.EnabledModules.Directories)
	excludes.WebhookConfiguration = configExcludes.WebhookConfiguration.Get()
	excludes.AlertGroupingAnnotations = pkg.StringRuleExcludeList(configExcludes.AlertGroupingAnnotations)
	excludes.MountPoints = pkg.StringRuleExcludeList(configExcludes.MountPoints)
	excludes.OpenAPIValuesQuote = pkg.StringRuleExcludeList(configExcludes.OpenAPIValuesQuote)
	excludes.SchemaValidation = configExcludes.SchemaValidation.Get()
	excludes.DeprecatedHTTPRouteAnnotations.Files = pkg.StringRuleExcludeList(configExcludes.DeprecatedHTTPRouteAnnotations.Files)
	excludes.DeprecatedHTTPRouteAnnotations.Directories = pkg.DirectoryRuleExcludeList(configExcludes.DeprecatedHTTPRouteAnnotations.Directories)
	excludes.DocumentationLinks.Files = pkg.StringRuleExcludeList(configExcludes.DocumentationLinks.Files)
	excludes.DocumentationLinks.Directories = pkg.DirectoryRuleExcludeList(configExcludes.DocumentationLinks.Directories)
	excludes.IngressEnablement.Files = pkg.StringRuleExcludeList(configExcludes.IngressEnablement.Files)
	excludes.IngressEnablement.Directories = pkg.DirectoryRuleExcludeList(configExcludes.IngressEnablement.Directories)
	excludes.GatewayEnablement.Files = pkg.StringRuleExcludeList(configExcludes.GatewayEnablement.Files)
	excludes.GatewayEnablement.Directories = pkg.DirectoryRuleExcludeList(configExcludes.GatewayEnablement.Directories)
	excludes.HTTPSCertificateReuse.Files = pkg.StringRuleExcludeList(configExcludes.HTTPSCertificateReuse.Files)
	excludes.HTTPSCertificateReuse.Directories = pkg.DirectoryRuleExcludeList(configExcludes.HTTPSCertificateReuse.Directories)
	excludes.ListenerSetRedirect = configExcludes.ListenerSetRedirect.Get()
	excludes.HTTPRouteRedirect = configExcludes.HTTPRouteRedirect.Get()
	excludes.VPAResourcesCondition.Files = pkg.StringRuleExcludeList(configExcludes.VPAResourcesCondition.Files)
	excludes.VPAResourcesCondition.Directories = pkg.DirectoryRuleExcludeList(configExcludes.VPAResourcesCondition.Directories)
	excludes.GrantableDefinitionName = pkg.StringRuleExcludeList(configExcludes.GrantableDefinitionName)

	// Additional settings
	linterSettings.Templates.PrometheusRuleSettings.Disable = configSettings.Templates.PrometheusRules.Disable
	linterSettings.Templates.GrafanaDashboardsSettings.Disable = configSettings.Templates.GrafanaDashboards.Disable
}

// mapRBACExclusions maps RBAC linter exclusion rules
func mapRBACExclusions(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	excludes := &linterSettings.RBAC.ExcludeRules
	configExcludes := &configSettings.Rbac.ExcludeRules

	excludes.BindingSubject = pkg.StringRuleExcludeList(configExcludes.BindingSubject)
	excludes.Placement = configExcludes.Placement.Get()
	excludes.Wildcards = configExcludes.Wildcards.Get()
	excludes.Coverage = pkg.StringRuleExcludeList(configExcludes.Coverage)
	excludes.Contract = configExcludes.Contract.Get()
	excludes.Sync = configExcludes.Sync.Get()
}

// mapHooksSettings maps Hooks linter settings
func mapHooksSettings(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	linterSettings.Hooks.IngressRuleSettings.Disable = configSettings.Hooks.Ingress.Disable
}

// mapModuleExclusionsAndSettings maps Module linter exclusions and settings
func mapModuleExclusionsAndSettings(linterSettings *pkg.LintersSettings, configSettings *config.LintersSettings) {
	// Exclusion rules
	excludes := &linterSettings.Module.ExcludeRules
	configExcludes := &configSettings.Module.ExcludeRules
	excludes.DisableConfirmation = configExcludes.DisableConfirmation.Get()
	excludes.License.Files = pkg.StringRuleExcludeList(configExcludes.License.Files)
	excludes.License.Directories = pkg.DirectoryRuleExcludeList(configExcludes.License.Directories)
	excludes.OSS.VersionNotSemver = configExcludes.OSS.VersionNotSemver.Get()

	// Additional settings
	linterSettings.Module.OSSRuleSettings.Disable = configSettings.Module.OSS.Disable
	linterSettings.Module.DefinitionFileRuleSettings.Disable = configSettings.Module.DefinitionFile.Disable
	linterSettings.Module.ConversionsRuleSettings.Disable = configSettings.Module.Conversions.Disable
	linterSettings.Module.HelmignoreRuleSettings.Disable = configSettings.Module.Helmignore.Disable
}

func NewModule(path string, vals *chartutil.Values, globalSchema *spec.Schema, rootConfig *config.RootConfig, errorList *dmtErrors.LintRuleErrorsList) (*Module, error) {
	return newLocalModule(path, vals, globalSchema, rootConfig, errorList, false)
}

// NewMatrixModule uses repeatable generated inputs for the whole matrix,
// including the first lint target.
func NewMatrixModule(path string, vals *chartutil.Values, globalSchema *spec.Schema, rootConfig *config.RootConfig, errorList *dmtErrors.LintRuleErrorsList) (*Module, error) {
	return newLocalModule(path, vals, globalSchema, rootConfig, errorList, true)
}

func newLocalModule(path string, vals *chartutil.Values, globalSchema *spec.Schema, rootConfig *config.RootConfig, errorList *dmtErrors.LintRuleErrorsList, stable bool) (*Module, error) {
	module, err := newModuleFromPath(path)
	if err != nil {
		return nil, err
	}

	var schemas chartutil.Values
	if stable {
		schemas, err = values.ComposeMatrixValues(path, module.GetName(), globalSchema, "values.yaml")
	} else {
		schemas, err = values.ComposeValuesFromSchemas(path, module.GetName(), globalSchema)
	}

	if err != nil {
		return nil, fmt.Errorf("compose values for module %q: %w", module.GetName(), err)
	}

	if err = values.OverrideValues(&schemas, vals); err != nil {
		return nil, fmt.Errorf("failed to override values from file: %w", err)
	}

	// Render strictly into a pooled store rather than a freshly allocated one.
	objectStore := objectStorePool.Get().(*storage.UnstructuredObjectStore)

	err = RunRender(module, schemas, objectStore, errorList)
	if err != nil {
		// Matrix variants fail to render often; return the store to the pool so
		// the next render reuses it instead of leaking it.
		objectStore.Reset()
		objectStorePool.Put(objectStore)

		return nil, err
	}

	module.objectStore = objectStore
	module.values = schemas

	werfFile, err := werf.GetWerfConfig(path)
	if err != nil {
		return nil, fmt.Errorf("failed to get werf config: %w", err)
	}

	if werfFile != "" {
		module.werfFile = werfFile
	}

	// Load module config
	cfg := &config.ModuleConfig{}
	if err := config.NewLoader(cfg, path).Load(); err != nil {
		return nil, fmt.Errorf("can not parse module config: %w", err)
	}

	cfg.LintersSettings.MergeGlobal(&rootConfig.GlobalSettings.Linters)

	module.linterConfig = remapLinterSettings(&cfg.LintersSettings, &rootConfig.GlobalSettings.Linters)

	return module, nil
}

// NewRemoteModule builds a module from a directory extracted out of a registry
// image. An image carries neither a loadable chart nor rendered objects, so this
// skips the render pipeline NewModule runs: the release and bundle scopes only
// ask for rules that need the path.
//
// The invariant that buys is one those scope tables have to keep — a rule reaching
// for GetChart, GetObjectStore or GetValues here finds nil. name comes from the
// image reference rather than module.yaml, because the image may ship no module.yaml
// at all and the module still has to be named in the findings.
func NewRemoteModule(path, name string, linters *global.Linters) *Module {
	// The image ships no .dmtlint.yaml of its own, and a remote scope is configured
	// independently of the source tree: severities come from its own `remote.<scope>`
	// section of the caller's config, so nothing from `linters-settings` leaks in.
	// An absent section leaves every impact empty, which remaps to the defaults.
	cfg := &config.LintersSettings{}
	cfg.MergeGlobal(linters)

	return &Module{
		name:         name,
		path:         path,
		linterConfig: remapLinterSettings(cfg, linters),
	}
}

func moduleInfo(path string) (ModuleYaml, error) {
	moduleYamlConfig, err := ParseModuleConfigFile(path)
	if err != nil {
		return ModuleYaml{}, err
	}

	chartYamlConfig, err := ParseChartFile(path)
	if err != nil {
		return ModuleYaml{}, err
	}

	var info ModuleYaml

	info.Name = GetModuleName(moduleYamlConfig, chartYamlConfig)
	if moduleYamlConfig != nil && moduleYamlConfig.Namespace != "" {
		info.Namespace = moduleYamlConfig.Namespace
	}

	if info.Namespace == "" {
		// fallback to the 'test' .namespace file
		namespace := getNamespace(path)
		if namespace == "" {
			return ModuleYaml{}, fmt.Errorf("module %q has no namespace", info.Name)
		}

		info.Namespace = namespace
	}

	return info, nil
}

// ModuleNamespace returns the configured release namespace, including the .namespace fallback.
func ModuleNamespace(path string) (string, error) {
	info, err := moduleInfo(path)
	return info.Namespace, err
}

func newModuleFromPath(path string) (*Module, error) {
	info, err := moduleInfo(path)
	if err != nil {
		return nil, err
	}

	moduleChart, err := LoadModuleAsChart(info.Name, path)
	if err != nil {
		return nil, err
	}

	resultModule := &Module{
		name:      info.Name,
		namespace: info.Namespace,
		path:      path,
		chart:     moduleChart,
	}

	return resultModule, nil
}

func getNamespace(path string) string {
	content, err := os.ReadFile(filepath.Join(path, ".namespace"))
	if err != nil {
		return ""
	}

	return strings.TrimRight(string(content), " \t\n")
}

func ParseModuleConfigFile(path string) (*ModuleYaml, error) {
	moduleFilename := filepath.Join(path, ModuleConfigFilename)

	yamlFile, err := os.ReadFile(moduleFilename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read module configuration: %w", err)
	}

	var moduleConfig ModuleYaml

	err = yaml.Unmarshal(yamlFile, &moduleConfig)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", moduleFilename, err)
	}

	return &moduleConfig, nil
}

func ParseChartFile(path string) (*ChartYaml, error) {
	chartFilename := filepath.Join(path, ChartConfigFilename)

	yamlFile, err := os.ReadFile(chartFilename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read chart configuration: %w", err)
	}

	var chartYaml ChartYaml

	err = yaml.Unmarshal(yamlFile, &chartYaml)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", chartFilename, err)
	}

	return &chartYaml, nil
}

func GetModuleName(moduleYamlFile *ModuleYaml, chartYamlFile *ChartYaml) string {
	if moduleYamlFile != nil && moduleYamlFile.Name != "" {
		return moduleYamlFile.Name
	}

	if chartYamlFile != nil && chartYamlFile.Name != "" {
		return chartYamlFile.Name
	}

	return ""
}
