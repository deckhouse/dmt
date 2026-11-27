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
	"context"
	"testing"

	"github.com/gojuno/minimock/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/dmt/internal/mocks"
	"github.com/deckhouse/dmt/pkg"
	"github.com/deckhouse/dmt/pkg/errors"
)

func TestHasPackageLabelsRule(t *testing.T) {
	validLabels := func() map[string]string {
		return map[string]string{
			PackageTypeLabel:    PackageTypeModule,
			PackageVersionLabel: "v1.2.3",
		}
	}

	cases := []struct {
		name  string
		image *pkg.Image
		// want holds a substring of each finding, in order; empty means no findings.
		want []string
	}{
		{
			name: "a module read from disk",
		},
		{
			name:  "a valid release image",
			image: &pkg.Image{Tag: "v1.2.3", Labels: validLabels()},
		},
		{
			name:  "no labels at all",
			image: &pkg.Image{Tag: "v1.2.3"},
			want: []string{
				`release image has no "io.deckhouse.package.type" label`,
				`release image has no "io.deckhouse.package.version" label`,
			},
		},
		{
			name: "an application in a module repository",
			image: &pkg.Image{Tag: "v1.2.3", Labels: func() map[string]string {
				l := validLabels()
				l[PackageTypeLabel] = "Application"

				return l
			}()},
			want: []string{`label "io.deckhouse.package.type" must be "Module"`},
		},
		{
			name:  "version label of another tag",
			image: &pkg.Image{Tag: "v1.2.4", Labels: validLabels()},
			want:  []string{`label "io.deckhouse.package.version" must be "v1.2.4"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewModuleMock(minimock.NewController(t))
			m.GetImageMock.Return(tc.image)

			errorList := errors.NewLintRuleErrorsList()
			NewHasPackageLabelsRule(m, errorList).Check(context.Background())

			errs := errorList.GetErrors()
			require.Len(t, errs, len(tc.want))

			for i, want := range tc.want {
				assert.Contains(t, errs[i].Text, want)
			}
		})
	}
}
