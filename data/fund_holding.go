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
package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// FundPortfolio is what a fund held on ReportDate, from one filing.
// Every share class of a fund has the same portfolio.
type FundPortfolio struct {
	// FundID is the SEC series ID, or the CIK when the fund has no series.
	FundID           string
	ReportDate       time.Time
	Tickers          []string
	CompositeFigis   []string
	SeriesID         string
	CIK              string
	RegistrantName   string
	FundName         string
	FiscalYearEnd    time.Time
	TotalAssets      *float64
	TotalLiabilities *float64
	NetAssets        *float64
	// CashNotInHoldings is cash the fund reports apart from its positions.
	CashNotInHoldings *float64
	Filed             time.Time
	SourceForm        string
	SourceAccession   string
	FetchedAt         time.Time
	// NumHoldings counts every holding in the filing, including those left
	// out of Holdings.
	NumHoldings int
	Holdings    []FundHolding
	// SourceFile labels the SEC bulk file it was read from, if any. It is
	// not stored.
	SourceFile string
}

// FundPortfolioLoad records that a SEC bulk file was read. It is sent after the
// file's portfolios and saved only if all of them were.
type FundPortfolioLoad struct {
	Label string
}

func (load *FundPortfolioLoad) SaveDB(ctx context.Context, portfolioTbl string, dbConn *pgxpool.Conn) error {
	return SaveFundPortfolioLoads(ctx, portfolioTbl, []string{load.Label}, dbConn)
}

// SaveFundPortfolioLoads records bulk files and filings that need not be read
// again.
func SaveFundPortfolioLoads(ctx context.Context, portfolioTbl string, labels []string, dbConn *pgxpool.Conn) error {
	if _, err := dbConn.Exec(ctx, fmt.Sprintf(`INSERT INTO %s (label, loaded_at) SELECT unnest($1::text[]), $2
		ON CONFLICT (label) DO UPDATE SET loaded_at = EXCLUDED.loaded_at`, portfolioTbl+FundPortfolioLoadsSuffix),
		labels, time.Now()); err != nil {
		return fmt.Errorf("record loaded files: %w", err)
	}

	return nil
}

// FundHolding is one position. CompositeFigi and Ticker identify the matched
// library asset and are empty when there is none.
type FundHolding struct {
	CompositeFigi      string
	Ticker             string
	ReportedTicker     string
	IssuerName         string
	Title              string
	IssuerLEI          string
	CUSIP              string
	ISIN               string
	Balance            *float64
	Units              string
	CurrencyCode       string
	ValueUSD           *float64
	PercentOfNetAssets *float64
	PayoffProfile      string
	AssetCategory      string
	IssuerCategory     string
	DerivativeCategory string
	Country            string
	FairValueLevel     *int16
}

func (portfolio *FundPortfolio) MarshalZerologObject(e *zerolog.Event) {
	e.Str("FundID", portfolio.FundID)
	e.Str("FundName", portfolio.FundName)
	e.Str("ReportDate", portfolio.ReportDate.Format("2006-01-02"))
	e.Int("Holdings", len(portfolio.Holdings))
	e.Str("SourceAccession", portfolio.SourceAccession)
}

var fundHoldingColumns = []string{
	"fund_id", "report_date", "line_number", "composite_figi", "ticker", "reported_ticker",
	"issuer_name", "title", "issuer_lei", "cusip", "isin", "balance", "units", "currency_code",
	"value_usd", "percent_of_net_assets", "payoff_profile", "asset_category", "issuer_category",
	"derivative_category", "country", "fair_value_level",
}

// SaveDB replaces the fund's portfolio for the report date in one
// transaction, unless a later filing is already stored. Either table name may
// be empty when the subscription does not store that data type.
func (portfolio *FundPortfolio) SaveDB(ctx context.Context, portfolioTbl, holdingTbl string, dbConn *pgxpool.Conn) error {
	tx, err := dbConn.Begin(ctx)
	if err != nil {
		return err
	}

	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			log.Error().Err(err).Msg("error rolling back fund portfolio transaction")
		}
	}()

	if portfolioTbl != "" {
		current, err := portfolio.savePortfolio(ctx, portfolioTbl, tx)
		if err != nil {
			return fmt.Errorf("save portfolio of %s: %w", portfolio.FundID, err)
		}

		if !current {
			return nil
		}
	}

	if holdingTbl != "" {
		if err := portfolio.saveHoldings(ctx, holdingTbl, tx); err != nil {
			return fmt.Errorf("save holdings of %s: %w", portfolio.FundID, err)
		}
	}

	return tx.Commit(ctx)
}

// savePortfolio upserts the portfolio row. It reports false when the stored
// row comes from a later filing.
func (portfolio *FundPortfolio) savePortfolio(ctx context.Context, tbl string, tx pgx.Tx) (bool, error) {
	sql := fmt.Sprintf(`INSERT INTO %[1]s (
		"fund_id", "report_date", "tickers", "composite_figis", "series_id", "cik",
		"registrant_name", "fund_name", "fiscal_year_end", "total_assets",
		"total_liabilities", "net_assets", "num_holdings", "filed", "source_form",
		"source_accession", "fetched_at", "cash_not_in_holdings"
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18
	) ON CONFLICT ON CONSTRAINT %[1]s_pkey DO UPDATE SET
		tickers = EXCLUDED.tickers,
		composite_figis = EXCLUDED.composite_figis,
		series_id = EXCLUDED.series_id,
		cik = EXCLUDED.cik,
		registrant_name = EXCLUDED.registrant_name,
		fund_name = EXCLUDED.fund_name,
		fiscal_year_end = EXCLUDED.fiscal_year_end,
		total_assets = EXCLUDED.total_assets,
		total_liabilities = EXCLUDED.total_liabilities,
		net_assets = EXCLUDED.net_assets,
		cash_not_in_holdings = EXCLUDED.cash_not_in_holdings,
		num_holdings = EXCLUDED.num_holdings,
		filed = EXCLUDED.filed,
		source_form = EXCLUDED.source_form,
		source_accession = EXCLUDED.source_accession,
		fetched_at = EXCLUDED.fetched_at
	WHERE (EXCLUDED.filed, EXCLUDED.source_accession) >= (%[1]s.filed, %[1]s.source_accession)`, tbl)

	var fiscalYearEnd *time.Time
	if !portfolio.FiscalYearEnd.IsZero() {
		fiscalYearEnd = &portfolio.FiscalYearEnd
	}

	tag, err := tx.Exec(ctx, sql, portfolio.FundID, portfolio.ReportDate, portfolio.Tickers,
		portfolio.CompositeFigis, textOrNil(portfolio.SeriesID), portfolio.CIK, portfolio.RegistrantName,
		portfolio.FundName, fiscalYearEnd, portfolio.TotalAssets, portfolio.TotalLiabilities,
		portfolio.NetAssets, portfolio.NumHoldings, portfolio.Filed, portfolio.SourceForm,
		portfolio.SourceAccession, portfolio.FetchedAt, portfolio.CashNotInHoldings)

	return tag.RowsAffected() > 0, err
}

func (portfolio *FundPortfolio) saveHoldings(ctx context.Context, tbl string, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE fund_id = $1 AND report_date = $2`, tbl),
		portfolio.FundID, portfolio.ReportDate); err != nil {
		return err
	}

	_, err := tx.CopyFrom(ctx, pgx.Identifier{tbl}, fundHoldingColumns,
		pgx.CopyFromSlice(len(portfolio.Holdings), func(i int) ([]any, error) {
			return portfolio.holdingRow(i), nil
		}))

	return err
}

// holdingRow returns the values of fundHoldingColumns for one holding.
func (portfolio *FundPortfolio) holdingRow(i int) []any {
	holding := &portfolio.Holdings[i]

	return []any{
		portfolio.FundID, portfolio.ReportDate, int32(i + 1),
		textOrNil(holding.CompositeFigi), textOrNil(holding.Ticker), textOrNil(holding.ReportedTicker),
		textOrNil(holding.IssuerName), textOrNil(holding.Title), textOrNil(holding.IssuerLEI),
		textOrNil(holding.CUSIP), textOrNil(holding.ISIN), holding.Balance, textOrNil(holding.Units),
		textOrNil(holding.CurrencyCode), holding.ValueUSD, holding.PercentOfNetAssets,
		textOrNil(holding.PayoffProfile), textOrNil(holding.AssetCategory), textOrNil(holding.IssuerCategory),
		textOrNil(holding.DerivativeCategory), textOrNil(holding.Country), holding.FairValueLevel,
	}
}

func textOrNil(s string) any {
	if s == "" {
		return nil
	}

	return s
}
