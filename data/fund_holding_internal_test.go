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

package data

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("fund views", func() {
	It("take a fund's portfolio and its holdings from the same source", func() {
		Expect(DataTypes[FundHoldingKey].DedupKeys).To(Equal(DataTypes[FundPortfolioKey].DedupKeys))
	})
})

var _ = Describe("FundPortfolio", func() {
	portfolio := &FundPortfolio{
		FundID:     "S000002848",
		ReportDate: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC),
		Holdings:   []FundHolding{{Ticker: "AAPL"}, {IssuerName: "Unmatched"}},
	}

	It("gives every column of a holding row a value", func() {
		Expect(portfolio.holdingRow(0)).To(HaveLen(len(fundHoldingColumns)))

		for _, column := range fundHoldingColumns {
			Expect(DataTypes[FundHoldingKey].Schema).To(MatchRegexp(`(?m)^` + column + `\s`))
		}
	})

	It("numbers holdings from 1 and stores empty text as NULL", func() {
		row := portfolio.holdingRow(1)
		Expect(row[2]).To(Equal(int32(2)))
		Expect(row[4]).To(BeNil())
		Expect(row[6]).To(Equal("Unmatched"))
	})
})
