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

package web

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Fiber app", func() {
	var app *fiber.App

	BeforeEach(func() {
		app = CreateFiberApp(nil, nil, nil, nil)
	})

	send := func(req *http.Request) (*http.Response, string) {
		resp, err := app.Test(req)
		Expect(err).NotTo(HaveOccurred())

		body, err := io.ReadAll(resp.Body)
		Expect(err).NotTo(HaveOccurred())

		return resp, string(body)
	}

	It("serves index.html for web app routes that are not files", func() {
		index, err := fs.ReadFile(uiAssets, "ui/dist/index.html")
		Expect(err).NotTo(HaveOccurred())

		resp, body := send(httptest.NewRequest(http.MethodGet, "/subscriptions/abc", nil))

		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(resp.Header.Get("Content-Type")).To(HavePrefix("text/html"))
		Expect(body).To(Equal(string(index)))
	})

	It("serves embedded asset files", func() {
		entries, err := fs.ReadDir(uiAssets, "ui/dist/assets")
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).NotTo(BeEmpty())

		asset, err := fs.ReadFile(uiAssets, "ui/dist/assets/"+entries[0].Name())
		Expect(err).NotTo(HaveOccurred())

		resp, body := send(httptest.NewRequest(http.MethodGet, "/assets/"+entries[0].Name(), nil))

		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(body).To(Equal(string(asset)))
	})

	It("serves the public config as JSON", func() {
		resp, body := send(httptest.NewRequest(http.MethodGet, "/config.json", nil))

		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(resp.Header.Get("Content-Type")).To(HavePrefix("application/json"))
		Expect(body).To(ContainSubstring(`"version"`))
	})

	It("allows the default development origins", func() {
		req := httptest.NewRequest(http.MethodGet, "/config.json", nil)
		req.Header.Set("Origin", "http://localhost:9000")

		resp, _ := send(req)

		Expect(resp.Header.Get("Access-Control-Allow-Origin")).To(Equal("http://localhost:9000"))
	})

	It("does not allow other origins", func() {
		req := httptest.NewRequest(http.MethodGet, "/config.json", nil)
		req.Header.Set("Origin", "http://example.com")

		resp, _ := send(req)

		Expect(resp.Header.Get("Access-Control-Allow-Origin")).To(BeEmpty())
	})

	It("reads JSON request bodies", func() {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/sql", strings.NewReader(`{"query": ""}`))
		req.Header.Set("Content-Type", "application/json")

		resp, body := send(req)

		Expect(resp.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(body).To(ContainSubstring("query is required"))
	})

	It("rejects request bodies that are not valid JSON", func() {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/sql", strings.NewReader(`{not json`))
		req.Header.Set("Content-Type", "application/json")

		resp, body := send(req)

		Expect(resp.StatusCode).To(Equal(http.StatusBadRequest))
		Expect(body).To(ContainSubstring("invalid request body"))
	})
})
