//go:build integration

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
	"context"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Federal Reserve files", func() {
	It("reproduces the published median net worth of every survey", func() {
		surveys, err := newClient(federalReserve).surveys(context.Background(), time.Now())
		Expect(err).NotTo(HaveOccurred())

		// Table 4 of the historical tables based on public data, in
		// survey-year dollars.
		medians := map[int]int64{
			1989: 47_060, 1992: 49_700, 1995: 57_800, 1998: 71_700, 2001: 86_740, 2004: 93_100, 2007: 121_000,
			2010: 77_000, 2013: 81_400, 2016: 97_290, 2019: 121_760, 2022: 192_700, 2025: 216_100,
		}

		found := make(map[int]int64)

		for _, survey := range surveys {
			if _, ok := medians[survey.SurveyYear]; ok {
				found[survey.SurveyYear] = percentilesOf(survey, "all", "all")[50].NetWorth
			}

			groups := make(map[string]bool)
			for _, p := range survey.Percentiles {
				groups[p.GroupType+"/"+p.GroupName] = true
			}

			Expect(groups).To(HaveLen(11))
		}

		Expect(found).To(Equal(medians))

		// The same table's 2022 average, which it rounds to $10.
		for _, survey := range surveys {
			if survey.SurveyYear == 2022 {
				Expect(percentilesOf(survey, "all", "all")[50].MeanNetWorth).To(BeNumerically("~", 1_059_460, 20))
			}
		}
	})
})
