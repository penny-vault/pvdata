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

package fundfee_test

import (
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/provider/fundfee"
)

var _ = Describe("Filer", func() {
	It("reads the filer name from companyfacts and from submissions", func() {
		facts, err := os.ReadFile("testdata/companyfacts_gld.json")
		Expect(err).NotTo(HaveOccurred())

		submissions, err := os.ReadFile("testdata/submissions_spy.json")
		Expect(err).NotTo(HaveOccurred())

		Expect(fundfee.FilerName(facts)).To(Equal("SPDR GOLD TRUST"))
		Expect(fundfee.FilerName(submissions)).To(Equal("SPDR S&P 500 ETF TRUST"))
	})

	// Filer names from SEC and asset names from pvdata, as of 2026-12.
	DescribeTable("matches a fund's filer to its asset",
		func(filer, asset string, same bool) {
			Expect(fundfee.SameFiler(filer, asset)).To(Equal(same))
		},
		Entry("GLD", "SPDR GOLD TRUST", "SPDR Gold Trust, SPDR Gold Shares", true),
		Entry("SLV", "iShares Silver Trust", "ISHARES SILVER TRUST", true),
		Entry("USO", "United States Oil Fund, LP", "UNITED STATES OIL FUND, LP", true),
		Entry("SPY", "SPDR S&P 500 ETF TRUST", "State Street SPDR S&P 500 ETF Trust", true),
		Entry("MDY", "SPDR S&P MIDCAP 400 ETF TRUST", "State Street SPDR S&P MIDCAP 400 ETF Trust", true),
		Entry("BST", "BlackRock Science & Technology Trust", "BlackRock Science and Technology Trust", true),
		Entry("a state suffix", "SPDR GOLD TRUST /NY/", "SPDR Gold Trust", true),
		Entry("MCVT, whose CIK is a former holder of the ticker", "SUI Group Holdings Ltd.", "Miller Convertible Total Return ETF", false),
		Entry("SCA, whose CIK is a former holder of the ticker", "Stellus Capital Investment Corp", "GraniteShares Autocallable SMCI ETF", false),
		Entry("an empty filer name", "", "SPDR Gold Trust", false),
	)
})
