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

package secfundholdings_test

import (
	"archive/zip"
	"context"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider"
	"github.com/penny-vault/pvdata/provider/edgar"
	"github.com/penny-vault/pvdata/provider/secfundholdings"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	Expect(err).NotTo(HaveOccurred())

	return t
}

func asset(ticker string, assetType data.AssetType) *data.Asset {
	return &data.Asset{Ticker: ticker, CompositeFigi: "TEST" + ticker, AssetType: assetType, Active: true}
}

func fundsByTicker(assets ...*data.Asset) map[string]*data.Asset {
	return edgar.ActiveFunds(assets)
}

func readFile(name string) []byte {
	body, err := os.ReadFile("testdata/" + name)
	Expect(err).NotTo(HaveOccurred())

	return body
}

const (
	arbitrageAccession = "0001410368-26-069110"
	mfsAccession       = "0001410368-26-098015"
)

// Classes of the two funds in testdata/nport_sample.zip.
var sampleClasses = map[string]edgar.FundClass{
	"C1": {CIK: 1105076, SeriesID: "S000006440", ClassID: "C1", Ticker: "ARBFX"},
	"C2": {CIK: 1105076, SeriesID: "S000006440", ClassID: "C2", Ticker: "ARBNX"},
	"C3": {CIK: 783740, SeriesID: "S000033795", ClassID: "C3", Ticker: "EMLAX"},
}

var _ = Describe("provider", func() {
	It("is registered as sec-fund-holdings with both data types", func() {
		Expect(provider.Map).To(HaveKey("sec-fund-holdings"))

		dataset := provider.Map["sec-fund-holdings"].Datasets()["Fund Holdings"]
		Expect(dataset.DataTypes).To(ConsistOf(
			data.DataTypes[data.FundPortfolioKey], data.DataTypes[data.FundHoldingKey]))
		Expect(dataset.DataTypes).NotTo(ContainElement(BeNil()))
	})
})

var _ = Describe("bulk data sets", func() {
	var (
		archive *zip.ReadCloser
		filings []secfundholdings.Filing
		index   *secfundholdings.FundIndex
	)

	BeforeEach(func() {
		var err error

		archive, err = zip.OpenReader("testdata/nport_sample.zip")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(archive.Close)

		filings, err = secfundholdings.ReadBulkFilings(context.Background(), &archive.Reader)
		Expect(err).NotTo(HaveOccurred())

		index = secfundholdings.NewFundIndex(fundsByTicker(
			asset("ARBFX", data.MutualFund), asset("ARBNX", data.MutualFund), asset("EMLAX", data.MutualFund),
		), sampleClasses, nil)
	})

	load := func(matcher secfundholdings.Matcher, maxHoldings int) map[string]*data.FundPortfolio {
		out := make(map[string]*data.FundPortfolio)
		portfolios := secfundholdings.LatestPortfolios(filings, index, time.Now())

		Expect(secfundholdings.ReadBulkHoldings(context.Background(), &archive.Reader, portfolios, matcher, maxHoldings,
			func(portfolio *data.FundPortfolio) { out[portfolio.SourceAccession] = portfolio })).To(Succeed())

		return out
	}

	It("lists the quarterly files", func() {
		files := edgar.ParseBulkFileList(readFile("nport_datasets_page.html"), edgar.Host, "_nport.zip")
		Expect(files).To(HaveLen(28))
		Expect(files[0].Label).To(Equal("2019q4"))
		Expect(files[27].URL).To(Equal("https://www.sec.gov/files/dera/data/form-n-port-data-sets/2026q3_nport.zip"))
	})

	It("reads the filing headers in filing order", func() {
		Expect(filings).To(HaveLen(2))
		Expect(filings[0].Accession).To(Equal(arbitrageAccession))
		Expect(filings[0].Filed).To(Equal(day("2026-07-07")))
		Expect(filings[0].ReportDate).To(Equal(day("2026-05-31")))
		Expect(filings[0].CIK).To(Equal(1105076))
		Expect(filings[1].SeriesID).To(Equal("S000033795"))
		Expect(filings[1].FiscalYearEnd).To(Equal(day("2026-10-31")))
	})

	It("stores one portfolio with every share class", func() {
		portfolio := load(secfundholdings.Matcher{}, 1000)[arbitrageAccession]
		Expect(portfolio.FundID).To(Equal("S000006440"))
		Expect(portfolio.Tickers).To(Equal([]string{"ARBFX", "ARBNX"}))
		Expect(portfolio.CompositeFigis).To(Equal([]string{"TESTARBFX", "TESTARBNX"}))
	})

	It("leaves out bonds but still counts them", func() {
		portfolio := load(secfundholdings.Matcher{}, 1000)[arbitrageAccession]
		Expect(portfolio.NumHoldings).To(Equal(95))
		Expect(portfolio.Holdings).To(HaveLen(94))
		Expect(portfolio.Holdings).NotTo(ContainElement(HaveField("AssetCategory", "DBT")))
	})

	It("keeps the cash a fund reports apart from its positions", func() {
		portfolio := load(secfundholdings.Matcher{}, 1000)[mfsAccession]
		Expect(portfolio.CashNotInHoldings).To(HaveValue(Equal(7364103.86)))
	})

	It("gives the same holdings as the filings' own XML", func() {
		portfolios := load(secfundholdings.Matcher{}, 1000)

		for _, filing := range filings {
			entry := secfundholdings.IndexEntry{Form: filing.Form, CIK: filing.CIK, Filed: filing.Filed, Accession: filing.Accession}

			fromXML, holdings, err := secfundholdings.ParseFiling(readFile(filing.Accession+".xml"), entry)
			Expect(err).NotTo(HaveOccurred())
			Expect(fromXML).To(Equal(filing))

			portfolio := &data.FundPortfolio{}
			secfundholdings.SetHoldings(portfolio, holdings)
			Expect(portfolio.NumHoldings).To(Equal(portfolios[filing.Accession].NumHoldings))
			Expect(portfolio.Holdings).To(ConsistOf(portfolios[filing.Accession].Holdings))
		}
	})

	It("gives the same result when it reads the file in several passes", func() {
		Expect(load(secfundholdings.Matcher{}, 1)).To(HaveLen(2))
		Expect(load(secfundholdings.Matcher{}, 1)[mfsAccession].Holdings).
			To(Equal(load(secfundholdings.Matcher{}, 1000)[mfsAccession].Holdings))
	})

	It("keeps the latest filing for a fund and report date", func() {
		amended := filings[0]
		amended.Accession = "0001410368-26-099999"
		amended.Form = "NPORT-P/A"
		amended.Filed = day("2026-08-01")

		portfolios := secfundholdings.LatestPortfolios([]secfundholdings.Filing{filings[0], amended}, index, time.Now())
		Expect(portfolios).To(HaveLen(1))
		Expect(portfolios[0].SourceAccession).To(Equal(amended.Accession))
	})

	It("skips filings with impossible dates", func() {
		future, missing := filings[0], filings[0]
		future.ReportDate = day("2062-05-31")
		missing.ReportDate = time.Time{}

		Expect(secfundholdings.LatestPortfolios([]secfundholdings.Filing{future, missing}, index, time.Now())).To(BeEmpty())
	})

	It("stops when the run is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := secfundholdings.ReadBulkFilings(ctx, &archive.Reader)
		Expect(err).To(MatchError(context.Canceled))
	})
})

var _ = DescribeTable("SetHoldings",
	func(holding data.FundHolding, kept bool) {
		portfolio := &data.FundPortfolio{}
		secfundholdings.SetHoldings(portfolio, []data.FundHolding{holding})
		Expect(portfolio.NumHoldings).To(Equal(1))
		Expect(len(portfolio.Holdings) == 1).To(Equal(kept))
	},
	Entry("leaves out a bond", data.FundHolding{AssetCategory: "DBT"}, false),
	Entry("leaves out a loan", data.FundHolding{AssetCategory: "LON"}, false),
	Entry("leaves out a mortgage-backed security", data.FundHolding{AssetCategory: "ABS-MBS"}, false),
	Entry("keeps a stock", data.FundHolding{AssetCategory: "EC"}, true),
	Entry("keeps a cash-like holding", data.FundHolding{AssetCategory: "STIV"}, true),
	Entry("keeps a derivative", data.FundHolding{AssetCategory: "DIR", DerivativeCategory: "SWP"}, true),
	Entry("keeps a holding with no category", data.FundHolding{}, true),
	Entry("keeps a library asset filed as debt", data.FundHolding{AssetCategory: "DBT", CompositeFigi: "TESTSPY"}, true),
)

var _ = Describe("FilesToLoad", func() {
	files := []edgar.BulkFile{{Label: "2026q1"}, {Label: "2026q2"}, {Label: "2026q3"}}

	BeforeEach(func() {
		files[0].PeriodEnd = day("2026-03-31")
		files[1].PeriodEnd = day("2026-06-30")
		files[2].PeriodEnd = day("2026-09-30")
	})

	It("selects files not yet loaded, including one that failed earlier", func() {
		loaded := map[string]bool{"2026q1": true, "2026q3": true}
		Expect(secfundholdings.FilesToLoad(files, loaded, time.Time{})).To(Equal(files[1:2]))
	})

	It("selects only the files a lookback covers, loaded or not", func() {
		loaded := map[string]bool{"2026q2": true}
		Expect(secfundholdings.FilesToLoad(files, loaded, day("2026-05-01"))).To(Equal(files[1:]))
	})
})

var _ = Describe("ParseFormIndex", func() {
	It("reads only public N-PORT reports and their amendments", func() {
		entries := secfundholdings.ParseFormIndex(readFile("form.idx"))
		Expect(entries).To(HaveLen(3))
		Expect(entries).To(ContainElement(secfundholdings.IndexEntry{
			Form: "NPORT-P", CIK: 884394, Filed: day("2026-11-25"), Accession: "0001410368-26-123764",
		}))
		Expect(entries).To(ContainElement(HaveField("Form", "NPORT-P/A")))
	})

	It("builds the document URL", func() {
		entry := secfundholdings.IndexEntry{CIK: 884394, Accession: "0001410368-26-123764"}
		Expect(entry.URL("https://www.sec.gov")).To(Equal(
			"https://www.sec.gov/Archives/edgar/data/884394/000141036826123764/primary_doc.xml"))
	})
})

var _ = Describe("ParseFiling", func() {
	It("rejects a document that is not an N-PORT report", func() {
		_, _, err := secfundholdings.ParseFiling([]byte("<html><body>Not here</body></html>"), secfundholdings.IndexEntry{})
		Expect(err).To(HaveOccurred())
	})

	It("rejects a truncated document", func() {
		body := readFile(arbitrageAccession + ".xml")
		_, _, err := secfundholdings.ParseFiling(body[:len(body)/2], secfundholdings.IndexEntry{})
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("FundIndex", func() {
	classes := map[string]edgar.FundClass{
		"C1": {CIK: 36405, SeriesID: "S000002848", ClassID: "C1", Ticker: "VTI"},
		"C2": {CIK: 36405, SeriesID: "S000002848", ClassID: "C2", Ticker: "VTSAX"},
		"C3": {CIK: 36405, SeriesID: "S000002839", ClassID: "C3", Ticker: "VFIAX"},
		"C4": {CIK: 1067839, SeriesID: "S000101292", ClassID: "C4", Ticker: "QQQ"},
	}

	filing := func(cik int, seriesID, registrant string) secfundholdings.Filing {
		return secfundholdings.Filing{CIK: cik, SeriesID: seriesID, Registrant: registrant}
	}

	It("finds a fund by series and ignores series not in the library", func() {
		index := secfundholdings.NewFundIndex(fundsByTicker(asset("VTI", data.ETF), asset("VTSAX", data.MutualFund)), classes, nil)

		Expect(index.Find(filing(36405, "S000002848", "")).Assets).To(HaveLen(2))
		Expect(index.Find(filing(36405, "S000002839", ""))).To(BeNil())
		Expect(index.Find(filing(36405, "", ""))).To(BeNil())
	})

	It("finds SPY, which has no series, through SEC's issuer list", func() {
		index := secfundholdings.NewFundIndex(fundsByTicker(asset("SPY", data.ETF)), classes, map[string]int{"SPY": 884394})

		fund := index.Find(filing(884394, "", "State Street(R) SPDR(R) S&P 500(R) ETF Trust"))
		Expect(fund).NotTo(BeNil())
		Expect(fund.ID).To(Equal("884394"))
	})

	It("keeps one ID for QQQ's filings from before it had a series", func() {
		index := secfundholdings.NewFundIndex(fundsByTicker(asset("QQQ", data.ETF)), classes, nil)
		Expect(index.Find(filing(1067839, "", "Invesco QQQ Trust, Series 1")).ID).To(Equal("S000101292"))
	})

	It("uses the asset's own CIK only when the registrant's name matches", func() {
		fund := asset("XYZ", data.CEF)
		fund.CIK = "0000001234"
		fund.Name = "Example Income Fund"

		index := secfundholdings.NewFundIndex(fundsByTicker(fund), classes, nil)
		Expect(index.Find(filing(1234, "", "Example Income Fund"))).NotTo(BeNil())
		Expect(index.Find(filing(1234, "", "Former Ticker Holder Fund"))).To(BeNil())
	})

	It("keeps every share class when limited to one ticker", func() {
		funds := fundsByTicker(asset("VTI", data.ETF), asset("VTSAX", data.MutualFund), asset("VFIAX", data.MutualFund))
		index := secfundholdings.NewFundIndex(funds, classes, nil).Only("vti", "")

		Expect(index.Find(filing(36405, "S000002848", "")).Assets).To(HaveLen(2))
		Expect(index.Find(filing(36405, "S000002839", ""))).To(BeNil())
	})
})

var _ = Describe("Matcher", func() {
	apple := asset("AAPL", data.CommonStock)
	apple.CUSIP = []string{"037833100"}

	shell := asset("SHEL", data.ADRC)
	shell.ISIN = []string{"GB00BP6MXD84"}

	matcher := secfundholdings.Matcher{Assets: data.BuildAssetIndex([]*data.Asset{apple, shell})}

	DescribeTable("matches by identifier",
		func(holding data.FundHolding, ticker string) {
			Expect(matcher.Match(&holding)).To(Equal(ticker != ""))
			Expect(holding.Ticker).To(Equal(ticker))
		},
		Entry("CUSIP", data.FundHolding{CUSIP: "037833100"}, "AAPL"),
		Entry("the CUSIP inside a US ISIN", data.FundHolding{ISIN: "US0378331005"}, "AAPL"),
		Entry("ISIN", data.FundHolding{ISIN: "GB00BP6MXD84"}, "SHEL"),
		Entry("not a reported ticker alone", data.FundHolding{ReportedTicker: "AAPL"}, ""),
		Entry("not an option filed under the stock's CUSIP", data.FundHolding{CUSIP: "037833100", DerivativeCategory: "OPT"}, ""),
		Entry("not an unknown security", data.FundHolding{CUSIP: "594918104"}, ""),
	)
})
