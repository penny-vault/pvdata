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
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/penny-vault/pvdata/provider/edgar"
)

// bulkFileSuffix ends the names of SEC's risk/return summary data sets.
const bulkFileSuffix = "_rr1.zip"

// FilesToLoad returns the files with no stored rows, so a file that failed
// on an earlier run is tried again, plus every file that can hold filings
// made on or after since.
func FilesToLoad(files []edgar.BulkFile, loaded map[string]bool, since time.Time) []edgar.BulkFile {
	var out []edgar.BulkFile

	for _, file := range files {
		if !loaded[file.Label] || (!since.IsZero() && !file.PeriodEnd.Before(since)) {
			out = append(out, file)
		}
	}

	return out
}

// ProspectusFee is the fee table of one share class in one filing.
type ProspectusFee struct {
	Accession     string
	CIK           int
	Form          string
	Filed         time.Time
	EffectiveDate time.Time
	SeriesID      string
	ClassID       string
	Net           float64
	Gross         *float64
	FrontLoad     *float64
	DeferredLoad  *float64
	RedemptionFee *float64
}

// Dimensions allowed on a fee row. Any other dimension means the row is not
// the plain fee of a share class.
var feeDimensions = map[string]bool{
	"Class":                       true,
	"ProspectusShareClass":        true,
	"LegalEntity":                 true,
	"DocumentInformationDocument": true,
}

// Fee table tags read from num.tsv. A deferred load is stated over the
// offering price or, for some funds, over the lesser of price and proceeds.
const (
	tagGross             = "ExpensesOverAssets"
	tagNet               = "NetExpensesOverAssets"
	tagFrontLoad         = "MaximumSalesChargeImposedOnPurchasesOverOfferingPrice"
	tagDeferredLoad      = "MaximumDeferredSalesChargeOverOfferingPrice"
	tagDeferredLoadOther = "MaximumDeferredSalesChargeOverOther"
	tagRedemptionFee     = "RedemptionFeeOverRedemption"
)

var feeTags = map[string]bool{
	tagGross: true, tagNet: true, tagFrontLoad: true,
	tagDeferredLoad: true, tagDeferredLoadOther: true, tagRedemptionFee: true,
}

// ParseBulkZip reads the fee tables from a data set zip file.
func ParseBulkZip(path string) ([]ProspectusFee, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer archive.Close()

	open := func(name string) (io.ReadCloser, error) {
		for _, file := range archive.File {
			if file.Name == name {
				return file.Open()
			}
		}

		return nil, fmt.Errorf("%s has no %s", path, name)
	}

	subFile, err := open("sub.tsv")
	if err != nil {
		return nil, err
	}
	defer subFile.Close()

	numFile, err := open("num.tsv")
	if err != nil {
		return nil, err
	}
	defer numFile.Close()

	return ParseBulk(subFile, numFile)
}

type submission struct {
	cik           int
	form          string
	filed         time.Time
	effectiveDate time.Time
}

// ParseBulk joins the submission table and the number table of a data set
// into one fee table per share class and filing. Net is the net expense
// ratio after waivers when tagged, otherwise the total; Gross is the total.
func ParseBulk(sub, num io.Reader) ([]ProspectusFee, error) {
	submissions, err := parseSubmissions(sub)
	if err != nil {
		return nil, err
	}

	table, err := edgar.OpenTable(num, "num.tsv", "adsh", "tag", "series", "class", "otherdims", "value")
	if err != nil {
		return nil, err
	}

	type key struct{ accession, classID string }

	type classFees struct {
		seriesID string
		values   map[string]float64
	}

	byClass := make(map[key]*classFees)

	var order []key

	for {
		row, err := table.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		tag := row.Get("tag")
		if !feeTags[tag] {
			continue
		}

		classID := row.Get("class")
		if classID == "" || !onlyFeeDimensions(row.Get("otherdims")) {
			continue
		}

		value, err := strconv.ParseFloat(row.Get("value"), 64)
		if err != nil {
			continue
		}

		k := key{row.Get("adsh"), classID}

		class, ok := byClass[k]
		if !ok {
			class = &classFees{seriesID: row.Get("series"), values: make(map[string]float64)}
			byClass[k] = class
			order = append(order, k)
		}

		// A class can appear in several documents of one filing; the first
		// value wins.
		if _, seen := class.values[tag]; !seen {
			class.values[tag] = value
		}
	}

	fees := make([]ProspectusFee, 0, len(order))

	for _, k := range order {
		class := byClass[k]

		s, ok := submissions[k.accession]
		if !ok || s.effectiveDate.IsZero() {
			continue
		}

		value := func(tags ...string) *float64 {
			for _, tag := range tags {
				if v, ok := class.values[tag]; ok {
					return &v
				}
			}

			return nil
		}

		// The expense ratio is required; a class with loads only is skipped.
		net := value(tagNet, tagGross)
		if net == nil {
			continue
		}

		fees = append(fees, ProspectusFee{
			Accession:     k.accession,
			CIK:           s.cik,
			Form:          s.form,
			Filed:         s.filed,
			EffectiveDate: s.effectiveDate,
			SeriesID:      class.seriesID,
			ClassID:       k.classID,
			Net:           *net,
			Gross:         value(tagGross),
			FrontLoad:     value(tagFrontLoad),
			DeferredLoad:  value(tagDeferredLoad, tagDeferredLoadOther),
			RedemptionFee: value(tagRedemptionFee),
		})
	}

	return fees, nil
}

// parseSubmissions reads sub.tsv. A filing's effective date is its
// prospectus date, else its effective date, else the date it was filed.
func parseSubmissions(sub io.Reader) (map[string]submission, error) {
	table, err := edgar.OpenTable(sub, "sub.tsv", "adsh", "cik", "form", "filed", "pdate", "effdate")
	if err != nil {
		return nil, err
	}

	out := make(map[string]submission)

	for {
		row, err := table.Next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		cik, _ := strconv.Atoi(row.Get("cik"))
		s := submission{cik: cik, form: row.Get("form"), filed: parseCompactDate(row.Get("filed"))}

		for _, name := range []string{"pdate", "effdate", "filed"} {
			if date := parseCompactDate(row.Get(name)); !date.IsZero() {
				s.effectiveDate = date
				break
			}
		}

		out[row.Get("adsh")] = s
	}

	return out, nil
}

// onlyFeeDimensions reports whether every dimension in an otherdims value
// (Class=C000007808;LegalEntity=S000002848;) is a fee-table dimension.
func onlyFeeDimensions(otherdims string) bool {
	for _, part := range strings.Split(otherdims, ";") {
		name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
		if name != "" && !feeDimensions[name] {
			return false
		}
	}

	return true
}

func parseCompactDate(s string) time.Time {
	t, err := time.Parse("20060102", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}

	return t
}
