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

// Package scf calculates household net worth percentiles from the Federal
// Reserve's Survey of Consumer Finances, which runs every three years.
package scf

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/rs/zerolog"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
	"github.com/penny-vault/pvdata/provider"
)

const (
	firstSurvey     = 1989
	surveyInterval  = 3
	newestKnown     = 2025
	overdueAfter    = 2
	federalReserve  = "https://www.federalreserve.gov/econres/files"
	priceIndexFile  = "bulletin.macro.txt"
	surveyFileNames = "scfp%dexcel.zip"
)

var errNotFound = errors.New("not found")

func init() {
	provider.Register("scf", &SCF{})
}

type SCF struct{}

func (s *SCF) Name() string {
	return "Survey of Consumer Finances"
}

func (s *SCF) Description() string {
	return "Household net worth percentiles from the Federal Reserve's Survey of Consumer Finances"
}

func (s *SCF) ConfigDescription() map[string]string {
	return map[string]string{}
}

func (s *SCF) Datasets() map[string]provider.Dataset {
	return map[string]provider.Dataset{
		"Wealth": {
			Name:        "Wealth",
			Description: "Net worth percentiles and averages of United States households, overall, by age and by occupation, for every survey since 1989.",
			DataTypes:   []*data.DataType{data.DataTypes[data.WealthPercentileKey]},
			DateRange: func() (time.Time, time.Time) {
				return time.Date(firstSurvey, 1, 1, 0, 0, 0, 0, time.UTC), time.Now().UTC()
			},
			ExpectedDuration: 5 * time.Minute,
			Fetch:            fetch,
		},
	}
}

func fetch(ctx context.Context, sub *library.Subscription, out chan<- *data.Observation, exit chan<- data.RunSummary) {
	logger := zerolog.Ctx(ctx)

	summary := data.RunSummary{
		StartTime:        time.Now(),
		Status:           data.RunSuccess,
		SubscriptionID:   sub.ID,
		SubscriptionName: sub.Name,
	}

	defer func() {
		summary.EndTime = time.Now()
		exit <- summary
	}()

	if ticker, figi := provider.SecurityFilterFromContext(ctx); ticker != "" || figi != "" {
		logger.Info().Msg("ticker/FIGI filtering not applicable to this provider, skipping")
		return
	}

	surveys, err := newClient(federalReserve).surveys(ctx, time.Now())
	if err != nil {
		logger.Error().Err(err).Msg("could not load the Survey of Consumer Finances")

		summary.Status = data.RunFailed

		return
	}

	for _, survey := range surveys {
		logger.Info().Object("Survey", survey).Msg("calculated wealth percentiles")

		out <- &data.Observation{
			WealthSurvey:     survey,
			ObservationDate:  time.Now(),
			SubscriptionID:   sub.ID,
			SubscriptionName: sub.Name,
		}

		summary.NumObservations += len(survey.Percentiles)
	}
}

type client struct {
	baseURL string
	resty   *resty.Client
}

func newClient(baseURL string) *client {
	return &client{
		baseURL: baseURL,
		resty: resty.New().
			SetTimeout(5 * time.Minute).
			SetRetryCount(3).
			SetRetryWaitTime(5 * time.Second).
			SetRetryMaxWaitTime(30 * time.Second).
			AddRetryCondition(func(r *resty.Response, err error) bool {
				return err != nil || r.StatusCode() == http.StatusTooManyRequests || r.StatusCode() >= 500
			}),
	}
}

func (c *client) get(ctx context.Context, file string) ([]byte, error) {
	url := c.baseURL + "/" + file

	resp, err := c.resty.R().SetContext(ctx).Get(url)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}

	switch resp.StatusCode() {
	case http.StatusOK:
		return resp.Body(), nil
	case http.StatusNotFound:
		return nil, fmt.Errorf("GET %s: %w", url, errNotFound)
	default:
		return nil, fmt.Errorf("GET %s: status %d", url, resp.StatusCode())
	}
}

// surveys downloads every survey published by now. It is all or nothing,
// because a new survey restates the earlier ones in its own dollars.
func (c *client) surveys(ctx context.Context, now time.Time) ([]*data.WealthSurvey, error) {
	logger := zerolog.Ctx(ctx)

	program, err := c.get(ctx, priceIndexFile)
	if err != nil {
		return nil, err
	}

	prices := parsePriceIndex(program)
	families := make(map[int][]record)
	dollarYear := 0

	for year := firstSurvey; year <= max(now.Year(), newestKnown); year += surveyInterval {
		body, err := c.get(ctx, fmt.Sprintf(surveyFileNames, year))
		if errors.Is(err, errNotFound) && year > newestKnown {
			if now.Year() > year+overdueAfter {
				logger.Warn().Int("SurveyYear", year).Msg("survey is overdue; check whether the Federal Reserve renamed its files")
			} else {
				logger.Info().Int("SurveyYear", year).Msg("survey is not published yet")
			}

			continue
		}

		if err != nil {
			return nil, err
		}

		if families[year], err = parseSurvey(body); err != nil {
			return nil, fmt.Errorf("%d survey: %w", year, err)
		}

		dollarYear = year
	}

	var out []*data.WealthSurvey

	for year := firstSurvey; year <= dollarYear; year += surveyInterval {
		records, ok := families[year]
		if !ok {
			continue
		}

		survey, err := calculate(year, dollarYear, prices, records)
		if err != nil {
			return nil, err
		}

		out = append(out, survey)
	}

	return out, nil
}
