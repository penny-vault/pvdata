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
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/penny-vault/pvdata/data"
)

const (
	// implicates is how many records each family has. The survey fills in
	// missing answers five times. Percentiles use all five together, as the
	// Federal Reserve's published tables do.
	implicates = 5

	// minFamilies is how many surveyed families must be on each side of a
	// percentile for it to be stored.
	minFamilies = 10

	// minWholeDollars is the share of net worth answers that must be whole
	// dollars once converted to survey-year dollars. The right price index
	// gives over 99%, a wrong one about 5%.
	minWholeDollars = 0.9

	// roundingError is how far a running total of weights may fall short of a
	// percentile it reaches exactly.
	roundingError = 1e-9
)

// Names of the codes in the survey's AGECL and OCCAT2 columns.
var (
	ageGroups = map[int]string{
		1: "under 35",
		2: "35-44",
		3: "45-54",
		4: "55-64",
		5: "65-74",
		6: "75 and over",
	}
	occupationGroups = map[int]string{
		1: "managerial or professional",
		2: "technical, sales or services",
		3: "other occupation",
		4: "retired or not working",
	}
)

type record struct {
	netWorth   float64
	weight     float64
	age        string
	occupation string
}

var priceIndexPattern = regexp.MustCompile(`&YEAR=(\d{4})\)\s*%THEN\s*%DO;\s*%LET\s+CPIADJ=&CPIBASE/(\d+);`)

// parsePriceIndex reads the September price index of each survey year from
// the Federal Reserve's SAS program.
func parsePriceIndex(program []byte) map[int]float64 {
	prices := make(map[int]float64)

	for _, match := range priceIndexPattern.FindAllSubmatch(program, -1) {
		year, _ := strconv.Atoi(string(match[1]))
		index, _ := strconv.ParseFloat(string(match[2]), 64)
		prices[year] = index
	}

	return prices
}

// parseSurvey reads the records in a zipped summary extract.
func parseSurvey(body []byte) ([]record, error) {
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return nil, err
	}

	for _, file := range archive.File {
		if !strings.HasSuffix(strings.ToLower(file.Name), ".csv") {
			continue
		}

		reader, err := file.Open()
		if err != nil {
			return nil, err
		}

		records, err := parseRecords(reader)

		return records, errors.Join(err, reader.Close())
	}

	return nil, errors.New("no CSV file in the archive")
}

func parseRecords(r io.Reader) ([]record, error) {
	reader := csv.NewReader(r)
	reader.ReuseRecord = true

	header, err := reader.Read()
	if err != nil {
		return nil, err
	}

	names := []string{"NETWORTH", "WGT", "AGECL", "OCCAT2"}
	columns := make([]int, len(names))

	for i, name := range names {
		if columns[i] = slices.Index(header, name); columns[i] < 0 {
			return nil, fmt.Errorf("column %s is missing", name)
		}
	}

	var records []record

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		var values [4]float64

		for i, column := range columns {
			if values[i], err = strconv.ParseFloat(row[column], 64); err != nil {
				return nil, fmt.Errorf("column %s: %w", names[i], err)
			}
		}

		age, ageOK := ageGroups[int(values[2])]
		occupation, occupationOK := occupationGroups[int(values[3])]

		if !ageOK || !occupationOK {
			return nil, fmt.Errorf("unknown age group %v or occupation %v", values[2], values[3])
		}

		records = append(records, record{netWorth: values[0], weight: values[1], age: age, occupation: occupation})
	}

	if len(records) == 0 {
		return nil, errors.New("no records")
	}

	return records, nil
}

// calculate summarizes one survey, whose records are in dollarYear dollars.
func calculate(surveyYear, dollarYear int, prices map[int]float64, records []record) (*data.WealthSurvey, error) {
	if prices[surveyYear] == 0 || prices[dollarYear] == 0 {
		return nil, fmt.Errorf("no price index for %d or %d", surveyYear, dollarYear)
	}

	toSurveyDollars := prices[surveyYear] / prices[dollarYear]
	if share := wholeDollarShare(records, toSurveyDollars); share < minWholeDollars {
		return nil, fmt.Errorf("%d survey is not in %d dollars: only %.0f%% of its values convert to whole dollars",
			surveyYear, dollarYear, share*100)
	}

	slices.SortFunc(records, func(a, b record) int {
		switch {
		case a.netWorth < b.netWorth:
			return -1
		case a.netWorth > b.netWorth:
			return 1
		default:
			return 0
		}
	})

	survey := &data.WealthSurvey{SurveyYear: surveyYear, DollarYear: dollarYear}

	add := func(groupType, name string, include func(*record) bool) {
		group := make([]record, 0, len(records))

		for i := range records {
			if include(&records[i]) {
				group = append(group, records[i])
			}
		}

		if len(group) > 0 {
			addGroup(survey, groupType, name, group, toSurveyDollars)
		}
	}

	add(data.WealthGroupAll, data.WealthGroupAll, func(*record) bool { return true })

	for code := 1; code <= len(ageGroups); code++ {
		name := ageGroups[code]
		add(data.WealthGroupAge, name, func(r *record) bool { return r.age == name })
	}

	for code := 1; code <= len(occupationGroups); code++ {
		name := occupationGroups[code]
		add(data.WealthGroupOccupation, name, func(r *record) bool { return r.occupation == name })
	}

	return survey, nil
}

// wholeDollarShare is the share of nonzero values that are whole dollars
// after conversion. Families answer in whole dollars.
func wholeDollarShare(records []record, toSurveyDollars float64) float64 {
	var whole, total float64

	for i := range records {
		value := records[i].netWorth * toSurveyDollars
		if value == 0 {
			continue
		}

		total++

		if math.Abs(value-math.Round(value)) < 0.02 {
			whole++
		}
	}

	if total == 0 {
		return 0
	}

	return whole / total
}

// addGroup adds the percentiles of records sorted by net worth.
func addGroup(survey *data.WealthSurvey, groupType, name string, records []record, toSurveyDollars float64) {
	var households, sum float64

	for i := range records {
		households += records[i].weight
		sum += records[i].weight * records[i].netWorth
	}

	mean := sum / households

	var below float64

	percentile := 1

	for i := range records {
		below += records[i].weight

		for ; percentile <= 99 && below >= households*float64(percentile)/100*(1-roundingError); percentile++ {
			if min(i+1, len(records)-i-1) < minFamilies*implicates {
				continue
			}

			survey.Percentiles = append(survey.Percentiles, data.WealthPercentile{
				GroupType:        groupType,
				GroupName:        name,
				Percentile:       percentile,
				NetWorth:         dollars(records[i].netWorth * toSurveyDollars),
				RealNetWorth:     dollars(records[i].netWorth),
				MeanNetWorth:     dollars(mean * toSurveyDollars),
				RealMeanNetWorth: dollars(mean),
				Families:         int(math.Round(float64(len(records)) / implicates)),
				Households:       int64(math.Round(households)),
			})
		}
	}
}

func dollars(value float64) int64 {
	return int64(math.Round(value))
}
