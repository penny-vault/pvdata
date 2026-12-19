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

package secfundholdings

import (
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/edgar"
)

// This spec reaches live SEC EDGAR. It uses no database.
var _ = Describe("Integration", func() {
	It("reads the filings SPY and QQQ made since the newest bulk file", func() {
		ctx := context.Background()
		client := edgar.NewClient("pvdata/1.0 integration-test@example.com", "")

		body, err := client.Get(ctx, edgar.FundTickersURL)
		Expect(err).NotTo(HaveOccurred())

		classes, err := edgar.ParseFundClasses(body)
		Expect(err).NotTo(HaveOccurred())

		body, err = client.Get(ctx, edgar.IssuerTickerURL)
		Expect(err).NotTo(HaveOccurred())

		issuers, err := edgar.ParseIssuerCIKs(body)
		Expect(err).NotTo(HaveOccurred())

		funds := map[string]*data.Asset{
			"SPY": {Ticker: "SPY", CompositeFigi: "TESTSPY", AssetType: data.ETF, Active: true},
			"QQQ": {Ticker: "QQQ", CompositeFigi: "TESTQQQ", AssetType: data.ETF, Active: true},
		}

		sent := make(map[string]*data.FundPortfolio)
		run := &fetchRun{
			client:    client,
			fetchedAt: time.Now(),
			funds:     funds,
			index:     NewFundIndex(funds, classes, issuers),
			filtered:  true,
			loads:     make(map[string]bool),
			stored:    make(map[portfolioKey]storedFiling),
			send:      func(portfolio *data.FundPortfolio) { sent[portfolio.Tickers[0]] = portfolio },
		}

		// Each fund files once a quarter, so the last 100 days hold one.
		start := time.Now().UTC().AddDate(0, 0, -100).Truncate(24 * time.Hour)
		Expect(run.loadRecentFilings(ctx, start)).To(Succeed())

		Expect(sent).To(HaveKey("SPY"))
		Expect(len(sent["SPY"].Holdings)).To(BeNumerically(">", 490))
		Expect(sent).To(HaveKey("QQQ"))
		Expect(len(sent["QQQ"].Holdings)).To(BeNumerically(">", 95))

		// A second read finds nothing new.
		read := run.filings
		Expect(run.loadRecentFilings(ctx, start)).To(Succeed())
		Expect(run.filings).To(Equal(read))
	})
})
