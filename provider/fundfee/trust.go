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
	"fmt"
	"sort"
	"time"

	"github.com/tidwall/gjson"

	"github.com/penny-vault/pvdata/data"
)

// Concepts read from a trust's companyfacts, most preferred first. Commodity
// trusts have no incentive allocation, so the expense ratio before and after
// it is the same.
// Total expenses come before sponsor fees: GLD's fiscal 2015 sponsor fee
// was under half its total expenses, so the fee alone gave 0.20%, not 0.40%.
var (
	taggedExpenseRatioConcepts = []string{
		"InvestmentCompanyExpenseRatioAfterIncentiveAllocation",
		"InvestmentCompanyExpenseRatioBeforeIncentiveAllocation",
	}
	expenseConcepts  = []string{"OperatingExpenses", "SponsorFees", "ManagementFeeExpense"}
	netAssetConcepts = []string{"AssetsNet", "PartnersCapital"}
)

// CompanyFact is one value from companyfacts.
type CompanyFact struct {
	Start, End, Filed time.Time
	Value             float64
	Accession         string
	Form              string
}

// CompanyFacts maps a concept name to its facts, oldest filing first.
type CompanyFacts map[string][]CompanyFact

// ParseCompanyFacts reads the concepts that a trust's or a closed-end fund's
// expense ratio needs from a companyfacts JSON document. Trust concepts are
// read from 10-K and 10-Q filings only; closed-end fund fee tables come from
// any form (N-2, 424B, N-CSR).
func ParseCompanyFacts(body []byte) (CompanyFacts, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("companyfacts is not valid JSON")
	}

	// wanted maps each concept to whether only 10-K and 10-Q facts count.
	wanted := make(map[string]bool)

	for _, list := range [][]string{taggedExpenseRatioConcepts, expenseConcepts, netAssetConcepts} {
		for _, concept := range list {
			wanted[concept] = true
		}
	}

	for _, concept := range closedEndFundConcepts {
		wanted[concept] = false
	}

	facts := make(CompanyFacts)

	gjson.GetBytes(body, "facts").ForEach(func(_, namespace gjson.Result) bool {
		namespace.ForEach(func(concept, detail gjson.Result) bool {
			annualReportsOnly, ok := wanted[concept.String()]
			if !ok {
				return true
			}

			detail.Get("units").ForEach(func(_, entries gjson.Result) bool {
				entries.ForEach(func(_, entry gjson.Result) bool {
					form := entry.Get("form").String()
					if annualReportsOnly && form != "10-K" && form != "10-Q" {
						return true
					}

					facts[concept.String()] = append(facts[concept.String()], CompanyFact{
						Start:     parseDate(entry.Get("start").String()),
						End:       parseDate(entry.Get("end").String()),
						Filed:     parseDate(entry.Get("filed").String()),
						Value:     entry.Get("val").Float(),
						Accession: entry.Get("accn").String(),
						Form:      form,
					})

					return true
				})

				return false
			})

			return true
		})

		return true
	})

	for concept := range facts {
		sort.SliceStable(facts[concept], func(i, j int) bool {
			return facts[concept][i].Filed.Before(facts[concept][j].Filed)
		})
	}

	return facts, nil
}

const (
	// fullYearDays is the shortest period treated as a fiscal year.
	fullYearDays = 300
	// maxYearDays is the longest; it excludes inception-to-date periods.
	maxYearDays = 380
	// netAssetTolerance is how far a net-asset date may sit from the
	// fiscal-year boundary it stands in for.
	netAssetTolerance = 10 * 24 * time.Hour
)

// TrustFundFees derives a trust's expense ratios from its 10-K and 10-Q
// facts: one per fiscal year, from the tagged expense ratio when present and
// otherwise total expenses over average net assets, plus the latest 10-Q
// year-to-date expense ratio for a fiscal year with no 10-K yet. Each expense
// ratio's effective date is the start of its fiscal year.
func TrustFundFees(facts CompanyFacts, ticker, compositeFigi string, fetchedAt time.Time) []data.FundFee {
	byStart := make(map[time.Time]data.FundFee)

	add := func(fact CompanyFact, value float64, method data.FundFeeMethod) {
		if _, ok := byStart[fact.Start]; ok {
			return
		}

		byStart[fact.Start] = data.FundFee{
			Ticker:          ticker,
			CompositeFigi:   compositeFigi,
			EffectiveDate:   fact.Start,
			Filed:           fact.Filed,
			NetExpenseRatio: value,
			Method:          method,
			SourceForm:      fact.Form,
			SourceAccession: fact.Accession,
			FetchedAt:       fetchedAt,
		}
	}

	for _, concept := range taggedExpenseRatioConcepts {
		for _, fact := range latestPerPeriod(facts[concept]) {
			if fact.Form == "10-K" && isFullYear(fact) {
				add(fact, fact.Value, data.FundFeeReported)
			}
		}
	}

	for _, concept := range expenseConcepts {
		for _, expense := range latestPerPeriod(facts[concept]) {
			if expense.Form != "10-K" || !isFullYear(expense) || expense.Value < 0 {
				continue
			}

			average, ok := averageNetAssets(facts, expense.Start, expense.End)
			if !ok {
				continue
			}

			add(expense, expense.Value/average, data.FundFeeComputed)
		}
	}

	// A 10-Q expense ratio is used only when it runs from the start of the fiscal
	// year after the last 10-K; a quarter-only period would otherwise leave
	// a stray row that the next 10-K never replaces.
	lastYearEnd := lastFiscalYearEnd(facts)
	if quarterly, ok := latestQuarterlyExpenseRatio(facts); ok && !lastYearEnd.IsZero() &&
		quarterly.Start.Equal(lastYearEnd.AddDate(0, 0, 1)) {
		add(quarterly, quarterly.Value, data.FundFeeReported)
	}

	out := make([]data.FundFee, 0, len(byStart))
	for _, fee := range byStart {
		out = append(out, fee)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].EffectiveDate.Before(out[j].EffectiveDate) })

	return out
}

// latestQuarterlyExpenseRatio returns the tagged 10-Q expense ratio with the latest period
// end, taking the longest year-to-date period at that end.
func latestQuarterlyExpenseRatio(facts CompanyFacts) (CompanyFact, bool) {
	for _, concept := range taggedExpenseRatioConcepts {
		var (
			best  CompanyFact
			found bool
		)

		for _, fact := range latestPerPeriod(facts[concept]) {
			if fact.Form != "10-Q" || fact.Start.IsZero() {
				continue
			}

			if !found || fact.End.After(best.End) || (fact.End.Equal(best.End) && fact.Start.Before(best.Start)) {
				best, found = fact, true
			}
		}

		if found {
			return best, true
		}
	}

	return CompanyFact{}, false
}

// latestPerPeriod keeps, for each (start, end) period, the fact from the
// most recent filing.
func latestPerPeriod(facts []CompanyFact) []CompanyFact {
	type period struct{ start, end time.Time }

	latest := make(map[period]CompanyFact)

	var order []period

	for _, fact := range facts {
		key := period{fact.Start, fact.End}
		if _, ok := latest[key]; !ok {
			order = append(order, key)
		}

		latest[key] = fact
	}

	out := make([]CompanyFact, 0, len(order))
	for _, key := range order {
		out = append(out, latest[key])
	}

	return out
}

func isFullYear(fact CompanyFact) bool {
	length := fact.End.Sub(fact.Start)

	return !fact.Start.IsZero() && length >= fullYearDays*24*time.Hour && length <= maxYearDays*24*time.Hour
}

// lastFiscalYearEnd is the end of the latest full-year period in any 10-K.
func lastFiscalYearEnd(facts CompanyFacts) time.Time {
	var end time.Time

	for _, concept := range facts {
		for _, fact := range concept {
			if fact.Form == "10-K" && isFullYear(fact) && fact.End.After(end) {
				end = fact.End
			}
		}
	}

	return end
}

// averageNetAssets averages the net assets reported at the start of a fiscal
// year (the day before start) and at every reporting date through its end.
// Quarter-end values make the average far closer to the daily average than
// the opening and closing values alone. Requires both the opening and the
// closing value.
func averageNetAssets(facts CompanyFacts, start, end time.Time) (float64, bool) {
	opening := start.AddDate(0, 0, -1)

	for _, concept := range netAssetConcepts {
		byDate := make(map[time.Time]float64)

		for _, fact := range facts[concept] {
			if !fact.Start.IsZero() || fact.End.Before(opening.Add(-netAssetTolerance)) || fact.End.After(end.Add(netAssetTolerance)) {
				continue
			}

			byDate[fact.End] = fact.Value
		}

		var hasOpening, hasClosing bool

		total := 0.0

		for date, value := range byDate {
			if absDuration(date.Sub(opening)) <= netAssetTolerance {
				hasOpening = true
			}

			if absDuration(date.Sub(end)) <= netAssetTolerance {
				hasClosing = true
			}

			total += value
		}

		if hasOpening && hasClosing && total > 0 {
			return total / float64(len(byDate)), true
		}
	}

	return 0, false
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}

	return d
}

func parseDate(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}
	}

	return t
}
