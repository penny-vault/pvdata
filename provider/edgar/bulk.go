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

package edgar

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

// BulkFile is one file of an SEC bulk data set, covering a year, a quarter
// or a month.
type BulkFile struct {
	Label     string
	URL       string
	PeriodEnd time.Time
}

// ParseBulkFileList reads a data set page and returns its files, oldest
// first. suffix is the file name after the label, such as "_rr1.zip". host is
// prefixed to the page's site-relative links.
func ParseBulkFileList(page []byte, host, suffix string) []BulkFile {
	pattern := regexp.MustCompile(`href="([^"]*/(\d{4}(?:q[1-4]|-\d{2})?)` + regexp.QuoteMeta(suffix) + `)"`)
	seen := make(map[string]bool)

	var files []BulkFile

	for _, match := range pattern.FindAllSubmatch(page, -1) {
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

// OpenZipTable opens the named tab-separated file of a data set zip. Close
// the returned closer when done with the table.
func OpenZipTable(archive *zip.Reader, name string, required ...string) (*Table, io.Closer, error) {
	for _, file := range archive.File {
		if file.Name != name {
			continue
		}

		reader, err := file.Open()
		if err != nil {
			return nil, nil, fmt.Errorf("open %s: %w", name, err)
		}

		table, err := OpenTable(reader, name, required...)
		if err != nil {
			_ = reader.Close()

			return nil, nil, err
		}

		return table, reader, nil
	}

	return nil, nil, fmt.Errorf("data set has no %s", name)
}

// Table reads a tab-separated data set file with a header row. Fields are
// quoted when they hold tabs or quotes, so it reads them as CSV.
type Table struct {
	name   string
	reader *csv.Reader
	col    map[string]int
	width  int
}

// OpenTable reads the header of a data set file and checks that it has the
// required columns.
func OpenTable(r io.Reader, name string, required ...string) (*Table, error) {
	reader := csv.NewReader(r)
	reader.Comma = '\t'
	reader.LazyQuotes = true
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = true

	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("read %s header: %w", name, err)
	}

	table := &Table{name: name, reader: reader, col: make(map[string]int, len(header))}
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

// Row is one row of a Table, valid until the next call to Next.
type Row struct {
	fields []string
	col    map[string]int
}

// Get returns the value of a required column.
func (row Row) Get(column string) string {
	return row.fields[row.col[column]]
}

// Next returns the next row that has every required column; shorter rows are
// skipped. It returns io.EOF at the end.
func (table *Table) Next() (Row, error) {
	for {
		fields, err := table.reader.Read()
		if errors.Is(err, io.EOF) {
			return Row{}, io.EOF
		}

		if err != nil {
			return Row{}, fmt.Errorf("read %s: %w", table.name, err)
		}

		if len(fields) >= table.width {
			return Row{fields: fields, col: table.col}, nil
		}
	}
}
