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
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

// FundClass is one row of SEC's company_tickers_mf.json.
type FundClass struct {
	CIK      int
	SeriesID string
	ClassID  string
	Ticker   string
}

// ParseFundClasses parses company_tickers_mf.json into a class-ID-keyed map.
func ParseFundClasses(body []byte) (map[string]FundClass, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("company_tickers_mf.json is not valid JSON")
	}

	out := make(map[string]FundClass)

	gjson.GetBytes(body, "data").ForEach(func(_, row gjson.Result) bool {
		fields := row.Array()
		if len(fields) < 4 {
			return true
		}

		class := FundClass{
			CIK:      int(fields[0].Int()),
			SeriesID: fields[1].String(),
			ClassID:  fields[2].String(),
			Ticker:   strings.ToUpper(strings.TrimSpace(fields[3].String())),
		}

		if class.ClassID != "" && class.Ticker != "" {
			out[class.ClassID] = class
		}

		return true
	})

	return out, nil
}

// ParseIssuerCIKs parses SEC's company_tickers.json into ticker -> CIK.
func ParseIssuerCIKs(body []byte) (map[string]int, error) {
	if !gjson.ValidBytes(body) {
		return nil, fmt.Errorf("company_tickers.json is not valid JSON")
	}

	out := make(map[string]int)

	gjson.ParseBytes(body).ForEach(func(_, entry gjson.Result) bool {
		ticker := strings.ToUpper(strings.TrimSpace(entry.Get("ticker").String()))
		if cik := int(entry.Get("cik_str").Int()); ticker != "" && cik > 0 {
			out[ticker] = cik
		}

		return true
	})

	return out, nil
}
