// Copyright 2026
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

package massive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
)

func day(value string) time.Time {
	parsed, err := time.Parse(time.DateOnly, value)
	Expect(err).NotTo(HaveOccurred())

	return parsed
}

var _ = Describe("listingReview", func() {
	var (
		review *listingReview
		trades map[string]lastTrade
		asked  []string
		ends   map[string]time.Time
		figis  map[string]string
	)

	active := func(ticker, composite string) *data.Asset {
		asset := &data.Asset{Ticker: ticker, CompositeFigi: composite, Active: true}
		review.assets = append(review.assets, asset)

		return asset
	}

	inactive := func(ticker, composite, delisted string) {
		review.assets = append(review.assets, &data.Asset{Ticker: ticker, CompositeFigi: composite, DelistingDate: delisted})
	}

	onMassive := func(ticker, reported, resolved string) {
		review.massive[ticker] = tickerListing{reportedFigi: reported, resolvedFigi: resolved}
	}

	onNasdaq := func(ticker string) {
		review.directory[ticker] = data.NYSEExchange
	}

	run := func() *listingChanges {
		changes, err := review.run(context.Background())
		Expect(err).NotTo(HaveOccurred())

		return changes
	}

	BeforeEach(func() {
		trades = map[string]lastTrade{}
		asked = nil
		ends = map[string]time.Time{}
		figis = map[string]string{}
		review = &listingReview{
			missingSince: map[string]time.Time{},
			massive:      map[string]tickerListing{},
			directory:    map[string]data.Exchange{},
			today:        day("2026-12-18"),
			lastTrade: func(_ context.Context, ticker string) (lastTrade, error) {
				asked = append(asked, ticker)

				return trades[ticker], nil
			},
			endDates: func(context.Context, []*data.Asset) (map[string]time.Time, error) {
				return ends, nil
			},
			lookupFigis: func([]string) map[string]string { return figis },
		}
	})

	Describe("active assets", func() {
		It("keeps a stock on both lists even when its FIGI could not be resolved", func() {
			active("RCL", "BBG000BB5792")
			onMassive("RCL", "", "")
			onNasdaq("RCL")

			Expect(run()).To(Equal(&listingChanges{}))
			Expect(asked).To(BeEmpty())
		})

		It("keeps a stock on one list that still trades", func() {
			active("MKTX", "BBG000BJBZ23")
			onNasdaq("MKTX")
			trades["MKTX"] = lastTrade{Day: day("2026-12-17"), Recent: true}

			Expect(run()).To(Equal(&listingChanges{}))
		})

		It("misses a stock on one list that stopped trading", func() {
			active("NTZ", "BBG000BBNFX4")
			onMassive("NTZ", "BBG000BBNFX4", "BBG000BBNFX4")
			trades["NTZ"] = lastTrade{Day: day("2026-08-25")}

			changes := run()
			Expect(tickersOf(changes.missed)).To(Equal([]string{"NTZ"}))
			Expect(changes.ended).To(BeEmpty())
		})

		It("misses a stock on neither list although it trades over the counter", func() {
			active("STEM", "BBG00RJW0RY4")
			trades["STEM"] = lastTrade{Day: day("2026-12-17"), Recent: true}

			Expect(tickersOf(run().missed)).To(Equal([]string{"STEM"}))
			Expect(asked).To(BeEmpty())
		})

		It("changes nothing when Tiingo's vote decides and Tiingo has no answer", func() {
			asset := active("NTZ", "BBG000BBNFX4")
			onMassive("NTZ", "BBG000BBNFX4", "BBG000BBNFX4")
			review.missingSince[asset.ID()] = day("2026-11-01")
			review.lastTrade = func(context.Context, string) (lastTrade, error) {
				return lastTrade{}, errors.New("timeout")
			}

			Expect(run()).To(Equal(&listingChanges{}))
		})

		It("ends a missing stock at once when Massive has its end date", func() {
			asset := active("FULC", "BBG00LJXWQL4")
			ends[asset.ID()] = day("2026-12-15")

			changes := run()
			Expect(changes.ended).To(HaveLen(1))
			Expect(changes.ended[0].Active).To(BeFalse())
			Expect(changes.ended[0].DelistingDate).To(Equal("2026-12-15"))
			Expect(asset.Active).To(BeTrue(), "the input must not change")
		})

		It("waits 14 days from the first night it was missed", func() {
			asset := active("GONE", "BBG000000001")

			review.missingSince[asset.ID()] = day("2026-12-05")
			Expect(run()).To(Equal(&listingChanges{}))

			review.missingSince[asset.ID()] = day("2026-12-04")
			Expect(tickersOf(run().ended)).To(Equal([]string{"GONE"}))
		})

		DescribeTable("estimates the end date",
			func(trade lastTrade, expected string) {
				asset := active("GONE", "BBG000000001")
				review.missingSince[asset.ID()] = day("2026-12-04")
				trades["GONE"] = trade

				Expect(run().ended[0].DelistingDate).To(Equal(expected))
			},
			Entry("day after the last trade", lastTrade{Day: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, "2026-12-02"),
			Entry("first missed when it trades over the counter", lastTrade{Day: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), Recent: true}, "2026-12-04"),
			Entry("first missed when it has no trades", lastTrade{}, "2026-12-04"),
		)

		It("starts over when a missed stock is listed again", func() {
			asset := active("BACK", "BBG000000002")
			onMassive("BACK", "BBG000000002", "BBG000000002")
			onNasdaq("BACK")

			review.missingSince[asset.ID()] = day("2026-12-01")

			changes := run()
			Expect(tickersOf(changes.found)).To(Equal([]string{"BACK"}))
			Expect(changes.ended).To(BeEmpty())
		})

		It("ends the old security when its ticker has another FIGI", func() {
			asset := active("XOM", "BBG000GZQ728")
			onMassive("XOM", "BBG023CY9MM1", "BBG023CY9MM1")
			onNasdaq("XOM")

			Expect(tickersOf(run().missed)).To(Equal([]string{"XOM"}))

			review.missingSince[asset.ID()] = day("2026-12-04")
			trades["XOM"] = lastTrade{Day: day("2026-12-17"), Recent: true}
			Expect(run().ended[0].DelistingDate).To(Equal("2026-12-04"))
		})

		It("refuses to end assets when far too many are missing", func() {
			for idx := range maxMissingAssets + 1 {
				active(fmt.Sprintf("T%d", idx), fmt.Sprintf("BBG%09d", idx))
			}

			_, err := review.run(context.Background())
			Expect(err).To(MatchError(ErrTooManyMissing))
		})
	})

	Describe("inactive assets", func() {
		It("makes a stock active again when OpenFIGI gives its FIGI", func() {
			inactive("RCL", "BBG000BB5792", "2026-08-28")
			onMassive("RCL", "", "BBG000BB5792")
			onNasdaq("RCL")

			figis["RCL"] = "BBG000BB5792"

			changes := run()
			Expect(changes.returned).To(HaveLen(1))
			Expect(changes.returned[0].Active).To(BeTrue())
			Expect(changes.returned[0].DelistingDate).To(BeEmpty())
		})

		It("leaves an older company with the same ticker inactive", func() {
			inactive("PORT", "BBG013SVSHG8", "2024-03-22")
			onMassive("PORT", "", "BBG013SVSHG8")
			onNasdaq("PORT")

			figis["PORT"] = "BBG025N3TGS7"

			Expect(run().returned).To(BeEmpty())
		})

		It("leaves an asset inactive when nothing identifies the security", func() {
			inactive("DTSS", "BBG000000003", "2024-03-22")
			onMassive("DTSS", "", "BBG000000003")
			onNasdaq("DTSS")

			Expect(run().returned).To(BeEmpty())
		})

		It("leaves a stock inactive with only one vote", func() {
			inactive("NTZ", "BBG000BBNFX4", "2026-08-27")
			onMassive("NTZ", "BBG000BBNFX4", "BBG000BBNFX4")

			trades["NTZ"] = lastTrade{Day: day("2026-08-25")}

			Expect(run().returned).To(BeEmpty())
		})

		It("does not touch old rows of a ticker that has an active asset", func() {
			inactive("NG", "BBG000D25424", "")
			active("NG", "BBG026NQCB94")
			onMassive("NG", "BBG026NQCB94", "BBG026NQCB94")
			onNasdaq("NG")

			Expect(run()).To(Equal(&listingChanges{}))
		})
	})
})

var _ = Describe("refreshing assets", func() {
	It("leaves out assets that are inactive, so a refresh cannot make them active", func() {
		stored := func(ticker string, active bool) *data.Asset {
			return &data.Asset{Ticker: ticker, CompositeFigi: "BBG" + ticker, Active: active}
		}
		walked := stored("WALK", false)
		walked.ValidFor = day("2026-12-10")

		assets := []*data.Asset{stored("KEEP", true), stored("ENDED", true), stored("OLD", false), stored("BACK", false), walked}
		inactive := inactiveAfter(assets, &listingChanges{
			ended:    []*data.Asset{stored("ENDED", false)},
			returned: []*data.Asset{stored("BACK", true)},
		})

		Expect(tickersOf(withoutInactive(assets, inactive))).To(Equal([]string{"KEEP", "BACK", "WALK"}))
	})
})

var _ = Describe("endDate", func() {
	asset := &data.Asset{Ticker: "OMH", CompositeFigi: "BBG01BWV1TD1", CIK: "0001", ListingDate: "2023-03-21T00:00:00Z"}

	DescribeTable("matches the record to the asset",
		func(record massiveStock, matches bool) {
			_, ok := endDate(asset, &record)
			Expect(ok).To(Equal(matches))
		},
		Entry("same FIGI", massiveStock{CompositeFIGI: "BBG01BWV1TD1", DelistDate: "2026-12-08T00:00:00Z"}, true),
		Entry("no FIGI, same CIK", massiveStock{CIK: "0001", DelistDate: "2026-12-08T00:00:00Z"}, true),
		Entry("no FIGI, other CIK", massiveStock{CIK: "0002", DelistDate: "2026-12-08T00:00:00Z"}, false),
		Entry("no FIGI and no CIK", massiveStock{DelistDate: "2026-12-08T00:00:00Z"}, true),
		Entry("other FIGI, same CIK", massiveStock{CompositeFIGI: "BBG000000009", CIK: "0001", DelistDate: "2026-12-08T00:00:00Z"}, true),
		Entry("other FIGI, no CIK", massiveStock{CompositeFIGI: "BBG000000009", DelistDate: "2026-12-08T00:00:00Z"}, false),
		Entry("ended before the asset was listed", massiveStock{CIK: "0001", DelistDate: "2019-12-08T00:00:00Z"}, false),
		Entry("no end date", massiveStock{CompositeFIGI: "BBG01BWV1TD1"}, false),
	)
})

var _ = Describe("Nasdaq symbol directory", func() {
	const created = "File Creation Time: 1218202618:01|||||||"

	now := time.Date(2026, 12, 21, 9, 20, 0, 0, time.UTC)
	nasdaqFile := nasdaqDirectoryFile{name: "nasdaqlisted.txt", symbolColumn: "Symbol", minSymbols: 1}
	otherFile := nasdaqDirectoryFile{name: "otherlisted.txt", symbolColumn: "ACT Symbol", minSymbols: 1}

	nasdaqBody := strings.Join([]string{
		"Symbol|Security Name|Market Category|Test Issue|Financial Status|Round Lot Size|ETF|NextShares",
		"AAPL|Apple Inc. - Common Stock|Q|N|N|40|N|N",
		"ZVZZT|NASDAQ TEST STOCK|G|Y|N|100|N|N",
		created,
	}, "\r\n")
	otherBody := strings.Join([]string{
		"ACT Symbol|Security Name|Exchange|CQS Symbol|ETF|Round Lot Size|Test Issue|NASDAQ Symbol",
		"BRK.B|Berkshire Hathaway Inc. New Common Stock|N|BRK.B|N|40|N|BRK.B",
		"ET|Energy Transfer LP Common Units|F|ET|N|100|N|ET",
		"SPY|State Street SPDR S&P 500 ETF Trust|P|SPY|Y|40|N|SPY",
		"File Creation Time: 1218202618:01||||||",
	}, "\r\n")

	It("reads both files, with our ticker format and no test symbols", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "nasdaqlisted.txt") {
				fmt.Fprint(w, nasdaqBody)
			} else {
				fmt.Fprint(w, otherBody)
			}
		}))
		defer server.Close()

		directory, err := fetchNasdaqDirectory(context.Background(), server.URL+"/", []nasdaqDirectoryFile{nasdaqFile, otherFile}, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(directory).To(Equal(map[string]data.Exchange{
			"AAPL":  data.NasdaqExchange,
			"BRK/B": data.NYSEExchange,
			"ET":    data.TexasExchange,
			"SPY":   data.ARCAExchange,
		}))
	})

	DescribeTable("refuses a file it cannot rely on",
		func(body string, at time.Time, minSymbols int) {
			file := nasdaqFile
			file.minSymbols = minSymbols

			_, err := parseNasdaqDirectory(body, file, at)
			Expect(err).To(MatchError(ErrNasdaqDirectory))
		},
		Entry("too old", nasdaqBody, now.AddDate(0, 0, 7), 1),
		Entry("too small", nasdaqBody, now, 100),
		Entry("cut off", strings.TrimSuffix(nasdaqBody, created), now, 1),
		Entry("not a directory", "<html></html>", now, 1),
		Entry("empty", "", now, 1),
	)
})

var _ = Describe("tiingoTrades", func() {
	var (
		server   *httptest.Server
		requests []string
	)

	prices := func(volumes map[string]int) string {
		out := make([]string, 0, len(volumes))

		for _, date := range []string{"2026-12-10", "2026-12-11", "2026-12-14", "2026-12-15", "2026-12-16", "2026-12-17"} {
			if volume, ok := volumes[date]; ok {
				out = append(out, fmt.Sprintf(`{"date":"%sT00:00:00.000Z","volume":%d}`, date, volume))
			}
		}

		return "[" + strings.Join(out, ",") + "]"
	}

	BeforeEach(func() {
		requests = nil
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.URL.Path)

			w.Header().Set("Content-Type", "application/json")

			switch r.URL.Path {
			case "/tiingo/daily/SPY/prices":
				fmt.Fprint(w, prices(map[string]int{"2026-12-10": 1, "2026-12-11": 1, "2026-12-14": 1, "2026-12-15": 1, "2026-12-16": 1, "2026-12-17": 1}))
			case "/tiingo/daily/BRK-B/prices":
				fmt.Fprint(w, prices(map[string]int{"2026-12-10": 5, "2026-12-11": 5, "2026-12-17": 0}))
			case "/tiingo/daily/OLD/prices":
				fmt.Fprint(w, prices(map[string]int{"2026-12-10": 5, "2026-12-16": 0, "2026-12-17": 0}))
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		DeferCleanup(server.Close)
	})

	It("counts a trade in the last five trading days, and ignores days without volume", func() {
		tiingo := newTiingoTrades(server.URL, "key", day("2026-12-18"))

		trade, err := tiingo.LastTrade(context.Background(), "BRK/B")
		Expect(err).NotTo(HaveOccurred())
		Expect(trade).To(Equal(lastTrade{Day: day("2026-12-11"), Recent: true}))

		trade, err = tiingo.LastTrade(context.Background(), "OLD")
		Expect(err).NotTo(HaveOccurred())
		Expect(trade).To(Equal(lastTrade{Day: day("2026-12-10")}))
	})

	It("answers for a ticker Tiingo does not have, and asks only once", func() {
		tiingo := newTiingoTrades(server.URL, "key", day("2026-12-18"))

		for range 2 {
			trade, err := tiingo.LastTrade(context.Background(), "NONE")
			Expect(err).NotTo(HaveOccurred())
			Expect(trade).To(Equal(lastTrade{}))
		}

		Expect(requests).To(HaveLen(2))
	})

	It("fails when its prices are out of date, or there is no subscription", func() {
		_, err := newTiingoTrades(server.URL, "key", day("2026-12-28")).LastTrade(context.Background(), "OLD")
		Expect(err).To(MatchError(ErrTiingoUnavailable))

		_, err = newTiingoTrades(server.URL, "", day("2026-12-18")).LastTrade(context.Background(), "OLD")
		Expect(err).To(MatchError(ErrTiingoUnavailable))
	})
})

var _ = Describe("tiingoAPIKey", func() {
	subscription := func(provider, dataset, key string) *library.Subscription {
		return &library.Subscription{Provider: provider, Dataset: dataset, Config: map[string]string{"apiKey": key}}
	}

	It("uses the key of a price subscription, not that of the ticker list", func() {
		Expect(tiingoAPIKey([]*library.Subscription{
			subscription("massive", "EOD", "massive"),
			subscription("tiingo", "Stock Tickers", "unused"),
			subscription("tiingo", "EOD", "prices"),
		})).To(Equal("prices"))
	})

	It("returns nothing without a price subscription", func() {
		Expect(tiingoAPIKey([]*library.Subscription{subscription("tiingo", "Stock Tickers", "unused")})).To(BeEmpty())
	})
})
