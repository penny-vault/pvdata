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

package edgar_test

import (
	"context"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/penny-vault/pvdata/provider/edgar"
)

var _ = Describe("Client", func() {
	get := func(status int, body string) ([]byte, error) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		DeferCleanup(server.Close)

		return edgar.NewClient("pvdata-test", "").Get(context.Background(), server.URL)
	}

	It("returns the document", func() {
		body, err := get(http.StatusOK, "form index")
		Expect(err).NotTo(HaveOccurred())
		Expect(string(body)).To(Equal("form index"))
	})

	It("reports a 404 as not found", func() {
		_, err := get(http.StatusNotFound, "<Error><Code>NoSuchKey</Code></Error>")
		Expect(err).To(MatchError(edgar.ErrNotFound))
	})

	It("reports SEC's 403 for an index that does not exist yet as not found", func() {
		_, err := get(http.StatusForbidden,
			"<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>")
		Expect(err).To(MatchError(edgar.ErrNotFound))
	})

	It("reports a blocked client as an error, not as a missing document", func() {
		_, err := get(http.StatusForbidden,
			"<html><title>Your Request Originates from an Undeclared Automated Tool</title></html>")
		Expect(err).To(MatchError(ContainSubstring("status 403")))
		Expect(err).NotTo(MatchError(edgar.ErrNotFound))
	})
})
