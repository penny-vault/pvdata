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
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/penny-vault/pvdata/data"
)

// firstYear is the year public N-PORT reports begin.
const firstYear = 2019

// Filing is the header of a Form N-PORT filing.
type Filing struct {
	Accession  string
	Filed      time.Time
	ReportDate time.Time
	CIK        int
	Registrant string
	SeriesID   string
}

// usable reports whether the filing's dates make sense.
func (filing *Filing) usable() bool {
	return filing.ReportDate.Year() >= firstYear &&
		!filing.Filed.IsZero() && !filing.ReportDate.After(filing.Filed)
}

// Holding is one position in a filing. Resolver sets CompositeFigi and Ticker.
type Holding struct {
	CompositeFigi      string
	Ticker             string
	CUSIP              string
	ISIN               string
	AssetCategory      string
	DerivativeCategory string
	// Weight is the share of net assets, negative for a short position.
	Weight float64
}

// Portfolio is what a fund held on a date. Its share classes hold it together.
type Portfolio struct {
	Fund       *Fund
	ReportDate time.Time
	Accession  string
	Holdings   []Holding
}

// Snapshots returns the portfolio as one index snapshot for each share class.
func (portfolio *Portfolio) Snapshots() []*data.IndexSnapshot {
	constituents := portfolio.constituents()
	out := make([]*data.IndexSnapshot, 0, len(portfolio.Fund.Assets))

	for _, asset := range portfolio.Fund.Assets {
		out = append(out, &data.IndexSnapshot{
			IndexTicker:  asset.Ticker,
			SnapshotDate: portfolio.ReportDate,
			Constituents: constituents,
		})
	}

	return out
}

// constituents adds up the positions in each security, largest first.
func (portfolio *Portfolio) constituents() []data.IndexConstituent {
	position := make(map[string]int, len(portfolio.Holdings))
	out := make([]data.IndexConstituent, 0, len(portfolio.Holdings))

	for i := range portfolio.Holdings {
		holding := &portfolio.Holdings[i]

		if at, ok := position[holding.CompositeFigi]; ok {
			out[at].Weight += holding.Weight
			continue
		}

		position[holding.CompositeFigi] = len(out)
		out = append(out, data.IndexConstituent{
			Ticker: holding.Ticker, CompositeFigi: holding.CompositeFigi, Weight: holding.Weight,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Weight != out[j].Weight {
			return out[i].Weight > out[j].Weight
		}

		return out[i].CompositeFigi < out[j].CompositeFigi
	})

	return out
}

var (
	cusipPattern = regexp.MustCompile(`^[0-9A-Z*@#]{9}$`)
	isinPattern  = regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{9}[0-9]$`)
)

// cleanText trims a value and drops N/A.
func cleanText(s string) string {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "N/A") {
		return ""
	}

	return s
}

// cleanCUSIP returns a well-formed CUSIP, or "" for placeholders such as
// 000000000 and 999999999.
func cleanCUSIP(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !cusipPattern.MatchString(s) || strings.Count(s, s[:1]) == len(s) {
		return ""
	}

	return s
}

// cleanISIN returns a well-formed ISIN, or "" when it is mistyped.
func cleanISIN(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !isinPattern.MatchString(s) || !validISINChecksum(s) {
		return ""
	}

	return s
}

// validISINChecksum runs the Luhn check on an ISIN, with A as 10 to Z as 35.
func validISINChecksum(isin string) bool {
	sum, double := 0, false

	add := func(digit int) {
		if double {
			digit *= 2
		}

		sum += digit/10 + digit%10
		double = !double
	}

	for i := len(isin) - 1; i >= 0; i-- {
		if isin[i] <= '9' {
			add(int(isin[i] - '0'))
			continue
		}

		value := int(isin[i]-'A') + 10
		add(value % 10)
		add(value / 10)
	}

	return sum%10 == 0
}

func cleanSeriesID(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !seriesIDPattern.MatchString(s) {
		return ""
	}

	return s
}

// parseWeight turns a percent of net assets into a fraction. Funds report the
// percent of a short position with either sign.
func parseWeight(percent, payoffProfile string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(percent), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}

	if strings.EqualFold(strings.TrimSpace(payoffProfile), "Short") {
		value = -math.Abs(value)
	}

	return value / 100
}
