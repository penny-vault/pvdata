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
	"slices"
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
	It("is registered as sec-fund-holdings and stores index snapshots", func() {
		Expect(provider.Map).To(HaveKey("sec-fund-holdings"))

		dataset := provider.Map["sec-fund-holdings"].Datasets()["Fund Holdings"]
		Expect(dataset.DataTypes).To(ConsistOf(data.DataTypes[data.IndexSnapshotKey]))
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

	load := func(maxHoldings int) map[string]*secfundholdings.Portfolio {
		out := make(map[string]*secfundholdings.Portfolio)
		portfolios := secfundholdings.LatestPortfolios(filings, index)

		Expect(secfundholdings.ReadBulkHoldings(context.Background(), &archive.Reader, portfolios, maxHoldings,
			func(batch []*secfundholdings.Portfolio) error {
				for _, portfolio := range batch {
					out[portfolio.Accession] = portfolio
				}

				return nil
			})).To(Succeed())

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
	})

	It("gives the same holdings as the filings' own XML", func() {
		portfolios := load(1000)

		// Neither source has the same order, and the bulk file also lists the
		// contract underneath an option, so compare without derivatives.
		securities := func(holdings []secfundholdings.Holding) []secfundholdings.Holding {
			return slices.DeleteFunc(holdings, func(holding secfundholdings.Holding) bool {
				return holding.DerivativeCategory != ""
			})
		}

		for _, filing := range filings {
			entry := secfundholdings.IndexEntry{CIK: filing.CIK, Filed: filing.Filed, Accession: filing.Accession}

			fromXML, holdings, err := secfundholdings.ParseFiling(readFile(filing.Accession+".xml"), entry)
			Expect(err).NotTo(HaveOccurred())
			Expect(fromXML).To(Equal(filing))

			holdings = securities(holdings)
			Expect(holdings).NotTo(BeEmpty())
			Expect(holdings).To(ContainElement(HaveField("ISIN", HavePrefix("US"))))
			Expect(holdings).To(ConsistOf(securities(portfolios[filing.Accession].Holdings)))
		}
	})

	It("gives the same result when it reads the file in several passes", func() {
		Expect(load(1)).To(HaveLen(2))
		Expect(load(1)[mfsAccession].Holdings).To(Equal(load(1000)[mfsAccession].Holdings))
	})

	It("keeps the latest filing for a fund and report date", func() {
		amended := filings[0]
		amended.Accession = "0001410368-26-099999"
		amended.Filed = day("2026-08-01")

		portfolios := secfundholdings.LatestPortfolios([]secfundholdings.Filing{filings[0], amended}, index)
		Expect(portfolios).To(HaveLen(1))
		Expect(portfolios[0].Accession).To(Equal(amended.Accession))
	})

	It("skips filings with impossible dates", func() {
		future, missing := filings[0], filings[0]
		future.ReportDate = day("2062-05-31")
		missing.ReportDate = time.Time{}

		Expect(secfundholdings.LatestPortfolios([]secfundholdings.Filing{future, missing}, index)).To(BeEmpty())
	})

	It("stops when the run is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := secfundholdings.ReadBulkFilings(ctx, &archive.Reader)
		Expect(err).To(MatchError(context.Canceled))
	})
})

var _ = Describe("FilesToLoad", func() {
	files := []edgar.BulkFile{{Label: "2026q1"}, {Label: "2026q2"}, {Label: "2026q3"}}

	BeforeEach(func() {
		files[0].PeriodEnd = day("2026-03-31")
		files[1].PeriodEnd = day("2026-06-30")
		files[2].PeriodEnd = day("2026-09-30")
	})

	It("selects every file on the first run", func() {
		Expect(secfundholdings.FilesToLoad(files, time.Time{})).To(Equal(files))
	})

	It("selects only the files that can hold filings since a date", func() {
		Expect(secfundholdings.FilesToLoad(files, day("2026-05-01"))).To(Equal(files[1:]))
		Expect(secfundholdings.FilesToLoad(files, day("2026-12-12"))).To(BeEmpty())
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
