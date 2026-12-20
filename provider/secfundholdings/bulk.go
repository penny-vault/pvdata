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
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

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
		[]string{"ACCESSION_NUMBER", "FILING_DATE", "SUB_TYPE", "REPORT_DATE"},
		func(row edgar.Row) {
			form := strings.TrimSpace(row.Get("SUB_TYPE"))
			if form != formNPORT && form != formNPORTAmended {
				return
			}

			accession := strings.Clone(row.Get("ACCESSION_NUMBER"))
			byAccession[accession] = &Filing{
				Accession:  accession,
				Filed:      parseBulkDate(row.Get("FILING_DATE")),
				ReportDate: parseBulkDate(row.Get("REPORT_DATE")),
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
		[]string{"ACCESSION_NUMBER", "SERIES_ID"},
		func(row edgar.Row) {
			if filing, ok := byAccession[row.Get("ACCESSION_NUMBER")]; ok {
				filing.SeriesID = strings.Clone(cleanSeriesID(row.Get("SERIES_ID")))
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
func LatestPortfolios(filings []Filing, index *FundIndex) []*Portfolio {
	var all []*Portfolio

	latest := make(map[portfolioKey]*Portfolio)

	for i := range filings {
		filing := &filings[i]

		fund := index.Find(*filing)
		if fund == nil || !filing.usable() {
			continue
		}

		portfolio := &Portfolio{Fund: fund, ReportDate: filing.ReportDate, Accession: filing.Accession}
		latest[portfolioKey{fund.ID, filing.ReportDate}] = portfolio
		all = append(all, portfolio)
	}

	return slices.DeleteFunc(all, func(portfolio *Portfolio) bool {
		return latest[portfolioKey{portfolio.Fund.ID, portfolio.ReportDate}] != portfolio
	})
}

var holdingColumns = []string{
	"ACCESSION_NUMBER", "HOLDING_ID", "ISSUER_CUSIP", "PERCENTAGE", "PAYOFF_PROFILE", "ASSET_CAT", "DERIVATIVE_CAT",
}

// ReadBulkHoldings fills in the holdings of the portfolios and passes complete
// ones to save, some at a time. The rows of a filing are not together in the
// file, so it reads the file several times, taking at most maxHoldings each
// time (or one filing, if larger).
func ReadBulkHoldings(ctx context.Context, archive *zip.Reader, portfolios []*Portfolio, maxHoldings int, save func([]*Portfolio) error) error {
	counts := make(map[string]int, len(portfolios))
	for _, portfolio := range portfolios {
		counts[portfolio.Accession] = 0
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
		for end < len(portfolios) && (end == start || total+counts[portfolios[end].Accession] <= maxHoldings) {
			total += counts[portfolios[end].Accession]
			end++
		}

		batch := portfolios[start:end]

		if err := readHoldingBatch(ctx, archive, batch, counts); err != nil {
			return err
		}

		if err := save(batch); err != nil {
			return err
		}

		// Let the saved holdings go.
		clear(batch)

		start = end
	}

	return nil
}

func readHoldingBatch(ctx context.Context, archive *zip.Reader, batch []*Portfolio, counts map[string]int) error {
	byAccession := make(map[string]*Portfolio, len(batch))
	total := 0

	for _, portfolio := range batch {
		portfolio.Holdings = make([]Holding, 0, counts[portfolio.Accession])
		byAccession[portfolio.Accession] = portfolio
		total += counts[portfolio.Accession]
	}

	type position struct {
		portfolio *Portfolio
		at        int
	}

	byID := make(map[string]position, total)

	if err := eachRow(ctx, archive, "FUND_REPORTED_HOLDING.tsv", holdingColumns, func(row edgar.Row) {
		portfolio, ok := byAccession[row.Get("ACCESSION_NUMBER")]
		if !ok {
			return
		}

		byID[strings.Clone(row.Get("HOLDING_ID"))] = position{portfolio, len(portfolio.Holdings)}
		portfolio.Holdings = append(portfolio.Holdings, Holding{
			CUSIP:              strings.Clone(cleanCUSIP(row.Get("ISSUER_CUSIP"))),
			Weight:             parseWeight(row.Get("PERCENTAGE"), row.Get("PAYOFF_PROFILE")),
			AssetCategory:      strings.Clone(cleanText(row.Get("ASSET_CAT"))),
			DerivativeCategory: strings.Clone(cleanText(row.Get("DERIVATIVE_CAT"))),
		})
	}); err != nil {
		return err
	}

	// ISINs are in a table of their own.
	return eachRow(ctx, archive, "IDENTIFIERS.tsv", []string{"HOLDING_ID", "IDENTIFIER_ISIN"}, func(row edgar.Row) {
		isin := cleanISIN(row.Get("IDENTIFIER_ISIN"))
		if isin == "" {
			return
		}

		if found, ok := byID[row.Get("HOLDING_ID")]; ok {
			found.portfolio.Holdings[found.at].ISIN = strings.Clone(isin)
		}
	})
}

// parseBulkDate parses a data set date such as 24-JUL-2026.
func parseBulkDate(s string) time.Time {
	t, err := time.Parse("02-Jan-2006", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}

	return t
}
