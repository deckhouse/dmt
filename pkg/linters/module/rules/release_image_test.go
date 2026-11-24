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

func TestReleaseImageRule(t *testing.T) {
	valid := func() *pkg.Image {
		return &pkg.Image{
			Tag:         "v1.2.3",
			Annotations: map[string]string{VersionAnnotation: "v1.2.3"},
			Labels:      map[string]string{PackageTypeLabel: PackageTypeModule},
		}
	}

	for _, tc := range []struct {
		name  string
		image func() *pkg.Image
		// want is a substring of the single finding; empty means no findings.
		want string
	}{
		{
			name:  "a module read from disk",
			image: func() *pkg.Image { return nil },
		},
		{
			name:  "a release image built by the modules CI",
			image: valid,
		},
		{
			name: "no version annotation",
			image: func() *pkg.Image {
				img := valid()
				img.Annotations = nil
				return img
			},
			want: `release image has no "packages.deckhouse.io/version" annotation`,
		},
		{
			name: "version annotation of another tag",
			image: func() *pkg.Image {
				img := valid()
				img.Annotations[VersionAnnotation] = "v1.2.2"
				return img
			},
			want: `must equal the image tag "v1.2.3"`,
		},
		{
			name: "no package type label",
			image: func() *pkg.Image {
				img := valid()
				img.Labels = nil
				return img
			},
			want: PackageTypeLabel,
		},
		{
			name: "an application in a module repository",
			image: func() *pkg.Image {
				img := valid()
				img.Labels[PackageTypeLabel] = "Application"
				return img
			},
			want: PackageTypeLabel,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := mocks.NewModuleMock(minimock.NewController(t))
			m.GetImageMock.Return(tc.image())

			errorList := errors.NewLintRuleErrorsList()
			NewReleaseImageRule(m, errorList).Check(context.Background())

			errs := errorList.GetErrors()
			if tc.want == "" {
				assert.Empty(t, errs)

				return
			}

			require.Len(t, errs, 1)
			assert.Contains(t, errs[0].Text, tc.want)
		})
	}
}
