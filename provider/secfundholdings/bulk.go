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

package secfundholdings

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/edgar"
)

const (
	// bulkFileSuffix ends the names of SEC's N-PORT data sets.
	bulkFileSuffix = "_nport.zip"
	// maxHoldingsInMemory limits how many holdings ReadBulkHoldings keeps at
	// once. A file holds over five million.
	maxHoldingsInMemory = 500_000
)

// eachRow calls fn for every row of a data set table.
func eachRow(ctx context.Context, archive *zip.Reader, name string, columns []string, fn func(edgar.Row)) error {
	table, closer, err := edgar.OpenZipTable(archive, name, columns...)
	if err != nil {
		return err
	}
	defer closer.Close()

	for {
		row, err := table.Next()
		if errors.Is(err, io.EOF) {
			return ctx.Err()
		}

		if err != nil {
			return err
		}

		fn(row)

		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// ReadBulkFilings reads the header of every filing in a data set.
func ReadBulkFilings(ctx context.Context, archive *zip.Reader) ([]Filing, error) {
	byAccession := make(map[string]*Filing)

	err := eachRow(ctx, archive, "SUBMISSION.tsv",
		[]string{"ACCESSION_NUMBER", "FILING_DATE", "SUB_TYPE", "REPORT_ENDING_PERIOD", "REPORT_DATE"},
		func(row edgar.Row) {
			form := strings.TrimSpace(row.Get("SUB_TYPE"))
			if form != formNPORT && form != formNPORTAmended {
				return
			}

			accession := strings.Clone(row.Get("ACCESSION_NUMBER"))
			byAccession[accession] = &Filing{
				Accession:     accession,
				Form:          strings.Clone(form),
				Filed:         parseBulkDate(row.Get("FILING_DATE")),
				ReportDate:    parseBulkDate(row.Get("REPORT_DATE")),
				FiscalYearEnd: parseBulkDate(row.Get("REPORT_ENDING_PERIOD")),
			}
		})
	if err != nil {
		return nil, err
	}

	err = eachRow(ctx, archive, "REGISTRANT.tsv", []string{"ACCESSION_NUMBER", "CIK", "REGISTRANT_NAME"},
		func(row edgar.Row) {
			if filing, ok := byAccession[row.Get("ACCESSION_NUMBER")]; ok {
				filing.CIK, _ = strconv.Atoi(strings.TrimSpace(row.Get("CIK")))
				filing.Registrant = strings.Clone(cleanText(row.Get("REGISTRANT_NAME")))
			}
		})
	if err != nil {
		return nil, err
	}

	err = eachRow(ctx, archive, "FUND_REPORTED_INFO.tsv",
		[]string{"ACCESSION_NUMBER", "SERIES_NAME", "SERIES_ID", "TOTAL_ASSETS", "TOTAL_LIABILITIES", "NET_ASSETS", "CASH_NOT_RPTD_IN_C_OR_D"},
		func(row edgar.Row) {
			if filing, ok := byAccession[row.Get("ACCESSION_NUMBER")]; ok {
				filing.FundName = strings.Clone(cleanText(row.Get("SERIES_NAME")))
				filing.SeriesID = strings.Clone(cleanSeriesID(row.Get("SERIES_ID")))
				filing.TotalAssets = parseNumber(row.Get("TOTAL_ASSETS"))
				filing.TotalLiabilities = parseNumber(row.Get("TOTAL_LIABILITIES"))
				filing.NetAssets = parseNumber(row.Get("NET_ASSETS"))
				filing.CashNotInHoldings = parseNumber(row.Get("CASH_NOT_RPTD_IN_C_OR_D"))
			}
		})
	if err != nil {
		return nil, err
	}

	out := make([]Filing, 0, len(byAccession))
	for _, filing := range byAccession {
		out = append(out, *filing)
	}

	sort.Slice(out, func(i, j int) bool {
		return filedBefore(out[i].Filed, out[i].Accession, out[j].Filed, out[j].Accession)
	})

	return out, nil
}

// filedBefore orders filings by filing date, then accession number.
func filedBefore(filed time.Time, accession string, otherFiled time.Time, otherAccession string) bool {
	if !filed.Equal(otherFiled) {
		return filed.Before(otherFiled)
	}

	return accession < otherAccession
}

type portfolioKey struct {
	fundID     string
	reportDate time.Time
}

// LatestPortfolios returns the portfolio, without holdings, of each library
// fund and report date in filings, which must be in filing order. The latest
// filing wins.
func LatestPortfolios(filings []Filing, index *FundIndex, fetchedAt time.Time) []*data.FundPortfolio {
	latest := make(map[portfolioKey]*data.FundPortfolio)

	for i := range filings {
		filing := &filings[i]
		if !filing.usable() {
			continue
		}

		if fund := index.Find(*filing); fund != nil {
			latest[portfolioKey{fund.ID, filing.ReportDate}] = filing.portfolio(fund, fetchedAt)
		}
	}

	out := make([]*data.FundPortfolio, 0, len(latest))
	for _, portfolio := range latest {
		out = append(out, portfolio)
	}

	sort.Slice(out, func(i, j int) bool {
		return filedBefore(out[i].Filed, out[i].SourceAccession, out[j].Filed, out[j].SourceAccession)
	})

	return out
}

var holdingColumns = []string{
	"ACCESSION_NUMBER", "HOLDING_ID", "ISSUER_NAME", "ISSUER_LEI", "ISSUER_TITLE", "ISSUER_CUSIP",
	"BALANCE", "UNIT", "CURRENCY_CODE", "CURRENCY_VALUE", "PERCENTAGE", "PAYOFF_PROFILE",
	"ASSET_CAT", "ISSUER_TYPE", "INVESTMENT_COUNTRY", "FAIR_VALUE_LEVEL", "DERIVATIVE_CAT",
}

// ReadBulkHoldings fills in the holdings of the portfolios and passes each
// complete one to emit. The rows of a filing are not together in the file,
// so it reads the file several times, taking at most maxHoldings each time
// (or one filing, if larger).
func ReadBulkHoldings(ctx context.Context, archive *zip.Reader, portfolios []*data.FundPortfolio, matcher Matcher, maxHoldings int, emit func(*data.FundPortfolio)) error {
	counts := make(map[string]int, len(portfolios))
	for _, portfolio := range portfolios {
		counts[portfolio.SourceAccession] = 0
	}

	if err := eachRow(ctx, archive, "FUND_REPORTED_HOLDING.tsv", holdingColumns, func(row edgar.Row) {
		if n, ok := counts[row.Get("ACCESSION_NUMBER")]; ok {
			counts[row.Get("ACCESSION_NUMBER")] = n + 1
		}
	}); err != nil {
		return err
	}

	for start := 0; start < len(portfolios); {
		end, total := start, 0
		for end < len(portfolios) && (end == start || total+counts[portfolios[end].SourceAccession] <= maxHoldings) {
			total += counts[portfolios[end].SourceAccession]
			end++
		}

		batch := portfolios[start:end]

		if err := readHoldingBatch(ctx, archive, batch, counts, total); err != nil {
			return err
		}

		for i, portfolio := range batch {
			for j := range portfolio.Holdings {
				matcher.Match(&portfolio.Holdings[j])
			}

			SetHoldings(portfolio, portfolio.Holdings)
			emit(portfolio)

			// The receiver owns the holdings now; let them go once saved.
			batch[i] = nil
		}

		start = end
	}

	return nil
}

type holdingRef struct {
	portfolio *data.FundPortfolio
	position  int
}

func readHoldingBatch(ctx context.Context, archive *zip.Reader, batch []*data.FundPortfolio, counts map[string]int, total int) error {
	byAccession := make(map[string]*data.FundPortfolio, len(batch))
	for _, portfolio := range batch {
		portfolio.Holdings = make([]data.FundHolding, 0, counts[portfolio.SourceAccession])
		byAccession[portfolio.SourceAccession] = portfolio
	}

	refs := make(map[string]holdingRef, total)

	if err := eachRow(ctx, archive, "FUND_REPORTED_HOLDING.tsv", holdingColumns, func(row edgar.Row) {
		portfolio, ok := byAccession[row.Get("ACCESSION_NUMBER")]
		if !ok || isNestedDerivative(row) {
			return
		}

		refs[row.Get("HOLDING_ID")] = holdingRef{portfolio, len(portfolio.Holdings)}
		portfolio.Holdings = append(portfolio.Holdings, data.FundHolding{
			IssuerName:         cleanText(row.Get("ISSUER_NAME")),
			Title:              cleanText(row.Get("ISSUER_TITLE")),
			IssuerLEI:          cleanText(row.Get("ISSUER_LEI")),
			CUSIP:              cleanCUSIP(row.Get("ISSUER_CUSIP")),
			Balance:            parseNumber(row.Get("BALANCE")),
			Units:              cleanText(row.Get("UNIT")),
			CurrencyCode:       cleanText(row.Get("CURRENCY_CODE")),
			ValueUSD:           parseNumber(row.Get("CURRENCY_VALUE")),
			PercentOfNetAssets: parseNumber(row.Get("PERCENTAGE")),
			PayoffProfile:      strings.TrimSpace(row.Get("PAYOFF_PROFILE")),
			AssetCategory:      cleanText(row.Get("ASSET_CAT")),
			IssuerCategory:     cleanText(row.Get("ISSUER_TYPE")),
			DerivativeCategory: cleanText(row.Get("DERIVATIVE_CAT")),
			Country:            cleanText(row.Get("INVESTMENT_COUNTRY")),
			FairValueLevel:     parseFairValueLevel(row.Get("FAIR_VALUE_LEVEL")),
		})
	}); err != nil {
		return err
	}

	// A holding has one row per identifier; the first of each kind wins.
	return eachRow(ctx, archive, "IDENTIFIERS.tsv", []string{"HOLDING_ID", "IDENTIFIER_ISIN", "IDENTIFIER_TICKER"},
		func(row edgar.Row) {
			ref, ok := refs[row.Get("HOLDING_ID")]
			if !ok {
				return
			}

			holding := &ref.portfolio.Holdings[ref.position]
			if holding.ISIN == "" {
				holding.ISIN = strings.Clone(cleanISIN(row.Get("IDENTIFIER_ISIN")))
			}

			if holding.ReportedTicker == "" {
				holding.ReportedTicker = strings.Clone(cleanText(row.Get("IDENTIFIER_TICKER")))
			}
		})
}

// isNestedDerivative reports whether a row is the contract underneath an
// option or swaption. The data sets list it as a position of its own, with
// the value of the option, but without the fields every position has.
func isNestedDerivative(row edgar.Row) bool {
	return row.Get("DERIVATIVE_CAT") != "" && row.Get("PAYOFF_PROFILE") == "" && row.Get("FAIR_VALUE_LEVEL") == ""
}

// parseBulkDate parses a data set date such as 24-JUL-2026.
func parseBulkDate(s string) time.Time {
	t, err := time.Parse("02-Jan-2006", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}

	return t
}
