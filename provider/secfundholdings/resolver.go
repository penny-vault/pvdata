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

package secfundholdings

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/penny-vault/pvdata/data"
)

// lookupFunc returns the composite FIGIs OpenFIGI has for identifiers.
type lookupFunc func(ctx context.Context, identifiers []string) (map[string]string, error)

// saveFunc adds identifiers to library assets. It maps identifier to composite
// FIGI.
type saveFunc func(ctx context.Context, figis map[string]string) error

// Resolver finds the composite FIGI of every holding by CUSIP: that of the
// library asset with the CUSIP, else OpenFIGI's answer. A holding without a
// CUSIP is found by ISIN in the same way, but only kept when it is a library
// asset, because most of those trade only abroad.
type Resolver struct {
	Assets      data.AssetIndex
	LookupCUSIP lookupFunc
	LookupISIN  lookupFunc
	SaveCUSIPs  saveFunc
	SaveISINs   saveFunc

	// answers holds what OpenFIGI said, with "" for identifiers it lacks.
	answers map[string]string
	// savedISINs holds the ISINs saved in this run.
	savedISINs map[string]struct{}
	// unidentified counts the holdings dropped for having no FIGI.
	unidentified int
}

// Resolve sets the composite FIGI and ticker of the portfolios' holdings. The
// ticker is empty when the security is not a library asset. It drops
// derivatives, holdings without a FIGI, and debt, except debt with the CUSIP or
// ISIN of a library asset: that is a stock or fund filed under the wrong
// category.
func (r *Resolver) Resolve(ctx context.Context, portfolios ...*Portfolio) error {
	var unknownCUSIPs, unknownISINs []string

	for _, portfolio := range portfolios {
		kept := portfolio.Holdings[:0]

		for _, holding := range portfolio.Holdings {
			if holding.DerivativeCategory != "" {
				continue
			}

			if asset, ok := r.Assets.Lookup(holding.identifiers()); ok {
				holding.CompositeFigi, holding.Ticker = asset.CompositeFigi, asset.Ticker
			} else if holding.isDebt() {
				continue
			} else if holding.CUSIP != "" {
				unknownCUSIPs = append(unknownCUSIPs, holding.CUSIP)
			} else if holding.ISIN != "" {
				unknownISINs = append(unknownISINs, holding.ISIN)
			}

			kept = append(kept, holding)
		}

		portfolio.Holdings = kept
	}

	if err := r.askCUSIPs(ctx, unknownCUSIPs); err != nil {
		return fmt.Errorf("look up CUSIPs: %w", err)
	}

	if err := r.askISINs(ctx, unknownISINs); err != nil {
		return fmt.Errorf("look up ISINs: %w", err)
	}

	for _, portfolio := range portfolios {
		before := len(portfolio.Holdings)
		portfolio.Holdings = slices.DeleteFunc(portfolio.Holdings, func(holding Holding) bool {
			return holding.CompositeFigi == "" && r.answers[holding.identifier()] == ""
		})
		r.unidentified += before - len(portfolio.Holdings)

		for i := range portfolio.Holdings {
			r.applyAnswer(&portfolio.Holdings[i])
		}
	}

	return r.saveISINs(ctx, portfolios)
}

func (r *Resolver) applyAnswer(holding *Holding) {
	if holding.CompositeFigi != "" {
		return
	}

	holding.CompositeFigi = r.answers[holding.identifier()]
	if asset, ok := r.Assets.Lookup(&data.Asset{CompositeFigi: holding.CompositeFigi}); ok {
		holding.Ticker = asset.Ticker
	}
}

// askCUSIPs asks OpenFIGI about CUSIPs, and saves those that turn out to belong
// to library assets.
func (r *Resolver) askCUSIPs(ctx context.Context, cusips []string) error {
	found, err := r.ask(ctx, cusips, r.LookupCUSIP)
	if err != nil {
		return err
	}

	for cusip, composite := range found {
		if !r.isLibraryAsset(composite) {
			delete(found, cusip)
		}
	}

	if len(found) == 0 {
		return nil
	}

	return r.SaveCUSIPs(ctx, found)
}

// askISINs asks OpenFIGI about ISINs, and forgets the answers that are not
// library assets.
func (r *Resolver) askISINs(ctx context.Context, isins []string) error {
	found, err := r.ask(ctx, isins, r.LookupISIN)
	if err != nil {
		return err
	}

	for isin, composite := range found {
		if !r.isLibraryAsset(composite) {
			r.answers[isin] = ""
		}
	}

	return nil
}

// ask sends OpenFIGI the identifiers it was not asked about before. It records
// the answers and returns those with a FIGI.
func (r *Resolver) ask(ctx context.Context, identifiers []string, lookup lookupFunc) (map[string]string, error) {
	if r.answers == nil {
		r.answers = make(map[string]string)
	}

	identifiers = slices.DeleteFunc(identifiers, func(identifier string) bool {
		_, asked := r.answers[identifier]
		return asked
	})
	if len(identifiers) == 0 {
		return nil, nil
	}

	slices.Sort(identifiers)
	identifiers = slices.Compact(identifiers)

	answers, err := lookup(ctx, identifiers)
	if err != nil {
		return nil, err
	}

	found := make(map[string]string)

	for _, identifier := range identifiers {
		r.answers[identifier] = answers[identifier]

		if answers[identifier] != "" {
			found[identifier] = answers[identifier]
		}
	}

	return found, nil
}

// saveISINs saves the ISINs of holdings that are library assets.
func (r *Resolver) saveISINs(ctx context.Context, portfolios []*Portfolio) error {
	toSave := make(map[string]string)

	for _, portfolio := range portfolios {
		for i := range portfolio.Holdings {
			holding := &portfolio.Holdings[i]
			if holding.Ticker == "" || !holding.trustISIN() {
				continue
			}

			if _, saved := r.savedISINs[holding.ISIN]; saved {
				continue
			}

			if _, stored := r.Assets.Lookup(&data.Asset{ISIN: []string{holding.ISIN}}); !stored {
				toSave[holding.ISIN] = holding.CompositeFigi
			}
		}
	}

	if len(toSave) == 0 {
		return nil
	}

	if err := r.SaveISINs(ctx, toSave); err != nil {
		return err
	}

	if r.savedISINs == nil {
		r.savedISINs = make(map[string]struct{}, len(toSave))
	}

	for isin := range toSave {
		r.savedISINs[isin] = struct{}{}
	}

	return nil
}

func (r *Resolver) isLibraryAsset(compositeFigi string) bool {
	_, ok := r.Assets.Lookup(&data.Asset{CompositeFigi: compositeFigi})

	return ok
}

// identifiers returns the CUSIP to look for, or the ISIN when there is none.
func (holding *Holding) identifiers() *data.Asset {
	switch {
	case holding.CUSIP != "":
		return &data.Asset{CUSIP: []string{holding.CUSIP}}
	case holding.ISIN != "":
		return &data.Asset{ISIN: []string{holding.ISIN}}
	default:
		return &data.Asset{}
	}
}

func (holding *Holding) identifier() string {
	if holding.CUSIP != "" {
		return holding.CUSIP
	}

	return holding.ISIN
}

// trustISIN reports whether the ISIN is sure to be that of the security found.
// A holding found by CUSIP may have the wrong ISIN, unless it contains the
// CUSIP, as those of US securities do.
func (holding *Holding) trustISIN() bool {
	return holding.ISIN != "" && (holding.CUSIP == "" || holding.ISIN[2:11] == holding.CUSIP)
}

// isDebt reports whether a holding is a bond, loan or asset-backed security.
func (holding *Holding) isDebt() bool {
	return holding.AssetCategory == "DBT" || holding.AssetCategory == "LON" ||
		strings.HasPrefix(holding.AssetCategory, "ABS-")
}
