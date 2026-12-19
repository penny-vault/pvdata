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
	"math"
	"sort"
	"time"
)

// Growth is averaged over 1 to growthYears years and needs minGrowthRates of
// them.
const (
	growthYears    = 4
	minGrowthRates = 2
	// maxReportAge is how long a company's latest report stays in use.
	maxReportAge = 400 * 24 * time.Hour
	// maxPeriodGap is how far a fiscal period may be from exactly k years ago.
	maxPeriodGap = 46 * 24 * time.Hour
	// publishingDelay stands in for a missing filing date.
	publishingDelay = 90 * 24 * time.Hour
)

// report holds a company's trailing twelve months as of one fiscal period end.
type report struct {
	period time.Time
	filed  time.Time
	shares float64
	// totals are earnings, sales, book value and operating cash flow, in the
	// order of the historical growth factors.
	totals [numFactors - 1]float64
}

// corporateAction is a dividend or split on its ex-date.
type corporateAction struct {
	date     time.Time
	dividend float64
	split    float64
}

// knownOn is the date the report became public.
func (r *report) knownOn() time.Time {
	if r.filed.After(r.period) {
		return r.filed
	}

	return r.period.Add(publishingDelay)
}

// historicalGrowth returns the earnings, sales, book value and cash flow growth
// per share known on asOf, NaN where there is too little history.
func historicalGrowth(reports []report, actions []corporateAction, asOf time.Time) [numFactors - 1]float64 {
	var out [numFactors - 1]float64
	for i := range out {
		out[i] = math.NaN()
	}

	known := make([]report, 0, len(reports))

	for _, r := range reports {
		if !r.knownOn().After(asOf) && r.shares > 0 {
			known = append(known, r)
		}
	}

	if len(known) == 0 {
		return out
	}

	sort.SliceStable(known, func(i, j int) bool {
		if !known[i].period.Equal(known[j].period) {
			return known[i].period.Before(known[j].period)
		}

		return known[i].knownOn().Before(known[j].knownOn())
	})

	now := known[len(known)-1]
	if asOf.Sub(now.knownOn()) > maxReportAge {
		return out
	}

	var (
		sums   [numFactors - 1]float64
		counts [numFactors - 1]int
	)

	for years := 1; years <= growthYears; years++ {
		then, ok := nearestReport(known, now.period.AddDate(-years, 0, 0))
		if !ok {
			continue
		}

		thenShares := comparableShares(then, now, actions)

		for i := range out {
			start, end := then.totals[i]/thenShares, now.totals[i]/now.shares
			if start > 0 && end > 0 {
				sums[i] += math.Pow(end/start, 1/float64(years)) - 1
				counts[i]++
			}
		}
	}

	for i := range out {
		if counts[i] >= minGrowthRates {
			out[i] = sums[i] / float64(counts[i])
		}
	}

	return out
}

func nearestReport(reports []report, target time.Time) (report, bool) {
	var (
		best report
		gap  = maxPeriodGap + 1
	)

	for _, r := range reports {
		if d := r.period.Sub(target).Abs(); d <= gap {
			best, gap = r, d
		}
	}

	return best, gap <= maxPeriodGap
}

// comparableShares returns the earlier share count on the later report's split
// basis. Some providers restate old share counts after a split and some do not,
// so the split is applied only if that brings the two counts closer.
func comparableShares(then, now report, actions []corporateAction) float64 {
	split := splitsBetween(actions, then.knownOn(), now.knownOn())
	asReported := math.Abs(math.Log(now.shares / then.shares))
	adjusted := math.Abs(math.Log(now.shares / (then.shares * split)))

	if adjusted < asReported {
		return then.shares * split
	}

	return then.shares
}

// splitsBetween multiplies the splits after start, up to and including end.
func splitsBetween(actions []corporateAction, start, end time.Time) float64 {
	factor := 1.0

	for _, action := range actions {
		if action.split > 0 && action.date.After(start) && !action.date.After(end) {
			factor *= action.split
		}
	}

	return factor
}

// exDateShift is how far an ex-date may move from one year to the next.
const exDateShift = 10

// trailingDividends sums the dividends per share of the year to asOf, on the
// split basis of asOf. Ex-dates move by a few days each year, so the window
// opens early and drops payments that the latest one repeats a year later.
func trailingDividends(actions []corporateAction, asOf time.Time) float64 {
	var paid []corporateAction

	start := asOf.AddDate(-1, 0, -exDateShift)

	for _, action := range actions {
		if action.dividend > 0 && action.date.After(start) && !action.date.After(asOf) {
			paid = append(paid, action)
		}
	}

	sum := 0.0

	for _, action := range paid {
		repeated := action.date.AddDate(1, 0, -exDateShift)
		if paid[len(paid)-1].date.Before(repeated) {
			sum += action.dividend / splitsBetween(actions, action.date, asOf)
		}
	}

	return sum
}

// yield inverts a price ratio, where 0 means missing.
func yield(ratio float64) float64 {
	if ratio == 0 {
		return math.NaN()
	}

	return 1 / ratio
}
