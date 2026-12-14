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

package expenseratio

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

		if err1 != nil || err2 != nil {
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

// FilesSince returns the files that can hold filings made on or after since.
// A zero since returns every file.
func FilesSince(files []BulkFile, since time.Time) []BulkFile {
	var out []BulkFile

	for _, file := range files {
		if since.IsZero() || !file.PeriodEnd.Before(since) {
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
}

// Dimensions allowed on a fee row. Any other dimension means the row is not
// the plain fee of a share class.
var feeDimensions = map[string]bool{
	"Class":                       true,
	"ProspectusShareClass":        true,
	"LegalEntity":                 true,
	"DocumentInformationDocument": true,
}

const (
	tagGross = "ExpensesOverAssets"
	tagNet   = "NetExpensesOverAssets"
)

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
// into one fee table per share class and filing. Net is the net-of-waiver
// ratio when tagged, otherwise the total; Gross is the total.
func ParseBulk(sub, num io.Reader) ([]ProspectusFee, error) {
	submissions, err := parseSubmissions(sub)
	if err != nil {
		return nil, err
	}

	reader := newTSVReader(num)

	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read num.tsv header: %w", err)
	}

	col := columnIndex(header)
	for _, name := range []string{"adsh", "tag", "series", "class", "otherdims", "value"} {
		if _, ok := col[name]; !ok {
			return nil, fmt.Errorf("num.tsv has no %s column", name)
		}
	}

	type key struct{ accession, classID string }

	type pair struct {
		seriesID   string
		gross, net *float64
	}

	pairs := make(map[key]*pair)

	var order []key

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("read num.tsv: %w", err)
		}

		tag := row[col["tag"]]
		if tag != tagGross && tag != tagNet {
			continue
		}

		classID := row[col["class"]]
		if classID == "" || !onlyFeeDimensions(row[col["otherdims"]]) {
			continue
		}

		value, err := strconv.ParseFloat(row[col["value"]], 64)
		if err != nil {
			continue
		}

		k := key{row[col["adsh"]], classID}

		p, ok := pairs[k]
		if !ok {
			p = &pair{seriesID: row[col["series"]]}
			pairs[k] = p
			order = append(order, k)
		}

		if tag == tagGross && p.gross == nil {
			p.gross = &value
		}

		if tag == tagNet && p.net == nil {
			p.net = &value
		}
	}

	fees := make([]ProspectusFee, 0, len(order))

	for _, k := range order {
		p := pairs[k]

		s, ok := submissions[k.accession]
		if !ok {
			continue
		}

		fee := ProspectusFee{
			Accession:     k.accession,
			CIK:           s.cik,
			Form:          s.form,
			Filed:         s.filed,
			EffectiveDate: s.effectiveDate,
			SeriesID:      p.seriesID,
			ClassID:       k.classID,
			Gross:         p.gross,
		}

		if p.net != nil {
			fee.Net = *p.net
		} else {
			fee.Net = *p.gross
		}

		fees = append(fees, fee)
	}

	return fees, nil
}

// parseSubmissions reads sub.tsv. A filing's effective date is its
// prospectus date, else its effective date, else the date it was filed.
func parseSubmissions(sub io.Reader) (map[string]submission, error) {
	reader := newTSVReader(sub)

	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read sub.tsv header: %w", err)
	}

	col := columnIndex(header)
	for _, name := range []string{"adsh", "cik", "form", "filed", "pdate", "effdate"} {
		if _, ok := col[name]; !ok {
			return nil, fmt.Errorf("sub.tsv has no %s column", name)
		}
	}

	out := make(map[string]submission)

	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("read sub.tsv: %w", err)
		}

		cik, _ := strconv.Atoi(row[col["cik"]])
		s := submission{cik: cik, form: row[col["form"]], filed: parseCompactDate(row[col["filed"]])}

		for _, name := range []string{"pdate", "effdate", "filed"} {
			if date := parseCompactDate(row[col[name]]); !date.IsZero() {
				s.effectiveDate = date
				break
			}
		}

		out[row[col["adsh"]]] = s
	}

	return out, nil
}

func newTSVReader(r io.Reader) *csv.Reader {
	reader := csv.NewReader(r)
	reader.Comma = '\t'
	reader.LazyQuotes = true
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true

	return reader
}

func columnIndex(header []string) map[string]int {
	col := make(map[string]int, len(header))
	for i, name := range header {
		col[strings.TrimSpace(name)] = i
	}

	return col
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
