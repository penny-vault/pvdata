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
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

// FilerName returns the SEC filer name from a companyfacts ("entityName")
// or submissions ("name") document.
func FilerName(body []byte) string {
	if name := gjson.GetBytes(body, "entityName").String(); name != "" {
		return name
	}

	return gjson.GetBytes(body, "name").String()
}

var (
	stateSuffix = regexp.MustCompile(`/[A-Za-z]{2,3}/?`)
	nonWord     = regexp.MustCompile(`[^a-z0-9]+`)
)

// filerNameNoise are words that differ between SEC's filer name and an
// asset's name for the same fund.
var filerNameNoise = map[string]bool{
	"the": true, "and": true, "inc": true, "incorporated": true, "ltd": true, "limited": true,
	"lp": true, "llc": true, "co": true, "corp": true, "corporation": true, "company": true,
	"plc": true, "trust": true, "fund": true,
}

func filerNameWords(name string) []string {
	name = stateSuffix.ReplaceAllString(name, " ")
	name = strings.ReplaceAll(strings.ToLower(name), "&", " and ")

	var words []string

	for _, word := range strings.Fields(nonWord.ReplaceAllString(name, " ")) {
		if !filerNameNoise[word] {
			words = append(words, word)
		}
	}

	return words
}

// SameFiler reports whether an SEC filer is the fund an asset names: every
// word of the filer's name must appear in the asset's name. An asset's CIK
// can belong to an earlier holder of its ticker, whose filings say nothing
// about the fund.
func SameFiler(filerName, assetName string) bool {
	filer := filerNameWords(filerName)
	if len(filer) == 0 {
		return false
	}

	asset := make(map[string]bool)
	for _, word := range filerNameWords(assetName) {
		asset[word] = true
	}

	for _, word := range filer {
		if !asset[word] {
			return false
		}
	}

	return true
}
