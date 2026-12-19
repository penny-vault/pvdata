//go:build integration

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

package fundfee

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/edgar"
)

// These specs reach live SEC EDGAR. They use no database.
var _ = Describe("Integration", Ordered, func() {
	var (
		ctx  context.Context
		run  *fetchRun
		sent []data.FundFee
	)

	BeforeAll(func() {
		ctx = context.Background()
		run = &fetchRun{
			client:         edgar.NewClient("pvdata/1.0 integration-test@example.com", ""),
			fetchedAt:      time.Now(),
			found:          make(map[string]string),
			storedTrustAcc: make(map[string]bool),
			emit:           func(fee data.FundFee) { sent = append(sent, fee) },
		}

		body, err := run.client.Get(ctx, edgar.FundTickersURL)
		Expect(err).NotTo(HaveOccurred())

		run.classes, err = edgar.ParseFundClasses(body)
		Expect(err).NotTo(HaveOccurred())
	})

	BeforeEach(func() {
		sent = nil
	})

	It("finds VTI, VOO, VFIAX and BND in the 2026q2 data set", func() {
		page, err := run.client.Get(ctx, DataSetsPageURL)
		Expect(err).NotTo(HaveOccurred())

		var file edgar.BulkFile

		for _, f := range edgar.ParseBulkFileList(page, edgar.Host, bulkFileSuffix) {
			if f.Label == "2026q2" {
				file = f
			}
		}

		Expect(file.URL).NotTo(BeEmpty())

		fees, err := run.loadBulkFile(ctx, file)
		Expect(err).NotTo(HaveOccurred())

		funds := map[string]*data.Asset{}
		for _, ticker := range []string{"VTI", "VOO", "VFIAX", "BND"} {
			funds[ticker] = &data.Asset{Ticker: ticker, CompositeFigi: "TEST" + ticker, AssetType: data.ETF, Active: true}
		}

		fundFees, _ := ProspectusFundFees(fees, run.classes, funds, run.fetchedAt)

		got := map[string]float64{}
		for _, fee := range fundFees {
			got[fee.Ticker] = fee.NetExpenseRatio
		}

		Expect(got).To(HaveKeyWithValue("VTI", 0.0003))
		Expect(got).To(HaveKeyWithValue("VOO", 0.0003))
		Expect(got).To(HaveKeyWithValue("VFIAX", 0.0004))
		Expect(got).To(HaveKeyWithValue("BND", 0.0003))
	})

	It("reads GLD's and IAU's expense ratios from companyfacts", func() {
		for ticker, cik := range map[string]int{"GLD": 1222333, "IAU": 1278680} {
			body, err := run.client.Get(ctx, fmt.Sprintf("%sCIK%010d.json", CompanyFactsURL, cik))
			Expect(err).NotTo(HaveOccurred())

			facts, err := ParseCompanyFacts(body)
			Expect(err).NotTo(HaveOccurred())

			fees := TrustFundFees(facts, ticker, "TEST"+ticker, run.fetchedAt)
			Expect(fees).NotTo(BeEmpty(), ticker)
			Expect(fees[len(fees)-1].NetExpenseRatio).To(BeNumerically(">", 0), ticker)
		}
	})

	It("reads PDI's closed-end fund fee table from companyfacts", func() {
		pdi := &data.Asset{Ticker: "PDI", Name: "PIMCO Dynamic Income Fund", CompositeFigi: "TESTPDI", AssetType: data.CEF, Active: true}

		found, err := run.companyFactsFees(ctx, pdi, 1510599)
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(sent).NotTo(BeEmpty())
		Expect(sent[len(sent)-1].InterestExpenseRatio).NotTo(BeNil())
	})

	It("reads SPY's history from its prospectuses", func() {
		spy := &data.Asset{Ticker: "SPY", Name: "State Street SPDR S&P 500 ETF Trust", CompositeFigi: "TESTSPY", AssetType: data.ETF, Active: true}

		Expect(run.unitTrustFees(ctx, spy, 884394)).To(Succeed())
		Expect(len(sent)).To(BeNumerically(">=", 20))
		Expect(sent[0].NetExpenseRatio).To(BeNumerically("~", 0.000945, 1e-12))
		Expect(sent[0].SourceForm).To(Equal("485BPOS"))

		for _, fee := range sent {
			GinkgoWriter.Printf("%s %s %.4f%%\n", fee.EffectiveDate.Format(time.DateOnly), fee.SourceAccession, fee.NetExpenseRatio*100)
		}
	})
})
