// Copyright 2024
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

package secfundholdings

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("cleanText",
	func(in, want string) { Expect(cleanText(in)).To(Equal(want)) },
	Entry("trims", "  Apple Inc. ", "Apple Inc."),
	Entry("drops a placeholder", "n/a", ""),
	Entry("removes NUL characters", "Apple\x00 Inc.", "Apple Inc."),
	Entry("removes invalid UTF-8", "Soci\xe9t\xe9", "Socit"),
	Entry("keeps valid UTF-8", "Société", "Société"),
)
