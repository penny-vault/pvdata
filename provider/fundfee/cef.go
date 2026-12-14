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
	"sort"
	"time"

	"github.com/penny-vault/pvdata/data"
)

// Closed-end fund fee table concepts. Funds that use SEC's short-form shelf
// tag the fee table in their N-2, 424B prospectus supplements and N-CSR
// annual reports. Total annual expenses include interest on borrowings.
// The fee table's sales load is not read: it is the commission on shares
// sold in an offering (1% in PDI's at-the-market supplement), which buyers
// on the exchange do not pay.
const (
	cefTotalExpenses    = "TotalAnnualExpensesPercent"
	cefNetExpenses      = "NetExpenseOverAssetsPercent"
	cefInterestExpenses = "InterestExpensesOnBorrowingsPercent"
)

var closedEndFundConcepts = []string{cefTotalExpenses, cefNetExpenses, cefInterestExpenses}

// ClosedEndFundFees reads a closed-end fund's fee tables from companyfacts,
// one per filing. The expense ratio is the net expense ratio when tagged,
// otherwise total annual expenses; both include interest on borrowings,
// which is also stored on its own. Each filing's fees take effect on the
// date it was filed; when two filings share a date, the later accession wins.
func ClosedEndFundFees(facts CompanyFacts, ticker, compositeFigi string, fetchedAt time.Time) []data.FundFee {
	type filing struct {
		accession string
		form      string
		filed     time.Time
		values    map[string]float64
	}

	byAccession := make(map[string]*filing)

	for _, concept := range closedEndFundConcepts {
		for _, fact := range facts[concept] {
			f, ok := byAccession[fact.Accession]
			if !ok {
				f = &filing{accession: fact.Accession, form: fact.Form, filed: fact.Filed, values: make(map[string]float64)}
				byAccession[fact.Accession] = f
			}

			if _, seen := f.values[concept]; !seen {
				f.values[concept] = fact.Value
			}
		}
	}

	byDate := make(map[time.Time]data.FundFee)

	for _, f := range byAccession {
		value := func(concepts ...string) *float64 {
			for _, concept := range concepts {
				if v, ok := f.values[concept]; ok {
					return &v
				}
			}

			return nil
		}

		net := value(cefNetExpenses, cefTotalExpenses)
		if net == nil || f.filed.IsZero() {
			continue
		}

		if current, ok := byDate[f.filed]; ok && current.SourceAccession > f.accession {
			continue
		}

		byDate[f.filed] = data.FundFee{
			Ticker:               ticker,
			CompositeFigi:        compositeFigi,
			EffectiveDate:        f.filed,
			Filed:                f.filed,
			NetExpenseRatio:      *net,
			GrossExpenseRatio:    plausibleOrNil(value(cefTotalExpenses)),
			InterestExpenseRatio: plausibleOrNil(value(cefInterestExpenses)),
			Method:               data.FundFeeProspectus,
			SourceForm:           f.form,
			SourceAccession:      f.accession,
			FetchedAt:            fetchedAt,
		}
	}

	out := make([]data.FundFee, 0, len(byDate))
	for _, fee := range byDate {
		out = append(out, fee)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].EffectiveDate.Before(out[j].EffectiveDate) })

	return out
}
