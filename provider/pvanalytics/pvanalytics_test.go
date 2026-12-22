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

package pvanalytics

import (
	"context"
	"fmt"
	"math"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	pvlibrary "github.com/penny-vault/pvdata/library"
	"github.com/penny-vault/pvdata/provider"
)

var missing = math.NaN()

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	Expect(err).NotTo(HaveOccurred())

	return t
}

func missingFactors() [numFactors]float64 {
	return [numFactors]float64{missing, missing, missing, missing, missing}
}

// testStock has the same value and growth reading in every factor.
func testStock(ticker, company string, marketCap, value, growth float64) stock {
	s := stock{ticker: ticker, figi: "FIGI" + ticker, company: company, cap: marketCap}
	for i := range numFactors {
		s.value[i], s.growth[i] = value, growth
	}

	return s
}

var _ = Describe("provider", func() {
	It("is registered with an Analytics dataset", func() {
		Expect(provider.Map).To(HaveKey("pv-analytics-calculator"))

		calculator := provider.Map["pv-analytics-calculator"]
		Expect(calculator.Name()).To(Equal("PV Analytics Calculator"))

		dataset := calculator.Datasets()["Analytics"]
		Expect(dataset.DataTypes).To(ConsistOf(data.DataTypes[data.AnalyticKey]))
		Expect(dataset.ConfigDescription).To(HaveKey("calculations"))
		Expect(dataset.CheckConfig(map[string]string{"calculations": "style-and-size"})).To(Succeed())
	})

	It("fails a run whose calculations setting is empty or unknown", func() {
		for _, setting := range []string{"", "momentum"} {
			out := make(chan *data.Observation, 1)
			exit := make(chan data.RunSummary, 1)

			fetchAnalytics(context.Background(),
				&pvlibrary.Subscription{Config: map[string]string{"calculations": setting}}, out, exit)

			Expect((<-exit).Status).To(Equal(data.RunFailed))
			Expect(out).To(BeEmpty())
		}
	})
})

var _ = Describe("size", func() {
	It("sets the cutoffs where the running total reaches 70% and 90%", func() {
		large, mid, err := sizeCutoffs([]stock{{cap: 50}, {cap: 20}, {cap: 15}, {cap: 5}, {cap: 5}, {cap: 5}})
		Expect(err).NotTo(HaveOccurred())
		Expect(large).To(Equal(20.0))
		Expect(mid).To(Equal(5.0))
	})

	It("refuses to score a market too small to have cutoffs", func() {
		_, _, err := sizeCutoffs([]stock{{cap: 10}})
		Expect(err).To(MatchError(errTooFewStocks))
		_, _, err = sizeCutoffs(nil)
		Expect(err).To(MatchError(errTooFewStocks))
	})

	DescribeTable("scores on a log scale",
		func(marketCap, want float64, group string) {
			score := sizeScore(marketCap, 100, 10)
			Expect(score).To(BeNumerically("~", want, 1e-9))
			Expect(sizeGroup(score)).To(Equal(group))
		},
		Entry("large cutoff", 100.0, 200.0, midGroup),
		Entry("mid cutoff", 10.0, 100.0, midGroup),
		Entry("above", 1000.0, 300.0, largeGroup),
		Entry("below", 1.0, 0.0, smallGroup),
	)
})

var _ = Describe("factor scores", func() {
	It("puts the mean at 50 and clamps beyond three standard deviations", func() {
		d := distribution{mean: 10, stdDev: 2}
		Expect(factorScore(10, d)).To(Equal(50.0))
		Expect(factorScore(13, d)).To(Equal(75.0))
		Expect(factorScore(16, d)).To(Equal(100.0))
		Expect(factorScore(100, d)).To(Equal(100.0))
		Expect(factorScore(-100, d)).To(Equal(0.0))
	})

	It("weights the mean and standard deviation by market cap", func() {
		d := weightedDistribution([]sample{{0, 3}, {4, 1}})
		Expect(d.mean).To(Equal(1.0))
		Expect(d.stdDev).To(BeNumerically("~", math.Sqrt(3), 1e-12))
	})

	It("keeps the dividend factor when most of a group pays none", func() {
		var companies []stock

		for i := range 100 {
			s := testStock(fmt.Sprintf("T%d", i), fmt.Sprintf("T%d", i), 1, float64(i%5), float64(i%7))
			s.value[dividendFactor] = 0

			if i%10 < 3 {
				s.value[dividendFactor] = 0.01 * float64(1+i%10)
			}

			companies = append(companies, s)
		}

		model := fitGroup(companies)
		Expect(model.value.factors[dividendFactor].usable()).To(BeTrue())
		Expect(model.value.factors[dividendFactor].mean).To(BeNumerically("~", 0.006, 1e-9))
	})

	It("does not mistake rounding error for a spread of values", func() {
		var in []sample
		for i := range 20 {
			in = append(in, sample{0.1, 1.1 + 0.37*float64(i)})
		}

		Expect(weightedDistribution(in).usable()).To(BeFalse())
	})

	It("drops outliers until none are left", func() {
		var in []sample
		for i := range 100 {
			in = append(in, sample{float64(i % 2), 1})
		}

		in = append(in, sample{50, 1}, sample{10000, 1})
		Expect(trimmedDistribution(in).mean).To(BeNumerically("~", 0.5, 1e-9))
	})

	Describe("combining them", func() {
		s := side{required: dividendFactor}
		for i := range numFactors {
			s.factors[i] = distribution{mean: 0, stdDev: 1}
		}

		It("gives the first factor half the weight", func() {
			score, ok := s.score([numFactors]float64{3, 0, 0, 0, 0})
			Expect(ok).To(BeTrue())
			Expect(score).To(BeNumerically("~", 75, 1e-9))
		})

		It("shares the weight equally when the first factor is missing", func() {
			score, ok := s.score([numFactors]float64{missing, 3, 0, 0, 0})
			Expect(ok).To(BeTrue())
			Expect(score).To(BeNumerically("~", 62.5, 1e-9))
		})

		It("gives no value score from a dividend yield alone", func() {
			_, ok := s.score([numFactors]float64{missing, missing, missing, missing, 3})
			Expect(ok).To(BeFalse())
		})
	})
})

var _ = Describe("scoreStocks", func() {
	// Ten companies of each size, from cheap and slow to dear and fast.
	market := func() []stock {
		var out []stock

		for group, marketCap := range map[string]float64{"L": 1000, "M": 100, "S": 10} {
			for i := range 10 {
				name := fmt.Sprintf("%s%d", group, i)
				out = append(out, testStock(name, name, marketCap+float64(i), float64(9-i), float64(i)))
			}
		}

		return out
	}

	It("orders stocks from value to growth within each size group", func() {
		result, err := scoreStocks(market())
		Expect(err).NotTo(HaveOccurred())
		Expect(result).To(HaveLen(30))

		for _, group := range []string{"L", "S"} {
			cheap, dear := result["FIGI"+group+"0"], result["FIGI"+group+"9"]
			Expect(cheap.value[styleIndex]).To(BeNumerically("<", 100))
			Expect(dear.value[styleIndex]).To(BeNumerically(">", 200))
			Expect(cheap.value[valueIndex]).To(BeNumerically(">", dear.value[valueIndex]))
			Expect(cheap.value[growthIndex]).To(BeNumerically("<", dear.value[growthIndex]))
			Expect(cheap.coverage[styleIndex]).To(Equal(1.0))
		}
	})

	It("gives both share classes the company's size and counts it once", func() {
		before, err := scoreStocks(market())
		Expect(err).NotTo(HaveOccurred())

		second := testStock("L9B", "L9", 500, 0, 9)
		after, err := scoreStocks(append(market(), second))
		Expect(err).NotTo(HaveOccurred())

		Expect(after["FIGIL9B"]).To(Equal(before["FIGIL9"]))

		// Any change to the cutoffs or averages would change other scores.
		delete(after, "FIGIL9B")
		Expect(after).To(Equal(before))
	})

	It("gives a size but no style to a stock without growth factors", func() {
		stocks := market()
		noGrowth := testStock("X", "X", 1005, 5, 0)
		noGrowth.growth = missingFactors()

		result, err := scoreStocks(append(stocks, noGrowth))
		Expect(err).NotTo(HaveOccurred())
		Expect(result["FIGIX"].coverage).To(Equal([4]float64{0, 1, 1, 0}))
	})
})

var _ = Describe("historicalGrowth", func() {
	annual := func(shares float64, totals ...float64) []report {
		var out []report

		for i, total := range totals {
			period := day("2021-12-31").AddDate(i, 0, 0)
			out = append(out, report{
				period: period, filed: period.AddDate(0, 2, 0), shares: shares,
				totals: [4]float64{total, total, total, total},
			})
		}

		return out
	}

	It("averages the annualized rates over one to four years", func() {
		growth := historicalGrowth(annual(10, 100, 110, 121, 133.1, 146.41), nil, day("2026-03-31"))
		for _, g := range growth {
			Expect(g).To(BeNumerically("~", 0.10, 1e-9))
		}
	})

	It("needs two rates", func() {
		growth := historicalGrowth(annual(10, 100, 110), nil, day("2023-03-31"))
		Expect(math.IsNaN(growth[0])).To(BeTrue())
	})

	It("skips a year that started with a loss", func() {
		growth := historicalGrowth(annual(10, -50, 100, 110, 121), nil, day("2025-03-31"))
		Expect(growth[0]).To(BeNumerically("~", 0.10, 1e-9))
	})

	It("ignores a report not yet filed on the date", func() {
		reports := annual(10, 100, 110, 121, 500)
		Expect(historicalGrowth(reports, nil, day("2025-01-31"))[0]).To(BeNumerically("~", 0.10, 1e-9))
		Expect(historicalGrowth(reports, nil, day("2025-03-31"))[0]).To(BeNumerically(">", 1))
	})

	It("ignores a company that stopped reporting", func() {
		growth := historicalGrowth(annual(10, 100, 110, 121), nil, day("2026-06-30"))
		Expect(math.IsNaN(growth[0])).To(BeTrue())
	})

	It("allows for a split whether or not old share counts were restated", func() {
		split := []corporateAction{{date: day("2024-06-10"), split: 10}}
		restated := annual(100, 100, 110, 121, 133.1)
		asReported := annual(100, 100, 110, 121, 133.1)

		for i := range 3 {
			asReported[i].shares = 10
		}

		for _, reports := range [][]report{restated, asReported} {
			Expect(historicalGrowth(reports, split, day("2025-03-31"))[0]).To(BeNumerically("~", 0.10, 1e-9))
		}
	})
})

var _ = Describe("trailingDividends", func() {
	It("sums one year on the current split basis", func() {
		actions := []corporateAction{
			{date: day("2025-11-10"), dividend: 9},
			{date: day("2026-02-10"), dividend: 4},
			{date: day("2026-06-10"), split: 4},
			{date: day("2026-08-10"), dividend: 1},
			{date: day("2026-12-10"), dividend: 9},
		}
		Expect(trailingDividends(actions, day("2026-11-30"))).To(Equal(2.0))
	})

	DescribeTable("counts four quarterly payments when ex-dates shift",
		func(dates ...string) {
			var actions []corporateAction
			for _, date := range dates {
				actions = append(actions, corporateAction{date: day(date), dividend: 1})
			}

			Expect(trailingDividends(actions, day("2024-02-29"))).To(Equal(4.0))
		},
		Entry("earlier this year", "2023-03-02", "2023-06-01", "2023-08-31", "2023-11-30", "2024-02-29"),
		Entry("later this year", "2023-02-27", "2023-05-30", "2023-08-30", "2023-11-30", "2024-03-04"),
		Entry("not at all", "2023-02-10", "2023-05-10", "2023-08-10", "2023-11-10", "2024-02-09"),
	)
})

var _ = Describe("latest", func() {
	It("keeps the newest value that is not missing", func() {
		var l latest

		l.add(day("2026-11-27"), 5)
		l.add(day("2026-11-30"), 0)
		l.add(day("2026-11-26"), 8)
		Expect(l.value).To(Equal(5.0))

		l.add(day("2026-11-30"), 3)
		Expect(l.value).To(Equal(3.0))
	})
})

var _ = Describe("newStock", func() {
	It("leaves out cash flow yield for financial companies", func() {
		q := &quote{priceToCashFlow: latest{value: 10}, pb: latest{value: 2}}

		for sector, isMissing := range map[string]bool{
			"Financial Services": true, "Finance": true, "Financials": true, "Technology": false,
		} {
			s := newStock(&data.Asset{Sector: sector, CIK: "0000320193"}, q, nil, nil, day("2026-11-30"))
			Expect(math.IsNaN(s.value[3])).To(Equal(isMissing), sector)
			Expect(s.value[1]).To(Equal(0.5))
			Expect(s.company).To(Equal("320193"))
		}
	})
})

var _ = Describe("fundOn", func() {
	fund := func(figi, listed, delisted string) *data.Asset {
		asset := &data.Asset{Ticker: "FUND", CompositeFigi: figi, Active: delisted == "", ListingDate: listed + "T00:00:00Z"}
		if delisted != "" {
			asset.DelistingDate = delisted + "T00:00:00Z"
		}

		return asset
	}

	figiOn := func(date string, funds ...*data.Asset) string {
		lib := &library{funds: map[string][]*data.Asset{"FUND": funds}}
		if found := lib.fundOn("FUND", day(date)); found != nil {
			return found.CompositeFigi
		}

		return ""
	}

	It("keeps the history of a fund that was delisted later", func() {
		closed := fund("CLOSED", "2019-06-03", "2026-12-17")

		Expect(figiOn("2019-05-31", closed)).To(BeEmpty())
		Expect(figiOn("2026-11-30", closed)).To(Equal("CLOSED"))
		Expect(figiOn("2026-12-17", closed)).To(BeEmpty())
	})

	It("counts an active fund before its listing date", func() {
		Expect(figiOn("2020-06-30", fund("ACTIVE", "2026-07-14", ""))).To(Equal("ACTIVE"))
	})

	It("gives a reused ticker to the fund listed on the date", func() {
		first, second := fund("FIRST", "2010-01-04", "2018-05-01"), fund("SECOND", "2021-03-01", "")

		for _, funds := range [][]*data.Asset{{first, second}, {second, first}} {
			Expect(figiOn("2017-12-29", funds...)).To(Equal("FIRST"))
			Expect(figiOn("2021-03-31", funds...)).To(Equal("SECOND"))
		}
	})

	It("leaves out an inactive fund without a delisting date", func() {
		unknown := fund("UNKNOWN", "2010-01-04", "")
		unknown.Active = false

		Expect(figiOn("2017-12-29", unknown)).To(BeEmpty())
	})

	It("breaks a tie the same way in any order", func() {
		older, newer := fund("A", "2010-01-04", ""), fund("B", "2010-01-04", "")
		newer.LastUpdated = day("2026-01-02")

		Expect(figiOn("2017-12-29", older, newer)).To(Equal("B"))
		Expect(figiOn("2017-12-29", newer, older)).To(Equal("B"))
	})

	It("finds nothing for an index", func() {
		Expect(figiOn("2017-12-29")).To(BeEmpty())
	})
})

var _ = Describe("scoreFunds", func() {
	stocks := map[string]scores{
		"A": {value: [4]float64{100, 300, 60, 40}, coverage: [4]float64{1, 1, 1, 1}},
		"B": {value: [4]float64{200, 100, 40, 60}, coverage: [4]float64{1, 1, 1, 1}},
		"C": {value: [4]float64{0, 200, 0, 0}, coverage: [4]float64{0, 1, 0, 0}},
	}

	It("averages the scored positions and reports how much was scored", func() {
		fund := &portfolio{figis: []string{"F1", "F2"}, positions: []position{{"A", 0.3}, {"B", 0.1}, {"C", 0.1}, {"bond", 0.5}}}
		result := scoreFunds([]*portfolio{fund}, stocks)

		Expect(result["F1"].value[styleIndex]).To(BeNumerically("~", 125, 1e-9))
		Expect(result["F1"].coverage[styleIndex]).To(BeNumerically("~", 0.4, 1e-9))
		Expect(result["F1"].value[sizeIndex]).To(BeNumerically("~", 240, 1e-9))
		Expect(result["F1"].coverage[sizeIndex]).To(BeNumerically("~", 0.5, 1e-9))
		Expect(result["F2"]).To(Equal(result["F1"]))
	})

	It("counts a fund it holds for the share of that fund that is scored", func() {
		inner := &portfolio{figis: []string{"IN"}, positions: []position{{"A", 0.5}}}
		outer := &portfolio{figis: []string{"OUT"}, positions: []position{{"IN", 0.8}, {"B", 0.2}}}
		result := scoreFunds([]*portfolio{outer, inner}, stocks)

		// 0.8 x 0.5 of A at 100, and 0.2 of B at 200.
		Expect(result["OUT"].coverage[styleIndex]).To(BeNumerically("~", 0.6, 1e-9))
		Expect(result["OUT"].value[styleIndex]).To(BeNumerically("~", 80.0/0.6, 1e-9))
	})

	It("gives the same result every time when two funds hold each other", func() {
		one := &portfolio{figis: []string{"ONE"}, positions: []position{{"TWO", 0.5}, {"A", 0.5}}}
		two := &portfolio{figis: []string{"TWO"}, positions: []position{{"ONE", 0.5}, {"B", 0.5}}}
		first := scoreFunds([]*portfolio{one, two}, stocks)
		Expect(first).To(HaveLen(2))

		for range 50 {
			Expect(scoreFunds([]*portfolio{one, two}, stocks)).To(Equal(first))
		}
	})
})

var _ = Describe("datesToScore", func() {
	// The last day of July to November.
	var available []time.Time
	for month := time.August; month <= time.December; month++ {
		available = append(available, time.Date(2026, month, 0, 0, 0, 0, 0, time.UTC))
	}

	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	stored := map[time.Time]bool{available[0]: true, available[2]: true, available[3]: true, available[4]: true}

	It("selects what is not stored, including a gap, and the two latest", func() {
		Expect(datesToScore(available, stored, time.Time{}, now)).To(
			Equal([]time.Time{available[1], available[3], available[4]}))
	})

	It("adds everything a lookback covers, its first day included", func() {
		Expect(datesToScore(available, stored, available[2], now)).To(Equal(available[1:]))
	})

	It("stops before the end date", func() {
		Expect(datesToScore(available, stored, available[0], available[3])).To(Equal(available[:3]))
	})

	It("never goes back before 2008, even when a lookback does", func() {
		old := []time.Time{day("2007-11-30"), day("2007-12-31"), day("2008-01-31"), day("2008-02-29")}
		Expect(datesToScore(old, nil, old[0], now)).To(Equal(old[2:]))
	})
})

var _ = Describe("newSnapshot", func() {
	It("leaves out missing scores and lists each FIGI once", func() {
		sized := scores{value: [4]float64{0, 120, 0, 0}, coverage: [4]float64{0, 1, 0, 0}}
		fund := &portfolio{tickers: []string{"VTI", "VTI"}, figis: []string{"F", "F"}}

		snapshot := newSnapshot(day("2026-11-30"), []stock{{ticker: "X", figi: "S"}}, map[string]scores{"S": sized},
			[]*portfolio{fund}, map[string]scores{"F": sized})

		Expect(snapshot.Series).To(ConsistOf(data.StyleScore, data.SizeScore, data.ValueScore, data.GrowthScore))
		Expect(snapshot.Analytics).To(Equal([]data.Analytic{
			{Ticker: "VTI", CompositeFigi: "F", Series: data.SizeScore, Value: 120, Coverage: 1},
			{Ticker: "X", CompositeFigi: "S", Series: data.SizeScore, Value: 120, Coverage: 1},
		}))
	})
})
