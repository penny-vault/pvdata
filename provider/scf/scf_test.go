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

package scf

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
)

// testPrices has an index for every survey from 1989 to 2028.
func testPrices() map[int]float64 {
	prices := make(map[int]float64)
	for year := firstSurvey; year <= 2028; year += surveyInterval {
		prices[year] = float64(1001 + (year-firstSurvey)*37)
	}

	return prices
}

func testProgram(prices map[int]float64) string {
	var program strings.Builder

	for year, index := range prices {
		fmt.Fprintf(&program, "  %%ELSE %%IF (&YEAR=%d) %%THEN %%DO;\n    %%LET CPIADJ=&CPIBASE/%.0f;\n    %%LET CPILAG=10/9;\n  %%END;\n", year, index)
	}

	return program.String()
}

// family is one surveyed family, in survey-year dollars.
type family struct {
	netWorth, weight float64
	age, occupation  int
}

// numbered returns count families of equal weight worth 1,000, 2,000, ...
func numbered(count int) []family {
	out := make([]family, count)
	for i := range out {
		out[i] = family{netWorth: float64(i+1) * 1000, weight: 2, age: 1, occupation: 1}
	}

	return out
}

// testSurvey zips families as the Federal Reserve does: five records each,
// each with a fifth of the weight, in dollars of another year.
func testSurvey(families []family, toDollarYear float64) []byte {
	var csv strings.Builder

	csv.WriteString("YY1,Y1,WGT,AGECL,OCCAT2,NETWORTH\n")

	for i, f := range families {
		for implicate := 1; implicate <= implicates; implicate++ {
			fmt.Fprintf(&csv, "%d,%d%d,%.10f,%d,%d,%.8f\n", i+1, i+1, implicate, f.weight/implicates, f.age, f.occupation, f.netWorth*toDollarYear)
		}
	}

	var out bytes.Buffer

	archive := zip.NewWriter(&out)
	file, err := archive.Create("SCFP.csv")
	Expect(err).NotTo(HaveOccurred())
	_, err = file.Write([]byte(csv.String()))
	Expect(err).NotTo(HaveOccurred())
	Expect(archive.Close()).To(Succeed())

	return out.Bytes()
}

func calculateFamilies(families []family) *data.WealthSurvey {
	prices := map[int]float64{1989: 1898, 2025: 4789}
	records, err := parseSurvey(testSurvey(families, 4789.0/1898))
	Expect(err).NotTo(HaveOccurred())

	survey, err := calculate(1989, 2025, prices, records)
	Expect(err).NotTo(HaveOccurred())

	return survey
}

func percentilesOf(survey *data.WealthSurvey, groupType, name string) map[int]data.WealthPercentile {
	out := make(map[int]data.WealthPercentile)

	for _, p := range survey.Percentiles {
		if p.GroupType == groupType && p.GroupName == name {
			out[p.Percentile] = p
		}
	}

	return out
}

var _ = Describe("parsePriceIndex", func() {
	It("reads the index of every survey year", func() {
		Expect(parsePriceIndex([]byte(testProgram(testPrices())))).To(Equal(testPrices()))
	})
})

var _ = Describe("calculate", func() {
	It("gives percentiles in survey-year and constant dollars", func() {
		all := percentilesOf(calculateFamilies(numbered(1000)), "all", "all")

		Expect(all).To(HaveLen(99))
		Expect(all[50].NetWorth).To(Equal(int64(500_000)))
		Expect(all[50].RealNetWorth).To(Equal(int64(1_261_591)))
		Expect(all[99].NetWorth).To(Equal(int64(990_000)))
	})

	It("weights families by the households they represent", func() {
		families := numbered(100)
		for i := 50; i < 100; i++ {
			families[i].weight = 6
		}

		// The lower 50 families are 100 of 400 households.
		all := percentilesOf(calculateFamilies(families), "all", "all")
		Expect(all[25].NetWorth).To(Equal(int64(50_000)))
		Expect(all[26].NetWorth).To(Equal(int64(51_000)))
	})

	It("splits by age and by occupation, but not by both", func() {
		families := append(numbered(200), numbered(100)...)
		for i := range families {
			if i >= 200 {
				families[i].age = 6
			}

			if i%2 == 0 {
				families[i].occupation = 4
			}
		}

		survey := calculateFamilies(families)
		Expect(percentilesOf(survey, "age", "under 35")[50].NetWorth).To(Equal(int64(100_000)))
		Expect(percentilesOf(survey, "age", "75 and over")[50].NetWorth).To(Equal(int64(50_000)))

		Expect(percentilesOf(survey, "age", "75 and over")[50].Families).To(Equal(100))
		Expect(percentilesOf(survey, "occupation", "retired or not working")[50].Families).To(Equal(150))
		Expect(percentilesOf(survey, "occupation", "managerial or professional")[50].Families).To(Equal(150))

		groups := make(map[string]bool)
		for _, p := range survey.Percentiles {
			groups[p.GroupType+"/"+p.GroupName] = true
		}

		Expect(groups).To(HaveLen(5))
	})

	It("leaves out percentiles with fewer than ten families on a side", func() {
		all := percentilesOf(calculateFamilies(numbered(100)), "all", "all")

		Expect(all).To(HaveLen(81))
		Expect(all).To(HaveKey(10))
		Expect(all).To(HaveKey(90))
	})

	It("repeats the group's average and size on every percentile", func() {
		survey := calculateFamilies(numbered(100))
		Expect(survey.Percentiles).NotTo(BeEmpty())

		for _, p := range survey.Percentiles {
			Expect(p.MeanNetWorth).To(Equal(int64(50_500)))
			Expect(p.RealMeanNetWorth).To(Equal(int64(127_421)))
			Expect(p.Families).To(Equal(100))
			Expect(p.Households).To(Equal(int64(200)))
		}
	})

	It("leaves out a group too small for any percentile", func() {
		Expect(calculateFamilies(numbered(15)).Percentiles).To(BeEmpty())
	})

	It("rejects a survey in another year's dollars", func() {
		prices := map[int]float64{1989: 1898, 2022: 4376, 2025: 4789}
		records, err := parseSurvey(testSurvey(numbered(1000), 4376.0/1898))
		Expect(err).NotTo(HaveOccurred())

		_, err = calculate(1989, 2025, prices, records)
		Expect(err).To(MatchError(ContainSubstring("not in 2025 dollars")))
	})

	It("rejects a survey without a price index", func() {
		_, err := calculate(2028, 2028, map[int]float64{2025: 4789}, nil)
		Expect(err).To(MatchError(ContainSubstring("no price index")))
	})
})

var _ = Describe("parseRecords", func() {
	It("rejects a missing column", func() {
		_, err := parseRecords(strings.NewReader("WGT,AGECL,NETWORTH\n1,1,1\n"))
		Expect(err).To(MatchError(ContainSubstring("OCCAT2")))
	})

	It("rejects an unknown group code", func() {
		_, err := parseRecords(strings.NewReader("WGT,AGECL,OCCAT2,NETWORTH\n1,7,1,1\n"))
		Expect(err).To(MatchError(ContainSubstring("unknown age group")))
	})
})

var _ = Describe("surveys", func() {
	var (
		files  map[string][]byte
		server *httptest.Server
	)

	publish := func(newest int) {
		prices := testPrices()
		files["/"+priceIndexFile] = []byte(testProgram(prices))

		for year := firstSurvey; year <= newest; year += surveyInterval {
			files["/"+fmt.Sprintf(surveyFileNames, year)] = testSurvey(numbered(100), prices[newest]/prices[year])
		}
	}

	load := func(year int) ([]*data.WealthSurvey, error) {
		return newClient(server.URL).surveys(context.Background(), time.Date(year, 11, 1, 0, 0, 0, 0, time.UTC))
	}

	BeforeEach(func() {
		files = make(map[string][]byte)
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body, ok := files[r.URL.Path]; ok {
				_, _ = w.Write(body)
				return
			}

			http.NotFound(w, r)
		}))
		DeferCleanup(server.Close)
		publish(2025)
	})

	It("succeeds while the next survey is not published", func() {
		surveys, err := load(2028)
		Expect(err).NotTo(HaveOccurred())
		Expect(surveys).To(HaveLen(13))
		Expect(surveys[0].SurveyYear).To(Equal(1989))
		Expect(surveys[12].SurveyYear).To(Equal(2025))
	})

	It("loads a new survey and restates the earlier ones in its dollars", func() {
		publish(2028)

		surveys, err := load(2029)
		Expect(err).NotTo(HaveOccurred())
		Expect(surveys).To(HaveLen(14))

		for _, survey := range surveys {
			Expect(survey.DollarYear).To(Equal(2028))
			Expect(percentilesOf(survey, "all", "all")[50].NetWorth).To(Equal(int64(50_000)))
		}
	})

	It("saves nothing when the earlier surveys are not restated yet", func() {
		prices := testPrices()
		files["/"+fmt.Sprintf(surveyFileNames, 2028)] = testSurvey(numbered(100), 1)
		Expect(prices[2028]).NotTo(Equal(prices[2025]))

		surveys, err := load(2029)
		Expect(err).To(MatchError(ContainSubstring("not in 2028 dollars")))
		Expect(surveys).To(BeEmpty())
	})

	It("fails when a survey known to exist is missing", func() {
		delete(files, "/"+fmt.Sprintf(surveyFileNames, 2007))

		_, err := load(2027)
		Expect(err).To(MatchError(errNotFound))
	})
})
