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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/fundfee"
)

func closedEndFundFees(file, ticker string) map[string]data.FundFee {
	return byEffectiveDate(fundfee.ClosedEndFundFees(readFacts(file), ticker, "TEST"+ticker, time.Now()))
}

var _ = Describe("closed-end fund fees", func() {
	It("reads PDI's fee table from its annual report and each prospectus", func() {
		fees := closedEndFundFees("testdata/companyfacts_pdi.json", "PDI")

		Expect(fees).To(HaveLen(3))

		annual := fees["2026-09-04"]
		Expect(annual.SourceForm).To(Equal("N-CSR"))
		Expect(annual.SourceAccession).To(Equal("0001193125-26-382436"))
		Expect(annual.Method).To(Equal(data.FundFeeProspectus))
		Expect(annual.Filed).To(Equal(day("2026-09-04")))

		Expect(fees["2026-09-24"].SourceForm).To(Equal("N-2ASR"))
		Expect(fees["2026-09-25"].SourceForm).To(Equal("424B5"))
	})

	It("stores total expenses including interest on borrowings, and the interest alone", func() {
		fee := closedEndFundFees("testdata/companyfacts_pdi.json", "PDI")["2026-09-04"]

		Expect(fee.NetExpenseRatio).To(Equal(0.0379))
		Expect(fee.GrossExpenseRatio).To(Equal(ptr(0.0379)))
		Expect(fee.InterestExpenseRatio).To(Equal(ptr(0.0216)))
	})

	It("does not store the offering sales load as a front-end load", func() {
		fee := closedEndFundFees("testdata/companyfacts_pdi.json", "PDI")["2026-09-25"]

		Expect(fee.MaxFrontLoad).To(BeNil())
	})

	It("uses the net expense ratio when the fund tags one", func() {
		fees := closedEndFundFees("testdata/companyfacts_bst.json", "BST")

		Expect(fees["2026-04-23"].NetExpenseRatio).To(Equal(0.011))
		Expect(fees["2026-04-23"].GrossExpenseRatio).To(Equal(ptr(0.011)))
		Expect(fees["2026-04-23"].InterestExpenseRatio).To(BeNil())
		Expect(fees["2026-05-29"].SourceForm).To(Equal("424B5"))
	})

	It("finds nothing in a trust's companyfacts", func() {
		Expect(fundfee.ClosedEndFundFees(readFacts("testdata/companyfacts_gld.json"), "GLD", "TESTGLD", time.Now())).To(BeEmpty())
	})
})
