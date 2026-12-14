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

package massive

import (
	"fmt"
	"math/rand/v2"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
)

func tickersOf(assets []*data.Asset) []string {
	out := make([]string, len(assets))
	for i, a := range assets {
		out[i] = a.Ticker
	}

	return out
}

var _ = Describe("orderAssetUpdates", func() {
	base := time.Date(2026, 12, 12, 7, 8, 15, 0, time.UTC)

	It("sorts oldest first when the updates span more than a few days", func() {
		assets := []*data.Asset{
			{Ticker: "C", LastUpdated: base},
			{Ticker: "A", LastUpdated: base.Add(-30 * 24 * time.Hour)},
			{Ticker: "B", LastUpdated: base.Add(-10 * 24 * time.Hour)},
		}

		orderAssetUpdates(assets, rand.New(rand.NewPCG(1, 2)).Shuffle)

		Expect(tickersOf(assets)).To(Equal([]string{"A", "B", "C"}))
	})

	It("shuffles when every update is within a few days of the others", func() {
		assets := make([]*data.Asset, 200)
		for i := range assets {
			assets[i] = &data.Asset{Ticker: fmt.Sprintf("T%03d", i), LastUpdated: base.Add(time.Duration(i) * time.Millisecond)}
		}

		sorted := tickersOf(assets)

		orderAssetUpdates(assets, rand.New(rand.NewPCG(1, 2)).Shuffle)

		Expect(tickersOf(assets)).To(ConsistOf(sorted))
		Expect(tickersOf(assets)[:100]).NotTo(Equal(sorted[:100]))
	})

	It("leaves a single update alone", func() {
		assets := []*data.Asset{{Ticker: "A", LastUpdated: base}}

		orderAssetUpdates(assets, rand.New(rand.NewPCG(1, 2)).Shuffle)

		Expect(tickersOf(assets)).To(Equal([]string{"A"}))
	})
})
