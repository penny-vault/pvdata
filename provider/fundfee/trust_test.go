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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/fundfee"
)

func readFacts(file string) fundfee.CompanyFacts {
	body, err := os.ReadFile(file)
	Expect(err).NotTo(HaveOccurred())

	facts, err := fundfee.ParseCompanyFacts(body)
	Expect(err).NotTo(HaveOccurred())

	return facts
}

func byEffectiveDate(fees []data.FundFee) map[string]data.FundFee {
	out := make(map[string]data.FundFee)
	for _, fee := range fees {
		out[fee.EffectiveDate.Format("2006-01-02")] = fee
	}

	return out
}

func trustFees(file, ticker string) map[string]data.FundFee {
	return byEffectiveDate(fundfee.TrustFundFees(readFacts(file), ticker, "TEST"+ticker, time.Now()))
}

var _ = Describe("trust fund fees", func() {
	It("reads GLD's tagged 10-K expense ratio of 0.40% for the fiscal year starting 2025-10-01", func() {
		fees := trustFees("testdata/companyfacts_gld.json", "GLD")

		Expect(fees).To(HaveKey("2025-10-01"))
		Expect(fees["2025-10-01"].NetExpenseRatio).To(Equal(0.004))
		Expect(fees["2025-10-01"].Method).To(Equal(data.FundFeeReported))
		Expect(fees["2025-10-01"].SourceForm).To(Equal("10-K"))
		Expect(fees["2025-10-01"].SourceAccession).To(Equal("0001437749-26-038190"))
		Expect(fees["2025-10-01"].GrossExpenseRatio).To(BeNil())
	})

	It("computes GLD's earlier years from total expenses and net assets", func() {
		fees := trustFees("testdata/companyfacts_gld.json", "GLD")

		computed := 0

		for _, fee := range fees {
			if fee.Method == data.FundFeeComputed {
				computed++

				// GLD's fee was 0.40% throughout. Actual total expenses over
				// quarter-end average net assets range from 0.39% to 0.417%
				// (fiscal 2015, which had $9.5M of other expenses).
				Expect(fee.NetExpenseRatio).To(BeNumerically("~", 0.004, 0.0002), fee.EffectiveDate.String())
			}
		}

		Expect(computed).To(BeNumerically(">", 0))
	})

	It("uses the latest 10-Q expense ratio when a trust tags it only in quarterly reports", func() {
		fees := trustFees("testdata/companyfacts_iau.json", "IAU")

		Expect(fees).To(HaveKey("2026-01-01"))
		Expect(fees["2026-01-01"].NetExpenseRatio).To(Equal(0.0025))
		Expect(fees["2026-01-01"].SourceForm).To(Equal("10-Q"))
		Expect(fees["2026-01-01"].Method).To(Equal(data.FundFeeReported))
	})

	It("ignores a 10-Q expense ratio that does not start at the fiscal year", func() {
		facts := readFacts("testdata/companyfacts_iau.json")

		concept := "InvestmentCompanyExpenseRatioBeforeIncentiveAllocation"

		var quarterOnly []fundfee.CompanyFact

		for _, fact := range facts[concept] {
			if fact.Form == "10-Q" && fact.Start.Equal(day("2026-01-01")) {
				fact.Start = day("2026-04-01")
			}

			quarterOnly = append(quarterOnly, fact)
		}

		facts[concept] = quarterOnly

		fees := byEffectiveDate(fundfee.TrustFundFees(facts, "IAU", "TESTIAU", time.Now()))
		Expect(fees).NotTo(HaveKey("2026-04-01"))
		Expect(fees).NotTo(HaveKey("2026-01-01"))
	})

	It("computes USO's expense ratio from its total expenses and partners' capital", func() {
		fees := trustFees("testdata/companyfacts_uso.json", "USO")

		// FY2025 total expenses of $8,456,095 over the average of partners'
		// capital at 2024 year end and each 2025 quarter end.
		Expect(fees).To(HaveKey("2025-01-01"))
		Expect(fees["2025-01-01"].Method).To(Equal(data.FundFeeComputed))
		Expect(fees["2025-01-01"].SourceForm).To(Equal("10-K"))
		Expect(fees["2025-01-01"].NetExpenseRatio).To(BeNumerically("~", 0.008515, 0.000001))
	})
})
