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

// Package expenseratio collects fund expense ratios from SEC EDGAR: N-1A
// prospectus fee tables from SEC's bulk risk/return summary data sets, and
// trust ratios from 10-K and 10-Q XBRL through the companyfacts API.
package expenseratio

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"golang.org/x/time/rate"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
	"github.com/penny-vault/pvdata/provider"
)

// EDGAR locations. Variables so tests can point them at a local server.
var (
	SECHost         = "https://www.sec.gov"
	DataSetsPageURL = "https://www.sec.gov/data-research/sec-markets-data/mutual-fund-prospectus-riskreturn-summary-data-sets"
	FundTickersURL  = "https://www.sec.gov/files/company_tickers_mf.json"
	IssuerTickerURL = "https://www.sec.gov/files/company_tickers.json"
	CompanyFactsURL = "https://data.sec.gov/api/xbrl/companyfacts/"
)

// maxRequestsPerSecond is SEC's fair-access limit.
const maxRequestsPerSecond = 10

func init() {
	provider.Register("expenseratio", &ExpenseRatios{})
}

type ExpenseRatios struct{}

func (e *ExpenseRatios) Name() string {
	return "Expense Ratios"
}

func (e *ExpenseRatios) Description() string {
	return "Fund expense ratios from SEC EDGAR prospectus fee tables and trust annual reports"
}

func (e *ExpenseRatios) ConfigDescription() map[string]string {
	return map[string]string{
		"userAgent": "User-Agent for SEC EDGAR requests, with a contact email (e.g. pvdata/1.0 user@email.com):",
		"rateLimit": "Maximum requests per second to SEC EDGAR (default and maximum 10):",
	}
}

func (e *ExpenseRatios) Datasets() map[string]provider.Dataset {
	return map[string]provider.Dataset{
		"Expense Ratios": {
			Name:        "Expense Ratios",
			Description: "Net and gross expense ratios of mutual funds, ETFs and exchange-traded trusts, with history.",
			DataTypes:   []*data.DataType{data.DataTypes[data.ExpenseRatioKey]},
			DateRange: func() (time.Time, time.Time) {
				return time.Date(2010, 10, 1, 0, 0, 0, 0, time.UTC), time.Now().UTC()
			},
			Fetch: fetchExpenseRatios,
		},
	}
}

func fetchExpenseRatios(ctx context.Context, sub *library.Subscription, out chan<- *data.Observation, exit chan<- data.RunSummary) {
	logger := zerolog.Ctx(ctx)

	summary := data.RunSummary{
		StartTime:        time.Now(),
		SubscriptionID:   sub.ID,
		SubscriptionName: sub.Name,
	}

	defer func() {
		summary.EndTime = time.Now()
		if summary.Status != data.RunFailed {
			summary.Status = data.RunSuccess
		}

		exit <- summary
	}()

	userAgent := strings.TrimSpace(sub.Config["userAgent"])
	if userAgent == "" {
		logger.Error().Msg("expense ratios: userAgent config is required by SEC")

		summary.Status = data.RunFailed

		return
	}

	run, err := newFetchRun(ctx, sub, userAgent)
	if err != nil {
		logger.Error().Err(err).Msg("expense ratios: could not start run")

		summary.Status = data.RunFailed

		return
	}

	emit := func(ratio data.ExpenseRatio) {
		out <- &data.Observation{
			ExpenseRatio:     &ratio,
			ObservationDate:  time.Now(),
			SubscriptionID:   sub.ID,
			SubscriptionName: sub.Name,
		}

		summary.NumObservations++
	}

	if err := run.prospectusRatios(ctx, emit); err != nil {
		logger.Error().Err(err).Msg("expense ratios: prospectus data sets failed")

		summary.Status = data.RunFailed
	}

	if ctx.Err() == nil {
		run.trustRatios(ctx, emit)
	}

	run.logCoverage(logger)
}

// fetchRun holds the state of one Fetch.
type fetchRun struct {
	sub       *library.Subscription
	client    *resty.Client
	fetchedAt time.Time

	funds     map[string]*data.Asset
	classes   map[string]FundClass
	issuers   map[string]int
	since     time.Time
	stored    map[string]bool
	found     map[string]data.ExpenseRatioMethod
	rejected  int
	fileCount int
}

func newFetchRun(ctx context.Context, sub *library.Subscription, userAgent string) (*fetchRun, error) {
	reqPerSec := maxRequestsPerSecond
	if r, err := strconv.Atoi(sub.Config["rateLimit"]); err == nil && r > 0 && r < reqPerSec {
		reqPerSec = r
	}

	run := &fetchRun{
		sub:       sub,
		client:    newClient(userAgent, rate.NewLimiter(rate.Limit(reqPerSec), 1)),
		fetchedAt: time.Now(),
		found:     make(map[string]data.ExpenseRatioMethod),
	}

	if err := run.loadLibraryState(ctx); err != nil {
		return nil, err
	}

	body, err := run.get(ctx, FundTickersURL)
	if err != nil {
		return nil, err
	}

	if run.classes, err = ParseFundClasses(body); err != nil {
		return nil, err
	}

	body, err = run.get(ctx, IssuerTickerURL)
	if err != nil {
		return nil, err
	}

	if run.issuers, err = ParseIssuerCIKs(body); err != nil {
		return nil, err
	}

	return run, nil
}

// loadLibraryState reads the active funds, the latest prospectus filing
// already stored, and which funds already have a ratio. --lookback overrides
// the stored filing date, to reload history after funds are added.
func (run *fetchRun) loadLibraryState(ctx context.Context) error {
	conn, err := run.sub.Library.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	assets, err := data.AllAssets(ctx, conn)
	if err != nil {
		return err
	}

	run.funds = filterFunds(ctx, ActiveFunds(assets))

	table := run.sub.DataTablesMap[data.ExpenseRatioKey]

	if err := conn.QueryRow(ctx, fmt.Sprintf(
		`SELECT coalesce(max(filed), '0001-01-01'::date) FROM %s WHERE method = $1`, table),
		string(data.ExpenseRatioProspectus)).Scan(&run.since); err != nil {
		return fmt.Errorf("read latest stored filing: %w", err)
	}

	if run.since.Year() <= 1 {
		run.since = time.Time{}
	}

	if lookback := provider.LookbackFromContext(ctx, 0); lookback > 0 {
		run.since = time.Now().Add(-lookback)
	}

	run.stored, err = storedFigis(ctx, conn, table)

	return err
}

func storedFigis(ctx context.Context, conn *pgxpool.Conn, table string) (map[string]bool, error) {
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT DISTINCT composite_figi FROM %s`, table))
	if err != nil {
		return nil, fmt.Errorf("read stored funds: %w", err)
	}
	defer rows.Close()

	out := make(map[string]bool)

	for rows.Next() {
		var figi string
		if err := rows.Scan(&figi); err != nil {
			return nil, err
		}

		out[strings.TrimSpace(figi)] = true
	}

	return out, rows.Err()
}

// filterFunds applies --ticker and --figi.
func filterFunds(ctx context.Context, funds map[string]*data.Asset) map[string]*data.Asset {
	ticker, figi := provider.SecurityFilterFromContext(ctx)
	if ticker == "" && figi == "" {
		return funds
	}

	out := make(map[string]*data.Asset)

	for key, asset := range funds {
		if (ticker != "" && strings.EqualFold(asset.Ticker, ticker)) || (figi != "" && asset.CompositeFigi == figi) {
			out[key] = asset
		}
	}

	return out
}

// prospectusRatios loads every bulk data set file that can hold filings made
// since the latest one stored.
func (run *fetchRun) prospectusRatios(ctx context.Context, emit func(data.ExpenseRatio)) error {
	logger := zerolog.Ctx(ctx)

	page, err := run.get(ctx, DataSetsPageURL)
	if err != nil {
		return err
	}

	files := FilesSince(ParseBulkFileList(page, SECHost), run.since)

	logger.Info().
		Time("Since", run.since).
		Int("Files", len(files)).
		Msg("expense ratios: loading prospectus data sets")

	for _, file := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		fees, err := run.loadBulkFile(ctx, file)
		if err != nil {
			return fmt.Errorf("data set %s: %w", file.Label, err)
		}

		ratios, implausible := ProspectusRatios(fees, run.classes, run.funds, run.fetchedAt)

		for _, fee := range implausible {
			logger.Warn().
				Str("Ticker", run.classes[fee.ClassID].Ticker).
				Str("ClassID", fee.ClassID).
				Str("Accession", fee.Accession).
				Float64("Net", fee.Net).
				Msg("expense ratios: skipped implausible fee table value")
		}

		for _, ratio := range ratios {
			run.found[ratio.CompositeFigi] = ratio.Method
			emit(ratio)
		}

		run.rejected += len(implausible)
		run.fileCount++

		logger.Info().
			Str("File", file.Label).
			Int("FeeTables", len(fees)).
			Int("Ratios", len(ratios)).
			Msg("expense ratios: loaded data set")
	}

	return nil
}

func (run *fetchRun) loadBulkFile(ctx context.Context, file BulkFile) ([]ProspectusFee, error) {
	tmp, err := os.CreateTemp("", "pvdata-rr-*.zip")
	if err != nil {
		return nil, err
	}

	path := tmp.Name()
	_ = tmp.Close()

	defer os.Remove(path)

	resp, err := run.client.R().SetContext(ctx).SetOutput(path).Get(file.URL)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", file.URL, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("download %s: status %d", file.URL, resp.StatusCode())
	}

	return ParseBulkZip(path)
}

// trustRatios reads companyfacts for active ETFs that are not N-1A share
// classes: grantor and commodity trusts such as GLD.
func (run *fetchRun) trustRatios(ctx context.Context, emit func(data.ExpenseRatio)) {
	logger := zerolog.Ctx(ctx)

	classTickers := make(map[string]bool, len(run.classes))
	for _, class := range run.classes {
		classTickers[class.Ticker] = true
	}

	for ticker, asset := range run.funds {
		if ctx.Err() != nil {
			return
		}

		if asset.AssetType != data.ETF || classTickers[ticker] {
			continue
		}

		cik, _ := strconv.Atoi(asset.CIK)
		if cik == 0 {
			cik = run.issuers[ticker]
		}

		if cik == 0 {
			continue
		}

		body, err := run.get(ctx, fmt.Sprintf("%sCIK%010d.json", CompanyFactsURL, cik))
		if errors.Is(err, errNotFound) {
			continue
		}

		if err != nil {
			logger.Warn().Err(err).Str("Ticker", ticker).Int("CIK", cik).Msg("expense ratios: companyfacts fetch failed")
			continue
		}

		facts, err := ParseCompanyFacts(body)
		if err != nil {
			logger.Warn().Err(err).Str("Ticker", ticker).Msg("expense ratios: companyfacts parse failed")
			continue
		}

		for _, ratio := range TrustRatios(facts, asset.Ticker, asset.CompositeFigi, run.fetchedAt) {
			if ratio.Net < 0 || ratio.Net >= maxPlausibleRatio {
				run.rejected++

				logger.Warn().Str("Ticker", ticker).Float64("Net", ratio.Net).
					Str("Accession", ratio.SourceAccession).Msg("expense ratios: skipped implausible trust ratio")

				continue
			}

			// Ratios come oldest first, so the latest one's method is kept.
			run.found[ratio.CompositeFigi] = ratio.Method

			emit(ratio)
		}
	}
}

// logCoverage logs how many funds got a ratio by each path this run, and
// which active funds have no ratio at all.
func (run *fetchRun) logCoverage(logger *zerolog.Logger) {
	byMethod := make(map[data.ExpenseRatioMethod]int)
	for _, method := range run.found {
		byMethod[method]++
	}

	missed := make(map[data.AssetType][]string)
	missedCount := 0

	for ticker, asset := range run.funds {
		if run.stored[asset.CompositeFigi] {
			continue
		}

		if _, ok := run.found[asset.CompositeFigi]; ok {
			continue
		}

		missed[asset.AssetType] = append(missed[asset.AssetType], ticker)
		missedCount++
	}

	event := logger.Info().
		Int("ActiveFunds", len(run.funds)).
		Int("DataSetFiles", run.fileCount).
		Int("Prospectus", byMethod[data.ExpenseRatioProspectus]).
		Int("AnnualReport", byMethod[data.ExpenseRatioAnnualReport]).
		Int("Computed", byMethod[data.ExpenseRatioComputed]).
		Int("SkippedImplausible", run.rejected).
		Int("Missed", missedCount)

	for assetType, tickers := range missed {
		sort.Strings(tickers)
		event = event.Strs("Missed"+string(assetType), tickers)
	}

	event.Msg("expense ratios: coverage summary")
}

var errNotFound = errors.New("not found")

func newClient(userAgent string, limiter *rate.Limiter) *resty.Client {
	return resty.New().
		SetHeader("User-Agent", userAgent).
		SetTimeout(10 * time.Minute).
		SetRetryCount(3).
		SetRetryWaitTime(5 * time.Second).
		AddRetryCondition(func(r *resty.Response, err error) bool {
			return err != nil || (r != nil && (r.StatusCode() == http.StatusTooManyRequests || r.StatusCode() >= 500))
		}).
		OnBeforeRequest(func(_ *resty.Client, r *resty.Request) error {
			return limiter.Wait(r.Context())
		})
}

func (run *fetchRun) get(ctx context.Context, url string) ([]byte, error) {
	resp, err := run.client.R().SetContext(ctx).Get(url)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}

	if resp.StatusCode() == http.StatusNotFound {
		return nil, errNotFound
	}

	if resp.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode())
	}

	return resp.Body(), nil
}
