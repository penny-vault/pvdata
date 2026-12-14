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

package expenseratio

import (
	"time"

	"github.com/penny-vault/pvdata/data"
)

// maxPlausibleRatio rejects fee table values that are almost certainly a
// percentage tagged as a fraction (0.6965 for 0.6965%). About 1% of fee rows
// in the bulk data sets look like this.
const maxPlausibleRatio = 0.25

// ProspectusRatios maps fee tables to pvdata funds through the share class
// ticker. When several filings give a ratio for the same fund and effective
// date, the latest filing wins. Fee tables whose net ratio is implausible are
// returned separately so the caller can log them.
func ProspectusRatios(fees []ProspectusFee, classes map[string]FundClass, funds map[string]*data.Asset, fetchedAt time.Time) ([]data.ExpenseRatio, []ProspectusFee) {
	type key struct {
		figi string
		date time.Time
	}

	best := make(map[key]data.ExpenseRatio)

	var (
		order       []key
		implausible []ProspectusFee
	)

	for _, fee := range fees {
		class, ok := classes[fee.ClassID]
		if !ok {
			continue
		}

		asset, ok := funds[class.Ticker]
		if !ok {
			continue
		}

		if fee.Net < 0 || fee.Net >= maxPlausibleRatio {
			implausible = append(implausible, fee)
			continue
		}

		ratio := data.ExpenseRatio{
			Ticker:          asset.Ticker,
			CompositeFigi:   asset.CompositeFigi,
			EffectiveDate:   fee.EffectiveDate,
			Filed:           fee.Filed,
			Net:             fee.Net,
			Gross:           fee.Gross,
			Method:          data.ExpenseRatioProspectus,
			SourceForm:      fee.Form,
			SourceAccession: fee.Accession,
			SeriesID:        fee.SeriesID,
			ClassID:         fee.ClassID,
			FetchedAt:       fetchedAt,
		}

		k := key{asset.CompositeFigi, fee.EffectiveDate}

		current, seen := best[k]
		if !seen {
			order = append(order, k)
		}

		if !seen || !ratio.Filed.Before(current.Filed) {
			best[k] = ratio
		}
	}

	out := make([]data.ExpenseRatio, 0, len(order))
	for _, k := range order {
		out = append(out, best[k])
	}

	return out, implausible
}

// fundTypes are the asset types that can carry an expense ratio.
var fundTypes = map[data.AssetType]bool{
	data.MutualFund: true,
	data.ETF:        true,
	data.ETN:        true,
	data.CEF:        true,
}

// ActiveFunds indexes active fund-type assets by ticker. When a ticker has
// more than one active row, the most recently updated wins.
func ActiveFunds(assets []*data.Asset) map[string]*data.Asset {
	out := make(map[string]*data.Asset)

	for _, asset := range assets {
		if !asset.Active || !fundTypes[asset.AssetType] || asset.CompositeFigi == "" {
			continue
		}

		if current, ok := out[asset.Ticker]; ok && !asset.LastUpdated.After(current.LastUpdated) {
			continue
		}

		out[asset.Ticker] = asset
	}

	return out
}
