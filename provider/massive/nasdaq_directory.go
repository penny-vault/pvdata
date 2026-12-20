// Copyright 2026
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

package massive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/penny-vault/pvdata/data"
)

const (
	nasdaqDirectoryURL = "https://www.nasdaqtrader.com/dynamic/SymDir/"

	// nasdaqDirectoryMaxAge spans a long weekend, when no file is created.
	nasdaqDirectoryMaxAge = 5 * 24 * time.Hour

	nasdaqCreationPrefix = "File Creation Time: "
)

var ErrNasdaqDirectory = errors.New("nasdaq symbol directory is not usable")

// nasdaqDirectoryFile is one of the two files in Nasdaq's symbol directory.
type nasdaqDirectoryFile struct {
	name         string
	symbolColumn string
	// minSymbols guards against a truncated file.
	minSymbols int
}

var nasdaqDirectoryFiles = []nasdaqDirectoryFile{
	{name: "nasdaqlisted.txt", symbolColumn: "Symbol", minSymbols: 4000},
	{name: "otherlisted.txt", symbolColumn: "ACT Symbol", minSymbols: 5000},
}

// nasdaqExchangeCodes maps the directory's exchange codes to exchanges.
var nasdaqExchangeCodes = map[string]data.Exchange{
	"A": data.NYSEMktExchange,
	"F": data.TexasExchange,
	"N": data.NYSEExchange,
	"P": data.ARCAExchange,
	"Z": data.BATSExchange,
}

// fetchNasdaqDirectory returns the exchange of every symbol listed on a US
// exchange, keyed by ticker. It fails when a file is missing, old or too small.
func fetchNasdaqDirectory(ctx context.Context, baseURL string, files []nasdaqDirectoryFile, now time.Time) (map[string]data.Exchange, error) {
	client := resty.New().
		SetTimeout(time.Minute).
		SetRetryCount(3).
		SetRetryWaitTime(2 * time.Second)

	directory := make(map[string]data.Exchange)

	for _, file := range files {
		resp, err := client.R().SetContext(ctx).Get(baseURL + file.name)
		if err != nil {
			return nil, fmt.Errorf("download %s: %w", file.name, err)
		}

		if resp.StatusCode() >= 300 {
			return nil, fmt.Errorf("%w: %s returned status %d", ErrNasdaqDirectory, file.name, resp.StatusCode())
		}

		symbols, err := parseNasdaqDirectory(resp.String(), file, now)
		if err != nil {
			return nil, err
		}

		maps.Copy(directory, symbols)
	}

	return directory, nil
}

func parseNasdaqDirectory(body string, file nasdaqDirectoryFile, now time.Time) (map[string]data.Exchange, error) {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(body, "\r", "")), "\n")

	columns := make(map[string]int)
	for idx, name := range strings.Split(lines[0], "|") {
		columns[name] = idx
	}

	symbolColumn, hasSymbol := columns[file.symbolColumn]
	testColumn, hasTest := columns["Test Issue"]
	exchangeColumn, hasExchange := columns["Exchange"]

	if !hasSymbol || !hasTest {
		return nil, fmt.Errorf("%w: %s has unexpected columns %q", ErrNasdaqDirectory, file.name, lines[0])
	}

	if err := checkNasdaqCreationTime(lines[len(lines)-1], file.name, now); err != nil {
		return nil, err
	}

	symbols := make(map[string]data.Exchange, len(lines))

	for _, line := range lines[1 : len(lines)-1] {
		fields := strings.Split(line, "|")
		if len(fields) != len(columns) || fields[testColumn] == "Y" {
			continue
		}

		exchange := data.NasdaqExchange
		if hasExchange {
			exchange = nasdaqExchangeCodes[fields[exchangeColumn]]
		}

		symbols[strings.ReplaceAll(fields[symbolColumn], ".", "/")] = exchange
	}

	if len(symbols) < file.minSymbols {
		return nil, fmt.Errorf("%w: %s has only %d symbols", ErrNasdaqDirectory, file.name, len(symbols))
	}

	return symbols, nil
}

// checkNasdaqCreationTime reads the last line of a directory file, such as
// "File Creation Time: 1218202618:01|||||||".
func checkNasdaqCreationTime(line, fileName string, now time.Time) error {
	stamp, found := strings.CutPrefix(strings.TrimRight(line, "|"), nasdaqCreationPrefix)
	if !found {
		return fmt.Errorf("%w: %s is incomplete, it has no creation time", ErrNasdaqDirectory, fileName)
	}

	nyc, err := time.LoadLocation("America/New_York")
	if err != nil {
		return err
	}

	created, err := time.ParseInLocation("0102200615:04", strings.TrimSpace(stamp), nyc)
	if err != nil {
		return fmt.Errorf("%w: %s creation time: %w", ErrNasdaqDirectory, fileName, err)
	}

	if now.Sub(created) > nasdaqDirectoryMaxAge {
		return fmt.Errorf("%w: %s was created on %s", ErrNasdaqDirectory, fileName, created.Format(time.DateOnly))
	}

	return nil
}
