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
	"context"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/secfundholdings"
)

var _ = Describe("Resolver", func() {
	const (
		appleCUSIP   = "037833100"
		exxonCUSIP   = "30231G102"
		foreignCUSIP = "G54950103"
		unknownCUSIP = "594918104"
		appleISIN    = "US0378331005"
		chubbISIN    = "CH0044328745"
		toyotaISIN   = "JP3633400001"
	)

	var (
		resolver   *secfundholdings.Resolver
		asked      [][]string
		askedISINs [][]string
		saved      map[string]string
		savedISINs []map[string]string
	)

	BeforeEach(func() {
		apple := asset("AAPL", data.CommonStock)
		apple.CUSIP = []string{appleCUSIP}

		asked, askedISINs, saved, savedISINs = nil, nil, nil, nil
		resolver = &secfundholdings.Resolver{
			Assets: data.BuildAssetIndex([]*data.Asset{
				apple, asset("XOM", data.CommonStock), asset("CB", data.CommonStock),
			}),
			LookupISIN: func(_ context.Context, isins []string) (map[string]string, error) {
				askedISINs = append(askedISINs, isins)

				return map[string]string{chubbISIN: "TESTCB", toyotaISIN: "NOTINLIBRARY"}, nil
			},
			SaveISINs: func(_ context.Context, figis map[string]string) error {
				savedISINs = append(savedISINs, figis)

				return nil
			},
			LookupCUSIP: func(_ context.Context, cusips []string) (map[string]string, error) {
				asked = append(asked, cusips)

				return map[string]string{exxonCUSIP: "TESTXOM", foreignCUSIP: "NOTINLIBRARY"}, nil
			},
			SaveCUSIPs: func(_ context.Context, figis map[string]string) error {
				saved = figis

				return nil
			},
		}
	})

	resolve := func(holdings ...secfundholdings.Holding) []secfundholdings.Holding {
		portfolio := &secfundholdings.Portfolio{Holdings: holdings}
		Expect(resolver.Resolve(context.Background(), portfolio)).To(Succeed())

		return portfolio.Holdings
	}

	It("uses the asset with the CUSIP without asking OpenFIGI", func() {
		held := resolve(secfundholdings.Holding{CUSIP: appleCUSIP})
		Expect(held).To(HaveLen(1))
		Expect(held[0].CompositeFigi).To(Equal("TESTAAPL"))
		Expect(held[0].Ticker).To(Equal("AAPL"))
		Expect(asked).To(BeEmpty())
	})

	It("asks OpenFIGI, matches the asset by FIGI and saves the CUSIP on it", func() {
		held := resolve(secfundholdings.Holding{CUSIP: exxonCUSIP})
		Expect(held[0].CompositeFigi).To(Equal("TESTXOM"))
		Expect(held[0].Ticker).To(Equal("XOM"))
		Expect(saved).To(Equal(map[string]string{exxonCUSIP: "TESTXOM"}))
	})

	It("keeps a security outside the library without saving its CUSIP", func() {
		held := resolve(secfundholdings.Holding{CUSIP: foreignCUSIP})
		Expect(held[0].CompositeFigi).To(Equal("NOTINLIBRARY"))
		Expect(held[0].Ticker).To(BeEmpty())
		Expect(saved).To(BeNil())
	})

	It("finds a holding without a CUSIP by ISIN, and saves the ISIN once", func() {
		for range 2 {
			held := resolve(secfundholdings.Holding{ISIN: chubbISIN})
			Expect(held).To(HaveLen(1))
			Expect(held[0].CompositeFigi).To(Equal("TESTCB"))
			Expect(held[0].Ticker).To(Equal("CB"))
		}

		Expect(askedISINs).To(Equal([][]string{{chubbISIN}}))
		Expect(savedISINs).To(Equal([]map[string]string{{chubbISIN: "TESTCB"}}))
		Expect(asked).To(BeEmpty())
	})

	It("uses the asset with the ISIN without asking OpenFIGI", func() {
		chubb := asset("CB", data.CommonStock)
		chubb.ISIN = []string{chubbISIN}
		resolver.Assets = data.BuildAssetIndex([]*data.Asset{chubb})

		Expect(resolve(secfundholdings.Holding{ISIN: chubbISIN})[0].Ticker).To(Equal("CB"))
		Expect(askedISINs).To(BeEmpty())
		Expect(savedISINs).To(BeEmpty())
	})

	It("drops a holding found only by ISIN that is not a library asset", func() {
		Expect(resolve(secfundholdings.Holding{ISIN: toyotaISIN})).To(BeEmpty())
		Expect(savedISINs).To(BeEmpty())
	})

	It("saves the ISIN of a holding found by CUSIP only when it contains the CUSIP", func() {
		resolve(
			secfundholdings.Holding{CUSIP: appleCUSIP, ISIN: appleISIN},
			secfundholdings.Holding{CUSIP: exxonCUSIP, ISIN: chubbISIN},
			secfundholdings.Holding{CUSIP: foreignCUSIP, ISIN: "KYG549501032"},
		)
		Expect(savedISINs).To(Equal([]map[string]string{{appleISIN: "TESTAAPL"}}))
		Expect(askedISINs).To(BeEmpty())
	})

	It("drops holdings that have no FIGI", func() {
		Expect(resolve(secfundholdings.Holding{CUSIP: unknownCUSIP}, secfundholdings.Holding{})).To(BeEmpty())
	})

	It("drops derivatives and debt, but not an asset filed as debt", func() {
		Expect(resolve(
			secfundholdings.Holding{CUSIP: appleCUSIP, DerivativeCategory: "OPT"},
			secfundholdings.Holding{CUSIP: exxonCUSIP, AssetCategory: "DBT"},
			secfundholdings.Holding{CUSIP: exxonCUSIP, AssetCategory: "LON"},
			secfundholdings.Holding{CUSIP: exxonCUSIP, AssetCategory: "ABS-MBS"},
		)).To(BeEmpty())
		Expect(asked).To(BeEmpty())
		Expect(resolve(secfundholdings.Holding{CUSIP: appleCUSIP, AssetCategory: "DBT"})).To(HaveLen(1))
	})

	It("asks about each CUSIP only once", func() {
		resolve(secfundholdings.Holding{CUSIP: unknownCUSIP}, secfundholdings.Holding{CUSIP: unknownCUSIP})
		resolve(secfundholdings.Holding{CUSIP: unknownCUSIP})
		Expect(asked).To(Equal([][]string{{unknownCUSIP}}))
	})

	It("fails when OpenFIGI does", func() {
		resolver.LookupCUSIP = func(context.Context, []string) (map[string]string, error) {
			return nil, errors.New("down")
		}

		portfolio := &secfundholdings.Portfolio{Holdings: []secfundholdings.Holding{{CUSIP: exxonCUSIP}}}
		Expect(resolver.Resolve(context.Background(), portfolio)).NotTo(Succeed())
	})
})

var _ = Describe("Portfolio", func() {
	It("gives every share class a snapshot, with the positions in a security added up", func() {
		portfolio := &secfundholdings.Portfolio{
			Fund:       &secfundholdings.Fund{Assets: []*data.Asset{asset("VTI", data.ETF), asset("VTSAX", data.MutualFund)}},
			ReportDate: day("2026-06-30"),
			Holdings: []secfundholdings.Holding{
				{CompositeFigi: "F1", Ticker: "AAPL", Weight: 0.02},
				{CompositeFigi: "F2", Weight: -0.01},
				{CompositeFigi: "F3", Ticker: "MSFT", Weight: 0.05},
				{CompositeFigi: "F1", Ticker: "AAPL", Weight: 0.04},
			},
		}

		snapshots := portfolio.Snapshots()
		Expect(snapshots).To(HaveLen(2))
		Expect(snapshots[0].IndexTicker).To(Equal("VTI"))
		Expect(snapshots[1].IndexTicker).To(Equal("VTSAX"))
		Expect(snapshots[1].SnapshotDate).To(Equal(day("2026-06-30")))

		held := snapshots[0].Constituents
		Expect(held).To(HaveLen(3))
		Expect(held[0].Ticker).To(Equal("AAPL"))
		Expect(held[0].Weight).To(BeNumerically("~", 0.06, 1e-12))
		Expect(held[1].CompositeFigi).To(Equal("F3"))
		Expect(held[2].Weight).To(Equal(-0.01))
	})
})
