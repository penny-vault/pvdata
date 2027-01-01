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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// Group types of the wealth tables. Each splits all households one way.
const (
	WealthGroupAll        = "all"
	WealthGroupAge        = "age"
	WealthGroupOccupation = "occupation"
)

// WealthPercentile is the household net worth at one percentile of a group,
// such as households aged 35-44. The group's average and size are repeated on
// each of its percentiles so that queries need no join.
type WealthPercentile struct {
	GroupType  string
	GroupName  string
	Percentile int
	// NetWorth and MeanNetWorth are in dollars of the survey year.
	NetWorth     int64
	MeanNetWorth int64
	// RealNetWorth and RealMeanNetWorth are in dollars of the survey's
	// DollarYear.
	RealNetWorth     int64
	RealMeanNetWorth int64
	// Families is how many families of the group were surveyed.
	Families int
	// Households is how many United States households they represent.
	Households int64
}

// WealthSurvey is everything calculated from one survey year.
type WealthSurvey struct {
	SurveyYear int
	// DollarYear is the year whose dollars the real values are in.
	DollarYear  int
	Percentiles []WealthPercentile
}

func (survey *WealthSurvey) MarshalZerologObject(e *zerolog.Event) {
	e.Int("SurveyYear", survey.SurveyYear)
	e.Int("DollarYear", survey.DollarYear)
	e.Int("Percentiles", len(survey.Percentiles))
}

// SaveDB replaces the survey year's rows in one transaction, so a percentile
// that a revised survey no longer supports does not linger.
func (survey *WealthSurvey) SaveDB(ctx context.Context, tbl string, dbConn *pgxpool.Conn) error {
	tx, err := dbConn.Begin(ctx)
	if err != nil {
		return err
	}

	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			log.Error().Err(err).Msg("error rolling back wealth survey transaction")
		}
	}()

	if _, err := tx.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE survey_year = $1`, tbl), survey.SurveyYear); err != nil {
		return fmt.Errorf("replace %s: %w", tbl, err)
	}

	if _, err := tx.CopyFrom(ctx, pgx.Identifier{tbl},
		[]string{
			"survey_year", "group_type", "group_name", "percentile", "net_worth", "real_net_worth",
			"mean_net_worth", "real_mean_net_worth", "dollar_year", "families", "households",
		},
		pgx.CopyFromSlice(len(survey.Percentiles), func(i int) ([]any, error) {
			row := &survey.Percentiles[i]

			return []any{
				survey.SurveyYear, row.GroupType, row.GroupName, row.Percentile, row.NetWorth, row.RealNetWorth,
				row.MeanNetWorth, row.RealMeanNetWorth, survey.DollarYear, row.Families, row.Households,
			}, nil
		})); err != nil {
		return fmt.Errorf("save %d wealth survey to %s: %w", survey.SurveyYear, tbl, err)
	}

	return tx.Commit(ctx)
}
