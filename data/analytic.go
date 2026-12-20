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

// Series names stored in the analytics view.
const (
	StyleScore  = "style-score"
	SizeScore   = "size-score"
	ValueScore  = "value-score"
	GrowthScore = "growth-score"
)

// Analytic is one calculated number about a security. Coverage is the share of
// the security it is based on: 1 for a stock, less for a fund that holds
// positions without the analytic. A leveraged fund can exceed 1.
type Analytic struct {
	Ticker        string
	CompositeFigi string
	Series        string
	Value         float64
	Coverage      float64
}

// AnalyticSnapshot holds everything one calculation produced for one date.
type AnalyticSnapshot struct {
	EventDate time.Time
	// Series names every series of the calculation. Saving replaces only
	// these, because calculations share a table.
	Series []string
	// PeriodStart is set when the snapshot stands for a period, such as a
	// month. Saving it replaces every date from PeriodStart to EventDate.
	PeriodStart time.Time
	Analytics   []Analytic
}

func (snapshot *AnalyticSnapshot) MarshalZerologObject(e *zerolog.Event) {
	e.Str("EventDate", snapshot.EventDate.Format(time.DateOnly))
	e.Int("Analytics", len(snapshot.Analytics))
}

// SaveDB replaces what is stored for the period in one transaction, so a security
// that no longer has a score does not keep an old one.
func (snapshot *AnalyticSnapshot) SaveDB(ctx context.Context, tbl string, dbConn *pgxpool.Conn) error {
	tx, err := dbConn.Begin(ctx)
	if err != nil {
		return err
	}

	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			log.Error().Err(err).Msg("error rolling back analytics transaction")
		}
	}()

	start := snapshot.PeriodStart
	if start.IsZero() {
		start = snapshot.EventDate
	}

	if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE event_date BETWEEN $1 AND $2 AND series = ANY($3)`, tbl),
		start, snapshot.EventDate, snapshot.Series); err != nil {
		return fmt.Errorf("replace %s: %w", tbl, err)
	}

	if _, err := tx.CopyFrom(ctx, pgx.Identifier{tbl},
		[]string{"ticker", "composite_figi", "event_date", "series", "value", "coverage"},
		pgx.CopyFromSlice(len(snapshot.Analytics), func(i int) ([]any, error) {
			row := &snapshot.Analytics[i]

			return []any{row.Ticker, row.CompositeFigi, snapshot.EventDate, row.Series, row.Value, row.Coverage}, nil
		})); err != nil {
		return fmt.Errorf("save analytics: %w", err)
	}

	return tx.Commit(ctx)
}
