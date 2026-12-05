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

package web

import (
	"github.com/go-co-op/gocron/v2"
	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/penny-vault/pvdata/library"
)

var _ = Describe("Scheduler.Sync", func() {
	var (
		inner     gocron.Scheduler
		scheduler *Scheduler
		bars      *library.Subscription
		tickers   *library.Subscription
	)

	BeforeEach(func() {
		var err error

		inner, err = gocron.NewScheduler()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { Expect(inner.Shutdown()).To(Succeed()) })

		scheduler = NewScheduler(inner, func(uuid.UUID) {})
		bars = &library.Subscription{ID: uuid.New(), Name: "bars", Schedule: "12 1 * * 1-5", Active: true}
		tickers = &library.Subscription{ID: uuid.New(), Name: "tickers", Schedule: "20 4 * * 1-5", Active: true}
	})

	It("schedules a subscription that was enabled after startup", func() {
		bars.Active = false
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())
		Expect(scheduler.jobs).NotTo(HaveKey(bars.ID))

		bars.Active = true
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())
		Expect(scheduler.jobs).To(HaveKey(bars.ID))
		Expect(inner.Jobs()).To(HaveLen(2))
	})

	It("removes a subscription that was disabled after startup", func() {
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())

		bars.Active = false
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())
		Expect(scheduler.jobs).NotTo(HaveKey(bars.ID))
		Expect(inner.Jobs()).To(HaveLen(1))
	})

	It("removes a subscription that was deleted", func() {
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())
		Expect(scheduler.Sync([]*library.Subscription{tickers})).To(Succeed())
		Expect(scheduler.jobs).NotTo(HaveKey(bars.ID))
		Expect(inner.Jobs()).To(HaveLen(1))
	})

	It("replaces the job when the schedule changes and keeps it when it does not", func() {
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())
		barsJob := scheduler.jobs[bars.ID].id
		tickersJob := scheduler.jobs[tickers.ID].id

		bars.Schedule = "30 2 * * 1-5"
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).To(Succeed())
		Expect(scheduler.jobs[bars.ID].id).NotTo(Equal(barsJob))
		Expect(scheduler.jobs[bars.ID].schedule).To(Equal("30 2 * * 1-5"))
		Expect(scheduler.jobs[tickers.ID].id).To(Equal(tickersJob))
		Expect(inner.Jobs()).To(HaveLen(2))
	})

	It("still schedules the other subscriptions when one schedule is invalid", func() {
		bars.Schedule = "not a schedule"
		Expect(scheduler.Sync([]*library.Subscription{bars, tickers})).NotTo(Succeed())
		Expect(scheduler.jobs).NotTo(HaveKey(bars.ID))
		Expect(scheduler.jobs).To(HaveKey(tickers.ID))
	})
})
