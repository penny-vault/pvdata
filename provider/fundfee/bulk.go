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
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// BulkFile is one SEC risk/return summary data set: a year, a quarter or a
// month of prospectus XBRL.
type BulkFile struct {
	Label     string
	URL       string
	PeriodEnd time.Time
}

var bulkFilePattern = regexp.MustCompile(`href="([^"]*/(\d{4}(?:q[1-4]|-\d{2})?)_rr1\.zip)"`)

// ParseBulkFileList reads the data set page and returns its files, oldest
// first. host is prefixed to the page's site-relative links.
func ParseBulkFileList(page []byte, host string) []BulkFile {
	seen := make(map[string]bool)

	var files []BulkFile

	for _, match := range bulkFilePattern.FindAllSubmatch(page, -1) {
		href, label := string(match[1]), string(match[2])
		if seen[label] {
			continue
		}

		end, ok := bulkPeriodEnd(label)
		if !ok {
			continue
		}

		seen[label] = true

		if strings.HasPrefix(href, "/") {
			href = host + href
		}

		files = append(files, BulkFile{Label: label, URL: href, PeriodEnd: end})
	}

	sort.Slice(files, func(i, j int) bool { return files[i].PeriodEnd.Before(files[j].PeriodEnd) })

	return files
}

// bulkPeriodEnd returns the last day covered by a file label: 2011, 2010q4
// or 2026-11.
func bulkPeriodEnd(label string) (time.Time, bool) {
	switch {
	case len(label) == 4:
		year, err := strconv.Atoi(label)
		if err != nil {
			return time.Time{}, false
		}

		return time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC), true
	case len(label) == 6 && label[4] == 'q':
		year, err1 := strconv.Atoi(label[:4])
		quarter, err2 := strconv.Atoi(label[5:])

		if err1 != nil || err2 != nil || quarter < 1 || quarter > 4 {
			return time.Time{}, false
		}

		return time.Date(year, time.Month(quarter*3)+1, 0, 0, 0, 0, 0, time.UTC), true
	case len(label) == 7 && label[4] == '-':
		month, err := time.Parse("2006-01", label)
		if err != nil {
			return time.Time{}, false
		}

		return month.AddDate(0, 1, -1), true
	}

	return time.Time{}, false
}

// FilesToLoad returns the files with no stored rows, so a file that failed
// on an earlier run is tried again, plus every file that can hold filings
// made on or after since.
func FilesToLoad(files []BulkFile, loaded map[string]bool, since time.Time) []BulkFile {
	var out []BulkFile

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

	table, err := openTSV(num, "num.tsv", "adsh", "tag", "series", "class", "otherdims", "value")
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
		row, err := table.next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		tag := row.get("tag")
		if !feeTags[tag] {
			continue
		}

		classID := row.get("class")
		if classID == "" || !onlyFeeDimensions(row.get("otherdims")) {
			continue
		}

		value, err := strconv.ParseFloat(row.get("value"), 64)
		if err != nil {
			continue
		}

		k := key{row.get("adsh"), classID}

		class, ok := byClass[k]
		if !ok {
			class = &classFees{seriesID: row.get("series"), values: make(map[string]float64)}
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
	table, err := openTSV(sub, "sub.tsv", "adsh", "cik", "form", "filed", "pdate", "effdate")
	if err != nil {
		return nil, err
	}

	out := make(map[string]submission)

	for {
		row, err := table.next()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, err
		}

		cik, _ := strconv.Atoi(row.get("cik"))
		s := submission{cik: cik, form: row.get("form"), filed: parseCompactDate(row.get("filed"))}

		for _, name := range []string{"pdate", "effdate", "filed"} {
			if date := parseCompactDate(row.get(name)); !date.IsZero() {
				s.effectiveDate = date
				break
			}
		}

		out[row.get("adsh")] = s
	}

	return out, nil
}

// tsvTable reads a tab-separated data set file with a header row. Fields
// are quoted when they hold tabs or quotes, so it reads them as CSV.
type tsvTable struct {
	name   string
	reader *csv.Reader
	col    map[string]int
	width  int
}

func openTSV(r io.Reader, name string, required ...string) (*tsvTable, error) {
	reader := csv.NewReader(r)
	reader.Comma = '\t'
	reader.LazyQuotes = true
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true

	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read %s header: %w", name, err)
	}

	table := &tsvTable{name: name, reader: reader, col: make(map[string]int, len(header))}
	for i, column := range header {
		table.col[strings.TrimSpace(column)] = i
	}

	for _, column := range required {
		i, ok := table.col[column]
		if !ok {
			return nil, fmt.Errorf("%s has no %s column", name, column)
		}

		table.width = max(table.width, i+1)
	}

	return table, nil
}

type tsvRow struct {
	fields []string
	col    map[string]int
}

func (row tsvRow) get(column string) string {
	return row.fields[row.col[column]]
}

// next returns the next row that has every required column; shorter rows
// are skipped. It returns io.EOF at the end.
func (table *tsvTable) next() (tsvRow, error) {
	for {
		fields, err := table.reader.Read()
		if errors.Is(err, io.EOF) {
			return tsvRow{}, io.EOF
		}

		if err != nil {
			return tsvRow{}, fmt.Errorf("read %s: %w", table.name, err)
		}

		if len(fields) >= table.width {
			return tsvRow{fields: fields, col: table.col}, nil
		}
	}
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
