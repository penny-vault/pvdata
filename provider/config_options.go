// Copyright 2026
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package provider

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

var ErrInvalidConfig = errors.New("invalid setting")

// ConfigOption is one choice of a setting that is shown as checkboxes.
type ConfigOption struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// SplitChoices returns the choices stored in a setting.
func SplitChoices(value string) []string {
	var out []string

	for choice := range strings.SplitSeq(value, ",") {
		if choice = strings.TrimSpace(choice); choice != "" {
			out = append(out, choice)
		}
	}

	return out
}

// CheckConfig returns an error unless every setting with choices has at least
// one, and only known ones.
func (dataset Dataset) CheckConfig(config map[string]string) error {
	for key, options := range dataset.ConfigOptions {
		choices := SplitChoices(config[key])
		if len(choices) == 0 {
			return fmt.Errorf("%w: choose at least one of the %s", ErrInvalidConfig, key)
		}

		for _, choice := range choices {
			if !slices.ContainsFunc(options, func(option ConfigOption) bool { return option.Value == choice }) {
				return fmt.Errorf("%w: %q is not one of the %s", ErrInvalidConfig, choice, key)
			}
		}
	}

	return nil
}
