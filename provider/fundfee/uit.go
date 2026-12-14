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
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

// Unit investment trusts such as SPY, DIA and MDY file no fee XBRL. Their
// 485BPOS prospectus states the fee in one of two layouts: since 2013 a fee
// table ending in a Total row (and a Net Expenses row after a waiver), and
// before that a line on the cover summary.
var (
	uitTable     = regexp.MustCompile(`(?is)Ordinary Operating Expenses As a % of Trust Average Net Assets(.{0,500}?)Future (?:expense )?accruals`)
	uitTotal     = regexp.MustCompile(`(?i)(?:^|[^g] )(?:Total(?: Expenses)?|Expenses)\*?\s+([0-9]*\.[0-9]+)\s*%`)
	uitNet       = regexp.MustCompile(`(?i)\bNet Expenses(?: After Waiver)?\*?\s+([0-9]*\.[0-9]+)\s*%`)
	uitCover     = regexp.MustCompile(`(?is)Estimated Ordinary Operating Expenses of the Trust:(.{0,150})`)
	uitPercent   = regexp.MustCompile(`([0-9]*\.[0-9]+)\s*%`)
	uitHundredth = regexp.MustCompile(`([0-9]*\.?[0-9]+)/100 of one percent`)
	htmlTag      = regexp.MustCompile(`<[^>]*>`)
)

// UITFee is the fee read from one trust prospectus, as fractions.
type UITFee struct {
	Net   float64
	Gross *float64
}

// ParseUITFeeTable reads the trust's operating expense ratio from a 485BPOS
// prospectus document.
func ParseUITFeeTable(document []byte) (UITFee, bool) {
	text := documentText(document)

	if m := uitTable.FindStringSubmatch(text); m != nil {
		total := uitTotal.FindStringSubmatch(m[1])
		if total == nil {
			return UITFee{}, false
		}

		gross, err := percentToFraction(total[1])
		if err != nil {
			return UITFee{}, false
		}

		fee := UITFee{Net: gross, Gross: &gross}

		if net := uitNet.FindStringSubmatch(m[1]); net != nil {
			if value, err := percentToFraction(net[1]); err == nil {
				fee.Net = value
			}
		}

		return fee, true
	}

	if m := uitCover.FindStringSubmatch(text); m != nil {
		if p := uitPercent.FindStringSubmatch(m[1]); p != nil {
			if value, err := percentToFraction(p[1]); err == nil {
				return UITFee{Net: value}, true
			}
		}

		if h := uitHundredth.FindStringSubmatch(m[1]); h != nil {
			if value, err := strconv.ParseFloat(h[1], 64); err == nil {
				return UITFee{Net: value / 10000}, true
			}
		}
	}

	return UITFee{}, false
}

// documentText strips tags and entities and collapses whitespace. Older
// filings are Latin-1, so invalid UTF-8 is read as Latin-1.
func documentText(document []byte) string {
	text := string(document)

	if !utf8.Valid(document) {
		runes := make([]rune, len(document))
		for i, b := range document {
			runes[i] = rune(b)
		}

		text = string(runes)
	}

	text = html.UnescapeString(htmlTag.ReplaceAllString(text, " "))

	return strings.Join(strings.Fields(text), " ")
}

func percentToFraction(s string) (float64, error) {
	value, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}

	return value / 100, nil
}

// ProspectusFiling is one 485BPOS filing from a registrant's submissions.
type ProspectusFiling struct {
	Accession       string
	Filed           time.Time
	PrimaryDocument string
}

// URL is the filing's primary document on EDGAR.
func (filing ProspectusFiling) URL(host string, cik int) string {
	return fmt.Sprintf("%s/Archives/edgar/data/%d/%s/%s",
		host, cik, strings.ReplaceAll(filing.Accession, "-", ""), filing.PrimaryDocument)
}

// ParseProspectusFilings lists the 485BPOS filings in a submissions
// document, newest first.
func ParseProspectusFilings(body []byte) ([]ProspectusFiling, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("submissions: invalid JSON")
	}

	recent := gjson.GetBytes(body, "filings.recent")
	forms := recent.Get("form").Array()
	accessions := recent.Get("accessionNumber").Array()
	filed := recent.Get("filingDate").Array()
	documents := recent.Get("primaryDocument").Array()

	if len(accessions) != len(forms) || len(filed) != len(forms) || len(documents) != len(forms) {
		return nil, fmt.Errorf("submissions: filing arrays differ in length")
	}

	var out []ProspectusFiling

	for i, form := range forms {
		if form.String() != "485BPOS" || documents[i].String() == "" {
			continue
		}

		date, err := time.Parse(time.DateOnly, filed[i].String())
		if err != nil {
			continue
		}

		out = append(out, ProspectusFiling{
			Accession:       accessions[i].String(),
			Filed:           date,
			PrimaryDocument: documents[i].String(),
		})
	}

	return out, nil
}
