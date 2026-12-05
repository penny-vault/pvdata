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

package library_test

import (
	"sync"

	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
)

var _ = Describe("SaveFailures", func() {
	var (
		failures *library.SaveFailures
		subA     uuid.UUID
		subB     uuid.UUID
	)

	BeforeEach(func() {
		failures = library.NewSaveFailures()
		subA = uuid.New()
		subB = uuid.New()
	})

	It("counts failures per subscription", func() {
		failures.Add(subA, 25000)
		failures.Add(subA, 3)
		failures.Add(subB, 1)

		Expect(failures.Count(subA)).To(Equal(25003))
		Expect(failures.Count(subB)).To(Equal(1))
		Expect(failures.Count(uuid.New())).To(Equal(0))
	})

	It("is safe to use from several writers at once", func() {
		var wg sync.WaitGroup

		for range 8 {
			wg.Go(func() {
				for range 1000 {
					failures.Add(subA, 1)
				}
			})
		}

		wg.Wait()

		Expect(failures.Count(subA)).To(Equal(8000))
	})

	It("marks a successful run as failed when observations were lost", func() {
		failures.Add(subA, 10)

		summary := data.RunSummary{SubscriptionID: subA, Status: data.RunSuccess}
		failures.Apply(&summary)

		Expect(summary.Status).To(Equal(data.RunFailed))
	})

	It("leaves a run alone when its own observations were all saved", func() {
		failures.Add(subB, 10)

		summary := data.RunSummary{SubscriptionID: subA, Status: data.RunSuccess}
		failures.Apply(&summary)

		Expect(summary.Status).To(Equal(data.RunSuccess))
	})

	It("does not change a cancelled run", func() {
		failures.Add(subA, 10)

		summary := data.RunSummary{SubscriptionID: subA, Status: data.RunCancelled}
		failures.Apply(&summary)

		Expect(summary.Status).To(Equal(data.RunCancelled))
	})

	It("ignores every call when nil", func() {
		var none *library.SaveFailures

		none.Add(subA, 5)
		Expect(none.Count(subA)).To(Equal(0))

		summary := data.RunSummary{SubscriptionID: subA, Status: data.RunSuccess}
		none.Apply(&summary)

		Expect(summary.Status).To(Equal(data.RunSuccess))
	})
})
