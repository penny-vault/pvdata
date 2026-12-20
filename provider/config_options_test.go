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
package provider_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/provider"
)

var _ = Describe("CheckConfig", func() {
	dataset := provider.Dataset{ConfigOptions: map[string][]provider.ConfigOption{
		"colors": {{Value: "red"}, {Value: "blue"}},
	}}

	It("accepts one or more known choices", func() {
		Expect(dataset.CheckConfig(map[string]string{"colors": "blue"})).To(Succeed())
		Expect(dataset.CheckConfig(map[string]string{"colors": "red, blue"})).To(Succeed())
	})

	It("rejects a setting without a choice", func() {
		Expect(dataset.CheckConfig(nil)).To(MatchError(provider.ErrInvalidConfig))
		Expect(dataset.CheckConfig(map[string]string{"colors": " , "})).To(MatchError(provider.ErrInvalidConfig))
	})

	It("rejects an unknown choice", func() {
		Expect(dataset.CheckConfig(map[string]string{"colors": "red,green"})).To(MatchError(provider.ErrInvalidConfig))
	})

	It("ignores settings that have no choices", func() {
		Expect(provider.Dataset{}.CheckConfig(map[string]string{"apiKey": ""})).To(Succeed())
	})
})
