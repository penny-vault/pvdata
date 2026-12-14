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

// Package fundfee collects fund expense ratios and loads from SEC EDGAR:
// N-1A prospectus fee tables from SEC's bulk risk/return summary data sets,
// grantor and commodity trust expense ratios from 10-K and 10-Q XBRL, and
// unit investment trust expense ratios from their prospectus documents.
package fundfee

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
	SubmissionsURL  = "https://data.sec.gov/submissions/"
)

const (
	// maxRequestsPerSecond is SEC's fair-access limit.
	maxRequestsPerSecond = 10
	// maxMissedListed caps the tickers listed per asset type in the
	// coverage summary; the count is always complete.
	maxMissedListed = 50
)

func init() {
	provider.Register("fundfee", &FundFees{})
}

type FundFees struct{}

func (f *FundFees) Name() string {
	return "Fund Fees"
}

func (f *FundFees) Description() string {
	return "Fund expense ratios and loads from SEC EDGAR prospectuses and trust annual reports"
}

func (f *FundFees) ConfigDescription() map[string]string {
	return map[string]string{
		"userAgent": "User-Agent for SEC EDGAR requests, with a contact email (e.g. pvdata/1.0 user@email.com):",
		"rateLimit": "Maximum requests per second to SEC EDGAR (default and maximum 10):",
	}
}

func (f *FundFees) Datasets() map[string]provider.Dataset {
	return map[string]provider.Dataset{
		"Fund Fees": {
			Name:        "Fund Fees",
			Description: "Net and gross expense ratios, sales loads and redemption fees of mutual funds, ETFs and exchange-traded trusts, with history.",
			DataTypes:   []*data.DataType{data.DataTypes[data.FundFeeKey]},
			DateRange: func() (time.Time, time.Time) {
				return time.Date(2010, 10, 1, 0, 0, 0, 0, time.UTC), time.Now().UTC()
			},
			Fetch: fetchFundFees,
		},
	}
}

func fetchFundFees(ctx context.Context, sub *library.Subscription, out chan<- *data.Observation, exit chan<- data.RunSummary) {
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
		logger.Error().Msg("fund fees: userAgent config is required by SEC")

		summary.Status = data.RunFailed

		return
	}

	run, err := newFetchRun(ctx, sub, userAgent)
	if err != nil {
		logger.Error().Err(err).Msg("fund fees: could not start run")

		summary.Status = data.RunFailed

		return
	}

	run.emit = func(fee data.FundFee) {
		out <- &data.Observation{
			FundFee:          &fee,
			ObservationDate:  time.Now(),
			SubscriptionID:   sub.ID,
			SubscriptionName: sub.Name,
		}

		summary.NumObservations++
	}

	if err := run.prospectusFundFees(ctx); err != nil {
		logger.Error().Err(err).Msg("fund fees: prospectus data sets failed")

		summary.Status = data.RunFailed
	}

	if ctx.Err() == nil {
		run.companyFactsFundFees(ctx)
	}

	run.logCoverage(logger)
}

// fetchRun holds the state of one Fetch.
type fetchRun struct {
	sub       *library.Subscription
	client    *resty.Client
	fetchedAt time.Time
	emit      func(data.FundFee)

	funds          map[string]*data.Asset
	classes        map[string]FundClass
	issuers        map[string]int
	since          time.Time
	loadedFiles    map[string]bool
	storedFigis    map[string]bool
	storedTrustAcc map[string]bool

	found       map[string]string
	rejected    int
	wrongFiler  int
	fileCount   int
	failedFiles []string
}

// Coverage paths for the summary log.
const (
	pathProspectus    = "Prospectus"
	pathReported      = "Reported"
	pathComputed      = "Computed"
	pathUnitTrust     = "UnitTrust"
	pathClosedEndFund = "ClosedEndFund"
)

func newFetchRun(ctx context.Context, sub *library.Subscription, userAgent string) (*fetchRun, error) {
	reqPerSec := maxRequestsPerSecond
	if r, err := strconv.Atoi(sub.Config["rateLimit"]); err == nil && r > 0 && r < reqPerSec {
		reqPerSec = r
	}

	run := &fetchRun{
		sub:       sub,
		client:    newClient(userAgent, rate.NewLimiter(rate.Limit(reqPerSec), 1)),
		fetchedAt: time.Now(),
		found:     make(map[string]string),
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

// loadLibraryState reads the active funds, which data set files have
// loaded, which funds already have fees, and which unit investment trust
// prospectus filings are already stored.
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

	table := run.sub.DataTablesMap[data.FundFeeKey]

	if err := run.loadFileRecord(ctx, conn); err != nil {
		return err
	}

	if run.storedFigis, err = distinctColumn(ctx, conn,
		fmt.Sprintf(`SELECT DISTINCT composite_figi FROM %s`, table)); err != nil {
		return err
	}

	run.storedTrustAcc, err = distinctColumn(ctx, conn,
		fmt.Sprintf(`SELECT DISTINCT source_accession FROM %s WHERE method = '%s' AND class_id IS NULL`,
			table, data.FundFeeProspectus))

	return err
}

// loadFileRecord reads which data set files have loaded. The newest loaded
// file is loaded again each run in case SEC reissues it; --lookback reloads
// every file covering the lookback window, to fill history after funds are
// added.
func (run *fetchRun) loadFileRecord(ctx context.Context, conn *pgxpool.Conn) error {
	rows, err := conn.Query(ctx, fmt.Sprintf(`SELECT label, period_end FROM %s`, run.filesTable()))
	if err != nil {
		return fmt.Errorf("read loaded data set files: %w", err)
	}
	defer rows.Close()

	run.loadedFiles = make(map[string]bool)

	for rows.Next() {
		var (
			label     string
			periodEnd time.Time
		)

		if err := rows.Scan(&label, &periodEnd); err != nil {
			return err
		}

		run.loadedFiles[label] = true

		if periodEnd.After(run.since) {
			run.since = periodEnd
		}
	}

	if lookback := provider.LookbackFromContext(ctx, 0); lookback > 0 {
		run.since = time.Now().Add(-lookback)
	}

	return rows.Err()
}

// recordFileLoaded notes that a data set file loaded. Runs limited by
// --ticker or --figi load only some funds, so they record nothing.
func (run *fetchRun) recordFileLoaded(ctx context.Context, file BulkFile) error {
	if ticker, figi := provider.SecurityFilterFromContext(ctx); ticker != "" || figi != "" {
		return nil
	}

	conn, err := run.sub.Library.AcquireWithTimeout(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	_, err = conn.Exec(ctx, fmt.Sprintf(`INSERT INTO %s (label, period_end, loaded_at) VALUES ($1, $2, $3)
		ON CONFLICT (label) DO UPDATE SET period_end = EXCLUDED.period_end, loaded_at = EXCLUDED.loaded_at`,
		run.filesTable()), file.Label, file.PeriodEnd, time.Now())
	if err != nil {
		return fmt.Errorf("record data set file %s: %w", file.Label, err)
	}

	return nil
}

func (run *fetchRun) filesTable() string {
	return run.sub.DataTablesMap[data.FundFeeKey] + data.FundFeeFilesSuffix
}

func distinctColumn(ctx context.Context, conn *pgxpool.Conn, sql string) (map[string]bool, error) {
	rows, err := conn.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("read stored fund fees: %w", err)
	}
	defer rows.Close()

	out := make(map[string]bool)

	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}

		out[strings.TrimSpace(value)] = true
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

// prospectusFundFees loads every bulk data set file not yet loaded, oldest
// first. A file that fails is logged and skipped; it has no record, so the
// next run tries it again. It returns an error when any file failed.
func (run *fetchRun) prospectusFundFees(ctx context.Context) error {
	logger := zerolog.Ctx(ctx)

	page, err := run.get(ctx, DataSetsPageURL)
	if err != nil {
		return err
	}

	files := FilesToLoad(ParseBulkFileList(page, SECHost), run.loadedFiles, run.since)

	logger.Info().
		Int("Loaded", len(run.loadedFiles)).
		Int("Files", len(files)).
		Msg("fund fees: loading prospectus data sets")

	for _, file := range files {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		fees, err := run.loadBulkFile(ctx, file)
		if err != nil {
			logger.Error().Err(err).Str("File", file.Label).Msg("fund fees: data set file failed; will retry next run")

			run.failedFiles = append(run.failedFiles, file.Label)

			continue
		}

		fundFees, implausible := ProspectusFundFees(fees, run.classes, run.funds, run.fetchedAt)

		for _, fee := range implausible {
			logger.Warn().
				Str("Ticker", run.classes[fee.ClassID].Ticker).
				Str("ClassID", fee.ClassID).
				Str("Accession", fee.Accession).
				Float64("NetExpenseRatio", fee.Net).
				Msg("fund fees: skipped implausible expense ratio")
		}

		for _, fee := range fundFees {
			run.found[fee.CompositeFigi] = pathProspectus
			run.emit(fee)
		}

		run.rejected += len(implausible)
		run.fileCount++

		logger.Info().
			Str("File", file.Label).
			Int("FeeTables", len(fees)).
			Int("FundFees", len(fundFees)).
			Msg("fund fees: loaded data set")

		if err := run.recordFileLoaded(ctx, file); err != nil {
			logger.Error().Err(err).Str("File", file.Label).Msg("fund fees: could not record data set file; it will load again next run")
		}
	}

	if len(run.failedFiles) > 0 {
		return fmt.Errorf("%d data set files failed: %s", len(run.failedFiles), strings.Join(run.failedFiles, ", "))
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

// companyFactsFundFees covers active ETFs and closed-end funds that are not
// N-1A share classes. Grantor and commodity trusts such as GLD report an
// expense ratio in companyfacts, and closed-end funds such as PDI tag their
// fee table there. Unit investment trusts such as SPY have no companyfacts
// and state their fee only in their prospectus.
func (run *fetchRun) companyFactsFundFees(ctx context.Context) {
	logger := zerolog.Ctx(ctx)

	classTickers := make(map[string]bool, len(run.classes))
	for _, class := range run.classes {
		classTickers[class.Ticker] = true
	}

	for ticker, asset := range run.funds {
		if ctx.Err() != nil {
			return
		}

		if (asset.AssetType != data.ETF && asset.AssetType != data.CEF) || classTickers[ticker] {
			continue
		}

		cik, _ := strconv.Atoi(asset.CIK)
		if cik == 0 {
			cik = run.issuers[ticker]
		}

		if cik == 0 {
			continue
		}

		fundLogger := logger.With().Str("Ticker", ticker).Int("CIK", cik).Logger()

		found, err := run.companyFactsFees(ctx, asset, cik)
		if err != nil {
			fundLogger.Warn().Err(err).Msg("fund fees: companyfacts failed")
			continue
		}

		if found || asset.AssetType != data.ETF {
			continue
		}

		if err := run.unitTrustFees(ctx, asset, cik); err != nil {
			fundLogger.Warn().Err(err).Msg("fund fees: unit trust prospectus failed")
		}
	}
}

// companyFactsFees emits a trust's or closed-end fund's fees from
// companyfacts. It reports whether there were any.
func (run *fetchRun) companyFactsFees(ctx context.Context, asset *data.Asset, cik int) (bool, error) {
	body, err := run.get(ctx, fmt.Sprintf("%sCIK%010d.json", CompanyFactsURL, cik))
	if errors.Is(err, errNotFound) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if !run.sameFiler(ctx, body, asset) {
		return false, nil
	}

	facts, err := ParseCompanyFacts(body)
	if err != nil {
		return false, err
	}

	var fees []data.FundFee
	if asset.AssetType == data.CEF {
		fees = ClosedEndFundFees(facts, asset.Ticker, asset.CompositeFigi, run.fetchedAt)
	} else {
		fees = TrustFundFees(facts, asset.Ticker, asset.CompositeFigi, run.fetchedAt)
	}

	for _, fee := range fees {
		if !plausibleFraction(fee.NetExpenseRatio) {
			run.rejected++

			zerolog.Ctx(ctx).Warn().Str("Ticker", asset.Ticker).Float64("NetExpenseRatio", fee.NetExpenseRatio).
				Str("Accession", fee.SourceAccession).Msg("fund fees: skipped implausible expense ratio from companyfacts")

			continue
		}

		// Fees come oldest first, so the latest one's path is kept.
		switch {
		case asset.AssetType == data.CEF:
			run.found[fee.CompositeFigi] = pathClosedEndFund
		case fee.Method == data.FundFeeComputed:
			run.found[fee.CompositeFigi] = pathComputed
		default:
			run.found[fee.CompositeFigi] = pathReported
		}

		run.emit(fee)
	}

	return len(fees) > 0, nil
}

// sameFiler reports whether an SEC document belongs to the asset's fund,
// counting and logging the assets whose CIK points at another filer.
func (run *fetchRun) sameFiler(ctx context.Context, body []byte, asset *data.Asset) bool {
	filer := FilerName(body)
	if SameFiler(filer, asset.Name) {
		return true
	}

	run.wrongFiler++

	zerolog.Ctx(ctx).Debug().Str("Ticker", asset.Ticker).Str("AssetName", asset.Name).Str("Filer", filer).
		Str("CIK", asset.CIK).Msg("fund fees: CIK belongs to another filer; skipped")

	return false
}

// unitTrustFees reads a unit investment trust's 485BPOS prospectuses, newest
// first, skipping those already stored. It stops at the first document
// without a recognizable fee table: an ETF that is not a unit trust, or a
// filing older than the layouts it reads.
func (run *fetchRun) unitTrustFees(ctx context.Context, asset *data.Asset, cik int) error {
	body, err := run.get(ctx, fmt.Sprintf("%sCIK%010d.json", SubmissionsURL, cik))
	if errors.Is(err, errNotFound) {
		return nil
	}

	if err != nil {
		return err
	}

	if !run.sameFiler(ctx, body, asset) {
		return nil
	}

	filings, err := ParseProspectusFilings(body)
	if err != nil {
		return err
	}

	for _, filing := range filings {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if run.storedTrustAcc[filing.Accession] {
			run.found[asset.CompositeFigi] = pathUnitTrust
			continue
		}

		// Some filings before 2002 list a primary document EDGAR no longer
		// serves; like a document with no fee table, it ends the walk.
		document, err := run.get(ctx, filing.URL(SECHost, cik))
		if errors.Is(err, errNotFound) {
			return nil
		}

		if err != nil {
			return err
		}

		fee, ok := ParseUITFeeTable(document)
		if !ok || !plausibleFraction(fee.Net) {
			return nil
		}

		run.found[asset.CompositeFigi] = pathUnitTrust

		run.emit(data.FundFee{
			Ticker:            asset.Ticker,
			CompositeFigi:     asset.CompositeFigi,
			EffectiveDate:     filing.Filed,
			Filed:             filing.Filed,
			NetExpenseRatio:   fee.Net,
			GrossExpenseRatio: plausibleOrNil(fee.Gross),
			Method:            data.FundFeeProspectus,
			SourceForm:        "485BPOS",
			SourceAccession:   filing.Accession,
			FetchedAt:         run.fetchedAt,
		})
	}

	return nil
}

// logCoverage logs how many funds got fees by each path this run, and which
// active funds have none at all.
func (run *fetchRun) logCoverage(logger *zerolog.Logger) {
	byPath := make(map[string]int)
	for _, path := range run.found {
		byPath[path]++
	}

	missed := make(map[data.AssetType][]string)
	missedCount := 0

	for ticker, asset := range run.funds {
		if run.storedFigis[asset.CompositeFigi] {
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
		Int(pathProspectus, byPath[pathProspectus]).
		Int(pathReported, byPath[pathReported]).
		Int(pathComputed, byPath[pathComputed]).
		Int(pathUnitTrust, byPath[pathUnitTrust]).
		Int(pathClosedEndFund, byPath[pathClosedEndFund]).
		Int("SkippedImplausible", run.rejected).
		Int("SkippedOtherFiler", run.wrongFiler).
		Int("Missed", missedCount)

	for assetType, tickers := range missed {
		sort.Strings(tickers)

		event = event.Int("Missed"+string(assetType), len(tickers)).
			Strs("Missed"+string(assetType)+"Sample", tickers[:min(len(tickers), maxMissedListed)])
	}

	event.Msg("fund fees: coverage summary")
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
