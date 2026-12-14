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
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
)

// ExpenseRatioMethod records where an expense ratio came from.
type ExpenseRatioMethod string

const (
	// ExpenseRatioProspectus is the fee table of an N-1A prospectus.
	ExpenseRatioProspectus ExpenseRatioMethod = "prospectus"
	// ExpenseRatioAnnualReport is a ratio tagged in a 10-K or 10-Q.
	ExpenseRatioAnnualReport ExpenseRatioMethod = "annual-report"
	// ExpenseRatioComputed is sponsor fee expense divided by average net assets.
	ExpenseRatioComputed ExpenseRatioMethod = "computed"
)

// ExpenseRatio is a fund's expense ratio in force from EffectiveDate. Ratios
// are fractions of average net assets: 0.0003 means 0.03%.
type ExpenseRatio struct {
	Ticker          string
	CompositeFigi   string
	EffectiveDate   time.Time
	Filed           time.Time
	Net             float64
	Gross           *float64
	Method          ExpenseRatioMethod
	SourceForm      string
	SourceAccession string
	SeriesID        string
	ClassID         string
	FetchedAt       time.Time
}

func (ratio *ExpenseRatio) MarshalZerologObject(e *zerolog.Event) {
	e.Str("Ticker", ratio.Ticker)
	e.Str("CompositeFigi", ratio.CompositeFigi)
	e.Str("EffectiveDate", ratio.EffectiveDate.Format("2006-01-02"))
	e.Float64("Net", ratio.Net)
	e.Str("Method", string(ratio.Method))
	e.Str("SourceAccession", ratio.SourceAccession)
}

// SaveDB upserts the ratio. When two filings give a ratio for the same
// effective date, the later filing wins.
func (ratio *ExpenseRatio) SaveDB(ctx context.Context, tbl string, dbConn *pgxpool.Conn) error {
	if ratio.CompositeFigi == "" {
		return nil
	}

	sql := fmt.Sprintf(`INSERT INTO %[1]s (
		"ticker",
		"composite_figi",
		"effective_date",
		"filed",
		"net_expense_ratio",
		"gross_expense_ratio",
		"method",
		"source_form",
		"source_accession",
		"series_id",
		"class_id",
		"fetched_at"
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''), NULLIF($11, ''), $12
	) ON CONFLICT ON CONSTRAINT %[1]s_pkey DO UPDATE SET
		ticker = EXCLUDED.ticker,
		filed = EXCLUDED.filed,
		net_expense_ratio = EXCLUDED.net_expense_ratio,
		gross_expense_ratio = EXCLUDED.gross_expense_ratio,
		method = EXCLUDED.method,
		source_form = EXCLUDED.source_form,
		source_accession = EXCLUDED.source_accession,
		series_id = EXCLUDED.series_id,
		class_id = EXCLUDED.class_id,
		fetched_at = EXCLUDED.fetched_at
	WHERE EXCLUDED.filed >= %[1]s.filed`, tbl)

	_, err := dbConn.Exec(ctx, sql, ratio.Ticker, ratio.CompositeFigi, ratio.EffectiveDate, ratio.Filed,
		ratio.Net, ratio.Gross, string(ratio.Method), ratio.SourceForm, ratio.SourceAccession,
		ratio.SeriesID, ratio.ClassID, ratio.FetchedAt)
	if err != nil {
		return fmt.Errorf("save expense ratio for %s: %w", ratio.Ticker, err)
	}

	return nil
}
