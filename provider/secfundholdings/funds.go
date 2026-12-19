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
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/provider/edgar"
)

var seriesIDPattern = regexp.MustCompile(`^S\d{9}$`)

// Fund is an SEC fund and the library assets that are its share classes.
type Fund struct {
	// ID is the series ID, or the CIK when the fund has no series.
	ID     string
	CIK    int
	Assets []*data.Asset

	// unverified means the CIK came from the asset, not from SEC, and could
	// belong to an earlier holder of the ticker.
	unverified bool
}

// FundIndex finds the fund that made a filing.
type FundIndex struct {
	bySeries map[string]*Fund
	byCIK    map[int]*Fund
}

// NewFundIndex maps library funds to SEC funds: through SEC's share class
// list, then for funds not on it, such as SPY and PDI, through SEC's issuer
// list, then through the CIK of the asset.
func NewFundIndex(funds map[string]*data.Asset, classes map[string]edgar.FundClass, issuers map[string]int) *FundIndex {
	index := &FundIndex{bySeries: make(map[string]*Fund), byCIK: make(map[int]*Fund)}
	seriesOfCIK := make(map[int]map[string]bool)
	onClassList := make(map[string]bool)

	for _, class := range classes {
		if !seriesIDPattern.MatchString(class.SeriesID) {
			continue
		}

		if seriesOfCIK[class.CIK] == nil {
			seriesOfCIK[class.CIK] = make(map[string]bool)
		}

		seriesOfCIK[class.CIK][class.SeriesID] = true

		asset, ok := funds[class.Ticker]
		if !ok {
			continue
		}

		onClassList[class.Ticker] = true

		fund, ok := index.bySeries[class.SeriesID]
		if !ok {
			fund = &Fund{ID: class.SeriesID, CIK: class.CIK}
			index.bySeries[class.SeriesID] = fund
		}

		fund.Assets = append(fund.Assets, asset)
	}

	for ticker, asset := range funds {
		if onClassList[ticker] {
			continue
		}

		cik, listed := issuers[ticker]
		if !listed {
			cik, _ = strconv.Atoi(asset.CIK)
		}

		if cik == 0 {
			continue
		}

		fund, ok := index.byCIK[cik]

		switch {
		case !ok || (fund.unverified && listed):
			index.byCIK[cik] = &Fund{ID: strconv.Itoa(cik), CIK: cik, Assets: []*data.Asset{asset}, unverified: !listed}
		case fund.unverified == !listed:
			fund.Assets = append(fund.Assets, asset)
		}
	}

	// A registrant with one series may have filed without a series ID
	// before it got one, as QQQ did.
	for _, fund := range index.bySeries {
		if _, taken := index.byCIK[fund.CIK]; !taken && len(seriesOfCIK[fund.CIK]) == 1 {
			index.byCIK[fund.CIK] = fund
		}
	}

	for _, fund := range index.funds() {
		sort.Slice(fund.Assets, func(i, j int) bool { return fund.Assets[i].Ticker < fund.Assets[j].Ticker })
	}

	return index
}

// Find returns the fund that made a filing, or nil when it is not in the
// library.
func (index *FundIndex) Find(filing Filing) *Fund {
	if filing.SeriesID != "" {
		return index.bySeries[filing.SeriesID]
	}

	fund := index.byCIK[filing.CIK]
	if fund == nil || (fund.unverified && !edgar.SameFiler(filing.Registrant, fund.Assets[0].Name)) {
		return nil
	}

	return fund
}

// Only returns an index of just the funds with a share class that has the
// ticker or composite FIGI. The funds keep all their share classes.
func (index *FundIndex) Only(ticker, figi string) *FundIndex {
	wanted := func(fund *Fund) bool {
		for _, asset := range fund.Assets {
			if (ticker != "" && strings.EqualFold(asset.Ticker, ticker)) || (figi != "" && asset.CompositeFigi == figi) {
				return true
			}
		}

		return false
	}

	out := &FundIndex{bySeries: make(map[string]*Fund), byCIK: make(map[int]*Fund)}

	for seriesID, fund := range index.bySeries {
		if wanted(fund) {
			out.bySeries[seriesID] = fund
		}
	}

	for cik, fund := range index.byCIK {
		if wanted(fund) {
			out.byCIK[cik] = fund
		}
	}

	return out
}

// funds returns every fund by ID.
func (index *FundIndex) funds() map[string]*Fund {
	out := make(map[string]*Fund, len(index.bySeries)+len(index.byCIK))

	for _, fund := range index.bySeries {
		out[fund.ID] = fund
	}

	for _, fund := range index.byCIK {
		out[fund.ID] = fund
	}

	return out
}

// ciks returns the registrants that file for a fund in the index.
func (index *FundIndex) ciks() map[int]bool {
	out := make(map[int]bool)
	for _, fund := range index.funds() {
		out[fund.CIK] = true
	}

	return out
}
