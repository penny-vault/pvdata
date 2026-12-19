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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/penny-vault/pvdata/data"
)

// Filing is the header of a Form N-PORT filing.
type Filing struct {
	Accession        string
	Form             string
	Filed            time.Time
	ReportDate       time.Time
	FiscalYearEnd    time.Time
	CIK              int
	Registrant       string
	SeriesID         string
	FundName         string
	TotalAssets      *float64
	TotalLiabilities *float64
	NetAssets        *float64
	// CashNotInHoldings is cash the fund reports apart from its positions.
	CashNotInHoldings *float64
}

// usable reports whether the filing has the dates its rows are keyed on.
func (filing *Filing) usable() bool {
	return filing.ReportDate.Year() >= data.FundHoldingStartYear &&
		!filing.Filed.IsZero() && !filing.ReportDate.After(filing.Filed)
}

// portfolio returns the fund's portfolio without its holdings.
func (filing *Filing) portfolio(fund *Fund, fetchedAt time.Time) *data.FundPortfolio {
	portfolio := &data.FundPortfolio{
		FundID:            fund.ID,
		ReportDate:        filing.ReportDate,
		Tickers:           make([]string, 0, len(fund.Assets)),
		CompositeFigis:    make([]string, 0, len(fund.Assets)),
		SeriesID:          filing.SeriesID,
		CIK:               strconv.Itoa(filing.CIK),
		RegistrantName:    filing.Registrant,
		FundName:          filing.FundName,
		FiscalYearEnd:     filing.FiscalYearEnd,
		TotalAssets:       filing.TotalAssets,
		TotalLiabilities:  filing.TotalLiabilities,
		NetAssets:         filing.NetAssets,
		CashNotInHoldings: filing.CashNotInHoldings,
		Filed:             filing.Filed,
		SourceForm:        filing.Form,
		SourceAccession:   filing.Accession,
		FetchedAt:         fetchedAt,
	}

	if portfolio.FundName == "" {
		portfolio.FundName = filing.Registrant
	}

	for _, asset := range fund.Assets {
		portfolio.Tickers = append(portfolio.Tickers, asset.Ticker)
		portfolio.CompositeFigis = append(portfolio.CompositeFigis, asset.CompositeFigi)
	}

	return portfolio
}

var (
	cusipPattern = regexp.MustCompile(`^[0-9A-Z*@#]{9}$`)
	isinPattern  = regexp.MustCompile(`^[A-Z]{2}[0-9A-Z]{9}[0-9]$`)
)

// cleanText trims a value, drops N/A, and removes what Postgres cannot store as
// text: NUL characters and invalid UTF-8.
func cleanText(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", ""))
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

func cleanISIN(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !isinPattern.MatchString(s) || strings.Trim(s[2:], "0") == "" {
		return ""
	}

	return s
}

func cleanSeriesID(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !seriesIDPattern.MatchString(s) {
		return ""
	}

	return s
}

func parseNumber(s string) *float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}

	return &value
}

// parseFairValueLevel returns 1, 2 or 3, or nil when the filing gives none.
func parseFairValueLevel(s string) *int16 {
	level, err := strconv.ParseInt(strings.TrimSpace(s), 10, 16)
	if err != nil || level < 1 || level > 3 {
		return nil
	}

	out := int16(level)

	return &out
}

// Matcher finds the library asset a holding is.
type Matcher struct {
	Assets data.AssetIndex
}

// Match sets the holding's composite FIGI and ticker from its CUSIP, the
// CUSIP inside a US or Canadian ISIN, or its ISIN. Derivatives are left
// alone: some funds report them under the CUSIP of the underlying security.
func (m Matcher) Match(holding *data.FundHolding) bool {
	if holding.DerivativeCategory != "" {
		return false
	}

	var cusips, isins []string

	if holding.CUSIP != "" {
		cusips = append(cusips, holding.CUSIP)
	}

	if holding.ISIN != "" {
		isins = append(isins, holding.ISIN)

		if strings.HasPrefix(holding.ISIN, "US") || strings.HasPrefix(holding.ISIN, "CA") {
			cusips = append(cusips, holding.ISIN[2:11])
		}
	}

	asset, ok := m.Assets.Lookup(&data.Asset{CUSIP: cusips, ISIN: isins})
	if !ok {
		return false
	}

	holding.CompositeFigi = asset.CompositeFigi
	holding.Ticker = asset.Ticker

	return true
}

// SetHoldings counts the matched holdings and gives the portfolio those that
// are stored. Debt is left out because it is over half of all holdings.
func SetHoldings(portfolio *data.FundPortfolio, holdings []data.FundHolding) {
	portfolio.NumHoldings = len(holdings)
	portfolio.Holdings = slices.DeleteFunc(holdings, isUnmatchedDebt)
}

// isUnmatchedDebt reports whether a holding is a bond, loan or asset-backed
// security. One that matched a library asset is a stock or fund filed under the
// wrong category.
func isUnmatchedDebt(holding data.FundHolding) bool {
	if holding.CompositeFigi != "" || holding.DerivativeCategory != "" {
		return false
	}

	return holding.AssetCategory == "DBT" || holding.AssetCategory == "LON" ||
		strings.HasPrefix(holding.AssetCategory, "ABS-")
}
