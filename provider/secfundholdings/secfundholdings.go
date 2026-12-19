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

// Package secfundholdings collects the holdings of mutual funds, ETFs and
// closed-end funds from SEC Form N-PORT: history from SEC's quarterly bulk
// data sets, and filings made since the last one from EDGAR.
package secfundholdings

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"golang.org/x/sync/errgroup"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
	"github.com/penny-vault/pvdata/provider"
	"github.com/penny-vault/pvdata/provider/edgar"
)

// DataSetsPageURL lists the bulk data sets. A variable so tests can point it
// at a local server.
var DataSetsPageURL = "https://www.sec.gov/data-research/sec-markets-data/form-n-port-data-sets"

const (
	// filingWorkers is how many EDGAR filings are read at once. The client
	// still keeps to SEC's request rate.
	filingWorkers = 4
	// recordEvery is how many skipped filings are recorded at a time.
	recordEvery = 500
	// maxMissedListed caps the tickers listed in the coverage summary; the
	// count is always complete.
	maxMissedListed = 50
)

func init() {
	provider.Register("sec-fund-holdings", &SECFundHoldings{})
}

type SECFundHoldings struct{}

func (p *SECFundHoldings) Name() string {
	return "SEC Fund Holdings"
}

func (p *SECFundHoldings) Description() string {
	return "Mutual fund, ETF and closed-end fund holdings from SEC Form N-PORT"
}

func (p *SECFundHoldings) ConfigDescription() map[string]string {
	return map[string]string{
		"userAgent": "User-Agent for SEC EDGAR requests, with a contact email (e.g. pvdata/1.0 user@email.com):",
		"rateLimit": "Maximum requests per second to SEC EDGAR (default and maximum 10):",
	}
}

func (p *SECFundHoldings) Datasets() map[string]provider.Dataset {
	return map[string]provider.Dataset{
		"Fund Holdings": {
			Name:        "Fund Holdings",
			Description: "Positions of mutual funds, ETFs and closed-end funds, except bonds and loans, once per fiscal quarter since 2019.",
			DataTypes: []*data.DataType{
				data.DataTypes[data.FundPortfolioKey],
				data.DataTypes[data.FundHoldingKey],
			},
			DateRange: func() (time.Time, time.Time) {
				return time.Date(2019, 9, 30, 0, 0, 0, 0, time.UTC), time.Now().UTC()
			},
			Fetch: fetchHoldings,
		},
	}
}

func fetchHoldings(ctx context.Context, sub *library.Subscription, out chan<- *data.Observation, exit chan<- data.RunSummary) {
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

	userAgent := strings.TrimSpace(sub.Config["userAgent"])
	if userAgent == "" {
		logger.Error().Msg("fund holdings: userAgent config is required by SEC")

		summary.Status = data.RunFailed

		return
	}

	run, err := newFetchRun(ctx, sub, userAgent)
	if err != nil {
		logger.Error().Err(err).Msg("fund holdings: could not start run")

		summary.Status = data.RunFailed

		return
	}

	run.send = func(obs *data.Observation) {
		obs.ObservationDate = time.Now()
		obs.SubscriptionID = sub.ID
		obs.SubscriptionName = sub.Name

		out <- obs

		if obs.FundPortfolio != nil {
			summary.NumObservations++
		}
	}

	if err := run.fetch(ctx); err != nil {
		logger.Error().Err(err).Msg("fund holdings: run incomplete; what is missing will be tried again next run")

		summary.Status = data.RunFailed
	}

	run.logCoverage(logger)
}

type storedFiling struct {
	filed     time.Time
	accession string
}

// fetchRun holds the state of one Fetch.
type fetchRun struct {
	sub       *library.Subscription
	client    *edgar.Client
	fetchedAt time.Time
	send      func(*data.Observation)
	matcher   Matcher
	index     *FundIndex
	funds     map[string]*data.Asset

	// since is set by --lookback: bulk files and filings from then on are
	// read again even when already stored.
	since time.Time
	// filtered is set by --ticker or --figi. Such a run reads only some
	// funds, so it records nothing as read.
	filtered bool
	// loads holds the bulk files and filings earlier runs read.
	loads map[string]bool
	// stored holds the filing each stored portfolio came from.
	stored map[portfolioKey]storedFiling

	bulkFiles   int
	filings     int
	holdings    int
	matched     int
	derivatives int
}

func newFetchRun(ctx context.Context, sub *library.Subscription, userAgent string) (*fetchRun, error) {
	if sub.DataTablesMap[data.FundPortfolioKey] == "" {
		return nil, fmt.Errorf("the subscription must include the %s data type", data.FundPortfolioKey)
	}

	run := &fetchRun{
		sub:       sub,
		client:    edgar.NewClient(userAgent, sub.Config["rateLimit"]),
		fetchedAt: time.Now(),
		loads:     make(map[string]bool),
		stored:    make(map[portfolioKey]storedFiling),
	}

	if lookback := provider.LookbackFromContext(ctx, 0); lookback > 0 {
		run.since = time.Now().UTC().Add(-lookback).Truncate(24 * time.Hour)
	}

	if err := run.loadLibraryState(ctx); err != nil {
		return nil, err
	}

	body, err := run.client.Get(ctx, edgar.FundTickersURL)
	if err != nil {
		return nil, err
	}

	classes, err := edgar.ParseFundClasses(body)
	if err != nil {
		return nil, err
	}

	if body, err = run.client.Get(ctx, edgar.IssuerTickerURL); err != nil {
		return nil, err
	}

	issuers, err := edgar.ParseIssuerCIKs(body)
	if err != nil {
		return nil, err
	}

	run.index = NewFundIndex(run.funds, classes, issuers)

	if ticker, figi := provider.SecurityFilterFromContext(ctx); ticker != "" || figi != "" {
		run.filtered = true
		run.index = run.index.Only(ticker, figi)
	}

	return run, nil
}

func (run *fetchRun) loadsTable() string {
	return run.sub.DataTablesMap[data.FundPortfolioKey] + data.FundPortfolioLoadsSuffix
}

// loadLibraryState reads the library's assets and what earlier runs stored.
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

	run.funds = edgar.ActiveFunds(assets)
	run.matcher = Matcher{Assets: data.BuildAssetIndex(assets)}

	if err := run.readLoads(ctx, conn); err != nil {
		return fmt.Errorf("read loaded files: %w", err)
	}

	if err := run.readStored(ctx, conn); err != nil {
		return fmt.Errorf("read stored portfolios: %w", err)
	}

	return nil
}

func (run *fetchRun) readLoads(ctx context.Context, conn *pgxpool.Conn) error {
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT label FROM %s`, run.loadsTable()))
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var label string
		if err := rows.Scan(&label); err != nil {
			return err
		}

		run.loads[label] = true
	}

	return rows.Err()
}

func (run *fetchRun) readStored(ctx context.Context, conn *pgxpool.Conn) error {
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT fund_id, report_date, filed, source_accession FROM %s`,
		run.sub.DataTablesMap[data.FundPortfolioKey]))
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			key    portfolioKey
			filing storedFiling
		)

		if err := rows.Scan(&key.fundID, &key.reportDate, &filing.filed, &filing.accession); err != nil {
			return err
		}

		run.stored[key] = filing
	}

	return rows.Err()
}

// recordLoads notes filings that need not be read again.
func (run *fetchRun) recordLoads(ctx context.Context, labels []string) error {
	if run.filtered || len(labels) == 0 {
		return nil
	}

	conn, err := run.sub.Library.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	return data.SaveFundPortfolioLoads(ctx, run.sub.DataTablesMap[data.FundPortfolioKey], labels, conn)
}

// needed reports whether a portfolio should be saved: none is stored, the
// stored one is from an earlier filing, or --lookback asked for it again.
func (run *fetchRun) needed(portfolio *data.FundPortfolio) bool {
	stored, ok := run.stored[portfolioKey{portfolio.FundID, portfolio.ReportDate}]
	if !ok || filedBefore(stored.filed, stored.accession, portfolio.Filed, portfolio.SourceAccession) {
		return true
	}

	return stored.accession == portfolio.SourceAccession && run.again(portfolio.Filed)
}

// again reports whether --lookback covers the date.
func (run *fetchRun) again(filed time.Time) bool {
	return !run.since.IsZero() && !filed.Before(run.since)
}

func (run *fetchRun) emit(portfolio *data.FundPortfolio) {
	for i := range portfolio.Holdings {
		switch {
		case portfolio.Holdings[i].DerivativeCategory != "":
			run.derivatives++
		case portfolio.Holdings[i].CompositeFigi != "":
			run.matched++
		}
	}

	run.holdings += len(portfolio.Holdings)
	run.stored[portfolioKey{portfolio.FundID, portfolio.ReportDate}] = storedFiling{portfolio.Filed, portfolio.SourceAccession}
	run.send(&data.Observation{FundPortfolio: portfolio})
}

// fetch reads the bulk files not yet loaded, oldest first, then the EDGAR
// filings made after the newest one.
func (run *fetchRun) fetch(ctx context.Context) error {
	logger := zerolog.Ctx(ctx)

	page, err := run.client.Get(ctx, DataSetsPageURL)
	if err != nil {
		return err
	}

	files := edgar.ParseBulkFileList(page, edgar.Host, bulkFileSuffix)
	if len(files) == 0 {
		return fmt.Errorf("no data sets listed at %s", DataSetsPageURL)
	}

	toLoad := FilesToLoad(files, run.loads, run.since)

	logger.Info().Int("Listed", len(files)).Int("Files", len(toLoad)).Msg("fund holdings: loading data sets")

	var failed []error

	for _, file := range toLoad {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if err := run.loadBulkFile(ctx, file); err != nil {
			logger.Error().Err(err).Str("File", file.Label).Msg("fund holdings: data set failed")

			failed = append(failed, fmt.Errorf("data set %s: %w", file.Label, err))
		}
	}

	if err := run.loadRecentFilings(ctx, files[len(files)-1].PeriodEnd.AddDate(0, 0, 1)); err != nil {
		failed = append(failed, err)
	}

	return errors.Join(failed...)
}

// FilesToLoad returns the bulk files to read: those not yet loaded or, with
// --lookback, every file that can hold filings made since then and no others.
func FilesToLoad(files []edgar.BulkFile, loaded map[string]bool, since time.Time) []edgar.BulkFile {
	var out []edgar.BulkFile

	for _, file := range files {
		if since.IsZero() && !loaded[file.Label] || !since.IsZero() && !file.PeriodEnd.Before(since) {
			out = append(out, file)
		}
	}

	return out
}

func (run *fetchRun) loadBulkFile(ctx context.Context, file edgar.BulkFile) error {
	path, err := run.client.Download(ctx, file.URL)
	if err != nil {
		return err
	}

	defer os.Remove(path)

	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()

	filings, err := ReadBulkFilings(ctx, &archive.Reader)
	if err != nil {
		return err
	}

	var portfolios []*data.FundPortfolio

	for _, portfolio := range LatestPortfolios(filings, run.index, run.fetchedAt) {
		if run.needed(portfolio) {
			portfolio.SourceFile = file.Label
			portfolios = append(portfolios, portfolio)
		}
	}

	count := len(portfolios)

	if err := ReadBulkHoldings(ctx, &archive.Reader, portfolios, run.matcher, maxHoldingsInMemory, run.emit); err != nil {
		return err
	}

	run.bulkFiles++

	zerolog.Ctx(ctx).Info().Str("File", file.Label).Int("Filings", len(filings)).Int("Portfolios", count).
		Msg("fund holdings: loaded data set")

	// Sent behind the portfolios so the file counts as loaded only once they
	// are all saved.
	if !run.filtered {
		run.send(&data.Observation{FundPortfolioLoad: &data.FundPortfolioLoad{Label: file.Label}})
	}

	return nil
}

// formIndexURLs returns the EDGAR form index of every quarter from start to
// end.
func formIndexURLs(start, end time.Time) []string {
	var out []string

	quarter := time.Date(start.Year(), (start.Month()-1)/3*3+1, 1, 0, 0, 0, 0, time.UTC)
	for ; !quarter.After(end); quarter = quarter.AddDate(0, 3, 0) {
		out = append(out, fmt.Sprintf("%s/Archives/edgar/full-index/%d/QTR%d/form.idx",
			edgar.Host, quarter.Year(), (int(quarter.Month())+2)/3))
	}

	return out
}

// recentEntries lists the filings made from start on, by registrants of
// library funds, that no earlier run has read.
func (run *fetchRun) recentEntries(ctx context.Context, start time.Time) ([]IndexEntry, error) {
	ciks := run.index.ciks()

	read := make(map[string]bool, len(run.stored))
	for _, filing := range run.stored {
		read[filing.accession] = true
	}

	var out []IndexEntry

	urls := formIndexURLs(start, time.Now().UTC())

	for i, url := range urls {
		body, err := run.client.Get(ctx, url)
		if errors.Is(err, edgar.ErrNotFound) && i == len(urls)-1 {
			// SEC publishes a quarter's index some time after it starts.
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("form index %s: %w", url, err)
		}

		for _, entry := range ParseFormIndex(body) {
			if !ciks[entry.CIK] || entry.Filed.Before(start) {
				continue
			}

			if (read[entry.Accession] || run.loads[entry.Accession]) && !run.again(entry.Filed) {
				continue
			}

			out = append(out, entry)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return filedBefore(out[i].Filed, out[i].Accession, out[j].Filed, out[j].Accession)
	})

	return out, nil
}

type filingResult struct {
	entry    IndexEntry
	filing   Filing
	holdings []data.FundHolding
	err      error
}

// loadRecentFilings reads filings from EDGAR one by one.
func (run *fetchRun) loadRecentFilings(ctx context.Context, start time.Time) error {
	logger := zerolog.Ctx(ctx)

	entries, err := run.recentEntries(ctx, start)
	if err != nil {
		return err
	}

	logger.Info().Int("Filings", len(entries)).Str("Since", start.Format(time.DateOnly)).
		Msg("fund holdings: reading recent filings")

	results := make(chan filingResult)

	go func() {
		defer close(results)

		var group errgroup.Group

		group.SetLimit(filingWorkers)

		for _, entry := range entries {
			group.Go(func() error {
				results <- run.readFiling(ctx, entry)

				return nil
			})
		}

		_ = group.Wait()
	}()

	var (
		failures int
		skipped  []string
	)

	for result := range results {
		if result.err != nil {
			failures++

			if ctx.Err() == nil {
				logger.Warn().Err(result.err).Str("Accession", result.entry.Accession).Msg("fund holdings: filing failed")
			}

			continue
		}

		run.filings++

		if portfolio := run.portfolioOf(result); portfolio != nil {
			run.emit(portfolio)
			continue
		}

		// Not a library fund, or replaced by a later filing. Saved filings
		// need no record: their portfolio row shows they were read.
		skipped = append(skipped, result.entry.Accession)

		if len(skipped) >= recordEvery {
			if err := run.recordLoads(ctx, skipped); err != nil {
				logger.Error().Err(err).Msg("fund holdings: skipped filings will be read again next run")
			}

			skipped = nil
		}
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	if err := run.recordLoads(ctx, skipped); err != nil {
		return err
	}

	if failures > 0 {
		return fmt.Errorf("%d of %d recent filings failed", failures, len(entries))
	}

	return nil
}

// readFiling downloads and parses a filing and matches its holdings. It
// changes nothing in run, so it can be called concurrently.
func (run *fetchRun) readFiling(ctx context.Context, entry IndexEntry) filingResult {
	result := filingResult{entry: entry}

	body, err := run.client.Get(ctx, entry.URL(edgar.Host))
	if err != nil {
		result.err = err

		return result
	}

	result.filing, result.holdings, result.err = ParseFiling(body, entry)

	if run.index.Find(result.filing) == nil {
		result.holdings = nil

		return result
	}

	for i := range result.holdings {
		run.matcher.Match(&result.holdings[i])
	}

	return result
}

// portfolioOf returns the portfolio to save for a filing, or nil.
func (run *fetchRun) portfolioOf(result filingResult) *data.FundPortfolio {
	fund := run.index.Find(result.filing)
	if fund == nil || !result.filing.usable() {
		return nil
	}

	portfolio := result.filing.portfolio(fund, run.fetchedAt)
	if !run.needed(portfolio) {
		return nil
	}

	SetHoldings(portfolio, result.holdings)

	return portfolio
}

// logCoverage logs how many holdings matched a library asset and which
// library funds have no portfolio stored.
func (run *fetchRun) logCoverage(logger *zerolog.Logger) {
	covered := make(map[string]bool)
	for key := range run.stored {
		covered[key.fundID] = true
	}

	found := make(map[string]bool)

	for id, fund := range run.index.funds() {
		if covered[id] {
			for _, asset := range fund.Assets {
				found[asset.Ticker] = true
			}
		}
	}

	event := logger.Info().
		Int("DataSets", run.bulkFiles).
		Int("RecentFilings", run.filings).
		Int("Holdings", run.holdings).
		Int("Derivatives", run.derivatives).
		Int("Matched", run.matched)

	if securities := run.holdings - run.derivatives; securities > 0 {
		event = event.Float64("MatchedPercent", 100*float64(run.matched)/float64(securities))
	}

	if !run.filtered {
		var missed []string

		for ticker := range run.funds {
			if !found[ticker] {
				missed = append(missed, ticker)
			}
		}

		sort.Strings(missed)

		event = event.Int("ActiveFunds", len(run.funds)).
			Int("Missed", len(missed)).
			Strs("MissedSample", missed[:min(len(missed), maxMissedListed)])
	}

	event.Msg("fund holdings: coverage summary")
}
