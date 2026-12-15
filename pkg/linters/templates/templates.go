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

package templates

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/deckhouse/dmt/internal/set"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
	"github.com/deckhouse/dmt/pkg/linters/templates/rules"
)

const (
	ID = "templates"
)

// Templates linter
type Templates struct {
	name, desc string
	cfg        *pkg.TemplatesLinterConfig
	module     pkg.Module
	ruleIDs    set.Set
	ErrorList  *errors.LintRuleErrorsList
}

func New(cfg *pkg.TemplatesLinterConfig, ruleIDs set.Set, m pkg.Module, errorList *errors.LintRuleErrorsList) *Templates {
	return &Templates{
		name:      ID,
		desc:      "Lint templates",
		cfg:       cfg,
		module:    m,
		ruleIDs:   ruleIDs,
		ErrorList: errorList.WithLinterID(ID).WithMaxLevel(cfg.Impact),
	}
}

func (l *Templates) Lint(ctx context.Context) {
	// rules() stats monitoring/ and reports a finding of its own when that read fails,
	// so it must not be built at all for a linter the scope asked no rules from.
	if l.ruleIDs.Size() == 0 {
		return
	}

	pkg.RunRules(ctx, l.ruleIDs, l.rules())
}

// rules builds this linter's rule set. Keeping the set as data — rather than a
// sequence of hand-written calls — is what lets rules be selected or grouped
// later without touching the rules themselves.
func (l *Templates) rules() []pkg.Rule {
	m := l.module
	cfg := l.cfg
	errorList := l.ErrorList.WithModule(m.GetName())

	// level scopes errorList to the configured impact of a single rule.
	level := func(rule pkg.RuleConfig) *errors.LintRuleErrorsList {
		return errorList.WithMaxLevel(rule.GetLevel())
	}

	ruleSet := []pkg.Rule{
		rules.NewVPARule(cfg.ExcludeRules.VPAAbsent.Get(), m, level(cfg.Rules.VPARule)),
		rules.NewPDBRule(cfg.ExcludeRules.PDBAbsent.Get(), m, level(cfg.Rules.PDBRule)),
	}

	// The monitoring/ file checks only apply to modules that ship that folder.
	// The promtool check below is deliberately not gated the same way: it runs
	// against rendered objects, which exist regardless of the folder.
	if err := dirExists(m.GetPath(), "monitoring"); err == nil {
		ruleSet = append(ruleSet,
			rules.NewGrafanaRule(cfg, m, level(cfg.Rules.GrafanaRule)),
			rules.NewPrometheusRule(cfg, m, level(cfg.Rules.PrometheusRule)),
		)
	} else if !stderrors.Is(err, os.ErrNotExist) {
		errorList.Errorf("reading the 'monitoring' folder failed: %s", err)
	}

	return append(ruleSet,
		rules.NewKubeRbacProxyRule(cfg.ExcludeRules.KubeRBACProxy.Get(), m, level(cfg.Rules.KubeRBACProxyRule)),
		rules.NewServicePortRule(cfg.ExcludeRules.ServicePort.Get(), m, level(cfg.Rules.ServicePortRule)),
		rules.NewPromtoolRule(cfg, m, level(cfg.Rules.PrometheusRule)),
		rules.NewIngressRule(
			cfg.ExcludeRules.Ingress.Get(),
			cfg.ExcludeRules.IngressPaths.Files.Get(),
			cfg.ExcludeRules.IngressPaths.Directories.Get(),
			m, level(cfg.Rules.IngressRule)),
		rules.NewHTTPRouteRule(cfg.ExcludeRules.HTTPRoute.Get(), m, level(cfg.Rules.HTTPRouteRule)),
		rules.NewCertificateGatewayIssuerRule(cfg.ExcludeRules.CertificateGatewayIssuer.Get(), m, level(cfg.Rules.CertificateGatewayIssuerRule)),
		rules.NewClusterDomainRule(m, level(cfg.Rules.ClusterDomainRule)),
		// The werf rule has no rule-level config, so it reports at the linter's level.
		rules.NewWerfRule(m, errorList),
		rules.NewRegistryRule(m, level(cfg.Rules.RegistryRule)),
		rules.NewWebhookConfigurationRule(cfg.ExcludeRules.WebhookConfiguration.Get(), m, level(cfg.Rules.WebhookConfigurationRule)),
		rules.NewAlertGroupingAnnotationsRule(cfg.ExcludeRules.AlertGroupingAnnotations.Get(), m, level(cfg.Rules.AlertGroupingAnnotationsRule)),
		rules.NewEnabledModulesRule(
			cfg.ExcludeRules.EnabledModules.Files.Get(),
			cfg.ExcludeRules.EnabledModules.Directories.Get(),
			m, level(cfg.Rules.EnabledModulesRule)),
		rules.NewCRDEnabledModulesRule(m, level(cfg.Rules.CRDEnabledModulesRule)),
		rules.NewMountPointsRule(cfg.ExcludeRules.MountPoints.Get(), m, level(cfg.Rules.MountPointsRule)),
		rules.NewHelmRenderRule(m, level(cfg.Rules.HelmRenderRule)),
		rules.NewOpenAPIValuesQuoteRule(cfg.ExcludeRules.OpenAPIValuesQuote.Get(), m, level(cfg.Rules.OpenAPIValuesQuoteRule)),
		rules.NewSchemaValidationRule(cfg.ExcludeRules.SchemaValidation.Get(), m, level(cfg.Rules.SchemaValidationRule)),
		rules.NewDeprecatedHTTPRouteAnnotationsRule(
			cfg.ExcludeRules.DeprecatedHTTPRouteAnnotations.Files.Get(),
			cfg.ExcludeRules.DeprecatedHTTPRouteAnnotations.Directories.Get(),
			m, level(cfg.Rules.DeprecatedHTTPRouteAnnotationsRule)),
		rules.NewDocumentationLinksRule(
			cfg.ExcludeRules.DocumentationLinks.Files.Get(),
			cfg.ExcludeRules.DocumentationLinks.Directories.Get(),
			m, level(cfg.Rules.DocumentationLinksRule)),
		rules.NewIngressEnablementRule(
			cfg.ExcludeRules.IngressEnablement.Files.Get(),
			cfg.ExcludeRules.IngressEnablement.Directories.Get(),
			m, level(cfg.Rules.IngressEnablementRule)),
		rules.NewGatewayEnablementRule(
			cfg.ExcludeRules.GatewayEnablement.Files.Get(),
			cfg.ExcludeRules.GatewayEnablement.Directories.Get(),
			m, level(cfg.Rules.GatewayEnablementRule)),
		rules.NewHTTPSCertificateReuseRule(
			cfg.ExcludeRules.HTTPSCertificateReuse.Files.Get(),
			cfg.ExcludeRules.HTTPSCertificateReuse.Directories.Get(),
			m, level(cfg.Rules.HTTPSCertificateReuseRule)),
		rules.NewListenerSetRedirectRule(cfg.ExcludeRules.ListenerSetRedirect.Get(), m, level(cfg.Rules.ListenerSetRedirectRule)),
		rules.NewHTTPRouteRedirectRule(cfg.ExcludeRules.HTTPRouteRedirect.Get(), m, level(cfg.Rules.HTTPRouteRedirectRule)),
		rules.NewVPAResourcesConditionRule(
			cfg.ExcludeRules.VPAResourcesCondition.Files.Get(),
			cfg.ExcludeRules.VPAResourcesCondition.Directories.Get(),
			m, level(cfg.Rules.VPAResourcesConditionRule)),
		rules.NewGrantableDefinitionNameRule(cfg.ExcludeRules.GrantableDefinitionName.Get(), m, level(cfg.Rules.GrantableDefinitionNameRule)),
	)
}

func (l *Templates) GetName() string {
	return l.name
}

func (l *Templates) Desc() string {
	return l.desc
}

func dirExists(modulePath string, path ...string) error {
	searchPath := filepath.Join(append([]string{modulePath}, path...)...)

	_, err := os.Stat(searchPath)
	if err != nil {
		return fmt.Errorf("inspect template directory: %w", err)
	}

	return nil
}
