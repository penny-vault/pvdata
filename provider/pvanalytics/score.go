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

package pvanalytics

import (
	"errors"
	"math"
	"sort"

	"github.com/penny-vault/pvdata/data"
)

// Size groups. A stock is compared only with others in its group.
const (
	largeGroup = "large"
	midGroup   = "mid"
	smallGroup = "small"
)

// Shares of total market cap that set the size cutoffs.
const (
	largeShare = 0.70
	midShare   = 0.90
)

const numFactors = 5

// factorWeights apply to both sides: the first factor is the forward-looking one.
var factorWeights = [numFactors]float64{0.5, 0.125, 0.125, 0.125, 0.125}

// dividendFactor is the index of the dividend yield, which every stock has.
const dividendFactor = 4

var (
	valueNames  = [numFactors]string{"forward-earnings-yield", "book-yield", "sales-yield", "cash-flow-yield", "dividend-yield"}
	growthNames = [numFactors]string{"long-term-growth", "earnings-growth", "sales-growth", "book-value-growth", "cash-flow-growth"}
)

// seriesNames gives the order of the values in scores.
var seriesNames = [...]string{data.StyleScore, data.SizeScore, data.ValueScore, data.GrowthScore}

const (
	styleIndex = iota
	sizeIndex
	valueIndex
	growthIndex
)

var errTooFewStocks = errors.New("too few stocks to set the size cutoffs")

// stock is what scoring needs to know about one share class. A missing factor
// is NaN.
type stock struct {
	ticker  string
	figi    string
	company string
	cap     float64
	value   [numFactors]float64
	growth  [numFactors]float64
}

// scores holds a security's value for each of seriesNames. A coverage of zero
// means there is none.
type scores struct {
	value    [len(seriesNames)]float64
	coverage [len(seriesNames)]float64
}

func (s *scores) set(i int, value float64) {
	s.value[i], s.coverage[i] = value, 1
}

// scoreStocks returns the scores of every stock by FIGI, and the numbers they
// were calculated from. Each company counts once in those numbers, and all its
// share classes get a score.
func scoreStocks(stocks []stock) (map[string]scores, []data.AnalyticParameter, error) {
	companies := representatives(stocks)

	large, mid, err := sizeCutoffs(companies)
	if err != nil {
		return nil, nil, err
	}

	parameters := []data.AnalyticParameter{{Name: "large-cutoff", Value: large}, {Name: "mid-cutoff", Value: mid}}
	out := make(map[string]scores, len(stocks))
	members := make(map[string][]stock)
	caps := make(map[string]float64, len(companies))

	for _, company := range companies {
		caps[company.company] = company.cap
		group := sizeGroup(sizeScore(company.cap, large, mid))
		members[group] = append(members[group], company)
	}

	classes := make(map[string][]stock)

	for _, s := range stocks {
		s.cap = caps[s.company]
		group := sizeGroup(sizeScore(s.cap, large, mid))
		classes[group] = append(classes[group], s)
	}

	for _, group := range []string{largeGroup, midGroup, smallGroup} {
		model, modelParameters := fitGroup(group, members[group])
		parameters = append(parameters, modelParameters...)

		for _, s := range classes[group] {
			result := scores{}
			result.set(sizeIndex, sizeScore(s.cap, large, mid))

			value, hasValue := model.value.score(s.value)
			growth, hasGrowth := model.growth.score(s.growth)

			if hasValue {
				result.set(valueIndex, value)
			}

			if hasGrowth {
				result.set(growthIndex, growth)
			}

			if hasValue && hasGrowth && model.style.usable() {
				result.set(styleIndex, 150+100*(growth-value-model.style.mean)/model.style.stdDev)
			}

			out[s.figi] = result
		}
	}

	return out, parameters, nil
}

// representatives returns one share class per company, carrying the company's
// market cap: the largest reported for any class, because providers report the
// whole company's cap on each. The class with the most factors is used.
func representatives(stocks []stock) []stock {
	best := make(map[string]stock)

	for _, s := range stocks {
		current, ok := best[s.company]
		if !ok {
			best[s.company] = s
			continue
		}

		companyCap := math.Max(s.cap, current.cap)

		if n, m := s.numFactors(), current.numFactors(); n > m || n == m && s.ticker < current.ticker {
			current = s
		}

		current.cap = companyCap
		best[s.company] = current
	}

	out := make([]stock, 0, len(best))
	for _, s := range best {
		out = append(out, s)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].cap != out[j].cap {
			return out[i].cap > out[j].cap
		}

		return out[i].ticker < out[j].ticker
	})

	return out
}

func (s *stock) numFactors() int {
	n := 0

	for i := range numFactors {
		if !math.IsNaN(s.value[i]) {
			n++
		}

		if !math.IsNaN(s.growth[i]) {
			n++
		}
	}

	return n
}

// sizeCutoffs returns the market caps at which the running total, largest
// company first, reaches 70% and 90%.
func sizeCutoffs(companies []stock) (large, mid float64, err error) {
	total := 0.0
	for _, company := range companies {
		total += company.cap
	}

	running := 0.0

	for _, company := range companies {
		running += company.cap

		if large == 0 && running >= largeShare*total {
			large = company.cap
		}

		if running >= midShare*total {
			mid = company.cap
			break
		}
	}

	if mid <= 0 || large <= mid {
		return 0, 0, errTooFewStocks
	}

	return large, mid, nil
}

// sizeScore is 100 at the mid cutoff and 200 at the large cutoff.
func sizeScore(marketCap, large, mid float64) float64 {
	return 100 * (1 + (math.Log(marketCap)-math.Log(mid))/(math.Log(large)-math.Log(mid)))
}

func sizeGroup(score float64) string {
	switch {
	case score > 200:
		return largeGroup
	case score >= 100:
		return midGroup
	default:
		return smallGroup
	}
}

// distribution is a mean and standard deviation weighted by market cap.
type distribution struct {
	mean   float64
	stdDev float64
}

// usable reports whether the values differ by more than rounding error.
func (d distribution) usable() bool {
	return d.stdDev > 1e-9*math.Max(1e-3, math.Abs(d.mean)) && !math.IsInf(d.stdDev, 0)
}

// side scores the value or the growth factors of one size group.
type side struct {
	factors [numFactors]distribution
	// required is the number of leading factors of which one must be present.
	required int
}

// score is the weighted average of the available factor scores. It reports
// false when there is too little to go on.
func (s *side) score(factors [numFactors]float64) (float64, bool) {
	var (
		sum, weight float64
		enough      bool
	)

	for i, x := range factors {
		if math.IsNaN(x) || !s.factors[i].usable() {
			continue
		}

		sum += factorWeights[i] * factorScore(x, s.factors[i])
		weight += factorWeights[i]
		enough = enough || i < s.required
	}

	if !enough {
		return 0, false
	}

	return sum / weight, true
}

// factorScore is 50 at the mean and reaches 0 and 100 at three standard
// deviations.
func factorScore(x float64, d distribution) float64 {
	return math.Min(100, math.Max(0, 50*(1+(x-d.mean)/(3*d.stdDev))))
}

type groupModel struct {
	value  side
	growth side
	style  distribution
}

// fitGroup measures a size group from one share class per company.
func fitGroup(group string, companies []stock) (*groupModel, []data.AnalyticParameter) {
	// A dividend yield alone says too little to call a stock cheap.
	model := &groupModel{value: side{required: dividendFactor}, growth: side{required: numFactors}}

	var parameters []data.AnalyticParameter

	record := func(name string, d distribution) {
		if d.usable() {
			parameters = append(parameters,
				data.AnalyticParameter{Group: group, Name: name + "-mean", Value: d.mean},
				data.AnalyticParameter{Group: group, Name: name + "-std-dev", Value: d.stdDev})
		}
	}

	for i := range numFactors {
		values := samples(companies, func(s stock) float64 { return s.value[i] })

		// Where about half a group pays no dividend, trimming would drop every
		// payer as an outlier and lose the factor.
		if i == dividendFactor {
			model.value.factors[i] = weightedDistribution(values)
		} else {
			model.value.factors[i] = trimmedDistribution(values)
		}

		model.growth.factors[i] = trimmedDistribution(samples(companies, func(s stock) float64 { return s.growth[i] }))

		record(valueNames[i], model.value.factors[i])
		record(growthNames[i], model.growth.factors[i])
	}

	model.style = weightedDistribution(samples(companies, func(s stock) float64 {
		value, hasValue := model.value.score(s.value)
		growth, hasGrowth := model.growth.score(s.growth)

		if !hasValue || !hasGrowth {
			return math.NaN()
		}

		return growth - value
	}))

	record("growth-minus-value", model.style)

	return model, parameters
}

type sample struct {
	x      float64
	weight float64
}

func samples(companies []stock, get func(stock) float64) []sample {
	out := make([]sample, 0, len(companies))

	for _, company := range companies {
		if x := get(company); !math.IsNaN(x) {
			out = append(out, sample{x, company.cap})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].x < out[j].x })

	return out
}

func weightedDistribution(in []sample) distribution {
	var total, sum, squares float64

	for _, s := range in {
		total += s.weight
		sum += s.weight * s.x
	}

	if total == 0 {
		return distribution{}
	}

	mean := sum / total

	for _, s := range in {
		squares += s.weight * (s.x - mean) * (s.x - mean)
	}

	return distribution{mean, math.Sqrt(squares / total)}
}

// weightedMedian expects samples in ascending order.
func weightedMedian(in []sample) float64 {
	total := 0.0
	for _, s := range in {
		total += s.weight
	}

	running := 0.0

	for _, s := range in {
		running += s.weight
		if running >= total/2 {
			return s.x
		}
	}

	return math.NaN()
}

// trimmedDistribution drops samples more than three standard deviations from
// the weighted median until none are left to drop.
func trimmedDistribution(in []sample) distribution {
	for {
		d := weightedDistribution(in)
		if !d.usable() {
			return d
		}

		median := weightedMedian(in)
		kept := make([]sample, 0, len(in))

		for _, s := range in {
			if math.Abs(s.x-median) <= 3*d.stdDev {
				kept = append(kept, s)
			}
		}

		if len(kept) == len(in) {
			return d
		}

		in = kept
	}
}

// position is a fund's long holding of a library asset, as a fraction of its
// net assets.
type position struct {
	figi   string
	weight float64
}

// portfolio is a fund's holdings. Every share class has the same ones.
type portfolio struct {
	tickers   []string
	figis     []string
	positions []position
}

// scoreFunds returns the scores of every fund share class by FIGI. A fund held
// by another fund counts for its weight times the share of it that is scored.
func scoreFunds(portfolios []*portfolio, stocks map[string]scores) map[string]scores {
	byFigi := make(map[string]*portfolio)

	for _, fund := range portfolios {
		for _, figi := range fund.figis {
			byFigi[figi] = fund
		}
	}

	var (
		done    = make(map[*portfolio]scores, len(portfolios))
		started = make(map[*portfolio]bool, len(portfolios))
		score   func(*portfolio) scores
	)

	score = func(fund *portfolio) scores {
		if result, ok := done[fund]; ok {
			return result
		}

		// Funds that hold each other contribute nothing the second time.
		if started[fund] {
			return scores{}
		}

		started[fund] = true

		var sum, weight scores

		for _, p := range fund.positions {
			held, ok := stocks[p.figi]
			if !ok {
				heldFund, isFund := byFigi[p.figi]
				if !isFund {
					continue
				}

				held = score(heldFund)
			}

			for i := range seriesNames {
				w := p.weight * held.coverage[i]
				sum.value[i] += w * held.value[i]
				weight.coverage[i] += w
			}
		}

		result := scores{coverage: weight.coverage}

		for i := range seriesNames {
			if weight.coverage[i] > 0 {
				result.value[i] = sum.value[i] / weight.coverage[i]
			}
		}

		done[fund] = result

		return result
	}

	out := make(map[string]scores, len(byFigi))

	// In order, so that funds holding each other score the same on every run.
	for _, fund := range portfolios {
		result := score(fund)

		for _, figi := range fund.figis {
			if byFigi[figi] == fund {
				out[figi] = result
			}
		}
	}

	return out
}
