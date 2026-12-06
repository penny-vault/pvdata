package provider

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
)

var _ = Describe("StitchEodSources", func() {
	day := func(d int) time.Time { return time.Date(2026, 4, d, 0, 0, 0, 0, time.UTC) }
	row := func(d int, closeVal, dividend float64) SourcedEodRow {
		return SourcedEodRow{EventDate: day(d), EodRow: EodRow{Close: closeVal, Dividend: dividend, SplitFactor: 1.0}}
	}

	boundary := day(24)
	sources := []data.ViewSource{
		{TableName: "legacy", UntilDate: &boundary},
		{TableName: "tiingo", FromDate: &boundary},
	}

	It("keeps only rows inside each source's window and orders them newest first", func() {
		rowsByTable := map[string][]SourcedEodRow{
			// legacy carries a row on the boundary date that the view hides
			"legacy": {row(22, 110.31, 0), row(23, 110.32, 0), row(24, 110.35, 0)},
			// tiingo starts before the boundary; those rows are hidden too
			"tiingo": {row(21, 110.29, 0), row(24, 110.35, 0), row(27, 110.00, 0.40)},
		}

		stitched := StitchEodSources(sources, rowsByTable)

		Expect(stitched).To(HaveLen(4))
		Expect(stitched[0].EventDate).To(Equal(day(27)))
		Expect(stitched[0].Table).To(Equal("tiingo"))
		Expect(stitched[1].EventDate).To(Equal(day(24)))
		Expect(stitched[1].Table).To(Equal("tiingo"))
		Expect(stitched[2].EventDate).To(Equal(day(23)))
		Expect(stitched[2].Table).To(Equal("legacy"))
		Expect(stitched[3].EventDate).To(Equal(day(22)))
		Expect(stitched[3].Table).To(Equal("legacy"))
	})

	It("prefers the earlier source when two sources hold the same date", func() {
		unbounded := []data.ViewSource{{TableName: "a"}, {TableName: "b"}}
		rowsByTable := map[string][]SourcedEodRow{
			"a": {row(23, 1.0, 0)},
			"b": {row(23, 2.0, 0)},
		}

		stitched := StitchEodSources(unbounded, rowsByTable)

		Expect(stitched).To(HaveLen(1))
		Expect(stitched[0].Table).To(Equal("a"))
		Expect(stitched[0].Close).To(Equal(1.0))
	})

	It("carries dividends from the newer source into the older source's adj_close", func() {
		rowsByTable := map[string][]SourcedEodRow{
			"legacy": {row(23, 110.32, 0)},
			"tiingo": {row(24, 110.35, 0), row(27, 110.00, 0.40)},
		}

		stitched := StitchEodSources(sources, rowsByTable)

		eodRows := make([]EodRow, len(stitched))
		for i, r := range stitched {
			eodRows[i] = r.EodRow
		}

		ComputeAdjustedClose(eodRows)

		// The 0.40 dividend on the 27th adjusts both the 24th (tiingo)
		// and the 23rd (legacy) by the same factor, so the day-over-day
		// change in adj_close across the boundary equals the price change.
		factor := 1 + 0.40/110.00
		Expect(eodRows[1].AdjClose).To(BeNumerically("~", 110.35/factor, 1e-9))
		Expect(eodRows[2].AdjClose).To(BeNumerically("~", 110.32/factor, 1e-9))
		Expect(eodRows[1].AdjClose / eodRows[2].AdjClose).To(BeNumerically("~", 110.35/110.32, 1e-12))
	})
})

var _ = Describe("ComputeAdjustedClose", func() {
	It("returns unadjusted prices when no dividends or splits", func() {
		rows := []EodRow{
			{Close: 100.0, Dividend: 0, SplitFactor: 1.0},
			{Close: 99.0, Dividend: 0, SplitFactor: 1.0},
			{Close: 98.0, Dividend: 0, SplitFactor: 1.0},
		}
		result := ComputeAdjustedClose(rows)
		Expect(result[0].AdjClose).To(BeNumerically("~", 100.0, 0.01))
		Expect(result[1].AdjClose).To(BeNumerically("~", 99.0, 0.01))
		Expect(result[2].AdjClose).To(BeNumerically("~", 98.0, 0.01))
	})

	It("adjusts for a 2:1 stock split", func() {
		// Rows in reverse chronological order (newest first).
		// Row 1 has SplitFactor=2, meaning a 2:1 split occurred on that date.
		// The CRSP adjustment divides older prices by the accumulated split factor.
		rows := []EodRow{
			{Close: 50.0, Dividend: 0, SplitFactor: 1.0},  // newest
			{Close: 100.0, Dividend: 0, SplitFactor: 2.0}, // split date
			{Close: 99.0, Dividend: 0, SplitFactor: 1.0},  // oldest
		}
		result := ComputeAdjustedClose(rows)
		Expect(result[0].AdjClose).To(BeNumerically("~", 50.0, 0.01))
		Expect(result[1].AdjClose).To(BeNumerically("~", 100.0, 0.01))
		Expect(result[2].AdjClose).To(BeNumerically("~", 49.5, 0.01))
	})

	It("adjusts for a dividend", func() {
		// Rows in reverse chronological order (newest first).
		// Row 1 has Dividend=2.0. The CRSP adjustment reduces older prices
		// by the dividend ratio: adjustFactor *= (1 + dividend/close).
		// After row 1: adjustFactor = 1.0 * (1 + 2/102) = 1.01961
		// Row 2: AdjClose = 101 / 1.01961 ~= 99.07
		rows := []EodRow{
			{Close: 100.0, Dividend: 0, SplitFactor: 1.0},   // newest
			{Close: 102.0, Dividend: 2.0, SplitFactor: 1.0}, // ex-dividend date
			{Close: 101.0, Dividend: 0, SplitFactor: 1.0},   // oldest
		}
		result := ComputeAdjustedClose(rows)
		Expect(result[0].AdjClose).To(BeNumerically("~", 100.0, 0.01))
		Expect(result[1].AdjClose).To(BeNumerically("~", 102.0, 0.01))
		Expect(result[2].AdjClose).To(BeNumerically("~", 99.07, 0.1))
	})

	It("handles zero close price by resetting adjust factor", func() {
		rows := []EodRow{
			{Close: 10.0, Dividend: 0, SplitFactor: 1.0},
			{Close: 0.0, Dividend: 0, SplitFactor: 1.0},
			{Close: 9.0, Dividend: 0, SplitFactor: 1.0},
		}
		result := ComputeAdjustedClose(rows)
		Expect(result).To(HaveLen(3))
		// First row: adjustFactor=1.0, so AdjClose = 10.0/1.0 = 10.0
		Expect(result[0].AdjClose).To(BeNumerically("~", 10.0, 0.01))
		// Second row: adjustFactor=1.0 (unchanged), AdjClose = 0.0/1.0 = 0.0
		// Then adjustFactor resets to 1.0 because Close is 0
		Expect(result[1].AdjClose).To(BeNumerically("~", 0.0, 0.01))
		// Third row: adjustFactor=1.0 (reset), AdjClose = 9.0/1.0 = 9.0
		Expect(result[2].AdjClose).To(BeNumerically("~", 9.0, 0.01))
	})

	It("combines a split and a dividend on the same date", func() {
		// Row 1 is both a 2:1 split and a 2.0 cash dividend on the same
		// ex-date. The CRSP formula multiplies the dividend ratio by the
		// split factor in the same step:
		//   adjustFactor = 1.0 * (1 + 2/102) * 2.0 = 208/102
		// So the oldest row's adj_close = 101 / (208/102) = 10302/208
		//   = 49.52884615...
		rows := []EodRow{
			{Close: 50.0, Dividend: 0, SplitFactor: 1.0},
			{Close: 102.0, Dividend: 2.0, SplitFactor: 2.0},
			{Close: 101.0, Dividend: 0, SplitFactor: 1.0},
		}
		result := ComputeAdjustedClose(rows)
		Expect(result[0].AdjClose).To(BeNumerically("~", 50.0, 0.0001))
		Expect(result[1].AdjClose).To(BeNumerically("~", 102.0, 0.0001))
		Expect(result[2].AdjClose).To(BeNumerically("~", 49.5288, 0.0001))
	})

	It("stacks multiple splits multiplicatively over time", func() {
		// Two 2:1 splits at different dates compound to a 4x adjustment
		// for prices older than both.
		rows := []EodRow{
			{Close: 25.0, Dividend: 0, SplitFactor: 1.0},  // newest
			{Close: 50.0, Dividend: 0, SplitFactor: 2.0},  // 2nd split
			{Close: 100.0, Dividend: 0, SplitFactor: 2.0}, // 1st split
			{Close: 99.0, Dividend: 0, SplitFactor: 1.0},  // oldest
		}
		result := ComputeAdjustedClose(rows)
		Expect(result[0].AdjClose).To(BeNumerically("~", 25.0, 0.0001))
		Expect(result[1].AdjClose).To(BeNumerically("~", 50.0, 0.0001))
		Expect(result[2].AdjClose).To(BeNumerically("~", 50.0, 0.0001))
		Expect(result[3].AdjClose).To(BeNumerically("~", 24.75, 0.0001))
	})

	It("returns an empty slice unchanged", func() {
		var rows []EodRow
		Expect(ComputeAdjustedClose(rows)).To(BeEmpty())
	})

	It("leaves a single row's adj_close equal to its close even when it carries a corporate action", func() {
		// The newest row's adj_close is always close, because the
		// adjustment from its own dividend/split applies only to rows
		// older than it.
		rows := []EodRow{
			{Close: 100.0, Dividend: 5.0, SplitFactor: 2.0},
		}
		result := ComputeAdjustedClose(rows)
		Expect(result).To(HaveLen(1))
		Expect(result[0].AdjClose).To(BeNumerically("~", 100.0, 0.0001))
	})
})
