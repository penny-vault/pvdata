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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/edgar"
	"github.com/penny-vault/pvdata/provider/fundfee"
)

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	Expect(err).NotTo(HaveOccurred())

	return t
}

func fund(ticker string, assetType data.AssetType) *data.Asset {
	return &data.Asset{Ticker: ticker, CompositeFigi: "TEST" + ticker, AssetType: assetType, Active: true}
}

func ptr(v float64) *float64 {
	return &v
}

var _ = Describe("prospectus fee tables", func() {
	var (
		fees    []fundfee.ProspectusFee
		classes map[string]edgar.FundClass
		funds   map[string]*data.Asset
		byFund  map[string]data.FundFee
	)

	BeforeEach(func() {
		var err error

		fees, err = fundfee.ParseBulkZip("testdata/rr_sample.zip")
		Expect(err).NotTo(HaveOccurred())

		body, err := os.ReadFile("testdata/company_tickers_mf.json")
		Expect(err).NotTo(HaveOccurred())

		classes, err = edgar.ParseFundClasses(body)
		Expect(err).NotTo(HaveOccurred())

		funds = edgar.ActiveFunds([]*data.Asset{
			fund("VTI", data.ETF), fund("VOO", data.ETF), fund("VFIAX", data.MutualFund),
			fund("BND", data.ETF), fund("OLGAX", data.MutualFund), fund("OLGCX", data.MutualFund),
			fund("SPYM", data.ETF), fund("AMREX", data.MutualFund), fund("QINIX", data.MutualFund),
		})

		list, rejected := fundfee.ProspectusFundFees(fees, classes, funds, time.Now())
		Expect(rejected).To(BeEmpty())

		byFund = make(map[string]data.FundFee)
		for _, fee := range list {
			Expect(byFund).NotTo(HaveKey(fee.Ticker), "one row per fund and date")
			byFund[fee.Ticker] = fee
		}
	})

	It("picks each class out of a multi-series Vanguard filing", func() {
		Expect(byFund["VTI"].NetExpenseRatio).To(Equal(0.0003))
		Expect(byFund["VTI"].ClassID).To(Equal("C000007808"))
		Expect(byFund["VTI"].SeriesID).To(Equal("S000002848"))
		Expect(byFund["VTI"].SourceAccession).To(Equal("0000036405-26-000181"))
		Expect(byFund["VTI"].SourceForm).To(Equal("485BPOS"))
		Expect(byFund["VTI"].EffectiveDate).To(Equal(day("2026-04-28")))
		Expect(byFund["VTI"].Method).To(Equal(data.FundFeeProspectus))

		Expect(byFund["VOO"].NetExpenseRatio).To(Equal(0.0003))
		Expect(byFund["VOO"].ClassID).To(Equal("C000092055"))

		Expect(byFund["BND"].NetExpenseRatio).To(Equal(0.0003))
		Expect(byFund["BND"].SourceAccession).To(Equal("0000794105-26-000106"))
	})

	It("separates share classes of the same series", func() {
		Expect(byFund["VFIAX"].NetExpenseRatio).To(Equal(0.0004))
		Expect(byFund["VFIAX"].ClassID).To(Equal("C000007774"))
		Expect(byFund["VFIAX"].SeriesID).To(Equal(byFund["VOO"].SeriesID))
	})

	It("stores net after a fee waiver and gross before it", func() {
		Expect(byFund["OLGAX"].NetExpenseRatio).To(Equal(0.0094))
		Expect(byFund["OLGAX"].GrossExpenseRatio).To(Equal(ptr(0.0098)))
	})

	It("uses the total as net when no waiver is tagged", func() {
		Expect(byFund["VTI"].GrossExpenseRatio).To(Equal(ptr(byFund["VTI"].NetExpenseRatio)))
	})

	It("reads the front-end load of A shares and the deferred load of C shares", func() {
		Expect(byFund["OLGAX"].MaxFrontLoad).To(Equal(ptr(0.0525)))
		Expect(byFund["OLGAX"].MaxDeferredLoad).To(Equal(ptr(0.0)))

		Expect(byFund["OLGCX"].MaxFrontLoad).To(Equal(ptr(0.0)))
		Expect(byFund["OLGCX"].MaxDeferredLoad).To(Equal(ptr(0.01)))
	})

	It("reads the redemption fee and a deferred load stated over the offering price", func() {
		Expect(byFund["AMREX"].MaxFrontLoad).To(Equal(ptr(0.0575)))
		Expect(byFund["AMREX"].MaxDeferredLoad).To(Equal(ptr(0.01)))
		Expect(byFund["AMREX"].RedemptionFee).To(Equal(ptr(0.0)))
		Expect(byFund["VFIAX"].RedemptionFee).To(Equal(ptr(0.0)))
	})

	It("leaves loads empty when the fee table states none", func() {
		Expect(byFund["VTI"].MaxFrontLoad).To(BeNil())
		Expect(byFund["VTI"].MaxDeferredLoad).To(BeNil())
		Expect(byFund["VTI"].RedemptionFee).To(BeNil())
	})

	It("keeps the later filing when two give the same prospectus date", func() {
		Expect(byFund["SPYM"].NetExpenseRatio).To(Equal(0.0002))
		Expect(byFund["SPYM"].SourceAccession).To(Equal("0001193125-26-439525"))
		Expect(byFund["SPYM"].SourceForm).To(Equal("497"))
	})

	It("reads pre-2024 rows tagged with the rr share class axis", func() {
		Expect(byFund["AMREX"].NetExpenseRatio).To(Equal(0.0481))
		Expect(byFund["AMREX"].EffectiveDate).To(Equal(day("2011-02-23")))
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

		list, _ := fundfee.ProspectusFundFees(fees, classes, edgar.ActiveFunds([]*data.Asset{inactive}), time.Now())
		Expect(list).To(BeEmpty())
	})

	It("rejects a net expense ratio that looks like a percentage tagged as a fraction", func() {
		bad := []fundfee.ProspectusFee{{ClassID: "C000007808", Net: 0.6965, EffectiveDate: day("2026-04-28")}}

		list, rejected := fundfee.ProspectusFundFees(bad, classes, funds, time.Now())
		Expect(list).To(BeEmpty())
		Expect(rejected).To(HaveLen(1))
	})

	It("drops an implausible gross expense ratio or load but keeps the row", func() {
		fee := fundfee.ProspectusFee{
			ClassID: "C000007808", Net: 0.0003, Gross: ptr(0.49), FrontLoad: ptr(5.25),
			EffectiveDate: day("2026-04-28"),
		}

		list, rejected := fundfee.ProspectusFundFees([]fundfee.ProspectusFee{fee}, classes, funds, time.Now())
		Expect(rejected).To(BeEmpty())
		Expect(list).To(HaveLen(1))
		Expect(list[0].GrossExpenseRatio).To(BeNil())
		Expect(list[0].MaxFrontLoad).To(BeNil())
	})
})

var _ = Describe("ParseBulk", func() {
	const subHeader = "adsh\tcik\tname\tform\tfiled\tpdate\teffdate\n"

	const numHeader = "adsh\ttag\tversion\tddate\tqtrs\tuom\tseries\tclass\tmeasure\tdocument\totherdims\tiprx\tvalue\n"

	It("skips rows too short to hold every column", func() {
		sub := subHeader + "0001\t1\tFund\t485BPOS\t20260101\t20260101\t\n"
		num := numHeader +
			"0001\tExpensesOverAssets\n" +
			"0001\tExpensesOverAssets\tv\t\t\t\tS1\tC1\t\t\tClass=C1;\t0\t0.0050\n"

		fees, err := fundfee.ParseBulk(strings.NewReader(sub), strings.NewReader(num))
		Expect(err).NotTo(HaveOccurred())
		Expect(fees).To(HaveLen(1))
		Expect(fees[0].Net).To(Equal(0.005))
	})

	It("skips filings with no usable date", func() {
		sub := subHeader + "0001\t1\tFund\t485BPOS\t\t\t\n"
		num := numHeader + "0001\tExpensesOverAssets\tv\t\t\t\tS1\tC1\t\t\tClass=C1;\t0\t0.0050\n"

		fees, err := fundfee.ParseBulk(strings.NewReader(sub), strings.NewReader(num))
		Expect(err).NotTo(HaveOccurred())
		Expect(fees).To(BeEmpty())
	})

	It("skips a class that states loads but no expense ratio", func() {
		sub := subHeader + "0001\t1\tFund\t485BPOS\t20260101\t20260101\t\n"
		num := numHeader + "0001\tMaximumSalesChargeImposedOnPurchasesOverOfferingPrice\tv\t\t\t\tS1\tC1\t\t\tClass=C1;\t0\t0.0525\n"

		fees, err := fundfee.ParseBulk(strings.NewReader(sub), strings.NewReader(num))
		Expect(err).NotTo(HaveOccurred())
		Expect(fees).To(BeEmpty())
	})
})

var _ = Describe("ActiveFunds", func() {
	It("ignores common stocks and ADRs", func() {
		funds := edgar.ActiveFunds([]*data.Asset{fund("AAPL", data.CommonStock), fund("TSM", data.ADRC), fund("VTI", data.ETF)})
		Expect(funds).To(HaveLen(1))
		Expect(funds).To(HaveKey("VTI"))
	})

	It("prefers the most recently updated row when a ticker has two active rows", func() {
		older := fund("SPYM", data.ETF)
		older.CompositeFigi = "OLDFIGI00001"
		older.LastUpdated = day("2024-09-04")

		newer := fund("SPYM", data.ETF)
		newer.LastUpdated = day("2026-05-24")

		Expect(edgar.ActiveFunds([]*data.Asset{newer, older})["SPYM"]).To(BeIdenticalTo(newer))
	})
})
