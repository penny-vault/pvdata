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
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/pvindex"
)

// requiredViews are the published views the scores are calculated from.
var requiredViews = []string{"assets", "eod", "estimates", "fundamentals", "indices_snapshot", "metrics"}

const (
	// minCoverage is the number of stocks with a market cap a date needs.
	minCoverage = 1000
	// priceDays is how many days back a price or ratio may come from.
	priceDays = 10
	// estimateDays is how many days back a growth estimate may come from.
	estimateDays = 45
	// portfolioDays is how old a fund's latest portfolio may be.
	portfolioDays = 270
)

var fundTypes = []data.AssetType{data.MutualFund, data.ETF, data.ETN, data.CEF}

// missingViews returns the required views that are not published.
func missingViews(ctx context.Context, conn *pgxpool.Conn) ([]string, error) {
	var missing []string

	err := conn.QueryRow(ctx, `SELECT coalesce(array_agg(name ORDER BY name), '{}')
		FROM unnest($1::text[]) AS name WHERE to_regclass(name) IS NULL`, requiredViews).Scan(&missing)

	return missing, err
}

// each runs a query and calls scan for every row.
func each(ctx context.Context, conn *pgxpool.Conn, scan func(scan func(...any) error) error, sql string, args ...any) error {
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		if err := scan(rows.Scan); err != nil {
			return err
		}
	}

	return rows.Err()
}

// monthEnds returns the last date with enough market caps of every month that
// has ended. A month counts as ended once a later month has data.
func monthEnds(ctx context.Context, conn *pgxpool.Conn) ([]time.Time, error) {
	var out []time.Time

	err := each(ctx, conn, func(scan func(...any) error) error {
		var day time.Time
		if err := scan(&day); err != nil {
			return err
		}

		out = append(out, day)

		return nil
	}, `WITH days AS (
			SELECT event_date FROM metrics WHERE market_cap > 0
			GROUP BY event_date HAVING count(DISTINCT composite_figi) >= $1
		)
		SELECT max(event_date) FROM days
		WHERE event_date < (SELECT date_trunc('month', max(event_date)) FROM days)
		GROUP BY date_trunc('month', event_date) ORDER BY 1`, minCoverage)
	if err != nil {
		return nil, fmt.Errorf("find month ends: %w", err)
	}

	return out, nil
}

// storedDates returns the dates that have any of the series.
func storedDates(ctx context.Context, conn *pgxpool.Conn, tbl string, series []string) (map[time.Time]bool, error) {
	out := make(map[time.Time]bool)

	err := each(ctx, conn, func(scan func(...any) error) error {
		var day time.Time
		if err := scan(&day); err != nil {
			return err
		}

		out[day] = true

		return nil
	}, fmt.Sprintf(`SELECT DISTINCT event_date FROM %s WHERE series = ANY($1)`, tbl), series)
	if err != nil {
		return nil, fmt.Errorf("read calculated dates: %w", err)
	}

	return out, nil
}

// library holds what is read once and used for every date.
type library struct {
	stocks  []*data.Asset
	funds   map[string][]*data.Asset // by ticker, which can be reused
	actions map[string][]corporateAction
	reports map[string][]report
}

func loadLibrary(ctx context.Context, conn *pgxpool.Conn, start time.Time) (*library, error) {
	assets, err := data.AllAssets(ctx, conn, "assets")
	if err != nil {
		return nil, fmt.Errorf("load assets: %w", err)
	}

	lib := &library{
		funds:   make(map[string][]*data.Asset),
		actions: make(map[string][]corporateAction),
		reports: make(map[string][]report),
	}

	for _, asset := range assets {
		_, listed := pvindex.AllowedExchanges[asset.PrimaryExchange]
		if listed && asset.AssetType == data.CommonStock && asset.CompositeFigi != "" {
			lib.stocks = append(lib.stocks, asset)
		}

		if slices.Contains(fundTypes, asset.AssetType) && asset.CompositeFigi != "" {
			lib.funds[asset.Ticker] = append(lib.funds[asset.Ticker], asset)
		}
	}

	// Two sources can both have a day, so each day counts once.
	err = each(ctx, conn, func(scan func(...any) error) error {
		var (
			figi   string
			action corporateAction
		)

		if err := scan(&figi, &action.date, &action.dividend, &action.split); err != nil {
			return err
		}

		lib.actions[figi] = append(lib.actions[figi], action)

		return nil
	}, `SELECT composite_figi, event_date, max(dividend)::float8, max(split_factor)::float8
		FROM eod
		WHERE event_date >= $1 AND (dividend > 0 OR (split_factor > 0 AND split_factor <> 1))
		GROUP BY composite_figi, event_date ORDER BY composite_figi, event_date`,
		start.AddDate(-growthYears-2, 0, 0))
	if err != nil {
		return nil, fmt.Errorf("load dividends and splits: %w", err)
	}

	err = each(ctx, conn, func(scan func(...any) error) error {
		var (
			figi string
			r    report
		)

		if err := scan(&figi, &r.filed, &r.period, &r.shares, &r.totals[0], &r.totals[1], &r.totals[2], &r.totals[3]); err != nil {
			return err
		}

		lib.reports[figi] = append(lib.reports[figi], r)

		return nil
	}, `SELECT composite_figi, event_date, report_period, shares_basic::float8,
			coalesce(net_income_common_stock, 0)::float8, coalesce(revenues, 0)::float8,
			coalesce(equity, 0)::float8, coalesce(net_cash_flow_from_operations, 0)::float8
		FROM fundamentals
		WHERE dimension = 'ART' AND shares_basic > 0 AND composite_figi IS NOT NULL
			AND event_date IS NOT NULL AND report_period >= $1
		ORDER BY composite_figi, report_period, event_date`,
		start.AddDate(-growthYears-2, 0, 0))
	if err != nil {
		return nil, fmt.Errorf("load fundamentals: %w", err)
	}

	return lib, nil
}

// latest keeps the newest value that is not missing, and the larger one when
// two sources have the same day.
type latest struct {
	day   time.Time
	value float64
}

func (l *latest) add(day time.Time, value float64) {
	if value == 0 || day.Before(l.day) || day.Equal(l.day) && value <= l.value {
		return
	}

	l.day, l.value = day, value
}

type quote struct {
	marketCap, pb, ps, peForward, priceToCashFlow, price, growthEstimate latest
}

// loadQuotes reads the prices, ratios and growth estimates in use on a date.
func loadQuotes(ctx context.Context, conn *pgxpool.Conn, asOf time.Time) (map[string]*quote, error) {
	out := make(map[string]*quote)

	get := func(figi string) *quote {
		q, ok := out[figi]
		if !ok {
			q = &quote{}
			out[figi] = q
		}

		return q
	}

	err := each(ctx, conn, func(scan func(...any) error) error {
		var (
			figi                               string
			day                                time.Time
			marketCap, pb, ps, peForward, cash float64
		)

		if err := scan(&figi, &day, &marketCap, &pb, &ps, &peForward, &cash); err != nil {
			return err
		}

		q := get(figi)
		q.marketCap.add(day, marketCap)
		q.pb.add(day, pb)
		q.ps.add(day, ps)
		q.peForward.add(day, peForward)
		q.priceToCashFlow.add(day, cash)

		return nil
	}, `SELECT composite_figi, event_date, market_cap::float8, pb::float8, ps::float8,
			pe_forward::float8, price_to_cash_flow::float8
		FROM metrics WHERE event_date BETWEEN $1 AND $2`, asOf.AddDate(0, 0, -priceDays), asOf)
	if err != nil {
		return nil, fmt.Errorf("load metrics: %w", err)
	}

	read := func(field func(*quote) *latest) func(func(...any) error) error {
		return func(scan func(...any) error) error {
			var (
				figi  string
				day   time.Time
				value float64
			)

			if err := scan(&figi, &day, &value); err != nil {
				return err
			}

			field(get(figi)).add(day, value)

			return nil
		}
	}

	if err := each(ctx, conn, read(func(q *quote) *latest { return &q.price }),
		`SELECT composite_figi, event_date, close::float8 FROM eod WHERE event_date BETWEEN $1 AND $2`,
		asOf.AddDate(0, 0, -priceDays), asOf); err != nil {
		return nil, fmt.Errorf("load prices: %w", err)
	}

	if err := each(ctx, conn, read(func(q *quote) *latest { return &q.growthEstimate }),
		`SELECT composite_figi, event_date, value::float8 FROM estimates
		WHERE series = 'lt-growth' AND event_date BETWEEN $1 AND $2`,
		asOf.AddDate(0, 0, -estimateDays), asOf); err != nil {
		return nil, fmt.Errorf("load growth estimates: %w", err)
	}

	return out, nil
}

// stocksOn builds the scoring inputs of every US common stock trading on a
// date.
func (lib *library) stocksOn(quotes map[string]*quote, asOf time.Time) []stock {
	var out []stock

	seen := make(map[string]bool)

	for _, asset := range lib.stocks {
		q, ok := quotes[asset.CompositeFigi]
		if !ok || q.marketCap.value <= 0 || seen[asset.CompositeFigi] || !pvindex.AssetAliveOn(asset, asOf) {
			continue
		}

		seen[asset.CompositeFigi] = true
		out = append(out, newStock(asset, q, lib.actions[asset.CompositeFigi], lib.reports[asset.CompositeFigi], asOf))
	}

	return out
}

func newStock(asset *data.Asset, q *quote, actions []corporateAction, reports []report, asOf time.Time) stock {
	s := stock{
		ticker:  asset.Ticker,
		figi:    asset.CompositeFigi,
		company: companyOf(asset),
		cap:     q.marketCap.value,
		value: [numFactors]float64{
			yield(q.peForward.value), yield(q.pb.value), yield(q.ps.value), yield(q.priceToCashFlow.value), math.NaN(),
		},
	}

	// Operating cash flow means little for banks and insurers.
	if strings.Contains(strings.ToLower(asset.Sector), "financ") {
		s.value[3] = math.NaN()
	}

	if q.price.value > 0 {
		s.value[dividendFactor] = trailingDividends(actions, asOf) / q.price.value
	}

	s.growth[0] = math.NaN()
	if q.growthEstimate.value != 0 {
		s.growth[0] = q.growthEstimate.value
	}

	for i, growth := range historicalGrowth(reports, actions, asOf) {
		s.growth[i+1] = growth
	}

	return s
}

// companyOf identifies the company, so its share classes count once.
func companyOf(asset *data.Asset) string {
	if cik := strings.TrimLeft(strings.TrimSpace(asset.CIK), "0"); cik != "" {
		return cik
	}

	return asset.CompositeFigi
}

// fundOn returns the fund that used a ticker on a date, or nil. An active fund
// counts even before its listing date, because many of those dates are too
// late, but a fund that was listed on the date comes first.
func (lib *library) fundOn(ticker string, asOf time.Time) *data.Asset {
	var (
		best     *data.Asset
		bestRank int
	)

	for _, fund := range lib.funds[ticker] {
		listed := pvindex.AssetAliveOn(fund, asOf)
		rank := 0

		switch {
		case fund.Active && listed:
			rank = 3
		case listed && fund.DelistingDate != "":
			rank = 2
		case fund.Active:
			rank = 1
		}

		if rank > bestRank || (rank > 0 && rank == bestRank && preferFund(fund, best)) {
			best, bestRank = fund, rank
		}
	}

	return best
}

// preferFund breaks ties: the record updated last, then the lower FIGI.
func preferFund(a, b *data.Asset) bool {
	if !a.LastUpdated.Equal(b.LastUpdated) {
		return a.LastUpdated.After(b.LastUpdated)
	}

	return a.CompositeFigi < b.CompositeFigi
}

// loadPortfolios reads each fund's latest snapshot by a date, with its long
// positions.
func (lib *library) loadPortfolios(ctx context.Context, conn *pgxpool.Conn, asOf time.Time) ([]*portfolio, error) {
	var out []*portfolio

	// Indexes are in the same view, and have no fund.
	err := each(ctx, conn, func(scan func(...any) error) error {
		var (
			ticker       string
			constituents []data.IndexConstituent
		)

		if err := scan(&ticker, &constituents); err != nil {
			return err
		}

		asset := lib.fundOn(ticker, asOf)
		if asset == nil {
			return nil
		}

		fund := &portfolio{tickers: []string{ticker}, figis: []string{asset.CompositeFigi}}

		for _, held := range constituents {
			if held.Weight > 0 {
				fund.positions = append(fund.positions, position{held.CompositeFigi, held.Weight})
			}
		}

		out = append(out, fund)

		return nil
	}, `SELECT DISTINCT ON (index_ticker) index_ticker, constituents
		FROM indices_snapshot
		WHERE snapshot_date BETWEEN $2 AND $1 AND index_ticker = ANY($3)
		ORDER BY index_ticker, snapshot_date DESC`,
		asOf, asOf.AddDate(0, 0, -portfolioDays), slices.Collect(maps.Keys(lib.funds)))
	if err != nil {
		return nil, fmt.Errorf("load fund holdings: %w", err)
	}

	return out, nil
}
