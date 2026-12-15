/*
Copyright 2026 Flant JSC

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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/pkg/errors"
)

const contextDashboardIngress = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: dashboard
  labels: {app: dashboard}
spec:
  defaultBackend: {service: {name: dashboard, port: {number: 80}}}
`

func TestIngressRuleScansModuleTemplatesNotDependencies(t *testing.T) {
	const annotation = nginxAnnotationPrefix + "server-snippet"

	ingress := ingressTemplate(annotationLine(annotation, "value"))
	m := renderModuleWithDependency(t, map[string]string{ingressTemplatePath: ingress}, map[string]string{
		ingressTemplatePath: strings.Replace(ingress, "name: test", "name: dependency", 1),
	}, "web", "application", nil)
	require.Len(t, collectStoreObjectsByKind(m, IngressKind), 2)

	findings := checkIngressSnippets(t, m)
	require.Len(t, findings, 1)
	require.Equal(t, ingressTemplatePath, findings[0].FilePath)
	require.Equal(t, annotation, findings[0].ObjectValue)
}

func TestIngressEnablementRule_ScansModuleTemplatesNotDependencies(t *testing.T) {
	const path = "templates/dashboard.yaml"

	m := renderModuleWithDependency(t, map[string]string{path: contextDashboardIngress}, map[string]string{
		path: strings.Replace(contextDashboardIngress, "name: dashboard", "name: dependency", 1),
	}, "web", "application", nil)
	require.Len(t, collectStoreObjectsByKind(m, IngressKind), 2)

	errs := errors.NewLintRuleErrorsList()
	NewIngressEnablementRule(nil, nil, m, errs).Check(t.Context())
	findings := errs.GetErrors()
	require.Len(t, findings, 1)
	require.Equal(t, path, findings[0].FilePath)
	require.Contains(t, findings[0].Text, ingressEnabledHelper)
}

func renderModuleWithDependency(t *testing.T, parent, child map[string]string, name, chartType string, values map[string]any) *mocks.ModuleMock {
	t.Helper()
	m := templateTextModule(t, parent)
	c := m.GetChart()
	dep := chartWithTemplates(child)
	dep.Metadata.Name, dep.Metadata.Type = name, chartType
	c.AddDependency(dep)

	renderTemplateTextModule(t, m, values)

	return m
}
