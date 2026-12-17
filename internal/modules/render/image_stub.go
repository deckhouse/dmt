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

package render

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// imageStubTemplate shadows deckhouse_lib_helm's image helpers so any image name
// resolves offline (see image_stub.tpl). Render injects it into templates/
// before each render.
//
//go:embed image_stub.tpl
var imageStubTemplate []byte

//go:embed image_inventory.tpl
var inventoryStub []byte

const imageTraceFile = "!dmt-image-trace.yaml"

type Image struct {
	Module string `json:"module"`
	Name   string `json:"name"`
}

type ImageIndex map[string]Image

func (idx ImageIndex) readTrace(obj Object) error {
	data, _ := obj.Object["data"].(map[string]any)

	raw, _ := data["images"].(string)
	if err := json.Unmarshal([]byte(raw), &idx); err != nil {
		return errors.New("invalid image trace")
	}

	return nil
}

// imageStubFile is the injected override's name. The "_" prefix marks it a Helm
// partial (defines only, never rendered as a manifest); the name is distinctive so
// a leftover is unmistakable if a render is ever killed mid-flight.
const imageStubFile = "_dmt_image_stub.tpl"

// injectImageStub writes the image-resolution override (image_stub.tpl) into
// chartDir/templates/ so deckhouse_lib_helm's image helpers resolve any image name
// offline, then returns a cleanup func the caller must defer. The override is removed
// once the render is done, leaving the module's source untouched.
//
// A module without a templates/ directory ships no chart manifests (hooks-only
// modules) and so renders nothing that needs image resolution — injection is skipped.
func injectImageStub(chartDir string, trace bool) (func(), error) {
	templatesDir := filepath.Join(chartDir, "templates")
	if _, err := os.Stat(templatesDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return func() {}, nil
		}

		return nil, fmt.Errorf("stat templates dir: %w", err)
	}

	name, body := imageStubFile, imageStubTemplate
	if trace {
		name, body = imageTraceFile, inventoryStub
	}

	stubPath := filepath.Join(templatesDir, name)

	f, err := os.OpenFile(stubPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("create image stub: %w", err)
	}

	_, writeErr := f.Write(body)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		// A partial write can leave the file behind; remove it so the module's
		// source is left untouched.
		_ = os.Remove(stubPath)

		return nil, fmt.Errorf("write image stub: %w", err)
	}

	return func() { _ = os.Remove(stubPath) }, nil
}
