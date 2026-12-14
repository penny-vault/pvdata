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

// FundFeeMethod records where a fund's fees came from.
type FundFeeMethod string

const (
	// FundFeeProspectus is the fee table of a prospectus, or of a closed-end
	// fund's annual report.
	FundFeeProspectus FundFeeMethod = "prospectus"
	// FundFeeReported is an expense ratio tagged in a 10-K or 10-Q.
	FundFeeReported FundFeeMethod = "reported"
	// FundFeeComputed is total expenses divided by average net assets.
	FundFeeComputed FundFeeMethod = "computed"
)

// FundFee is a fund's fees in force from EffectiveDate. All values are
// fractions: 0.0003 means 0.03%. Expense ratios are of average net assets,
// loads of the offering price, and the redemption fee of the amount redeemed.
type FundFee struct {
	Ticker            string
	CompositeFigi     string
	EffectiveDate     time.Time
	Filed             time.Time
	NetExpenseRatio   float64
	GrossExpenseRatio *float64
	// InterestExpenseRatio is the part of a closed-end fund's expense ratio
	// that is interest on borrowings.
	InterestExpenseRatio *float64
	MaxFrontLoad         *float64
	MaxDeferredLoad      *float64
	RedemptionFee        *float64
	Method               FundFeeMethod
	SourceForm           string
	SourceAccession      string
	SeriesID             string
	ClassID              string
	FetchedAt            time.Time
}

func (fee *FundFee) MarshalZerologObject(e *zerolog.Event) {
	e.Str("Ticker", fee.Ticker)
	e.Str("CompositeFigi", fee.CompositeFigi)
	e.Str("EffectiveDate", fee.EffectiveDate.Format("2006-01-02"))
	e.Float64("NetExpenseRatio", fee.NetExpenseRatio)
	e.Str("Method", string(fee.Method))
	e.Str("SourceAccession", fee.SourceAccession)
}

// SaveDB upserts the fees. When two filings give fees for the same
// effective date, the later filing wins.
func (fee *FundFee) SaveDB(ctx context.Context, tbl string, dbConn *pgxpool.Conn) error {
	if fee.CompositeFigi == "" {
		return nil
	}

	sql := fmt.Sprintf(`INSERT INTO %[1]s (
		"ticker",
		"composite_figi",
		"effective_date",
		"filed",
		"net_expense_ratio",
		"gross_expense_ratio",
		"interest_expense_ratio",
		"max_front_load",
		"max_deferred_load",
		"redemption_fee",
		"method",
		"source_form",
		"source_accession",
		"series_id",
		"class_id",
		"fetched_at"
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NULLIF($14, ''), NULLIF($15, ''), $16
	) ON CONFLICT ON CONSTRAINT %[1]s_pkey DO UPDATE SET
		ticker = EXCLUDED.ticker,
		filed = EXCLUDED.filed,
		net_expense_ratio = EXCLUDED.net_expense_ratio,
		gross_expense_ratio = EXCLUDED.gross_expense_ratio,
		interest_expense_ratio = EXCLUDED.interest_expense_ratio,
		max_front_load = EXCLUDED.max_front_load,
		max_deferred_load = EXCLUDED.max_deferred_load,
		redemption_fee = EXCLUDED.redemption_fee,
		method = EXCLUDED.method,
		source_form = EXCLUDED.source_form,
		source_accession = EXCLUDED.source_accession,
		series_id = EXCLUDED.series_id,
		class_id = EXCLUDED.class_id,
		fetched_at = EXCLUDED.fetched_at
	WHERE EXCLUDED.filed >= %[1]s.filed`, tbl)

	_, err := dbConn.Exec(ctx, sql, fee.Ticker, fee.CompositeFigi, fee.EffectiveDate, fee.Filed,
		fee.NetExpenseRatio, fee.GrossExpenseRatio, fee.InterestExpenseRatio, fee.MaxFrontLoad, fee.MaxDeferredLoad, fee.RedemptionFee,
		string(fee.Method), fee.SourceForm, fee.SourceAccession, fee.SeriesID, fee.ClassID, fee.FetchedAt)
	if err != nil {
		return fmt.Errorf("save fund fees for %s: %w", fee.Ticker, err)
	}

	return nil
}
