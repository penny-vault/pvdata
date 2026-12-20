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
)

var _ = DescribeTable("cleanISIN",
	func(in, want string) { Expect(cleanISIN(in)).To(Equal(want)) },
	Entry("accepts a US ISIN", " us0378331005 ", "US0378331005"),
	Entry("accepts an ISIN with letters", "KYG3730V1059", "KYG3730V1059"),
	Entry("rejects a wrong check digit", "US9220428585", ""),
	Entry("rejects a placeholder", "N/A", ""),
	Entry("rejects zeros", "000000000000", ""),
)

var _ = DescribeTable("parseWeight",
	func(percent, payoffProfile string, want float64) {
		Expect(parseWeight(percent, payoffProfile)).To(BeNumerically("~", want, 1e-12))
	},
	Entry("turns percent into a fraction", "6.64", "Long", 0.0664),
	Entry("keeps a short position negative", "-1.5", "Short", -0.015),
	Entry("makes an unsigned short position negative", "1.5", "Short", -0.015),
	Entry("reads a missing percent as zero", "N/A", "Long", 0.0),
)
