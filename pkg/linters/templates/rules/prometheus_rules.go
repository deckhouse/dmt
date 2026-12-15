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
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/dmt/internal/promtool"
	"github.com/deckhouse/dmt/internal/storage"
	"github.com/deckhouse/dmt/pkg"
	linterrors "github.com/deckhouse/dmt/pkg/errors"
)

const (
	PrometheusRuleName = "prometheus-rules"
)

func NewPrometheusRule(cfg *pkg.TemplatesLinterConfig, m pkg.Module, errorList *linterrors.LintRuleErrorsList) *PrometheusRule {
	return &PrometheusRule{
		RuleMeta: pkg.RuleMeta{
			Name: PrometheusRuleName,
		},
		BoolRule: pkg.BoolRule{
			Exclude: prometheusRuleExcluded(cfg),
		},
		module:    m,
		errorList: errorList.WithRule(PrometheusRuleName),
	}
}

func prometheusRuleExcluded(cfg *pkg.TemplatesLinterConfig) bool {
	if cfg == nil {
		return false
	}

	return cfg.PrometheusRuleSettings.Disable
}

type PrometheusRule struct {
	pkg.RuleMeta
	pkg.BoolRule

	module    pkg.Module
	errorList *linterrors.LintRuleErrorsList
}

var _ pkg.Rule = (*PrometheusRule)(nil)

type checkResult struct {
	success bool
	errMsg  string
}

type rulesCacheStruct struct {
	cache map[string]checkResult
	mu    sync.RWMutex
}

var rulesCache = rulesCacheStruct{
	cache: make(map[string]checkResult),
	mu:    sync.RWMutex{},
}

func (*rulesCacheStruct) Put(hash string, value checkResult) {
	rulesCache.mu.Lock()
	defer rulesCache.mu.Unlock()

	rulesCache.cache[hash] = value
}

func (*rulesCacheStruct) Get(hash string) (checkResult, bool) {
	rulesCache.mu.RLock()
	defer rulesCache.mu.RUnlock()

	res, ok := rulesCache.cache[hash]

	return res, ok
}

func (r *PrometheusRule) Check(_ context.Context) {
	errorList := r.errorList
	if !r.Enabled() {
		errorList = errorList.WithMaxLevel(ptr.To(pkg.Ignored))
	}

	modulePath := r.module.GetPath()
	errorList = errorList.WithFilePath(modulePath)

	monitoringFilePath := filepath.Join(modulePath, "templates", "monitoring.yaml")
	if info, _ := os.Stat(monitoringFilePath); info == nil {
		errorList.WithFilePath(monitoringFilePath).
			Error("Module with the 'monitoring' folder should have the 'templates/monitoring.yaml' file")

		return
	}

	content, err := os.ReadFile(monitoringFilePath)
	if err != nil {
		errorList.WithFilePath(monitoringFilePath).
			Errorf("Cannot read 'templates/monitoring.yaml' file: %s", err)

		return
	}

	searchPath := filepath.Join(modulePath, "monitoring", "prometheus-rules")

	_, err = os.Stat(searchPath)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}

		errorList.Errorf("reading the 'monitoring/prometheus-rules' folder failed: %s", err)

		return
	}

	if isContentMatching(content, `include "helm_lib_prometheus_rules`) {
		return
	}

	desiredContent := `{{- include "helm_lib_prometheus_rules" (list . %q) }}`
	errorList.WithFilePath(monitoringFilePath).
		Errorf("The content of the 'templates/monitoring.yaml' should be equal to:\n%s",
			fmt.Sprintf(desiredContent, "YOUR NAMESPACE TO DEPLOY RULES: d8-monitoring, d8-system or module namespace"),
		)
}

func isContentMatching(content []byte, desiredContent string) bool {
	foundIncludeLine := false

	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		line := scanner.Text()

		line = strings.ReplaceAll(line, " ", "")
		desiredContent = strings.ReplaceAll(desiredContent, " ", "")

		if strings.Contains(line, desiredContent) {
			foundIncludeLine = true
		}
	}

	if err := scanner.Err(); err != nil {
		return false
	}

	if foundIncludeLine {
		return true
	}

	return false
}

// PromtoolRule runs promtool against every rendered PrometheusRule object.
//
// It is a separate rule from PrometheusRule — which validates the module's
// monitoring/ files — because the two run under different preconditions: the
// file checks only apply to modules that ship a monitoring/ directory, while
// promtool applies to any rendered PrometheusRule. Both report under the same
// rule ID, so findings are indistinguishable in the output.
type PromtoolRule struct {
	pkg.RuleMeta
	pkg.BoolRule

	module    pkg.Module
	errorList *linterrors.LintRuleErrorsList
}

var _ pkg.Rule = (*PromtoolRule)(nil)

func NewPromtoolRule(cfg *pkg.TemplatesLinterConfig, m pkg.Module, errorList *linterrors.LintRuleErrorsList) *PromtoolRule {
	return &PromtoolRule{
		RuleMeta: pkg.RuleMeta{
			Name: PrometheusRuleName,
		},
		BoolRule: pkg.BoolRule{
			Exclude: prometheusRuleExcluded(cfg),
		},
		module:    m,
		errorList: errorList.WithRule(PrometheusRuleName),
	}
}

func (r *PromtoolRule) Check(_ context.Context) {
	for _, object := range r.module.GetStorage() {
		r.checkObject(object)
	}
}

func (r *PromtoolRule) checkObject(object storage.StoreObject) {
	errorList := r.errorList
	if !r.Enabled() {
		errorList = errorList.WithMaxLevel(ptr.To(pkg.Ignored))
	}

	errorList = errorList.WithFilePath(r.module.GetPath())

	if object.Unstructured.GetKind() != "PrometheusRule" {
		return
	}

	res, ok := rulesCache.Get(object.Hash)
	if ok {
		if !res.success {
			errorList.Errorf("Promtool check failed for Prometheus rule: %s", res.errMsg)
		}

		return
	}

	marshal, err := marshalStorageObject(object)
	if err != nil {
		errorList.Errorf("Error marshaling Prometheus rule to yaml: %s", err)
		return
	}

	err = promtool.CheckRules(marshal)
	if err != nil {
		rulesCache.Put(object.Hash, checkResult{
			success: false,
			errMsg:  err.Error(),
		})
		errorList.Errorf("Promtool check failed for Prometheus rule: %s", err.Error())

		return
	}

	rulesCache.Put(object.Hash, checkResult{success: true})
}

func marshalStorageObject(object storage.StoreObject) ([]byte, error) {
	ispec, ok := object.Unstructured.Object["spec"]
	if !ok {
		return nil, errors.New("spec field not found in object 'PrometheusRule'")
	}

	spec, ok := ispec.(map[string]any)
	if !ok {
		return nil, errors.New("spec field is not a map[string]any")
	}

	marshal, err := yaml.Marshal(spec)
	if err != nil {
		return nil, fmt.Errorf("marshal PrometheusRule spec: %w", err)
	}

	return marshal, nil
}
