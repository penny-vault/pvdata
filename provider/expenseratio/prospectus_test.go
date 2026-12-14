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

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	Expect(err).NotTo(HaveOccurred())

	return t
}

func fund(ticker string, assetType data.AssetType) *data.Asset {
	return &data.Asset{Ticker: ticker, CompositeFigi: "TEST" + ticker, AssetType: assetType, Active: true}
}

var _ = Describe("prospectus fee tables", func() {
	var (
		fees    []expenseratio.ProspectusFee
		classes map[string]expenseratio.FundClass
		funds   map[string]*data.Asset
		ratios  map[string]data.ExpenseRatio
	)

	BeforeEach(func() {
		var err error

		fees, err = expenseratio.ParseBulkZip("testdata/rr_sample.zip")
		Expect(err).NotTo(HaveOccurred())

		body, err := os.ReadFile("testdata/company_tickers_mf.json")
		Expect(err).NotTo(HaveOccurred())

		classes, err = expenseratio.ParseFundClasses(body)
		Expect(err).NotTo(HaveOccurred())

		funds = expenseratio.ActiveFunds([]*data.Asset{
			fund("VTI", data.ETF), fund("VOO", data.ETF), fund("VFIAX", data.MutualFund),
			fund("BND", data.ETF), fund("OLGAX", data.MutualFund), fund("SPYM", data.ETF),
			fund("AMREX", data.MutualFund), fund("QINIX", data.MutualFund),
		})

		list, rejected := expenseratio.ProspectusRatios(fees, classes, funds, time.Now())
		Expect(rejected).To(BeEmpty())

		ratios = make(map[string]data.ExpenseRatio)
		for _, ratio := range list {
			Expect(ratios).NotTo(HaveKey(ratio.Ticker), "one ratio per fund and date")
			ratios[ratio.Ticker] = ratio
		}
	})

	It("picks each class out of a multi-series Vanguard filing", func() {
		Expect(ratios["VTI"].Net).To(Equal(0.0003))
		Expect(ratios["VTI"].ClassID).To(Equal("C000007808"))
		Expect(ratios["VTI"].SeriesID).To(Equal("S000002848"))
		Expect(ratios["VTI"].SourceAccession).To(Equal("0000036405-26-000181"))
		Expect(ratios["VTI"].SourceForm).To(Equal("485BPOS"))
		Expect(ratios["VTI"].EffectiveDate).To(Equal(day("2026-04-28")))
		Expect(ratios["VTI"].Method).To(Equal(data.ExpenseRatioProspectus))

		Expect(ratios["VOO"].Net).To(Equal(0.0003))
		Expect(ratios["VOO"].ClassID).To(Equal("C000092055"))

		Expect(ratios["BND"].Net).To(Equal(0.0003))
		Expect(ratios["BND"].SourceAccession).To(Equal("0000794105-26-000106"))
	})

	It("separates share classes of the same series", func() {
		Expect(ratios["VFIAX"].Net).To(Equal(0.0004))
		Expect(ratios["VFIAX"].ClassID).To(Equal("C000007774"))
		Expect(ratios["VFIAX"].SeriesID).To(Equal(ratios["VOO"].SeriesID))
	})

	It("stores net after a fee waiver and gross before it", func() {
		Expect(ratios["OLGAX"].Net).To(Equal(0.0094))
		Expect(ratios["OLGAX"].Gross).NotTo(BeNil())
		Expect(*ratios["OLGAX"].Gross).To(Equal(0.0098))
	})

	It("uses the total as net when no waiver is tagged", func() {
		Expect(ratios["VTI"].Gross).NotTo(BeNil())
		Expect(*ratios["VTI"].Gross).To(Equal(ratios["VTI"].Net))
	})

	It("keeps the later filing when two give the same prospectus date", func() {
		Expect(ratios["SPYM"].Net).To(Equal(0.0002))
		Expect(ratios["SPYM"].SourceAccession).To(Equal("0001193125-26-439525"))
		Expect(ratios["SPYM"].SourceForm).To(Equal("497"))
	})

	It("reads pre-2024 rows tagged with the rr share class axis", func() {
		Expect(ratios["AMREX"].Net).To(Equal(0.0481))
		Expect(ratios["AMREX"].EffectiveDate).To(Equal(day("2011-02-23")))
	})

	It("parses rows whose footnotes are quoted", func() {
		var found bool

		for _, fee := range fees {
			if fee.ClassID == "C000275279" {
				found = true

				Expect(fee.Net).To(Equal(0.49))
			}
		}

		Expect(found).To(BeTrue())
	})

	It("skips funds that are not active in pvdata", func() {
		inactive := fund("VTI", data.ETF)
		inactive.Active = false

		list, _ := expenseratio.ProspectusRatios(fees, classes, expenseratio.ActiveFunds([]*data.Asset{inactive}), time.Now())
		Expect(list).To(BeEmpty())
	})

	It("rejects a net ratio that looks like a percentage tagged as a fraction", func() {
		bad := []expenseratio.ProspectusFee{{ClassID: "C000007808", Net: 0.6965, EffectiveDate: day("2026-04-28")}}

		list, rejected := expenseratio.ProspectusRatios(bad, classes, funds, time.Now())
		Expect(list).To(BeEmpty())
		Expect(rejected).To(HaveLen(1))
	})
})

var _ = Describe("ActiveFunds", func() {
	It("ignores common stocks and ADRs", func() {
		funds := expenseratio.ActiveFunds([]*data.Asset{fund("AAPL", data.CommonStock), fund("TSM", data.ADRC), fund("VTI", data.ETF)})
		Expect(funds).To(HaveLen(1))
		Expect(funds).To(HaveKey("VTI"))
	})

	It("prefers the most recently updated row when a ticker has two active rows", func() {
		older := fund("SPYM", data.ETF)
		older.CompositeFigi = "OLDFIGI00001"
		older.LastUpdated = day("2024-09-04")

		newer := fund("SPYM", data.ETF)
		newer.LastUpdated = day("2026-05-24")

		Expect(expenseratio.ActiveFunds([]*data.Asset{newer, older})["SPYM"]).To(BeIdenticalTo(newer))
	})
})
