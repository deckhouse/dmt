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

package global

import "github.com/deckhouse/dmt/pkg"

type Global struct {
	Linters Linters `mapstructure:"linters-settings"`
}

type Linters struct {
	Container     ContainerLinterConfig     `mapstructure:"container"`
	Hooks         LinterConfig              `mapstructure:"hooks"`
	Images        ImagesLinterConfig        `mapstructure:"images"`
	License       LinterConfig              `mapstructure:"license"`
	Module        ModuleLinterConfig        `mapstructure:"module"`
	NoCyrillic    LinterConfig              `mapstructure:"no-cyrillic"`
	OpenAPI       OpenAPILinterConfig       `mapstructure:"openapi"`
	Rbac          RBACLinterConfig          `mapstructure:"rbac"`
	Templates     TemplatesLinterConfig     `mapstructure:"templates"`
	Documentation DocumentationLinterConfig `mapstructure:"documentation"`
}

type LinterConfig struct {
	Impact string `mapstructure:"impact"`
}

type ContainerLinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        ContainerRules `mapstructure:"rules"`
}

type ContainerRules struct {
	RecommendedLabelsRule         RuleConfig `mapstructure:"recommended-labels"`
	NamespaceLabelsRule           RuleConfig `mapstructure:"object-namespace-labels"`
	APIVersionRule                RuleConfig `mapstructure:"api-version"`
	PriorityClassRule             RuleConfig `mapstructure:"priority-class"`
	DNSPolicyRule                 RuleConfig `mapstructure:"dns-policy"`
	ControllerSecurityContextRule RuleConfig `mapstructure:"controller-security-context"`
	NewRevisionHistoryLimitRule   RuleConfig `mapstructure:"revision-history-limit"`

	// Container-specific rules
	NameDuplicatesRule           RuleConfig `mapstructure:"name-duplicates"`
	ReadOnlyRootFilesystemRule   RuleConfig `mapstructure:"read-only-root-filesystem"`
	NoNewPrivilegesRule          RuleConfig `mapstructure:"no-new-privileges"`
	SeccompProfileRule           RuleConfig `mapstructure:"seccomp-profile"`
	HostNetworkPortsRule         RuleConfig `mapstructure:"host-network-ports"`
	EnvVariablesDuplicatesRule   RuleConfig `mapstructure:"env-variables-duplicates"`
	ImageDigestRule              RuleConfig `mapstructure:"image-digest"`
	ImagePullPolicyRule          RuleConfig `mapstructure:"image-pull-policy"`
	ResourcesRule                RuleConfig `mapstructure:"resources"`
	ContainerSecurityContextRule RuleConfig `mapstructure:"container-security-context"`
	PortsRule                    RuleConfig `mapstructure:"ports"`
	LivenessRule                 RuleConfig `mapstructure:"liveness-probe"`
	ReadinessRule                RuleConfig `mapstructure:"readiness-probe"`
	MountPointsRule              RuleConfig `mapstructure:"mount-points"`
	SysCgroupMountRule           RuleConfig `mapstructure:"sys-cgroup-mount"`
	HostPathRule                 RuleConfig `mapstructure:"host-path"`
	PodSecurityStandardsRule     RuleConfig `mapstructure:"pod-security-standards"`
	SPEDescriptionRule           RuleConfig `mapstructure:"security-policy-exception-description"`
	SPEUnusedRule                RuleConfig `mapstructure:"security-policy-exception-unused"`
	SPESchemaRule                RuleConfig `mapstructure:"security-policy-exception-schema"`
}

// RBACLinterConfig carries the linter-level impact of rbac and the per-rule impacts of the rules
// added for the module RBAC declaration. The four original rules (user-authz, binding-subject,
// placement, wildcards) have never had per-rule levels and keep the linter's: wiring them up
// would change the severity of existing findings.
type RBACLinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        RBACRules `mapstructure:"rules"`
}

type RBACRules struct {
	CoverageRule RuleConfig `mapstructure:"coverage"`
	SyncRule     RuleConfig `mapstructure:"sync"`
	ContractRule RuleConfig `mapstructure:"contract"`
}

type ImagesLinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        ImageRules `mapstructure:"rules"`
}

type ImageRules struct {
	DistrolessRule RuleConfig `mapstructure:"distroless"`
	ImageRule      RuleConfig `mapstructure:"image"`
	PatchesRule    RuleConfig `mapstructure:"patches"`
	WerfRule       RuleConfig `mapstructure:"werf"`
}

type RuleConfig struct {
	Impact string `mapstructure:"impact"`
}

type DocumentationLinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        DocumentationRules `mapstructure:"rules"`
}

type DocumentationRules struct {
	BilingualRule          RuleConfig `mapstructure:"bilingual"`
	ReadmeRule             RuleConfig `mapstructure:"readme"`
	NoCyrillicExcludeRules RuleConfig `mapstructure:"cyrillic-in-english"`
	NoLangKeyRule          RuleConfig `mapstructure:"no-lang-key"`
	MarkdownlintRule       RuleConfig `mapstructure:"markdownlint"`
	SizeRule               RuleConfig `mapstructure:"size"`
	FrontMatterRule        RuleConfig `mapstructure:"front-matter"`
}

type OpenAPILinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        OpenAPIRules `mapstructure:"rules"`
}

type OpenAPIRules struct {
	BilingualRule            RuleConfig `mapstructure:"bilingual"`
	DocRuYAMLRule            RuleConfig `mapstructure:"doc-ru-yaml"`
	DeckhouseValidationsRule RuleConfig `mapstructure:"deckhouse-validations"`
}

type ModuleLinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        ModuleLinterRules `mapstructure:"rules"`
}

type ModuleLinterRules struct {
	DefinitionFileRule           RuleConfig `mapstructure:"definition-file"`
	DisableConfirmationRule      RuleConfig `mapstructure:"disable-confirmation"`
	OSSRule                      RuleConfig `mapstructure:"oss"`
	ConversionRule               RuleConfig `mapstructure:"conversion"`
	HelmignoreRule               RuleConfig `mapstructure:"helmignore"`
	LicenseRule                  RuleConfig `mapstructure:"license"`
	RequarementsRule             RuleConfig `mapstructure:"requarements"`
	PackageYAMLRule              RuleConfig `mapstructure:"package-yaml"`
	ModulePackageConsistencyRule RuleConfig `mapstructure:"module-package-consistency"`
	LegacyReleaseFileRule        RuleConfig `mapstructure:"legacy-release-file"`
	EnabledScriptRule            RuleConfig `mapstructure:"enabled-script"`
	HelmignoreCoverageRule       RuleConfig `mapstructure:"helmignore-coverage"`
	HasChangelogRule             RuleConfig `mapstructure:"has-changelog"`
	ChangelogValidRule           RuleConfig `mapstructure:"changelog-valid"`
	HasPackageLabelsRule         RuleConfig `mapstructure:"has-package-labels"`
}

type TemplatesLinterConfig struct {
	LinterConfig `mapstructure:",squash"`
	Rules        TemplatesLinterRules `mapstructure:"rules"`
}

type TemplatesLinterRules struct {
	VPARule                            RuleConfig `mapstructure:"vpa"`
	PDBRule                            RuleConfig `mapstructure:"pdb"`
	IngressRule                        RuleConfig `mapstructure:"ingress"`
	HTTPRouteRule                      RuleConfig `mapstructure:"httproute"`
	PrometheusRule                     RuleConfig `mapstructure:"prometheus-rules"`
	GrafanaRule                        RuleConfig `mapstructure:"grafana-dashboards"`
	KubeRBACProxyRule                  RuleConfig `mapstructure:"kube-rbac-proxy"`
	ServicePortRule                    RuleConfig `mapstructure:"service-port"`
	ClusterDomainRule                  RuleConfig `mapstructure:"cluster-domain"`
	RegistryRule                       RuleConfig `mapstructure:"registry"`
	EnabledModulesRule                 RuleConfig `mapstructure:"enabled-modules"`
	CRDEnabledModulesRule              RuleConfig `mapstructure:"crd-enabled-modules"`
	WebhookConfigurationRule           RuleConfig `mapstructure:"webhook-configuration-annotations"`
	AlertGroupingAnnotationsRule       RuleConfig `mapstructure:"alert-grouping-annotations"`
	MountPointsRule                    RuleConfig `mapstructure:"mount-points"`
	HelmRenderRule                     RuleConfig `mapstructure:"helm-render"`
	OpenAPIValuesQuoteRule             RuleConfig `mapstructure:"openapi-values-quote"`
	SchemaValidationRule               RuleConfig `mapstructure:"schema-validation"`
	DeprecatedHTTPRouteAnnotationsRule RuleConfig `mapstructure:"deprecated-httproute-annotations"`
	DocumentationLinksRule             RuleConfig `mapstructure:"documentation-links"`
	IngressEnablementRule              RuleConfig `mapstructure:"ingress-enablement"`
	GatewayEnablementRule              RuleConfig `mapstructure:"gateway-enablement"`
	HTTPSCertificateReuseRule          RuleConfig `mapstructure:"https-certificate-reuse"`
	ListenerSetRedirectRule            RuleConfig `mapstructure:"listenerset-redirect"`
	HTTPRouteRedirectRule              RuleConfig `mapstructure:"httproute-redirect"`
	CertificateGatewayIssuerRule       RuleConfig `mapstructure:"certificate-gateway-issuer"`
	VPAResourcesConditionRule          RuleConfig `mapstructure:"vpa-resources-condition"`
	GrantableDefinitionNameRule        RuleConfig `mapstructure:"grantable-definition-name"`
}

func (c LinterConfig) IsWarn() bool {
	return c.Impact == pkg.Warn.String()
}
