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

package fundfee_test

import (
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/provider/edgar"
	"github.com/penny-vault/pvdata/provider/fundfee"
)

var _ = Describe("bulk data set file list", func() {
	var files []edgar.BulkFile

	BeforeEach(func() {
		page, err := os.ReadFile("testdata/rr_datasets_page.html")
		Expect(err).NotTo(HaveOccurred())

		files = edgar.ParseBulkFileList(page, "https://www.sec.gov", "_rr1.zip")
	})

	It("lists every file from 2010q4 to the latest month, oldest first", func() {
		Expect(files).To(HaveLen(24))
		Expect(files[0].Label).To(Equal("2010q4"))
		Expect(files[0].PeriodEnd).To(Equal(day("2010-12-31")))
		Expect(files[len(files)-1].Label).To(Equal("2026-11"))
		Expect(files[len(files)-1].PeriodEnd).To(Equal(day("2026-11-30")))
		Expect(files[0].URL).To(HavePrefix("https://www.sec.gov/files/dera/"))
	})

	It("reads year, quarter and month labels", func() {
		ends := make(map[string]string)
		for _, file := range files {
			ends[file.Label] = file.PeriodEnd.Format("2006-01-02")
		}

		Expect(ends).To(HaveKeyWithValue("2011", "2011-12-31"))
		Expect(ends).To(HaveKeyWithValue("2026q2", "2026-06-30"))
		Expect(ends).To(HaveKeyWithValue("2026-10", "2026-10-31"))
	})

	labels := func(list []edgar.BulkFile) []string {
		out := make([]string, 0, len(list))
		for _, file := range list {
			out = append(out, file.Label)
		}

		return out
	}

	loadedThrough := func(label string) map[string]bool {
		loaded := make(map[string]bool)
		for _, file := range files {
			loaded[file.Label] = true
			if file.Label == label {
				break
			}
		}

		return loaded
	}

	It("selects every file on the first run", func() {
		Expect(fundfee.FilesToLoad(files, map[string]bool{}, time.Time{})).To(HaveLen(len(files)))
	})

	It("selects files not yet loaded and reloads the newest loaded one", func() {
		loaded := loadedThrough("2026-10")

		Expect(labels(fundfee.FilesToLoad(files, loaded, day("2026-10-31")))).To(Equal([]string{"2026-10", "2026-11"}))
	})

	It("retries an earlier file that failed while later files loaded", func() {
		loaded := loadedThrough("2026-10")
		delete(loaded, "2026q2")

		Expect(labels(fundfee.FilesToLoad(files, loaded, day("2026-10-31")))).To(Equal([]string{"2026q2", "2026-10", "2026-11"}))
	})

	It("reloads every file covering a lookback window", func() {
		loaded := loadedThrough("2026-11")

		Expect(labels(fundfee.FilesToLoad(files, loaded, day("2026-09-15")))).To(Equal([]string{"2026q3", "2026-10", "2026-11"}))
	})

	It("ignores links whose labels are not a year, quarter or month", func() {
		page := []byte(`<a href="/files/dera/data/x/2026q5_rr1.zip">bad</a>` +
			`<a href="/files/dera/data/x/2026-13_rr1.zip">bad</a>` +
			`<a href="/files/dera/data/x/2026q1_rr1.zip">good</a>`)

		list := edgar.ParseBulkFileList(page, "https://www.sec.gov", "_rr1.zip")
		Expect(list).To(HaveLen(1))
		Expect(list[0].Label).To(Equal("2026q1"))
	})
})
