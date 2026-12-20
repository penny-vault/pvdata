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

package figi

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// cusipAttempts is how often a request is sent before giving up.
	// OpenFIGI now and then answers with success but leaves answers out,
	// for up to half a minute at a time. The waits add up to two minutes.
	cusipAttempts = 8
	// invalidCUSIP starts the error for a malformed CUSIP or ISIN, which is
	// an answer. Other errors are failures.
	invalidCUSIP = "Invalid idValue"

	isinLength = 12
)

// cusipRetryWait is the wait before the second attempt. It doubles each time.
var cusipRetryWait = time.Second

type mapFunc func(query []*OpenFigiQuery) ([]*MappingResponse, error)

// LookupCUSIPs returns the composite FIGI of each CUSIP, delisted securities
// included. The US composite is preferred. CUSIPs OpenFIGI does not know are
// left out. A request that keeps failing is an error, so a missing CUSIP always
// means there is no answer for it.
func LookupCUSIPs(ctx context.Context, cusips []string) (map[string]string, error) {
	return lookupIdentifiers(ctx, cusips, []string{"US", ""}, sendLimited(ctx))
}

// LookupISINs does for ISINs what LookupCUSIPs does for CUSIPs, but leaves out
// securities without a US listing.
func LookupISINs(ctx context.Context, isins []string) (map[string]string, error) {
	return lookupIdentifiers(ctx, isins, []string{"US"}, sendLimited(ctx))
}

func sendLimited(ctx context.Context) mapFunc {
	return func(query []*OpenFigiQuery) ([]*MappingResponse, error) {
		if err := RateLimit().Wait(ctx); err != nil {
			return nil, err
		}

		return mapFigis(query)
	}
}

// lookupIdentifiers asks for listings on each of the exchanges in turn, until
// an identifier has a composite FIGI. An empty exchange means any.
func lookupIdentifiers(ctx context.Context, identifiers, exchanges []string, send mapFunc) (map[string]string, error) {
	out := make(map[string]string, len(identifiers))
	remaining := identifiers

	for _, exchange := range exchanges {
		var unknown []string

		for start := 0; start < len(remaining); start += batchSize() {
			batch := remaining[start:min(start+batchSize(), len(remaining))]

			answers, err := askBatch(ctx, batch, exchange, send)
			if err != nil {
				return nil, err
			}

			for i, answer := range answers {
				if composite := firstComposite(answer.Data); composite != "" {
					out[batch[i]] = composite
				} else {
					unknown = append(unknown, batch[i])
				}
			}
		}

		remaining = unknown
	}

	return out, nil
}

// askBatch returns one answer for each identifier.
func askBatch(ctx context.Context, batch []string, exchange string, send mapFunc) ([]*MappingResponse, error) {
	query := make([]*OpenFigiQuery, len(batch))
	for i, identifier := range batch {
		query[i] = identifierQuery(identifier, exchange)
	}

	var problem error

	for attempt := range cusipAttempts {
		if attempt > 0 {
			log.Warn().Err(problem).Int("Attempt", attempt).Msg("openfigi request failed; trying again")

			select {
			case <-ctx.Done():
			case <-time.After(cusipRetryWait << (attempt - 1)):
			}
		}

		if err := ctx.Err(); err != nil {
			return nil, err
		}

		var answers []*MappingResponse

		if answers, problem = send(query); problem != nil {
			continue
		}

		if problem = checkAnswers(batch, answers); problem == nil {
			return answers, nil
		}
	}

	return nil, problem
}

func checkAnswers(batch []string, answers []*MappingResponse) error {
	if len(answers) != len(batch) {
		return fmt.Errorf("openfigi: %d answers for %d identifiers", len(answers), len(batch))
	}

	for i, answer := range answers {
		if answer.Error != "" && !strings.HasPrefix(answer.Error, invalidCUSIP) {
			return fmt.Errorf("openfigi: %s: %s", batch[i], answer.Error)
		}
	}

	return nil
}

func identifierQuery(identifier, exchange string) *OpenFigiQuery {
	includeUnlisted := true
	query := &OpenFigiQuery{
		IdType:                  "ID_CUSIP",
		IdValue:                 identifier,
		ExchangeCode:            exchange,
		IncludeUnlistedEquities: &includeUnlisted,
	}

	switch {
	case len(identifier) == isinLength:
		query.IdType = "ID_ISIN"
	case identifier[0] >= 'A' && identifier[0] <= 'Z':
		// CUSIPs of foreign securities start with a letter and have their own type.
		query.IdType = "ID_CINS"
	}

	return query
}

// firstComposite picks the lowest composite FIGI, so the choice is the same
// every time. A foreign stock has one for each country it trades in.
func firstComposite(listings []*OpenFigiAsset) string {
	first := ""

	for _, listing := range listings {
		if listing.CompositeFIGI != "" && (first == "" || listing.CompositeFIGI < first) {
			first = listing.CompositeFIGI
		}
	}

	return first
}
