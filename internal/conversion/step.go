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

package conversion

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/itchyny/gojq"
)

// Step moves settings between versions N-1 and N. Legacy lists have no Down query.
type Step struct {
	Up, Down *gojq.Query
}

// ParseStep accepts the same list and directional forms as Deckhouse's package converter.
func ParseStep(data json.RawMessage) (Step, error) {
	var rules struct {
		Up   []string `json:"up"`
		Down []string `json:"down"`
	}

	if len(data) == 0 {
		return Step{}, errors.New("missing conversions")
	}

	if data[0] == '[' {
		if err := json.Unmarshal(data, &rules.Up); err != nil {
			return Step{}, fmt.Errorf("decode conversions list: %w", err)
		}

		if len(rules.Up) == 0 {
			return Step{}, errors.New("empty conversions array")
		}
	} else {
		if err := json.Unmarshal(data, &rules); err != nil {
			return Step{}, fmt.Errorf("decode directional conversions: %w", err)
		}

		if len(rules.Up) == 0 || len(rules.Down) == 0 {
			return Step{}, errors.New("conversions.up and conversions.down must both be non-empty")
		}
	}

	up, err := gojq.Parse(strings.Join(rules.Up, " | "))
	if err != nil {
		return Step{}, fmt.Errorf("parse up conversion: %w", err)
	}

	step := Step{Up: up}
	if rules.Down != nil {
		step.Down, err = gojq.Parse(strings.Join(rules.Down, " | "))
		if err != nil {
			return Step{}, fmt.Errorf("parse down conversion: %w", err)
		}
	}

	return step, nil
}
