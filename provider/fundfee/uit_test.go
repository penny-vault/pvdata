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

func uitFee(file string) (fundfee.UITFee, bool) {
	body, err := os.ReadFile(file)
	Expect(err).NotTo(HaveOccurred())

	return fundfee.ParseUITFeeTable(body)
}

var _ = Describe("unit investment trust prospectus", func() {
	DescribeTable("reads the operating expense ratio",
		func(file string, net float64, gross *float64) {
			fee, ok := uitFee(file)
			Expect(ok).To(BeTrue())
			Expect(fee.Net).To(BeNumerically("~", net, 1e-12))

			if gross == nil {
				Expect(fee.Gross).To(BeNil())
			} else {
				Expect(fee.Gross).NotTo(BeNil())
				Expect(*fee.Gross).To(BeNumerically("~", *gross, 1e-12))
			}
		},
		Entry("SPY 2026 fee table", "testdata/uit_spy_2026.htm", 0.000945, ptr(0.000945)),
		Entry("SPY 2016 fee table with a trustee waiver", "testdata/uit_spy_2016.htm", 0.000945, ptr(0.0011)),
		Entry("DIA 2023 fee table with a footnote marker", "testdata/uit_dia_2023.htm", 0.0016, ptr(0.0016)),
		Entry("MDY 2011 cover stated in hundredths of a percent", "testdata/uit_mdy_2011.htm", 0.0025, nil),
		Entry("SPY 2007 cover stated as a percent", "testdata/uit_spy_2007.htm", 0.000945, nil),
		Entry("DIA 2012 cover stated as a cap", "testdata/uit_dia_2012.htm", 0.0018, nil),
	)

	It("finds no fee in a document without a trust fee table", func() {
		_, ok := fundfee.ParseUITFeeTable([]byte("<html><body>Annual Fund Operating Expenses 0.20%</body></html>"))
		Expect(ok).To(BeFalse())
	})

	It("lists SPY's 485BPOS filings newest first", func() {
		body, err := os.ReadFile("testdata/submissions_spy.json")
		Expect(err).NotTo(HaveOccurred())

		filings, err := fundfee.ParseProspectusFilings(body)
		Expect(err).NotTo(HaveOccurred())
		Expect(filings).To(HaveLen(7))
		Expect(filings[0].Accession).To(Equal("0001193125-26-022316"))
		Expect(filings[0].Filed).To(Equal(day("2026-01-26")))
		Expect(filings[0].URL("https://www.sec.gov", 884394)).To(Equal(
			"https://www.sec.gov/Archives/edgar/data/884394/000119312526022316/d77353d485bpos.htm"))
	})
})
