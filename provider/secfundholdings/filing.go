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

package secfundholdings

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/penny-vault/pvdata/data"
)

// Form types of public N-PORT reports.
const (
	formNPORT        = "NPORT-P"
	formNPORTAmended = "NPORT-P/A"
)

// IndexEntry is one N-PORT filing in an EDGAR form index.
type IndexEntry struct {
	Form      string
	CIK       int
	Filed     time.Time
	Accession string
}

// URL returns the location of the filing's XML document.
func (entry IndexEntry) URL(host string) string {
	return fmt.Sprintf("%s/Archives/edgar/data/%d/%s/primary_doc.xml",
		host, entry.CIK, strings.ReplaceAll(entry.Accession, "-", ""))
}

var indexEntryPattern = regexp.MustCompile(
	`(?m)^(NPORT-P(?:/A)?) .*? (\d+) +(\d{4}-\d{2}-\d{2}) +edgar/data/\d+/(\d{10}-\d{2}-\d{6})\.txt`)

// ParseFormIndex returns the N-PORT filings listed in an EDGAR form.idx.
func ParseFormIndex(body []byte) []IndexEntry {
	var out []IndexEntry

	for _, match := range indexEntryPattern.FindAllSubmatch(body, -1) {
		cik, err := strconv.Atoi(string(match[2]))
		if err != nil {
			continue
		}

		filed, err := time.Parse(time.DateOnly, string(match[3]))
		if err != nil {
			continue
		}

		out = append(out, IndexEntry{Form: string(match[1]), CIK: cik, Filed: filed, Accession: string(match[4])})
	}

	return out
}

type xmlValue struct {
	Value string `xml:"value,attr"`
}

type xmlHolding struct {
	Name          string     `xml:"name"`
	LEI           string     `xml:"lei"`
	Title         string     `xml:"title"`
	CUSIP         string     `xml:"cusip"`
	ISINs         []xmlValue `xml:"identifiers>isin"`
	Tickers       []xmlValue `xml:"identifiers>ticker"`
	Balance       string     `xml:"balance"`
	Units         string     `xml:"units"`
	Currency      string     `xml:"curCd"`
	OtherCurrency struct {
		Code string `xml:"curCd,attr"`
	} `xml:"currencyConditional"`
	ValueUSD      string `xml:"valUSD"`
	Percent       string `xml:"pctVal"`
	PayoffProfile string `xml:"payoffProfile"`
	AssetCategory string `xml:"assetCat"`
	OtherAsset    struct {
		Category string `xml:"assetCat,attr"`
	} `xml:"assetConditional"`
	IssuerCategory string `xml:"issuerCat"`
	OtherIssuer    struct {
		Category string `xml:"issuerCat,attr"`
	} `xml:"issuerConditional"`
	Country        string `xml:"invCountry"`
	FairValueLevel string `xml:"fairValLevel"`
	Derivative     struct {
		Contracts []struct {
			Category string `xml:"derivCat,attr"`
		} `xml:",any"`
	} `xml:"derivativeInfo"`
}

func firstText(values ...string) string {
	for _, value := range values {
		if text := cleanText(value); text != "" {
			return text
		}
	}

	return ""
}

func (h *xmlHolding) holding() data.FundHolding {
	out := data.FundHolding{
		IssuerName:         cleanText(h.Name),
		Title:              cleanText(h.Title),
		IssuerLEI:          cleanText(h.LEI),
		CUSIP:              cleanCUSIP(h.CUSIP),
		Balance:            parseNumber(h.Balance),
		Units:              cleanText(h.Units),
		CurrencyCode:       firstText(h.Currency, h.OtherCurrency.Code),
		ValueUSD:           parseNumber(h.ValueUSD),
		PercentOfNetAssets: parseNumber(h.Percent),
		PayoffProfile:      strings.TrimSpace(h.PayoffProfile),
		AssetCategory:      firstText(h.AssetCategory, h.OtherAsset.Category),
		IssuerCategory:     firstText(h.IssuerCategory, h.OtherIssuer.Category),
		Country:            cleanText(h.Country),
		FairValueLevel:     parseFairValueLevel(h.FairValueLevel),
	}

	for _, isin := range h.ISINs {
		if out.ISIN == "" {
			out.ISIN = cleanISIN(isin.Value)
		}
	}

	for _, ticker := range h.Tickers {
		out.ReportedTicker = firstText(out.ReportedTicker, ticker.Value)
	}

	for _, contract := range h.Derivative.Contracts {
		out.DerivativeCategory = firstText(out.DerivativeCategory, contract.Category)
	}

	return out
}

// ParseFiling reads an N-PORT XML document. The form, filing date, accession
// number and CIK come from the index entry.
func ParseFiling(body []byte, entry IndexEntry) (Filing, []data.FundHolding, error) {
	filing := Filing{Accession: entry.Accession, Form: entry.Form, Filed: entry.Filed, CIK: entry.CIK}

	var holdings []data.FundHolding

	sawFund := false
	decoder := xml.NewDecoder(bytes.NewReader(body))

	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return filing, nil, fmt.Errorf("parse %s: %w", entry.Accession, err)
		}

		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}

		switch start.Name.Local {
		case "genInfo":
			var info struct {
				Registrant    string `xml:"regName"`
				FundName      string `xml:"seriesName"`
				SeriesID      string `xml:"seriesId"`
				FiscalYearEnd string `xml:"repPdEnd"`
				ReportDate    string `xml:"repPdDate"`
			}

			if err := decoder.DecodeElement(&info, &start); err != nil {
				return filing, nil, fmt.Errorf("parse %s: %w", entry.Accession, err)
			}

			sawFund = true
			filing.Registrant = cleanText(info.Registrant)
			filing.FundName = cleanText(info.FundName)
			filing.SeriesID = cleanSeriesID(info.SeriesID)
			filing.FiscalYearEnd, _ = time.Parse(time.DateOnly, strings.TrimSpace(info.FiscalYearEnd))
			filing.ReportDate, _ = time.Parse(time.DateOnly, strings.TrimSpace(info.ReportDate))
		case "fundInfo":
			var info struct {
				TotalAssets      string `xml:"totAssets"`
				TotalLiabilities string `xml:"totLiabs"`
				NetAssets        string `xml:"netAssets"`
				Cash             string `xml:"cshNotRptdInCorD"`
			}

			if err := decoder.DecodeElement(&info, &start); err != nil {
				return filing, nil, fmt.Errorf("parse %s: %w", entry.Accession, err)
			}

			filing.TotalAssets = parseNumber(info.TotalAssets)
			filing.TotalLiabilities = parseNumber(info.TotalLiabilities)
			filing.NetAssets = parseNumber(info.NetAssets)
			filing.CashNotInHoldings = parseNumber(info.Cash)
		case "invstOrSec":
			var raw xmlHolding
			if err := decoder.DecodeElement(&raw, &start); err != nil {
				return filing, nil, fmt.Errorf("parse %s: %w", entry.Accession, err)
			}

			holdings = append(holdings, raw.holding())
		}
	}

	if !sawFund {
		return filing, nil, fmt.Errorf("parse %s: not an N-PORT report", entry.Accession)
	}

	return filing, holdings, nil
}
