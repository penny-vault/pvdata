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

package edgar

import "github.com/penny-vault/pvdata/data"

// fundTypes are the asset types that are funds.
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
