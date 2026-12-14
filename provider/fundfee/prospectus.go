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

package fundfee

import (
	"time"

	"github.com/penny-vault/pvdata/data"
)

// maxPlausibleFraction rejects fee values that are almost certainly a
// percentage tagged as a fraction (0.6965 for 0.6965%). About 1% of fee rows
// in the bulk data sets look like this. No expense ratio or load is 25%.
const maxPlausibleFraction = 0.25

// ProspectusFundFees maps fee tables to pvdata funds through the share class
// ticker. When several filings give fees for the same fund and effective
// date, the latest filing wins. Fee tables whose net expense ratio is
// implausible are returned separately so the caller can log them.
func ProspectusFundFees(fees []ProspectusFee, classes map[string]FundClass, funds map[string]*data.Asset, fetchedAt time.Time) ([]data.FundFee, []ProspectusFee) {
	type key struct {
		figi string
		date time.Time
	}

	best := make(map[key]data.FundFee)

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

		if !plausibleFraction(fee.Net) {
			implausible = append(implausible, fee)
			continue
		}

		fundFee := data.FundFee{
			Ticker:            asset.Ticker,
			CompositeFigi:     asset.CompositeFigi,
			EffectiveDate:     fee.EffectiveDate,
			Filed:             fee.Filed,
			NetExpenseRatio:   fee.Net,
			GrossExpenseRatio: plausibleOrNil(fee.Gross),
			MaxFrontLoad:      plausibleOrNil(fee.FrontLoad),
			MaxDeferredLoad:   plausibleOrNil(fee.DeferredLoad),
			RedemptionFee:     plausibleOrNil(fee.RedemptionFee),
			Method:            data.FundFeeProspectus,
			SourceForm:        fee.Form,
			SourceAccession:   fee.Accession,
			SeriesID:          fee.SeriesID,
			ClassID:           fee.ClassID,
			FetchedAt:         fetchedAt,
		}

		k := key{asset.CompositeFigi, fee.EffectiveDate}

		current, seen := best[k]
		if !seen {
			order = append(order, k)
		}

		if !seen || !fundFee.Filed.Before(current.Filed) {
			best[k] = fundFee
		}
	}

	out := make([]data.FundFee, 0, len(order))
	for _, k := range order {
		out = append(out, best[k])
	}

	return out, implausible
}

func plausibleFraction(value float64) bool {
	return value >= 0 && value < maxPlausibleFraction
}

// plausibleOrNil drops an implausible optional value; the row keeps its
// net expense ratio.
func plausibleOrNil(value *float64) *float64 {
	if value == nil || !plausibleFraction(*value) {
		return nil
	}

	return value
}

// fundTypes are the asset types that can carry fund fees.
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
