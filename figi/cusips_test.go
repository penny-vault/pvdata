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
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("lookupIdentifiers", func() {
	var exchanges []string

	BeforeEach(func() {
		exchanges = []string{"US", ""}

		wait := cusipRetryWait
		cusipRetryWait = 0

		DeferCleanup(func() { cusipRetryWait = wait })
	})

	found := func(composites ...string) *MappingResponse {
		answer := &MappingResponse{}
		for _, composite := range composites {
			answer.Data = append(answer.Data, &OpenFigiAsset{CompositeFIGI: composite})
		}

		return answer
	}

	lookup := func(cusips []string, answers ...[]*MappingResponse) (map[string]string, [][]*OpenFigiQuery, error) {
		var sent [][]*OpenFigiQuery

		out, err := lookupIdentifiers(context.Background(), cusips, exchanges, func(query []*OpenFigiQuery) ([]*MappingResponse, error) {
			sent = append(sent, query)

			return answers[min(len(sent), len(answers))-1], nil
		})

		return out, sent, err
	}

	It("asks for the US listing first, then everywhere for what is left", func() {
		out, sent, err := lookup([]string{"037833100", "G54950103", "594918104"},
			[]*MappingResponse{found("APPLE"), found(), {Error: "Invalid idValue format."}},
			[]*MappingResponse{found("B", "A"), found()})

		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(map[string]string{"037833100": "APPLE", "G54950103": "A"}))
		Expect(sent).To(HaveLen(2))
		Expect(sent[0][0].IdType).To(Equal("ID_CUSIP"))
		Expect(sent[0][0].ExchangeCode).To(Equal("US"))
		Expect(sent[1]).To(HaveLen(2))
		Expect(sent[1][0].IdType).To(Equal("ID_CINS"))
		Expect(sent[1][0].ExchangeCode).To(BeEmpty())
	})

	It("asks about ISINs on the given exchange only", func() {
		exchanges = []string{"US"}

		out, sent, err := lookup([]string{"CH0044328745", "JP3633400001"}, []*MappingResponse{found("CHUBB"), found()})

		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(map[string]string{"CH0044328745": "CHUBB"}))
		Expect(sent).To(HaveLen(1))
		Expect(sent[0][0].IdType).To(Equal("ID_ISIN"))
		Expect(sent[0][0].ExchangeCode).To(Equal("US"))
	})

	It("sends a request again when answers are missing or failed", func() {
		out, sent, err := lookup([]string{"037833100", "30231G102"},
			[]*MappingResponse{found("APPLE")},
			[]*MappingResponse{found("APPLE"), {Error: "There was an error while processing this request."}},
			[]*MappingResponse{found("APPLE"), found("EXXON")})

		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(HaveLen(2))
		Expect(sent).To(HaveLen(3))
	})

	It("sends a request again when the connection fails", func() {
		attempts := 0

		out, err := lookupIdentifiers(context.Background(), []string{"037833100"}, exchanges, func([]*OpenFigiQuery) ([]*MappingResponse, error) {
			if attempts++; attempts == 1 {
				return nil, errors.New("connection reset by peer")
			}

			return []*MappingResponse{found("APPLE")}, nil
		})

		Expect(err).NotTo(HaveOccurred())
		Expect(out).To(Equal(map[string]string{"037833100": "APPLE"}))
	})

	It("fails when answers stay missing", func() {
		_, sent, err := lookup([]string{"037833100", "30231G102"}, []*MappingResponse{found("APPLE")})
		Expect(err).To(HaveOccurred())
		Expect(sent).To(HaveLen(cusipAttempts))
	})
})
