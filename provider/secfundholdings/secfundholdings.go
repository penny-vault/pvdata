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

	"github.com/rs/zerolog"
	"golang.org/x/sync/errgroup"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/figi"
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
	// filingBatch is how many EDGAR filings are saved at a time.
	filingBatch = 200
	// overlapDays is how far before the last successful run a run starts, for
	// filings that reached EDGAR's index late.
	overlapDays = 7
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
			Description: "Holdings of mutual funds, ETFs and closed-end funds, except bonds, loans and derivatives, once per fiscal quarter since 2019.",
			DataTypes:   []*data.DataType{data.DataTypes[data.IndexSnapshotKey]},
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

	run.send = func(snapshot *data.IndexSnapshot) {
		out <- &data.Observation{
			IndexSnapshot:    snapshot,
			ObservationDate:  time.Now(),
			SubscriptionID:   sub.ID,
			SubscriptionName: sub.Name,
		}

		summary.NumObservations++
	}

	if err := run.fetch(ctx); err != nil {
		logger.Error().Err(err).Msg("fund holdings: run incomplete; the next run starts from the same date")

		summary.Status = data.RunFailed
	}

	logger.Info().
		Int("DataSets", run.bulkFiles).
		Int("RecentFilings", run.filings).
		Int("Portfolios", run.portfolios).
		Int("Snapshots", summary.NumObservations).
		Int("HoldingsWithoutFigi", run.resolver.unidentified).
		Msg("fund holdings: run summary")
}

// fetchRun holds the state of one Fetch.
type fetchRun struct {
	client   *edgar.Client
	send     func(*data.IndexSnapshot)
	resolver *Resolver
	index    *FundIndex

	// since is the first filing date to read, or zero to read everything.
	since time.Time

	bulkFiles  int
	filings    int
	portfolios int
}

func newFetchRun(ctx context.Context, sub *library.Subscription, userAgent string) (*fetchRun, error) {
	if sub.DataTablesMap[data.IndexSnapshotKey] == "" {
		return nil, fmt.Errorf("the subscription must include the %s data type", data.IndexSnapshotKey)
	}

	run := &fetchRun{client: edgar.NewClient(userAgent, sub.Config["rateLimit"])}

	if lookback := provider.LookbackFromContext(ctx, 0); lookback > 0 {
		run.since = time.Now().UTC().Add(-lookback).Truncate(24 * time.Hour)
	} else {
		last, err := sub.Library.LastSuccessfulRun(ctx, sub.ID)
		if err != nil {
			return nil, fmt.Errorf("find the last successful run: %w", err)
		}

		if !last.IsZero() {
			run.since = last.Truncate(24*time.Hour).AddDate(0, 0, -overlapDays)
		}
	}

	assets, err := loadAssets(ctx, sub.Library)
	if err != nil {
		return nil, fmt.Errorf("load assets: %w", err)
	}

	run.resolver = &Resolver{
		Assets:      data.BuildAssetIndex(assets),
		LookupCUSIP: figi.LookupCUSIPs,
		LookupISIN:  figi.LookupISINs,
		SaveCUSIPs:  sub.Library.AddCUSIPs,
		SaveISINs:   sub.Library.AddISINs,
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

	run.index = NewFundIndex(edgar.ActiveFunds(assets), classes, issuers)

	if ticker, figi := provider.SecurityFilterFromContext(ctx); ticker != "" || figi != "" {
		run.index = run.index.Only(ticker, figi)
	}

	return run, nil
}

func loadAssets(ctx context.Context, myLibrary *library.Library) ([]*data.Asset, error) {
	conn, err := myLibrary.AcquireWithTimeout(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()

	return data.AllAssets(ctx, conn)
}

// save resolves the portfolios' holdings and sends their snapshots in order.
func (run *fetchRun) save(ctx context.Context, portfolios []*Portfolio) error {
	if err := run.resolver.Resolve(ctx, portfolios...); err != nil {
		return err
	}

	for _, portfolio := range portfolios {
		for _, snapshot := range portfolio.Snapshots() {
			run.send(snapshot)
		}
	}

	run.portfolios += len(portfolios)

	return nil
}

// fetch reads the bulk files, oldest first, then the EDGAR filings made after
// the newest one. Amendments come after what they amend, so they replace it.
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

	toLoad := FilesToLoad(files, run.since)

	logger.Info().Int("Listed", len(files)).Int("Files", len(toLoad)).Msg("fund holdings: loading data sets")

	for _, file := range toLoad {
		if err := run.loadBulkFile(ctx, file); err != nil {
			return fmt.Errorf("data set %s: %w", file.Label, err)
		}
	}

	start := files[len(files)-1].PeriodEnd.AddDate(0, 0, 1)
	if run.since.After(start) {
		start = run.since
	}

	return run.loadRecentFilings(ctx, start)
}

// FilesToLoad returns the bulk files that can hold filings made since a date,
// or every file when the date is zero.
func FilesToLoad(files []edgar.BulkFile, since time.Time) []edgar.BulkFile {
	var out []edgar.BulkFile

	for _, file := range files {
		if !file.PeriodEnd.Before(since) {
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

	portfolios := LatestPortfolios(filings, run.index)

	if err := ReadBulkHoldings(ctx, &archive.Reader, portfolios, maxHoldingsInMemory, func(batch []*Portfolio) error {
		return run.save(ctx, batch)
	}); err != nil {
		return err
	}

	run.bulkFiles++

	zerolog.Ctx(ctx).Info().Str("File", file.Label).Int("Filings", len(filings)).Int("Portfolios", len(portfolios)).
		Msg("fund holdings: loaded data set")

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

// recentEntries lists the filings made from start on by registrants of library
// funds, in filing order.
func (run *fetchRun) recentEntries(ctx context.Context, start time.Time) ([]IndexEntry, error) {
	ciks := run.index.ciks()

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
			if ciks[entry.CIK] && !entry.Filed.Before(start) {
				out = append(out, entry)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return filedBefore(out[i].Filed, out[i].Accession, out[j].Filed, out[j].Accession)
	})

	return out, nil
}

// loadRecentFilings reads filings from EDGAR one by one.
func (run *fetchRun) loadRecentFilings(ctx context.Context, start time.Time) error {
	entries, err := run.recentEntries(ctx, start)
	if err != nil {
		return err
	}

	zerolog.Ctx(ctx).Info().Int("Filings", len(entries)).Str("Since", start.Format(time.DateOnly)).
		Msg("fund holdings: reading recent filings")

	for len(entries) > 0 {
		batch := entries[:min(filingBatch, len(entries))]
		entries = entries[len(batch):]

		portfolios, err := run.readFilings(ctx, batch)
		if err != nil {
			return err
		}

		if err := run.save(ctx, portfolios); err != nil {
			return err
		}

		run.filings += len(batch)
	}

	return nil
}

// readFilings downloads filings and returns the portfolios of library funds
// among them, in the order of the entries.
func (run *fetchRun) readFilings(ctx context.Context, entries []IndexEntry) ([]*Portfolio, error) {
	read := make([]*Portfolio, len(entries))

	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(filingWorkers)

	for i, entry := range entries {
		group.Go(func() error {
			body, err := run.client.Get(ctx, entry.URL(edgar.Host))
			if err != nil {
				return fmt.Errorf("filing %s: %w", entry.Accession, err)
			}

			filing, holdings, err := ParseFiling(body, entry)
			if err != nil {
				// It will not read better next time, so go on without it.
				zerolog.Ctx(ctx).Error().Err(err).Str("Accession", entry.Accession).Msg("fund holdings: skipped unreadable filing")

				return nil
			}

			if fund := run.index.Find(filing); fund != nil && filing.usable() {
				read[i] = &Portfolio{Fund: fund, ReportDate: filing.ReportDate, Accession: filing.Accession, Holdings: holdings}
			}

			return nil
		})
	}

	if err := group.Wait(); err != nil {
		return nil, err
	}

	portfolios := make([]*Portfolio, 0, len(read))

	for _, portfolio := range read {
		if portfolio != nil {
			portfolios = append(portfolios, portfolio)
		}
	}

	return portfolios, nil
}
