package pkg

type LinterConfig struct {
	Impact *Level
}

func (rc *LinterConfig) SetLevel(level string) {
	if level != "" {
		impact := ParseStringToLevel(level)
		rc.Impact = &impact

		return
	}

	lvl := Error
	rc.Impact = &lvl
}

type RuleConfig struct {
	impact *Level
}

func (rc *RuleConfig) GetLevel() *Level {
	return rc.impact
}

func (rc *RuleConfig) SetLevel(level, backoff string) {
	if level != "" {
		impact := ParseStringToLevel(level)
		rc.impact = &impact

		return
	}

	if backoff != "" {
		impact := ParseStringToLevel(backoff)
		rc.impact = &impact

		return
	}

	lvl := Error
	rc.impact = &lvl
}

func (rc *RuleConfig) SetStringLevel(current, backoff string) {
	if current != "" {
		level := ParseStringToLevel(current)
		rc.impact = &level

		return
	}

	if backoff != "" {
		level := ParseStringToLevel(backoff)
		rc.impact = &level

		return
	}

	level := Error
	rc.impact = &level
}

type LintersSettings struct {
	Container     ContainerLinterConfig
	Image         ImageLinterConfig
	NoCyrillic    NoCyrillicLinterConfig
	OpenAPI       OpenAPILinterConfig
	Templates     TemplatesLinterConfig
	RBAC          RBACLinterConfig
	Hooks         HooksLinterConfig
	Module        ModuleLinterConfig
	Documentation DocumentationLinterConfig
}

type DocumentationLinterConfig struct {
	LinterConfig
	Rules DocumentationLinterRules
}

type DocumentationLinterRules struct {
	ReadmeRule            RuleConfig
	BilingualRule         RuleConfig
	CyrillicInEnglishRule RuleConfig
	NoLangKeyRule         RuleConfig
	MarkdownlintRule      RuleConfig
	SizeRule              RuleConfig
	FrontMatterRule       RuleConfig
}

type NoCyrillicLinterConfig struct {
	LinterConfig
	Rules        NoCyrillicLinterRules
	ExcludeRules NoCyrillicExcludeRules
}
type NoCyrillicLinterRules struct {
	NoCyrillicRule RuleConfig
}

type NoCyrillicExcludeRules struct {
	Files       StringRuleExcludeList
	Directories DirectoryRuleExcludeList
}

type OpenAPILinterConfig struct {
	LinterConfig
	Rules        OpenAPILinterRules
	ExcludeRules OpenAPIExcludeRules
}
type OpenAPILinterRules struct {
	EnumRule                 RuleConfig
	HARule                   RuleConfig
	CRDsRule                 RuleConfig
	KeysRule                 RuleConfig
	BilingualRule            RuleConfig
	DocRuYAMLRule            RuleConfig
	DeckhouseValidationsRule RuleConfig
}

type OpenAPIExcludeRules struct {
	KeyBannedNames         []string
	EnumFileExcludes       []string
	HAAbsoluteKeysExcludes StringRuleExcludeList
	CRDNamesExcludes       StringRuleExcludeList
}

type TemplatesLinterConfig struct {
	LinterConfig
	Rules                     TemplatesLinterRules
	ExcludeRules              TemplatesExcludeRules
	PrometheusRuleSettings    PrometheusRuleSettings
	GrafanaDashboardsSettings GrafanaDashboardsSettings
}
type TemplatesLinterRules struct {
	VPARule                            RuleConfig
	PDBRule                            RuleConfig
	IngressRule                        RuleConfig
	PrometheusRule                     RuleConfig
	GrafanaRule                        RuleConfig
	KubeRBACProxyRule                  RuleConfig
	ServicePortRule                    RuleConfig
	ClusterDomainRule                  RuleConfig
	RegistryRule                       RuleConfig
	HTTPRouteRule                      RuleConfig
	EnabledModulesRule                 RuleConfig
	CRDEnabledModulesRule              RuleConfig
	WebhookConfigurationRule           RuleConfig
	AlertGroupingAnnotationsRule       RuleConfig
	MountPointsRule                    RuleConfig
	HelmRenderRule                     RuleConfig
	OpenAPIValuesQuoteRule             RuleConfig
	SchemaValidationRule               RuleConfig
	DeprecatedHTTPRouteAnnotationsRule RuleConfig
	DocumentationLinksRule             RuleConfig
	IngressEnablementRule              RuleConfig
	GatewayEnablementRule              RuleConfig
	HTTPSCertificateReuseRule          RuleConfig
	ListenerSetRedirectRule            RuleConfig
	HTTPRouteRedirectRule              RuleConfig
	CertificateGatewayIssuerRule       RuleConfig
	VPAResourcesConditionRule          RuleConfig
	GrantableDefinitionNameRule        RuleConfig
}

type PrometheusRuleSettings struct {
	Disable bool
}

type GrafanaDashboardsSettings struct {
	Disable bool
}
type TemplatesExcludeRules struct {
	VPAAbsent                      KindRuleExcludeList
	PDBAbsent                      KindRuleExcludeList
	ServicePort                    ServicePortExcludeList
	KubeRBACProxy                  StringRuleExcludeList
	Ingress                        KindRuleExcludeList
	IngressPaths                   PathRuleExclude
	HTTPRoute                      KindRuleExcludeList
	CertificateGatewayIssuer       KindRuleExcludeList
	EnabledModules                 EnabledModulesExcludeRule
	WebhookConfiguration           KindRuleExcludeList
	AlertGroupingAnnotations       StringRuleExcludeList
	MountPoints                    StringRuleExcludeList
	OpenAPIValuesQuote             StringRuleExcludeList
	SchemaValidation               KindRuleExcludeList
	DeprecatedHTTPRouteAnnotations PathRuleExclude
	DocumentationLinks             PathRuleExclude
	IngressEnablement              PathRuleExclude
	GatewayEnablement              PathRuleExclude
	HTTPSCertificateReuse          PathRuleExclude
	ListenerSetRedirect            ListenerSetRedirectExcludeList
	HTTPRouteRedirect              HTTPRouteRedirectExcludeList
	VPAResourcesCondition          PathRuleExclude
	GrantableDefinitionName        StringRuleExcludeList
}

type ListenerSetRedirectExcludeList []ListenerSetRedirectExclude

func (l ListenerSetRedirectExcludeList) Get() []ListenerSetRedirectExclude {
	result := make([]ListenerSetRedirectExclude, 0, len(l))
	result = append(result, l...)

	return result
}

type HTTPRouteRedirectExcludeList []HTTPRouteRedirectExclude

func (l HTTPRouteRedirectExcludeList) Get() []HTTPRouteRedirectExclude {
	result := make([]HTTPRouteRedirectExclude, 0, len(l))
	result = append(result, l...)

	return result
}

// PathRuleExclude excludes specific files and whole directories (both relative
// to the module root) from a rule that scans template source files.
type PathRuleExclude struct {
	Files       StringRuleExcludeList
	Directories DirectoryRuleExcludeList
}

type EnabledModulesExcludeRule struct {
	Files       StringRuleExcludeList
	Directories DirectoryRuleExcludeList
}

type ServicePortExcludeList []ServicePortExclude

func (l ServicePortExcludeList) Get() []ServicePortExclude {
	result := make([]ServicePortExclude, 0, len(l))

	for idx := range l {
		result = append(result, *remapServicePortRuleExclude(&l[idx]))
	}

	return result
}

func remapServicePortRuleExclude(input *ServicePortExclude) *ServicePortExclude {
	return &ServicePortExclude{
		Name: input.Name,
		Port: input.Port,
	}
}

type RBACLinterConfig struct {
	LinterConfig
	Rules        RBACLinterRules
	ExcludeRules RBACExcludeRules
}
type RBACLinterRules struct {
	UserAuthRule  RuleConfig
	BindingRule   RuleConfig
	PlacementRule RuleConfig
	WildcardsRule RuleConfig
	CoverageRule  RuleConfig
	SyncRule      RuleConfig
	ContractRule  RuleConfig
}

type RBACExcludeRules struct {
	BindingSubject StringRuleExcludeList
	Placement      KindRuleExcludeList
	Wildcards      KindRuleExcludeList
	Coverage       StringRuleExcludeList
	Contract       KindRuleExcludeList
	Sync           KindRuleExcludeList
}
type HooksLinterConfig struct {
	LinterConfig
	Rules               HooksLinterRules
	IngressRuleSettings IngressRuleSettings
}
type HooksLinterRules struct {
	HooksRule RuleConfig
}
type IngressRuleSettings struct {
	Disable bool
}

type ModuleLinterConfig struct {
	LinterConfig
	Rules                      ModuleLinterRules
	OSSRuleSettings            OSSRuleSettings
	DefinitionFileRuleSettings DefinitionFileRuleSettings
	ConversionsRuleSettings    ConversionsRuleSettings
	HelmignoreRuleSettings     HelmignoreRuleSettings
	ExcludeRules               ModuleExcludeRules
}
type ModuleLinterRules struct {
	DefinitionFileRule           RuleConfig
	DisableConfirmationRule      RuleConfig
	OSSRule                      RuleConfig
	ConversionRule               RuleConfig
	HelmignoreRule               RuleConfig
	LicenseRule                  RuleConfig
	RequarementsRule             RuleConfig
	PackageYAMLRule              RuleConfig
	ModulePackageConsistencyRule RuleConfig
	LegacyReleaseFileRule        RuleConfig
	EnabledScriptRule            RuleConfig
	HelmignoreCoverageRule       RuleConfig
	HasChangelogRule             RuleConfig
	ChangelogValidRule           RuleConfig
	HasPackageLabelsRule         RuleConfig
}
type OSSRuleSettings struct {
	Disable bool
}

type DefinitionFileRuleSettings struct {
	Disable bool
}
type ConversionsRuleSettings struct {
	Disable bool
}
type HelmignoreRuleSettings struct {
	Disable bool
}
type ModuleExcludeRules struct {
	DisableConfirmation KindRuleExcludeList
	License             LicenseExcludeRule
	OSS                 OSSExcludeRules
}

type OSSExcludeRules struct {
	VersionNotSemver []StringRuleExclude
}

type LicenseExcludeRule struct {
	Files       StringRuleExcludeList    `mapstructure:"files"`
	Directories DirectoryRuleExcludeList `mapstructure:"directories"`
}

type ContainerLinterConfig struct {
	LinterConfig
	Rules        ContainerLinterRules
	ExcludeRules ContainerExcludeRules
}

type ImageLinterConfig struct {
	LinterConfig
	Rules        ImageLinterRules
	ExcludeRules ImageExcludeRules
	Patches      PatchesRuleSettings
	Werf         WerfRuleSettings
}

type PatchesRuleSettings struct {
	Disable bool
}

type WerfRuleSettings struct {
	Disable bool
}

type ImageLinterRules struct {
	DistrolessRule RuleConfig
	ImageRule      RuleConfig
	PatchesRule    RuleConfig
	WerfRule       RuleConfig
}

type ImageExcludeRules struct {
	SkipImageFilePathPrefix      PrefixRuleExcludeList
	SkipDistrolessFilePathPrefix PrefixRuleExcludeList

	Patches PatchesExcludeRule
}

type PatchesExcludeRule struct {
	Files       StringRuleExcludeList
	Directories DirectoryRuleExcludeList
}

type PrefixRuleExcludeList []string

func (l PrefixRuleExcludeList) Get() []PrefixRuleExclude {
	result := make([]PrefixRuleExclude, 0, len(l))

	for idx := range l {
		result = append(result, PrefixRuleExclude(l[idx]))
	}

	return result
}

type DirectoryRuleExcludeList []string

func (l DirectoryRuleExcludeList) Get() []DirectoryRuleExclude {
	result := make([]DirectoryRuleExclude, 0, len(l))

	for idx := range l {
		result = append(result, DirectoryRuleExclude(l[idx]))
	}

	return result
}

type ContainerLinterRules struct {
	RecommendedLabelsRule         RuleConfig
	NamespaceLabelsRule           RuleConfig
	APIVersionRule                RuleConfig
	PriorityClassRule             RuleConfig
	DNSPolicyRule                 RuleConfig
	ControllerSecurityContextRule RuleConfig
	NewRevisionHistoryLimitRule   RuleConfig

	// Container-specific rules
	NameDuplicatesRule           RuleConfig
	ReadOnlyRootFilesystemRule   RuleConfig
	NoNewPrivilegesRule          RuleConfig
	SeccompProfileRule           RuleConfig
	HostNetworkPortsRule         RuleConfig
	EnvVariablesDuplicatesRule   RuleConfig
	ImageDigestRule              RuleConfig
	ContainerImageNameRule       RuleConfig
	ImagePullPolicyRule          RuleConfig
	ResourcesRule                RuleConfig
	ContainerSecurityContextRule RuleConfig
	PortsRule                    RuleConfig
	LivenessRule                 RuleConfig
	ReadinessRule                RuleConfig
	MountPointsRule              RuleConfig
	SysCgroupMountRule           RuleConfig
	HostPathRule                 RuleConfig
	PodSecurityStandardsRule     RuleConfig
	SPEDescriptionRule           RuleConfig
	SPEUnusedRule                RuleConfig
	SPESchemaRule                RuleConfig
}

type ContainerExcludeRules struct {
	ControllerSecurityContext KindRuleExcludeList
	NamespaceLabelsRule       KindRuleExcludeList
	DNSPolicy                 KindRuleExcludeList
	PriorityClass             KindRuleExcludeList

	HostNetworkPorts       ContainerRuleExcludeList
	Ports                  ContainerRuleExcludeList
	ReadOnlyRootFilesystem ContainerRuleExcludeList
	NoNewPrivileges        ContainerRuleExcludeList
	SeccompProfile         ContainerRuleExcludeList
	ImageDigest            ContainerRuleExcludeList
	ContainerImageName     ContainerRuleExcludeList
	Resources              ContainerRuleExcludeList
	SecurityContext        ContainerRuleExcludeList
	Liveness               ContainerRuleExcludeList
	Readiness              ContainerRuleExcludeList
	SysCgroupMount         ContainerRuleExcludeList

	Description StringRuleExcludeList
	MountPoints StringRuleExcludeList

	HostPath DirectoryRuleExcludeList

	SecurityPolicyExceptionUnused StringRuleExcludeList
}

type StringRuleExcludeList []string

func (l StringRuleExcludeList) Get() []StringRuleExclude {
	result := make([]StringRuleExclude, 0, len(l))
	for idx := range l {
		result = append(result, StringRuleExclude(l[idx]))
	}

	return result
}

type KindRuleExcludeList []KindRuleExclude

func (l KindRuleExcludeList) Get() []KindRuleExclude {
	result := make([]KindRuleExclude, 0, len(l))
	for idx := range l {
		result = append(result, l[idx])
	}

	return result
}

// ContainerRuleExcludeList represents a list of container exclusions
type ContainerRuleExcludeList []ContainerRuleExclude

func (l ContainerRuleExcludeList) Get() []ContainerRuleExclude {
	result := make([]ContainerRuleExclude, 0, len(l))
	for idx := range l {
		result = append(result, l[idx])
	}

	return result
}
