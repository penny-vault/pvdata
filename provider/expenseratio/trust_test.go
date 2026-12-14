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

package expenseratio_test

import (
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/expenseratio"
)

func trustRatios(file, ticker string) map[string]data.ExpenseRatio {
	body, err := os.ReadFile(file)
	Expect(err).NotTo(HaveOccurred())

	facts, err := expenseratio.ParseCompanyFacts(body)
	Expect(err).NotTo(HaveOccurred())

	out := make(map[string]data.ExpenseRatio)
	for _, ratio := range expenseratio.TrustRatios(facts, ticker, "TEST"+ticker, time.Now()) {
		out[ratio.EffectiveDate.Format("2006-01-02")] = ratio
	}

	return out
}

var _ = Describe("trust ratios", func() {
	It("reads GLD's tagged 10-K ratio of 0.40% for the fiscal year starting 2025-10-01", func() {
		ratios := trustRatios("testdata/companyfacts_gld.json", "GLD")

		Expect(ratios).To(HaveKey("2025-10-01"))
		Expect(ratios["2025-10-01"].Net).To(Equal(0.004))
		Expect(ratios["2025-10-01"].Method).To(Equal(data.ExpenseRatioAnnualReport))
		Expect(ratios["2025-10-01"].SourceForm).To(Equal("10-K"))
		Expect(ratios["2025-10-01"].SourceAccession).To(Equal("0001437749-26-038190"))
		Expect(ratios["2025-10-01"].Gross).To(BeNil())
	})

	It("computes GLD's earlier years from total expenses and net assets", func() {
		ratios := trustRatios("testdata/companyfacts_gld.json", "GLD")

		computed := 0

		for _, ratio := range ratios {
			if ratio.Method == data.ExpenseRatioComputed {
				computed++

				// GLD's fee was 0.40% throughout. Actual total expenses over
				// quarter-end average net assets range from 0.39% to 0.417%
				// (fiscal 2015, which had $9.5M of other expenses).
				Expect(ratio.Net).To(BeNumerically("~", 0.004, 0.0002), ratio.EffectiveDate.String())
			}
		}

		Expect(computed).To(BeNumerically(">", 0))
	})

	It("uses the latest 10-Q ratio when a trust tags it only in quarterly reports", func() {
		ratios := trustRatios("testdata/companyfacts_iau.json", "IAU")

		Expect(ratios).To(HaveKey("2026-01-01"))
		Expect(ratios["2026-01-01"].Net).To(Equal(0.0025))
		Expect(ratios["2026-01-01"].SourceForm).To(Equal("10-Q"))
	})

	It("computes USO's ratio from its total expenses and partners' capital", func() {
		ratios := trustRatios("testdata/companyfacts_uso.json", "USO")

		// FY2025 total expenses of $8,456,095 over the average of partners'
		// capital at 2024 year end and each 2025 quarter end.
		Expect(ratios).To(HaveKey("2025-01-01"))
		Expect(ratios["2025-01-01"].Method).To(Equal(data.ExpenseRatioComputed))
		Expect(ratios["2025-01-01"].SourceForm).To(Equal("10-K"))
		Expect(ratios["2025-01-01"].Net).To(BeNumerically("~", 0.008515, 0.000001))
	})
})
