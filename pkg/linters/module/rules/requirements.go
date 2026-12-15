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

package rules

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Masterminds/semver/v3"
	"golang.org/x/mod/modfile"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/fsutils"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

const (
	RequirementsRuleName = "requirements"
	// MinimalDeckhouseVersionForStage defines the minimum required Deckhouse version for stage usage
	MinimalDeckhouseVersionForStage = "1.68.0"
	// MinimalDeckhouseVersionForGoHooks defines the minimum required Deckhouse version for Go hooks usage
	MinimalDeckhouseVersionForGoHooks = "1.68.0"
	// MinimalDeckhouseVersionForReadinessProbes defines the minimum required Deckhouse version for readiness probes usage
	MinimalDeckhouseVersionForReadinessProbes = "1.71.0"
	// MinimalDeckhouseVersionForOptionalModules defines the minimum required Deckhouse version for optional modules usage
	MinimalDeckhouseVersionForOptionalModules = "1.73.0"

	// MinimalModuleSDKVersionRequiresDeckhouse171 defines the minimum module-sdk version that requires Deckhouse >= 1.71
	MinimalModuleSDKVersionRequiresDeckhouse171 = "0.3.0"
	// MinimalDeckhouseVersionForModuleSDK03 defines the minimum Deckhouse version required for Module-SDK >= 0.3
	MinimalDeckhouseVersionForModuleSDK03 = "1.71.0"

	// MinimalDeckhouseVersionForWeightDeprecation defines the version where weight became irrelevant for non-critical modules
	MinimalDeckhouseVersionForWeightDeprecation = "1.72.0"
	// MinimalDeckhouseVersionForBootstrappedDeprecation defines the version where bootstrapped was deprecated
	MinimalDeckhouseVersionForBootstrappedDeprecation = "1.72.0"

	// ExternalModuleWeightMin and ExternalModuleWeightMax bound the weight that
	// Deckhouse requires for external (non-critical) modules on versions where
	// weight is still meaningful (< MinimalDeckhouseVersionForWeightDeprecation).
	// Those versions reject an out-of-range weight with
	// "external module weight must be between 900 and 999".
	ExternalModuleWeightMin uint32 = 900
	ExternalModuleWeightMax uint32 = 999

	// Common patterns used in Go files
	AppRunPattern = `\w+\.Run\(`
)

// Precompiled regex patterns for better performance
var (
	appRunRegex            = regexp.MustCompile(AppRunPattern)
	versionConstraintRegex = regexp.MustCompile(`([><=]=?|!=)\s*v?(\d+(?:\.\d+){0,2})`)
)

func NewRequirementsRule(m pkg.Module, errorList *errors.LintRuleErrorsList) *RequirementsRule {
	return &RequirementsRule{
		RuleMeta: pkg.RuleMeta{
			Name: RequirementsRuleName,
		},
		module:    m,
		errorList: errorList.WithRule(RequirementsRuleName),
	}
}

type RequirementsRule struct {
	pkg.RuleMeta

	module    pkg.Module
	errorList *errors.LintRuleErrorsList
}

// ComponentType represents the type of component for requirements validation
type ComponentType string

const (
	ComponentDeckhouse ComponentType = "deckhouse"
	ComponentK8s       ComponentType = "kubernetes"
	ComponentModule    ComponentType = "module"
)

// ComponentRequirement defines a requirement for a specific component
type ComponentRequirement struct {
	ComponentType ComponentType
	MinVersion    string
	Description   string
}

// RequirementCheck defines a single requirement check configuration.
// Detector returns true if the check should be applied to the module.
// When Requirements is non-empty, validateRequirement verifies version constraints.
// When Requirements is empty, the Description is emitted as the error.
type RequirementCheck struct {
	Name         string
	Requirements []ComponentRequirement
	Description  string
	Detector     func(modulePath string, module *DeckhouseModule) bool
}

// RequirementsRegistry holds all requirement checks
type RequirementsRegistry struct {
	checks []RequirementCheck
}

// NewRequirementsRegistry creates a new registry with default checks
func NewRequirementsRegistry() *RequirementsRegistry {
	registry := &RequirementsRegistry{}

	// Stage check
	registry.RegisterCheck(RequirementCheck{
		Name: "stage",
		Requirements: []ComponentRequirement{
			{
				ComponentType: ComponentDeckhouse,
				MinVersion:    MinimalDeckhouseVersionForStage,
				Description:   "Stage usage requires minimum Deckhouse version",
			},
		},
		Description: "Stage usage requires minimum Deckhouse version",
		Detector: func(_ string, module *DeckhouseModule) bool {
			return module != nil && module.Stage != ""
		},
	})

	// Go hooks check - checks for go.mod with module-sdk dependency and app.Run calls
	registry.RegisterCheck(RequirementCheck{
		Name: "go_hooks",
		Requirements: []ComponentRequirement{
			{
				ComponentType: ComponentDeckhouse,
				MinVersion:    MinimalDeckhouseVersionForGoHooks,
				Description:   "Go hooks usage requires minimum Deckhouse version",
			},
		},
		Description: "Go hooks usage requires minimum Deckhouse version",
		Detector: func(modulePath string, _ *DeckhouseModule) bool {
			return hasGoHooks(modulePath)
		},
	})

	// Optional modules check - checks for !optional flag usage
	registry.RegisterCheck(RequirementCheck{
		Name: "optional_modules",
		Requirements: []ComponentRequirement{
			{
				ComponentType: ComponentDeckhouse,
				MinVersion:    MinimalDeckhouseVersionForOptionalModules,
				Description:   "Optional modules usage requires minimum Deckhouse version",
			},
		},
		Description: "Optional modules usage requires minimum Deckhouse version",
		Detector: func(_ string, module *DeckhouseModule) bool {
			return hasOptionalModules(module)
		},
	})

	// Module-SDK >= 1.3 check - requires Deckhouse >= 1.71
	registry.RegisterCheck(RequirementCheck{
		Name: "module_sdk_13",
		Requirements: []ComponentRequirement{
			{
				ComponentType: ComponentDeckhouse,
				MinVersion:    MinimalDeckhouseVersionForModuleSDK03,
				Description:   "Module-SDK version >= 0.3.0 requires minimum Deckhouse version",
			},
		},
		Description: "Module-SDK version >= 0.3.0 requires Deckhouse version >= 1.71.0",
		Detector: func(modulePath string, _ *DeckhouseModule) bool {
			return hasModuleSDK13(modulePath)
		},
	})

	// Bootstrapped deprecation check - bootstrapped must be removed for Deckhouse >= 1.72
	registry.RegisterCheck(RequirementCheck{
		Name:        "bootstrapped_deprecated",
		Description: "requirements.bootstrapped must be removed for Deckhouse >= " + MinimalDeckhouseVersionForBootstrappedDeprecation,
		Detector: func(_ string, module *DeckhouseModule) bool {
			return module != nil &&
				module.Requirements != nil &&
				module.Requirements.Bootstrapped &&
				deckhouseVersionAtLeast(module, MinimalDeckhouseVersionForBootstrappedDeprecation)
		},
	})

	// Weight deprecation check - weight must be removed for non-critical modules when Deckhouse >= 1.72
	registry.RegisterCheck(RequirementCheck{
		Name:        "weight_deprecated",
		Description: "weight must be removed for non-critical modules when Deckhouse >= " + MinimalDeckhouseVersionForWeightDeprecation,
		Detector: func(_ string, module *DeckhouseModule) bool {
			return module != nil &&
				module.Weight > 0 &&
				!module.Critical &&
				deckhouseVersionAtLeast(module, MinimalDeckhouseVersionForWeightDeprecation)
		},
	})

	// Weight required check - the counterpart of weight_deprecated. While a
	// non-critical module can still run on Deckhouse < 1.72, weight is mandatory
	// and must be in the 900-999 range; Deckhouse itself rejects anything else on
	// those versions ("external module weight must be between 900 and 999"). A
	// module without requirements.deckhouse is out of scope here (it is expected to
	// always be pinned), consistent with the other version-gated checks above.
	registry.RegisterCheck(RequirementCheck{
		Name:        "weight_required",
		Description: "external module weight must be between 900 and 999 for non-critical modules that support Deckhouse < " + MinimalDeckhouseVersionForWeightDeprecation,
		Detector: func(_ string, module *DeckhouseModule) bool {
			return module != nil &&
				!module.Critical &&
				module.Requirements != nil &&
				module.Requirements.Deckhouse != "" &&
				!deckhouseVersionAtLeast(module, MinimalDeckhouseVersionForWeightDeprecation) &&
				(module.Weight < ExternalModuleWeightMin || module.Weight > ExternalModuleWeightMax)
		},
	})

	return registry
}

// RegisterCheck adds a new requirement check to the registry
func (r *RequirementsRegistry) RegisterCheck(check RequirementCheck) {
	r.checks = append(r.checks, check)
}

// RunAllChecks executes all registered requirement checks.
func (r *RequirementsRegistry) RunAllChecks(modulePath string, module *DeckhouseModule, errorList *errors.LintRuleErrorsList) {
	for _, check := range r.checks {
		if !check.Detector(modulePath, module) {
			continue
		}

		r.validateRequirement(check, modulePath, module, errorList)
	}
}

// validateRequirement validates a single requirement check.
// When Requirements is empty the check is a pure detection rule and the Description is emitted as the error.
func (r *RequirementsRegistry) validateRequirement(check RequirementCheck, modulePath string, module *DeckhouseModule, errorList *errors.LintRuleErrorsList) {
	if len(check.Requirements) == 0 {
		errorList.Errorf("requirements [%s]: %s", check.Name, check.Description)
		return
	}

	if module == nil {
		errorList.Errorf("requirements [%s]: %s, module is not defined", check.Name, check.Description)
		return
	}

	for _, req := range check.Requirements {
		r.validateComponentRequirement(check.Name, req, modulePath, module, errorList)
	}
}

// validateComponentRequirement validates a single component requirement
func (*RequirementsRegistry) validateComponentRequirement(checkName string, req ComponentRequirement, modulePath string, module *DeckhouseModule, errorList *errors.LintRuleErrorsList) {
	var (
		constraintStr  string
		constraintName string
	)

	switch req.ComponentType {
	case ComponentDeckhouse:
		// Skip deckhouse version check for repositories in the ignore list
		if pkg.IsDeckhouseRepo(modulePath) {
			return
		}

		if module.Requirements == nil || module.Requirements.Deckhouse == "" {
			errorList.Errorf("requirements [%s]: %s, deckhouse version range should start no lower than %s",
				checkName, req.Description, req.MinVersion)

			return
		}

		constraintStr = module.Requirements.Deckhouse
		constraintName = "deckhouse"
	case ComponentK8s:
		if module.Requirements == nil || module.Requirements.Kubernetes == "" {
			errorList.Errorf("requirements [%s]: %s, kubernetes version constraint is required", checkName, req.Description)
			return
		}

		constraintStr = module.Requirements.Kubernetes
		constraintName = "kubernetes"
	case ComponentModule:
		// For module requirements, we would need to check specific modules
		// This is a placeholder for future implementation
		return
	default:
		errorList.Errorf("requirements [%s]: unknown component type %s", checkName, req.ComponentType)
		return
	}

	constraint, err := semver.NewConstraint(constraintStr)
	if err != nil {
		errorList.Errorf("requirements [%s]: invalid %s version constraint: %s", checkName, constraintName, constraintStr)
		return
	}

	minAllowed := findMinimalAllowedVersion(constraint)

	minimalVersion, err := semver.NewVersion(req.MinVersion)
	if err != nil {
		errorList.Errorf("requirements [%s]: invalid minimum version format %s: %s", checkName, req.MinVersion, err)
		return
	}

	if minAllowed != nil && minAllowed.LessThan(minimalVersion) {
		errorList.Errorf("requirements [%s]: %s, %s version range should start no lower than %s (currently: %s)",
			checkName, req.Description, constraintName, req.MinVersion, minAllowed.String())
	}
}

// findGoModFilesWithModuleSDK finds go.mod files that contain module-sdk dependency with version >= minVersion
func findGoModFilesWithModuleSDK(modulePath, minVersion string) []string {
	hooksDir := filepath.Join(modulePath, "hooks")

	// Check if hooks directory exists before scanning
	if _, err := os.Stat(hooksDir); os.IsNotExist(err) {
		return nil
	}

	goModFiles := fsutils.GetFiles(hooksDir, true, fsutils.FilterFileByNames("go.mod"))
	if len(goModFiles) == 0 {
		return nil
	}

	var validGoModDirs []string

	for _, goModFile := range goModFiles {
		if hasModuleSDKDependency(goModFile, minVersion) {
			validGoModDirs = append(validGoModDirs, filepath.Dir(goModFile))
		}
	}

	return validGoModDirs
}

// hasModuleSDKDependency checks if go.mod file contains module-sdk dependency with version >= minVersion
func hasModuleSDKDependency(goModFile, minVersion string) bool {
	goModFileContent, err := os.ReadFile(goModFile)
	if err != nil {
		return false
	}

	modFile, err := modfile.Parse(goModFile, goModFileContent, nil)
	if err != nil {
		return false
	}

	for _, req := range modFile.Require {
		if req.Mod.Path == "github.com/deckhouse/module-sdk" {
			if req.Mod.Version != "" {
				sdkVersion, err := semver.NewVersion(req.Mod.Version)
				if err != nil {
					continue
				}

				minVersionParsed, err := semver.NewVersion(minVersion)
				if err != nil {
					continue
				}

				if !sdkVersion.LessThan(minVersionParsed) {
					return true
				}
			}
		}
	}

	return false
}

// findPatternInGoFiles searches for a regex pattern in Go files within the specified directories
func findPatternInGoFiles(dirs []string, pattern *regexp.Regexp) bool {
	for _, dir := range dirs {
		goFiles := fsutils.GetFiles(dir, true, fsutils.FilterFileByExtensions(".go"))
		for _, goFile := range goFiles {
			content, err := os.ReadFile(goFile)
			if err != nil {
				continue
			}

			if pattern.Match(content) {
				return true
			}
		}
	}

	return false
}

// hasGoHooks determines if there are go hooks with module-sdk dependency and app.Run calls
func hasGoHooks(modulePath string) bool {
	// Check that there's module-sdk dependency in go.mod files (any version)
	validGoModDirs := findGoModFilesWithModuleSDK(modulePath, "0.0")
	if len(validGoModDirs) == 0 {
		return false
	}

	// Check that there are app.Run calls only in directories with module-sdk dependency
	return findPatternInGoFiles(validGoModDirs, appRunRegex)
}

// hasModuleSDK13 determines if Module-SDK version >= 0.3.0 is used
func hasModuleSDK13(modulePath string) bool {
	validGoModDirs := findGoModFilesWithModuleSDK(modulePath, MinimalModuleSDKVersionRequiresDeckhouse171)
	return len(validGoModDirs) > 0
}

// hasOptionalModules determines if there are optional module dependencies (with !optional flag)
func hasOptionalModules(module *DeckhouseModule) bool {
	if module == nil || module.Requirements == nil {
		return false
	}

	for _, version := range module.Requirements.ParentModules {
		if strings.Contains(version, "!optional") {
			return true
		}
	}

	return false
}

// deckhouseVersionAtLeast checks if the module's deckhouse version constraint starts at or above minVersion.
// Returns false if there is no deckhouse requirement or the constraint cannot be parsed.
func deckhouseVersionAtLeast(module *DeckhouseModule, minVersion string) bool {
	if module == nil || module.Requirements == nil || module.Requirements.Deckhouse == "" {
		return false
	}

	constraint, err := semver.NewConstraint(module.Requirements.Deckhouse)
	if err != nil {
		return false
	}

	minAllowed := findMinimalAllowedVersion(constraint)
	if minAllowed == nil {
		return false
	}

	minVer, err := semver.NewVersion(minVersion)
	if err != nil {
		return false
	}

	return !minAllowed.LessThan(minVer)
}

var _ pkg.Rule = (*RequirementsRule)(nil)

func (r *RequirementsRule) Check(_ context.Context) {
	modulePath := r.module.GetPath()
	errorList := r.errorList.WithFilePath(ModuleConfigFilename)

	moduleDescriptions, err := getDeckhouseModule(modulePath, errorList)
	if err != nil {
		return
	}

	registry := NewRequirementsRegistry()
	registry.RunAllChecks(modulePath, moduleDescriptions, errorList)
}

// findMinimalAllowedVersion finds the minimum allowed version among >=, >, = operators in constraint.
// != is deliberately excluded — it means "not equal" and does not set a lower bound.
// Returns the minimal version, or nil if only <, <=, or != are present.
func findMinimalAllowedVersion(constraint *semver.Constraints) *semver.Version {
	if constraint == nil {
		return nil
	}

	matches := versionConstraintRegex.FindAllStringSubmatch(constraint.String(), -1)

	var minVersion *semver.Version

	foundMin := false

	for _, m := range matches {
		if len(m) < 3 {
			continue
		}

		op := m[1]

		verStr := m[2]
		if op == ">=" || op == ">" || op == "=" {
			v, err := semver.NewVersion(verStr)
			if err == nil {
				if minVersion == nil || v.LessThan(minVersion) {
					minVersion = v
				}

				foundMin = true
			}
		}
	}

	if !foundMin {
		return nil
	}

	if minVersion != nil && constraint.Check(minVersion) {
		return minVersion
	}

	return minVersion
}

// getDeckhouseModule parse module.yaml file and return DeckhouseModule struct
func getDeckhouseModule(modulePath string, errorList *errors.LintRuleErrorsList) (*DeckhouseModule, error) {
	_, err := os.Stat(filepath.Join(modulePath, ModuleConfigFilename))
	if stderrors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		errorList.Errorf("Cannot stat file %q: %s", ModuleConfigFilename, err)

		return nil, fmt.Errorf("inspect module configuration: %w", err)
	}

	yamlFile, err := os.ReadFile(filepath.Join(modulePath, ModuleConfigFilename))
	if err != nil {
		errorList.Errorf("Cannot read file %q: %s", ModuleConfigFilename, err)

		return nil, fmt.Errorf("read module configuration: %w", err)
	}

	var yml DeckhouseModule

	err = yaml.Unmarshal(yamlFile, &yml)
	if err != nil {
		errorList.Errorf("Cannot parse file %q: %s", ModuleConfigFilename, err)

		return nil, fmt.Errorf("parse %s: %w", ModuleConfigFilename, err)
	}

	return &yml, nil
}
