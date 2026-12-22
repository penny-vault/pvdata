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

// Package pvanalytics calculates numbers about securities from the published
// views.
package pvanalytics

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/penny-vault/pvdata/data"
	pvlibrary "github.com/penny-vault/pvdata/library"
	"github.com/penny-vault/pvdata/provider"
	"github.com/rs/zerolog"
)

const (
	providerKey = "pv-analytics-calculator"
	datasetName = "Analytics"

	// calculationsKey is the setting that lists which calculations to run.
	calculationsKey = "calculations"
)

// earliestDate is the first date any calculation covers.
var earliestDate = time.Date(2008, 1, 1, 0, 0, 0, 0, time.UTC)

// calculation is one choice of the calculations setting.
type calculation struct {
	provider.ConfigOption

	run func(context.Context, *pvlibrary.Subscription, func(*data.AnalyticSnapshot)) error
}

var calculations = []calculation{
	{
		ConfigOption: provider.ConfigOption{
			Value: "style-and-size",
			Name:  "Style and Size",
			Description: "Month-end style (value to growth) and size scores of US common stocks, " +
				"and of the funds that hold them.",
		},
		run: calculateStyleAndSize,
	},
}

// PVAnalytics is a derived provider: it reads the published views, not an
// outside source.
type PVAnalytics struct{}

func init() {
	provider.Register(providerKey, &PVAnalytics{})
}

func (p *PVAnalytics) Name() string {
	return "PV Analytics Calculator"
}

func (p *PVAnalytics) Description() string {
	return "Analytics pvdata calculates from your published views, such as the style and size of stocks and funds."
}

func (p *PVAnalytics) ConfigDescription() map[string]string {
	return map[string]string{}
}

func (p *PVAnalytics) Datasets() map[string]provider.Dataset {
	options := make([]provider.ConfigOption, 0, len(calculations))
	for _, calc := range calculations {
		options = append(options, calc.ConfigOption)
	}

	return map[string]provider.Dataset{
		datasetName: {
			Name: datasetName,
			Description: "Numbers calculated about stocks and funds. " +
				"Reads the published views " + strings.Join(requiredViews, ", ") + ".",
			DataTypes:         []*data.DataType{data.DataTypes[data.AnalyticKey]},
			ConfigDescription: map[string]string{calculationsKey: "Which calculations to run:"},
			ConfigOptions:     map[string][]provider.ConfigOption{calculationsKey: options},
			DateRange: func() (time.Time, time.Time) {
				return earliestDate, time.Now().UTC()
			},
			Fetch: fetchAnalytics,
		},
	}
}

// fetchAnalytics runs the calculations the subscription chose. One that fails
// does not stop the others.
func fetchAnalytics(ctx context.Context, sub *pvlibrary.Subscription, out chan<- *data.Observation, exit chan<- data.RunSummary) {
	logger := zerolog.Ctx(ctx)

	summary := data.RunSummary{
		StartTime:        time.Now(),
		SubscriptionID:   sub.ID,
		SubscriptionName: sub.Name,
		Status:           data.RunSuccess,
	}

	defer func() {
		summary.EndTime = time.Now()

		exit <- summary
	}()

	if ticker, figi := provider.SecurityFilterFromContext(ctx); ticker != "" || figi != "" {
		logger.Info().Msg("analytics: calculations use the whole market, so --ticker and --figi do not apply; skipping")

		return
	}

	if err := new(PVAnalytics).Datasets()[datasetName].CheckConfig(sub.Config); err != nil {
		logger.Error().Err(err).Msg("analytics: run failed")

		summary.Status = data.RunFailed

		return
	}

	chosen := provider.SplitChoices(sub.Config[calculationsKey])
	emit := func(snapshot *data.AnalyticSnapshot) {
		out <- &data.Observation{
			AnalyticSnapshot: snapshot,
			ObservationDate:  time.Now(),
			SubscriptionID:   sub.ID,
			SubscriptionName: sub.Name,
		}

		summary.NumObservations += len(snapshot.Analytics)
	}

	for _, calc := range calculations {
		if !slices.Contains(chosen, calc.Value) {
			continue
		}

		if err := calc.run(ctx, sub, emit); err != nil {
			logger.Error().Err(err).Str("Calculation", calc.Name).Msg("analytics: calculation failed")

			summary.Status = data.RunFailed
		}
	}
}

// calculateStyleAndSize scores the month ends chosen by datesToScore.
func calculateStyleAndSize(ctx context.Context, sub *pvlibrary.Subscription, emit func(*data.AnalyticSnapshot)) error {
	logger := zerolog.Ctx(ctx)

	conn, err := sub.Library.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	missing, err := missingViews(ctx, conn)
	if err != nil {
		return fmt.Errorf("check published views: %w", err)
	}

	if len(missing) > 0 {
		return fmt.Errorf("these views are not published: %s; create them with pvdata publish", strings.Join(missing, ", "))
	}

	available, err := monthEnds(ctx, conn)
	if err != nil {
		return err
	}

	stored, err := storedDates(ctx, conn, sub.DataTablesMap[data.AnalyticKey], seriesNames[:])
	if err != nil {
		return err
	}

	// A lookback counts back from the end date when there is one.
	end, bounded := provider.EndDateFromContext(ctx)
	if !bounded {
		end = time.Now().UTC()
	}

	var since time.Time
	if lookback := provider.LookbackFromContext(ctx, 0); lookback > 0 {
		since = end.Add(-lookback).Truncate(24 * time.Hour)
	}

	dates := datesToScore(available, stored, since, end)
	if len(dates) == 0 {
		logger.Info().Msg("style and size: no new month ends")

		return nil
	}

	lib, err := loadLibrary(ctx, conn, dates[0])
	if err != nil {
		return err
	}

	for _, date := range dates {
		quotes, err := loadQuotes(ctx, conn, date)
		if err != nil {
			return err
		}

		stocks := lib.stocksOn(quotes, date)

		stockScores, err := scoreStocks(stocks)
		if err != nil || len(stocks) < minCoverage {
			logger.Warn().Err(err).Str("Date", date.Format(time.DateOnly)).Int("Stocks", len(stocks)).
				Msg("style and size: skipped a month end with too few US common stocks")

			continue
		}

		portfolios, err := lib.loadPortfolios(ctx, conn, date)
		if err != nil {
			return err
		}

		snapshot := newSnapshot(date, stocks, stockScores, portfolios, scoreFunds(portfolios, stockScores))
		emit(snapshot)

		logger.Info().Str("Date", date.Format(time.DateOnly)).Int("Stocks", len(stocks)).
			Int("StocksWithStyle", countStyle(stockScores)).Int("Funds", len(portfolios)).
			Int("Analytics", len(snapshot.Analytics)).Msg("style and size: scored month end")
	}

	return nil
}

// recentMonths is how many of the latest month ends every run scores again, to
// use filings and estimates that were loaded after they were first scored.
const recentMonths = 2

// datesToScore returns the dates from earliestDate until end that are not
// stored, are among the latest, or are on or after since when that is set.
func datesToScore(available []time.Time, stored map[time.Time]bool, since, end time.Time) []time.Time {
	var out []time.Time

	for i, date := range available {
		recent := i >= len(available)-recentMonths
		requested := !since.IsZero() && !date.Before(since)

		if !date.Before(earliestDate) && date.Before(end) && (!stored[date] || recent || requested) {
			out = append(out, date)
		}
	}

	return out
}

func countStyle(all map[string]scores) int {
	n := 0

	for _, s := range all {
		if s.coverage[styleIndex] > 0 {
			n++
		}
	}

	return n
}

func newSnapshot(date time.Time, stocks []stock, stockScores map[string]scores, portfolios []*portfolio,
	fundScores map[string]scores,
) *data.AnalyticSnapshot {
	// One date per month: late prices can move the month end.
	snapshot := &data.AnalyticSnapshot{
		PeriodStart: time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, time.UTC),
		EventDate:   date,
		Series:      seriesNames[:],
	}
	added := make(map[string]bool, len(stockScores)+len(fundScores))

	add := func(ticker, figi string, s scores) {
		if added[figi] {
			return
		}

		added[figi] = true

		for i, series := range seriesNames {
			if s.coverage[i] > 0 {
				snapshot.Analytics = append(snapshot.Analytics, data.Analytic{
					Ticker: ticker, CompositeFigi: figi, Series: series, Value: s.value[i], Coverage: s.coverage[i],
				})
			}
		}
	}

	for _, s := range stocks {
		add(s.ticker, s.figi, stockScores[s.figi])
	}

	for _, fund := range portfolios {
		for i, figi := range fund.figis {
			if i < len(fund.tickers) {
				add(fund.tickers[i], figi, fundScores[figi])
			}
		}
	}

	sort.SliceStable(snapshot.Analytics, func(i, j int) bool {
		return snapshot.Analytics[i].Ticker < snapshot.Analytics[j].Ticker
	})

	return snapshot
}
