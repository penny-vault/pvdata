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
package tui

import (
	"context"
	"errors"

	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/data"
	"github.com/penny-vault/pvdata/library"
)

type fakeRecorder struct {
	beginErr  error
	begun     []uuid.UUID
	progress  []int
	finished  []string
	cancelled []string
}

func (f *fakeRecorder) BeginRun(_ context.Context, summary data.RunSummary) (string, error) {
	if f.beginErr != nil {
		return "", f.beginErr
	}

	f.begun = append(f.begun, summary.SubscriptionID)

	return "run-1", nil
}

func (f *fakeRecorder) UpdateRunProgress(_ context.Context, _ string, count int) error {
	f.progress = append(f.progress, count)
	return nil
}

func (f *fakeRecorder) FinalizeRun(_ context.Context, runID string, _ data.RunSummary) error {
	f.finished = append(f.finished, runID)
	return nil
}

func (f *fakeRecorder) MarkRunCancelled(_ context.Context, runID string) error {
	f.cancelled = append(f.cancelled, runID)
	return nil
}

var _ = Describe("Recording runs", func() {
	var (
		ctx      context.Context
		sub      *library.Subscription
		recorder *fakeRecorder
		manager  *RunManager
	)

	BeforeEach(func() {
		ctx = context.Background()
		sub = &library.Subscription{ID: uuid.New(), Name: "Holdings"}
		recorder = &fakeRecorder{}
		manager = NewRunManager(nil, []*library.Subscription{sub})
		manager.recorder = recorder
	})

	It("records the start and finishes the same run", func() {
		manager.begin(ctx, sub)
		Expect(recorder.begun).To(Equal([]uuid.UUID{sub.ID}))
		Expect(recorder.finished).To(BeEmpty())

		Expect(manager.finish(ctx, data.RunSummary{})).To(Succeed())
		Expect(recorder.finished).To(Equal([]string{"run-1"}))
	})

	It("still records the end when the start could not be recorded", func() {
		recorder.beginErr = errors.New("no connection")

		manager.begin(ctx, sub)
		Expect(manager.finish(ctx, data.RunSummary{})).To(Succeed())
		Expect(recorder.finished).To(Equal([]string{""}))
	})

	It("cancels only a run in progress", func() {
		Expect(manager.Cancel(ctx)).To(Succeed())
		Expect(recorder.cancelled).To(BeEmpty())

		manager.begin(ctx, sub)
		Expect(manager.Cancel(ctx)).To(Succeed())
		Expect(recorder.cancelled).To(Equal([]string{"run-1"}))

		Expect(manager.finish(ctx, data.RunSummary{})).To(Succeed())
		Expect(manager.Cancel(ctx)).To(Succeed())
		Expect(recorder.cancelled).To(HaveLen(1))
	})

	It("saves the count without writing for every record, and passes all records on", func() {
		in := make(chan *data.Observation, 250)
		out := make(chan *data.Observation, 250)

		for range 250 {
			in <- &data.Observation{SubscriptionID: sub.ID}
		}

		close(in)
		manager.begin(ctx, sub)
		manager.countObservations(ctx, in, out)

		Expect(out).To(HaveLen(250))
		Expect(recorder.progress).To(Equal([]int{1}))
	})
})
