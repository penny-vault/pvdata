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
package nasdaq

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mxschmitt/playwright-go"
	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
	"github.com/penny-vault/pvdata/playwright_helpers"
	"github.com/penny-vault/pvdata/provider"
	"github.com/rs/zerolog"
	"github.com/spf13/viper"
)

func init() {
	provider.Register("nasdaq", &Nasdaq{})
}

const NASDAQ_NDX_URL = "https://www.nasdaq.com/market-activity/quotes/nasdaq-ndx-index"

type Nasdaq struct{}

// snapshotMonth and snapshotDay define the annual snapshot anchor date.
// NDX rebalances on the third Friday of December (latest possible: Dec 21),
// so anchoring just past that captures the post-rebalance state and keeps
// runs reproducible regardless of cron timing.
const (
	snapshotMonth = time.December
	snapshotDay   = 22
)

type nasdaqHolding struct {
	Ticker string
	Weight float64
}

func (n *Nasdaq) Name() string {
	return "Nasdaq"
}

func (n *Nasdaq) ConfigDescription() map[string]string {
	return map[string]string{}
}

func (n *Nasdaq) Description() string {
	return "Nasdaq provides NDX-100 index constituent data. This provider scrapes index constituent holdings with weights from the Nasdaq website."
}

func (n *Nasdaq) Datasets() map[string]provider.Dataset {
	return map[string]provider.Dataset{
		"NDX-100 Holdings": {
			Name:        "NDX-100 Holdings",
			Description: "Download NDX-100 index holdings and track index membership changes.",
			DataTypes: []*data.DataType{
				data.DataTypes[data.IndexSnapshotKey],
				data.DataTypes[data.IndexChangelogKey],
			},
			DateRange: func() (time.Time, time.Time) {
				return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), time.Now().UTC()
			},
			Fetch: downloadNasdaqHoldings,
		},
	}
}

func downloadNasdaqHoldings(ctx context.Context, subscription *library.Subscription, out chan<- *data.Observation, exitNotification chan<- data.RunSummary) {
	logger := zerolog.Ctx(ctx)

	runSummary := data.RunSummary{
		StartTime:        time.Now(),
		SubscriptionID:   subscription.ID,
		SubscriptionName: subscription.Name,
	}

	numObs := 0

	defer func() {
		runSummary.EndTime = time.Now()

		runSummary.NumObservations = numObs
		exitNotification <- runSummary
	}()

	// Acquire DB connection and build figi map
	conn, err := subscription.Library.AcquireWithTimeout(ctx)
	if err != nil {
		logger.Error().Err(err).Msg("could not acquire database connection")

		runSummary.Status = data.RunFailed

		return
	}
	defer conn.Release()

	assets, err := data.ActiveAssets(ctx, conn)
	if err != nil {
		logger.Error().Err(err).Msg("could not load active assets")

		runSummary.Status = data.RunFailed

		return
	}

	figiMap := make(map[string]string, len(assets))
	for _, asset := range assets {
		figiMap[asset.Ticker] = asset.CompositeFigi
	}

	// Apply ticker/FIGI filter if set
	tickerFilter, figiFilter := provider.SecurityFilterFromContext(ctx)
	if tickerFilter != "" || figiFilter != "" {
		filtered := make(map[string]string)

		for ticker, figi := range figiMap {
			if tickerFilter != "" && strings.EqualFold(ticker, tickerFilter) {
				filtered[ticker] = figi
			} else if figiFilter != "" && figi == figiFilter {
				filtered[ticker] = figi
			}
		}

		if len(filtered) == 0 {
			candidates := make([]string, 0, len(figiMap))
			if tickerFilter != "" {
				for ticker := range figiMap {
					candidates = append(candidates, ticker)
				}
			} else {
				for _, figi := range figiMap {
					candidates = append(candidates, figi)
				}
			}

			input := tickerFilter
			if input == "" {
				input = figiFilter
			}

			suggestions := provider.SuggestMatch(input, candidates)
			if len(suggestions) > 0 {
				logger.Error().Str("input", input).Strs("suggestions", suggestions).Msg("security not found in Nasdaq universe; did you mean one of these?")
			} else {
				logger.Error().Str("input", input).Msg("security not found in Nasdaq universe")
			}

			runSummary.Status = data.RunFailed

			return
		}

		figiMap = filtered

		logger.Info().Int("filtered_assets", len(filtered)).Msg("applied security filter")
	}

	// Start Playwright
	page, browserContext, browser, pw, err := playwright_helpers.StartPlaywright(ctx, viper.GetBool("playwright.headless"))
	if err != nil {
		logger.Error().Err(err).Msg("could not start browser")

		runSummary.Status = data.RunFailed

		return
	}
	defer playwright_helpers.StopPlaywright(ctx, page, browserContext, browser, pw)

	// Navigate to the Nasdaq NDX-100 page
	logger.Info().Str("URL", NASDAQ_NDX_URL).Msg("navigating to Nasdaq NDX-100 page")

	if _, err := page.Goto(NASDAQ_NDX_URL, playwright.PageGotoOptions{
		WaitUntil: playwright.WaitUntilStateDomcontentloaded,
		Timeout:   playwright.Float(60000),
	}); err != nil {
		logger.Error().Err(err).Msg("could not navigate to Nasdaq NDX-100 page")

		runSummary.Status = data.RunFailed

		return
	}

	// Wait for the ARIA role-based table to load
	tableSelector := "[role='table']"
	if err := page.Locator(tableSelector).WaitFor(playwright.LocatorWaitForOptions{
		State:   playwright.WaitForSelectorStateVisible,
		Timeout: playwright.Float(30000),
	}); err != nil {
		logger.Error().Err(err).Msg("timed out waiting for NDX-100 constituents table")

		runSummary.Status = data.RunFailed

		return
	}

	// Extract data rows only (they have data-row-index attribute, unlike the header row)
	rows, err := page.Locator(fmt.Sprintf("%s [data-row-index]", tableSelector)).All()
	if err != nil {
		logger.Error().Err(err).Msg("could not locate table rows")

		runSummary.Status = data.RunFailed

		return
	}

	logger.Info().Int("NumRows", len(rows)).Msg("found NDX-100 constituent rows")

	holdings := make([]nasdaqHolding, 0, len(rows))
	for _, row := range rows {
		// Ticker is in the first cell, wrapped in an <a> tag
		tickerLink := row.Locator("a[href*='/market-activity/stocks/']").First()

		tickerText, err := tickerLink.InnerText()
		if err != nil {
			continue
		}

		ticker := strings.TrimSpace(tickerText)
		if ticker == "" {
			continue
		}

		// Nasdaq does not provide weight data; weight will be 0
		holdings = append(holdings, nasdaqHolding{
			Ticker: ticker,
		})
	}

	if len(holdings) == 0 {
		logger.Warn().Msg("no holdings found in NDX-100 constituents table")

		runSummary.Status = data.RunFailed

		return
	}

	logger.Info().Int("NumHoldings", len(holdings)).Msg("parsed NDX-100 holdings")

	// Build current holdings map (ticker -> IndexMember)
	currentHoldings := make(map[string]provider.IndexMember, len(holdings))
	for _, holding := range holdings {
		if figi, ok := figiMap[holding.Ticker]; ok {
			currentHoldings[holding.Ticker] = provider.IndexMember{
				CompositeFigi: figi,
				Weight:        holding.Weight,
			}
		}
	}

	// Get previous snapshot and emit changelog
	snapshotTable := subscription.DataTablesMap[data.IndexSnapshotKey]
	changelogTable := subscription.DataTablesMap[data.IndexChangelogKey]

	prevRaw := provider.PreviousSnapshotTickers(ctx, subscription.Library.Pool, snapshotTable, "NDX")

	previous := make(map[string]provider.IndexMember, len(prevRaw))
	for ticker, figi := range prevRaw {
		previous[ticker] = provider.IndexMember{CompositeFigi: figi}
	}

	added, removed, _ := provider.DiffSnapshots(currentHoldings, previous)

	eventDate := time.Now().UTC().Truncate(24 * time.Hour)

	// Window-replace: clear any prior NDX rows for eventDate before emitting
	// fresh ones so re-runs converge even when the new run produces a
	// different set of events (source revisions, FIGI resolver fixes).
	if err := provider.DeleteIndexRange(ctx, subscription.Library.Pool, snapshotTable, changelogTable, "NDX", eventDate, eventDate); err != nil {
		logger.Error().Err(err).Time("Date", eventDate).Msg("failed to clear prior NDX rows")

		runSummary.Status = data.RunFailed

		return
	}

	provider.EmitChangelog(added, removed, "NDX", eventDate, &data.Observation{
		ObservationDate:  time.Now(),
		SubscriptionID:   subscription.ID,
		SubscriptionName: subscription.Name,
	}, out)
	numObs += len(added) + len(removed)

	// Check if a snapshot should be taken
	lastDate := provider.LastSnapshotDate(ctx, subscription.Library.Pool, snapshotTable, "NDX")
	if provider.ShouldTakeAnnualSnapshot(lastDate, eventDate, snapshotMonth, snapshotDay) {
		snapshotDate := eventDate

		constituents := make([]data.IndexConstituent, 0, len(currentHoldings))
		for ticker, member := range currentHoldings {
			constituents = append(constituents, data.IndexConstituent{
				Ticker:        ticker,
				CompositeFigi: member.CompositeFigi,
				Weight:        member.Weight,
			})
		}

		out <- &data.Observation{
			IndexSnapshot: &data.IndexSnapshot{
				IndexTicker:  "NDX",
				SnapshotDate: snapshotDate,
				Constituents: constituents,
			},
			ObservationDate:  time.Now(),
			SubscriptionID:   subscription.ID,
			SubscriptionName: subscription.Name,
		}

		numObs++

		logger.Info().
			Int("NumConstituents", len(constituents)).
			Time("SnapshotDate", snapshotDate).
			Msg("emitted NDX-100 index snapshot")
	}

	runSummary.Status = data.RunSuccess
}
