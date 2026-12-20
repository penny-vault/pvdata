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
	"github.com/penny-vault/pvdata/figi"
	"github.com/penny-vault/pvdata/provider/edgar"
)

// This spec reaches live SEC EDGAR and OpenFIGI. It uses no database.
var _ = Describe("Integration", func() {
	It("reads what SPY holds and finds its largest companies by CUSIP", func() {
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
		}

		// The assets have no CUSIP, so each must be found through OpenFIGI.
		stocks := map[string]string{
			"AAPL": "BBG000B9XRY4", "MU": "BBG000C5Z1S3", "JNJ": "BBG000BMHYD1", "INTC": "BBG000C0G1D1",
		}

		var assets []*data.Asset
		for ticker, composite := range stocks {
			assets = append(assets, &data.Asset{Ticker: ticker, CompositeFigi: composite, Active: true})
		}

		// SPY reports Linde with an ISIN and no CUSIP.
		const linde = "BBG01FND0CC1"

		assets = append(assets, &data.Asset{Ticker: "LIN", CompositeFigi: linde, Active: true})

		saved := make(map[string]string)

		var sent []*data.IndexSnapshot

		run := &fetchRun{
			client: client,
			index:  NewFundIndex(funds, classes, issuers),
			send:   func(snapshot *data.IndexSnapshot) { sent = append(sent, snapshot) },
			resolver: &Resolver{
				Assets:      data.BuildAssetIndex(assets),
				LookupCUSIP: figi.LookupCUSIPs,
				LookupISIN:  figi.LookupISINs,
				SaveISINs:   func(context.Context, map[string]string) error { return nil },
				SaveCUSIPs: func(_ context.Context, figis map[string]string) error {
					for cusip, composite := range figis {
						saved[composite] = cusip
					}

					return nil
				},
			},
		}

		// A fund files once a quarter, so the last 100 days hold one filing.
		start := time.Now().UTC().AddDate(0, 0, -100).Truncate(24 * time.Hour)
		Expect(run.loadRecentFilings(ctx, start)).To(Succeed())

		Expect(sent).NotTo(BeEmpty())
		Expect(sent[0].IndexTicker).To(Equal("SPY"))
		// About 30 of its 500 stocks have no CUSIP, and are dropped because they
		// are not among the assets above.
		Expect(len(sent[0].Constituents)).To(BeNumerically(">", 460))

		held := make(map[string]string)
		for _, constituent := range sent[0].Constituents {
			held[constituent.Ticker] = constituent.CompositeFigi
		}

		for ticker, composite := range stocks {
			Expect(held).To(HaveKeyWithValue(ticker, composite))
			Expect(saved).To(HaveKey(composite))
		}

		Expect(held).To(HaveKeyWithValue("LIN", linde))
	})
})
