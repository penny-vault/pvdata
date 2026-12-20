// Copyright 2026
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

package massive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/penny-vault/pvdata/library"
	"golang.org/x/time/rate"
)

const (
	tiingoBaseURL = "https://api.tiingo.com"

	// recentTradingDays is how many trading days back a trade still counts as
	// trading now.
	recentTradingDays = 5

	// tiingoHistory is how far back the last trade of a ticker is searched.
	tiingoHistory = 120 * 24 * time.Hour

	// tiingoCalendarTicker trades every day, so its prices give the trading days.
	tiingoCalendarTicker = "SPY"
)

var ErrTiingoUnavailable = errors.New("tiingo prices are not available")

// lastTrade is the last day a ticker traded. Day is zero when Tiingo has no
// trade, and Recent reports whether it is within the last trading days.
type lastTrade struct {
	Day    time.Time
	Recent bool
}

// tiingoTrades finds the last trade of a ticker. It asks Tiingo, because our
// stored prices stop when an asset is marked inactive.
type tiingoTrades struct {
	client  *resty.Client
	limiter *rate.Limiter
	today   time.Time
	// cutoff is the first of the recent trading days.
	cutoff time.Time
	trades map[string]lastTrade
}

func newTiingoTrades(baseURL, apiKey string, today time.Time) *tiingoTrades {
	trades := &tiingoTrades{
		limiter: rate.NewLimiter(rate.Limit(4), 1),
		today:   today,
		trades:  make(map[string]lastTrade),
	}

	if apiKey != "" {
		trades.client = resty.New().
			SetBaseURL(baseURL).
			SetHeader("Authorization", "Token "+apiKey).
			SetTimeout(time.Minute).
			SetRetryCount(3).
			SetRetryWaitTime(2 * time.Second)
	}

	return trades
}

// tiingoAPIKey returns the API key of the library's Tiingo price subscriptions,
// or "" when there is none. Tiingo's ticker list needs no key, so a key stored
// for it may not work.
func tiingoAPIKey(subscriptions []*library.Subscription) string {
	for _, subscription := range subscriptions {
		if subscription.Provider == "tiingo" && subscription.Dataset == "EOD" && subscription.Config["apiKey"] != "" {
			return subscription.Config["apiKey"]
		}
	}

	return ""
}

// LastTrade returns the last day with volume of a ticker.
func (t *tiingoTrades) LastTrade(ctx context.Context, ticker string) (lastTrade, error) {
	if trade, ok := t.trades[ticker]; ok {
		return trade, nil
	}

	if t.cutoff.IsZero() {
		if err := t.loadCutoff(ctx); err != nil {
			return lastTrade{}, err
		}
	}

	days, err := t.tradeDays(ctx, ticker)
	if err != nil {
		return lastTrade{}, err
	}

	trade := lastTrade{}
	if len(days) > 0 {
		trade.Day = days[len(days)-1]
		trade.Recent = !trade.Day.Before(t.cutoff)
	}

	t.trades[ticker] = trade

	return trade, nil
}

func (t *tiingoTrades) loadCutoff(ctx context.Context) error {
	days, err := t.tradeDays(ctx, tiingoCalendarTicker)
	if err != nil {
		return err
	}

	if len(days) < recentTradingDays || t.today.Sub(days[len(days)-1]) > nasdaqDirectoryMaxAge {
		return fmt.Errorf("%w: the prices of %s are out of date", ErrTiingoUnavailable, tiingoCalendarTicker)
	}

	t.cutoff = days[len(days)-recentTradingDays]

	return nil
}

// tradeDays returns the days a ticker had volume, oldest first.
func (t *tiingoTrades) tradeDays(ctx context.Context, ticker string) ([]time.Time, error) {
	if t.client == nil {
		return nil, fmt.Errorf("%w: there is no Tiingo subscription", ErrTiingoUnavailable)
	}

	if err := t.limiter.Wait(ctx); err != nil {
		return nil, err
	}

	var prices []struct {
		Date   time.Time `json:"date"`
		Volume float64   `json:"volume"`
	}

	resp, err := t.client.R().
		SetContext(ctx).
		SetQueryParam("startDate", t.today.Add(-tiingoHistory).Format(time.DateOnly)).
		SetResult(&prices).
		Get("/tiingo/daily/" + url.PathEscape(strings.ReplaceAll(ticker, "/", "-")) + "/prices")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTiingoUnavailable, err)
	}

	if resp.StatusCode() == http.StatusNotFound {
		return nil, nil
	}

	if resp.StatusCode() >= 300 {
		return nil, fmt.Errorf("%w: %s returned status %d", ErrTiingoUnavailable, ticker, resp.StatusCode())
	}

	days := make([]time.Time, 0, len(prices))

	for _, price := range prices {
		if price.Volume > 0 {
			days = append(days, price.Date)
		}
	}

	return days, nil
}
