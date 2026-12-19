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

// AnalyticParameter is a market-wide number the analytics of a date were
// calculated from, such as a size cutoff. Group is empty when it applies to
// every security.
type AnalyticParameter struct {
	Group string
	Name  string
	Value float64
}

// AnalyticSnapshot holds everything a provider calculated for one date.
type AnalyticSnapshot struct {
	EventDate time.Time
	// PeriodStart is set when the snapshot stands for a period, such as a
	// month. Saving it replaces every date from PeriodStart to EventDate.
	PeriodStart time.Time
	Analytics   []Analytic
	Parameters  []AnalyticParameter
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

	parameterTbl := tbl + AnalyticParametersSuffix

	start := snapshot.PeriodStart
	if start.IsZero() {
		start = snapshot.EventDate
	}

	for _, name := range []string{tbl, parameterTbl} {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE event_date BETWEEN $1 AND $2`, name),
			start, snapshot.EventDate); err != nil {
			return fmt.Errorf("replace %s: %w", name, err)
		}
	}

	if _, err := tx.CopyFrom(ctx, pgx.Identifier{tbl},
		[]string{"ticker", "composite_figi", "event_date", "series", "value", "coverage"},
		pgx.CopyFromSlice(len(snapshot.Analytics), func(i int) ([]any, error) {
			row := &snapshot.Analytics[i]

			return []any{row.Ticker, row.CompositeFigi, snapshot.EventDate, row.Series, row.Value, row.Coverage}, nil
		})); err != nil {
		return fmt.Errorf("save analytics: %w", err)
	}

	if _, err := tx.CopyFrom(ctx, pgx.Identifier{parameterTbl},
		[]string{"event_date", "size_group", "name", "value"},
		pgx.CopyFromSlice(len(snapshot.Parameters), func(i int) ([]any, error) {
			row := &snapshot.Parameters[i]

			return []any{snapshot.EventDate, row.Group, row.Name, row.Value}, nil
		})); err != nil {
		return fmt.Errorf("save analytic parameters: %w", err)
	}

	return tx.Commit(ctx)
}
