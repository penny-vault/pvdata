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
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/figi"
	"github.com/rs/zerolog"
)

const (
	// missingPeriod is how long an asset stays active after it is first missed,
	// unless Massive says when it ended.
	missingPeriod = 14 * 24 * time.Hour

	// maxMissingAssets stops a run whose sources are broken from ending
	// assets. Around ten assets are missing on a normal night.
	maxMissingAssets = 500
)

var ErrTooManyMissing = errors.New("too many active assets are missing from the exchange lists")

// tickerListing is the security Massive lists under a ticker.
type tickerListing struct {
	// reportedFigi is the composite FIGI in Massive's record, often empty.
	reportedFigi string
	// resolvedFigi is the composite FIGI after enrichment.
	resolvedFigi string
}

// listingReview decides which assets end, and which are active again. Massive's
// list, Nasdaq's symbol directory and Tiingo's trades have one vote each, and
// two votes make a ticker listed.
type listingReview struct {
	assets []*data.Asset
	// missingSince is the first night an asset was missed, by asset ID.
	missingSince map[string]time.Time
	massive      map[string]tickerListing
	directory    map[string]data.Exchange
	today        time.Time

	lastTrade func(ctx context.Context, ticker string) (lastTrade, error)
	// endDates returns the end dates Massive has for assets, by asset ID.
	endDates func(ctx context.Context, assets []*data.Asset) (map[string]time.Time, error)
	// lookupFigis returns the composite FIGIs OpenFIGI has for tickers.
	lookupFigis func(tickers []string) map[string]string
}

// listingChanges is what a review found.
type listingChanges struct {
	ended    []*data.Asset
	returned []*data.Asset
	// missed are active assets missed for the first time.
	missed []*data.Asset
	// found are assets that were missed before and are listed again.
	found []*data.Asset
}

func (r *listingReview) run(ctx context.Context) (*listingChanges, error) {
	changes := &listingChanges{}

	missing, err := r.findMissing(ctx, changes)
	if err != nil {
		return nil, err
	}

	if err := r.endMissing(ctx, missing, changes); err != nil {
		return nil, err
	}

	r.findReturned(ctx, changes)

	return changes, nil
}

// findMissing returns the active assets that are no longer listed.
func (r *listingReview) findMissing(ctx context.Context, changes *listingChanges) ([]*data.Asset, error) {
	var questionable []*data.Asset

	for _, asset := range r.assets {
		if !asset.Active {
			continue
		}

		if r.replaced(asset) || r.listVotes(asset.Ticker) < 2 {
			questionable = append(questionable, asset)
			continue
		}

		r.markFound(asset, changes)
	}

	if len(questionable) > maxMissingAssets {
		return nil, fmt.Errorf("%w: %d", ErrTooManyMissing, len(questionable))
	}

	missing := make([]*data.Asset, 0, len(questionable))

	for _, asset := range questionable {
		if r.replaced(asset) {
			missing = append(missing, asset)
			continue
		}

		listed, err := r.isListed(ctx, asset.Ticker)
		if err != nil {
			zerolog.Ctx(ctx).Warn().Err(err).Str("Asset", asset.ID()).Msg("cannot tell whether asset is listed; leaving its status alone")
			continue
		}

		if listed {
			r.markFound(asset, changes)
		} else {
			missing = append(missing, asset)
		}
	}

	return missing, nil
}

// endMissing ends missing assets that have an end date at Massive or were
// missing long enough. It notes the others.
func (r *listingReview) endMissing(ctx context.Context, missing []*data.Asset, changes *listingChanges) error {
	if len(missing) == 0 {
		return nil
	}

	endDates, err := r.endDates(ctx, missing)
	if err != nil {
		return fmt.Errorf("get end dates from massive: %w", err)
	}

	for _, asset := range missing {
		since, missedBefore := r.missingSince[asset.ID()]

		switch end, known := endDates[asset.ID()]; {
		case known:
			changes.ended = append(changes.ended, ended(asset, end))
		case !missedBefore:
			changes.missed = append(changes.missed, asset)
		case r.today.Sub(since) >= missingPeriod:
			changes.ended = append(changes.ended, ended(asset, r.estimateEnd(ctx, asset, since)))
		}
	}

	return nil
}

// estimateEnd returns the day after the last trade, or the first night the
// asset was missed if it kept trading over the counter or Tiingo has no answer.
func (r *listingReview) estimateEnd(ctx context.Context, asset *data.Asset, since time.Time) time.Time {
	// The trades of a replaced asset's ticker belong to another security.
	if r.replaced(asset) {
		return since
	}

	trade, err := r.lastTrade(ctx, asset.Ticker)
	if err != nil || trade.Recent || trade.Day.IsZero() {
		return since
	}

	if end := trade.Day.AddDate(0, 0, 1); end.Before(since) {
		return end
	}

	return since
}

// findReturned finds inactive assets that are listed again. The FIGI must come
// from Massive or OpenFIGI: enrichment can answer with an older company that
// had the same ticker and a similar name.
func (r *listingReview) findReturned(ctx context.Context, changes *listingChanges) {
	active := make(map[string]struct{})
	inactive := make(map[string][]*data.Asset)

	for _, asset := range r.assets {
		if asset.Active {
			active[asset.Ticker] = struct{}{}
		} else if _, listed := r.massive[asset.Ticker]; listed {
			inactive[asset.Ticker] = append(inactive[asset.Ticker], asset)
		}
	}

	var unidentified []string

	for ticker := range inactive {
		if _, ok := active[ticker]; ok {
			delete(inactive, ticker)
		} else if r.massive[ticker].reportedFigi == "" {
			unidentified = append(unidentified, ticker)
		}
	}

	figis := make(map[string]string)
	if len(unidentified) > 0 {
		figis = r.lookupFigis(unidentified)
	}

	for ticker, assets := range inactive {
		composite := r.massive[ticker].reportedFigi
		if composite == "" {
			composite = figis[ticker]
		}

		for _, asset := range assets {
			if composite == "" || asset.CompositeFigi != composite {
				continue
			}

			listed, err := r.isListed(ctx, ticker)
			if err != nil {
				zerolog.Ctx(ctx).Warn().Err(err).Str("Asset", asset.ID()).Msg("cannot tell whether asset is listed again; leaving its status alone")
				continue
			}

			if listed {
				again := *asset
				again.Active = true
				again.DelistingDate = ""
				changes.returned = append(changes.returned, &again)
			}
		}
	}
}

// replaced reports whether the asset's ticker now belongs to another security.
func (r *listingReview) replaced(asset *data.Asset) bool {
	resolved := r.massive[asset.Ticker].resolvedFigi

	return resolved != "" && resolved != asset.CompositeFigi
}

// listVotes counts how many of Massive and Nasdaq list the ticker.
func (r *listingReview) listVotes(ticker string) int {
	votes := 0

	if _, ok := r.massive[ticker]; ok {
		votes++
	}

	if _, ok := r.directory[ticker]; ok {
		votes++
	}

	return votes
}

// isListed reports whether a ticker has two votes. Tiingo is only asked when
// its vote decides.
func (r *listingReview) isListed(ctx context.Context, ticker string) (bool, error) {
	if votes := r.listVotes(ticker); votes != 1 {
		return votes == 2, nil
	}

	trade, err := r.lastTrade(ctx, ticker)

	return trade.Recent, err
}

func (r *listingReview) markFound(asset *data.Asset, changes *listingChanges) {
	if _, ok := r.missingSince[asset.ID()]; ok {
		changes.found = append(changes.found, asset)
	}
}

func ended(asset *data.Asset, end time.Time) *data.Asset {
	inactive := *asset
	inactive.Active = false
	inactive.DelistingDate = end.Format(time.DateOnly)
	inactive.LastUpdated = time.Now()

	return &inactive
}

// listingsByTicker records what Massive lists, before enrichment fills in the
// missing FIGIs.
func listingsByTicker(universe []*data.Asset) map[string]tickerListing {
	listings := make(map[string]tickerListing, len(universe))
	for _, asset := range universe {
		listings[asset.Ticker] = tickerListing{reportedFigi: asset.CompositeFigi}
	}

	return listings
}

// inactiveAfter returns the IDs of the assets that are inactive once the
// changes are made.
func inactiveAfter(assets []*data.Asset, changes *listingChanges) map[string]struct{} {
	inactive := make(map[string]struct{})

	for _, asset := range assets {
		if !asset.Active {
			inactive[asset.ID()] = struct{}{}
		}
	}

	for _, asset := range changes.ended {
		inactive[asset.ID()] = struct{}{}
	}

	for _, asset := range changes.returned {
		delete(inactive, asset.ID())
	}

	return inactive
}

// withoutInactive drops inactive assets from those to refresh, because a
// refresh would make them active on Massive's word alone. It keeps assets from
// the historical walk, which have their own dates.
func withoutInactive(assets []*data.Asset, inactive map[string]struct{}) []*data.Asset {
	return slices.DeleteFunc(assets, func(asset *data.Asset) bool {
		_, isInactive := inactive[asset.ID()]

		return isInactive && asset.ValidFor.IsZero()
	})
}

// updateListingStatus ends the assets that are no longer listed, and makes
// those that are listed again active. It changes nothing without Nasdaq's
// directory. It returns the IDs of the inactive assets.
func (api *massiveAssetFetcher) updateListingStatus(ctx context.Context, universe []*data.Asset, listings map[string]tickerListing) (map[string]struct{}, error) {
	logger := zerolog.Ctx(ctx)

	assets, missingSince, err := api.loadListingStatus(ctx)
	if err != nil {
		return nil, err
	}

	if api.directory == nil {
		return inactiveAfter(assets, &listingChanges{}), nil
	}

	nyc, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, err
	}

	now := time.Now().In(nyc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	for _, asset := range universe {
		listing := listings[asset.Ticker]
		listing.resolvedFigi = asset.CompositeFigi
		listings[asset.Ticker] = listing
	}

	subscriptions, err := api.subscription.Library.Subscriptions(ctx)
	if err != nil {
		return nil, fmt.Errorf("load subscriptions: %w", err)
	}

	review := &listingReview{
		assets:       assets,
		missingSince: missingSince,
		massive:      listings,
		directory:    api.directory,
		today:        today,
		lastTrade:    newTiingoTrades(tiingoBaseURL, tiingoAPIKey(subscriptions), today).LastTrade,
		endDates:     api.endDates,
		lookupFigis:  lookupCompositeFigis,
	}

	changes, err := review.run(ctx)
	if err != nil {
		return nil, err
	}

	for _, asset := range changes.ended {
		logger.Info().Str("Asset", asset.ID()).Str("Name", asset.Name).Str("DelistingDate", asset.DelistingDate).Msg("asset is no longer listed; marking it inactive")
		api.publish(ctx, asset)
	}

	for _, asset := range changes.returned {
		logger.Info().Str("Asset", asset.ID()).Str("Name", asset.Name).Msg("asset is listed again; marking it active")
		api.publish(ctx, asset)
	}

	for _, asset := range changes.missed {
		logger.Info().Str("Asset", asset.ID()).Str("Name", asset.Name).Msg("asset is missing from the exchange lists for the first time")
	}

	if err := api.setMissingSince(ctx, changes.missed, &today); err != nil {
		return nil, err
	}

	if err := api.setMissingSince(ctx, slices.Concat(changes.found, changes.returned), nil); err != nil {
		return nil, err
	}

	logger.Info().
		Int("Ended", len(changes.ended)).
		Int("Returned", len(changes.returned)).
		Int("FirstMissed", len(changes.missed)).
		Int("FoundAgain", len(changes.found)).
		Msg("checked which assets are listed")

	return inactiveAfter(assets, changes), nil
}

func lookupCompositeFigis(tickers []string) map[string]string {
	assets := make([]*data.Asset, len(tickers))
	for idx, ticker := range tickers {
		assets[idx] = &data.Asset{Ticker: ticker}
	}

	composites := make(map[string]string, len(tickers))
	for ticker, found := range figi.LookupFigi(assets, figi.RateLimit()) {
		composites[ticker] = found.CompositeFIGI
	}

	return composites
}

// loadListingStatus returns every asset of the subscription, and the first
// night each missing one was missed.
func (api *massiveAssetFetcher) loadListingStatus(ctx context.Context) ([]*data.Asset, map[string]time.Time, error) {
	table := api.subscription.DataTablesMap[data.AssetKey]

	conn, err := api.subscription.Library.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Release()

	assets, err := data.AllAssets(ctx, conn, table)
	if err != nil {
		return nil, nil, err
	}

	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT ticker, composite_figi, missing_since FROM %s WHERE missing_since IS NOT NULL`, table))
	if err != nil {
		return nil, nil, fmt.Errorf("query missing assets: %w", err)
	}
	defer rows.Close()

	missingSince := make(map[string]time.Time)

	for rows.Next() {
		var (
			asset data.Asset
			since time.Time
		)

		if err := rows.Scan(&asset.Ticker, &asset.CompositeFigi, &since); err != nil {
			return nil, nil, fmt.Errorf("scan missing assets: %w", err)
		}

		missingSince[asset.ID()] = since
	}

	return assets, missingSince, rows.Err()
}

// setMissingSince stores the first night assets were missed, or clears it.
func (api *massiveAssetFetcher) setMissingSince(ctx context.Context, assets []*data.Asset, since *time.Time) error {
	if len(assets) == 0 {
		return nil
	}

	tickers := make([]string, len(assets))
	composites := make([]string, len(assets))

	for idx, asset := range assets {
		tickers[idx] = asset.Ticker
		composites[idx] = asset.CompositeFigi
	}

	if _, err := api.subscription.Library.Pool.Exec(ctx, fmt.Sprintf(`UPDATE %s AS asset SET missing_since = $1
		FROM unnest($2::text[], $3::text[]) AS changed(ticker, composite_figi)
		WHERE asset.ticker = changed.ticker AND asset.composite_figi = changed.composite_figi`,
		api.subscription.DataTablesMap[data.AssetKey]), since, tickers, composites); err != nil {
		return fmt.Errorf("save when assets were first missed: %w", err)
	}

	return nil
}

// endDates reads Massive's list of ended tickers until it has every asset.
func (api *massiveAssetFetcher) endDates(ctx context.Context, assets []*data.Asset) (map[string]time.Time, error) {
	byTicker := make(map[string][]*data.Asset, len(assets))
	for _, asset := range assets {
		byTicker[asset.Ticker] = append(byTicker[asset.Ticker], asset)
	}

	ends := make(map[string]time.Time, len(assets))

	for _, assetType := range massiveStockTypes {
		next := "https://api.massive.com/v3/reference/tickers"
		params := map[string]string{
			"active": "false",
			"sort":   "last_updated_utc",
			"order":  "desc",
			"limit":  "1000",
			"type":   assetType,
		}

		for next != "" && len(ends) < len(assets) {
			if err := api.limiter.Wait(ctx); err != nil {
				return nil, err
			}

			var page massiveResponse

			resp, err := api.client.R().SetContext(ctx).SetQueryParams(params).SetResult(&page).Get(next)
			if err != nil {
				return nil, err
			}

			if resp.StatusCode() >= 300 || page.Results == nil {
				return nil, fmt.Errorf("%w (%d): %s", ErrInvalidStatusCode, resp.StatusCode(), string(resp.Body()))
			}

			var records []*massiveStock
			if err := json.Unmarshal(*page.Results, &records); err != nil {
				return nil, fmt.Errorf("decode ended tickers: %w", err)
			}

			for _, record := range records {
				for _, asset := range byTicker[massiveTicker2PvTicker(record.Ticker)] {
					if end, ok := endDate(asset, record); ok && end.After(ends[asset.ID()]) {
						ends[asset.ID()] = end
					}
				}
			}

			next, params = page.Next, nil
		}
	}

	return ends, nil
}

// endDate returns the end date in the record of an ended ticker, when the record
// is about the asset with that ticker. Massive's FIGI is often empty, or that of
// a foreign listing, so a record with the asset's CIK matches too. An end before
// the asset was listed belongs to an older security.
func endDate(asset *data.Asset, record *massiveStock) (time.Time, bool) {
	sameCIK := record.CIK != "" && record.CIK == asset.CIK
	unidentified := record.CompositeFIGI == "" && (record.CIK == "" || asset.CIK == "")

	if record.CompositeFIGI != asset.CompositeFigi && !sameCIK && !unidentified {
		return time.Time{}, false
	}

	end, err := parseDay(record.DelistDate)
	if err != nil {
		return time.Time{}, false
	}

	if listed, err := parseDay(asset.ListingDate); err == nil && !end.After(listed) {
		return time.Time{}, false
	}

	return end, true
}

// parseDay reads the date of a timestamp such as 2026-12-18T00:00:00Z.
func parseDay(timestamp string) (time.Time, error) {
	day, _, _ := strings.Cut(timestamp, "T")

	return time.Parse(time.DateOnly, day)
}
