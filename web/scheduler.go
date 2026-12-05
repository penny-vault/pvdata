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
	"errors"
	"sync"

	"github.com/go-co-op/gocron/v2"
	"github.com/google/uuid"
	"github.com/penny-vault/pvdata/library"
	"github.com/rs/zerolog/log"
)

// SubscriptionRunner is invoked by Scheduler when a subscription's cron
// fires. It receives only the subscription id so the runner can load the
// current subscription state from the library, ensuring edits made after
// scheduling (config, schedule, etc.) are reflected on the next run.
type SubscriptionRunner func(subID uuid.UUID)

// Scheduler wraps a gocron.Scheduler with per-subscription job tracking so
// the web handlers can add, remove, and replace jobs as subscriptions are
// created, edited, activated, or deactivated.
type Scheduler struct {
	inner  gocron.Scheduler
	runner SubscriptionRunner

	mu   sync.Mutex
	jobs map[uuid.UUID]scheduledJob
}

type scheduledJob struct {
	id       uuid.UUID
	schedule string
}

// NewScheduler wraps the given gocron.Scheduler. The runner is called on
// every cron fire with the subscription id.
func NewScheduler(inner gocron.Scheduler, runner SubscriptionRunner) *Scheduler {
	return &Scheduler{
		inner:  inner,
		runner: runner,
		jobs:   make(map[uuid.UUID]scheduledJob),
	}
}

// Schedule registers (or replaces) the cron job for sub. No-op when sub or
// sub.Schedule is empty.
func (s *Scheduler) Schedule(sub *library.Subscription) error {
	if sub == nil || sub.Schedule == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.schedule(sub)
}

// Unschedule removes the cron job registered for the subscription, if any.
func (s *Scheduler) Unschedule(subID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.unschedule(subID)
}

// Sync makes the scheduled jobs match subs: active subscriptions with a
// schedule are added or updated, and every other job is removed. It picks up
// changes made outside the web API, such as `pvdata enable` and `pvdata disable`.
func (s *Scheduler) Sync(subs []*library.Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var errs []error

	wanted := make(map[uuid.UUID]bool, len(subs))

	for _, sub := range subs {
		if !sub.Active || sub.Schedule == "" {
			continue
		}

		wanted[sub.ID] = true

		if existing, ok := s.jobs[sub.ID]; ok && existing.schedule == sub.Schedule {
			continue
		}

		if err := s.schedule(sub); err != nil {
			errs = append(errs, err)

			continue
		}

		log.Info().Str("subscription", sub.Name).Str("schedule", sub.Schedule).Msg("scheduled subscription")
	}

	for subID := range s.jobs {
		if wanted[subID] {
			continue
		}

		if err := s.unschedule(subID); err != nil {
			errs = append(errs, err)

			continue
		}

		log.Info().Str("subscription_id", subID.String()).Msg("unscheduled subscription")
	}

	return errors.Join(errs...)
}

// Len returns the number of scheduled subscriptions.
func (s *Scheduler) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.jobs)
}

func (s *Scheduler) schedule(sub *library.Subscription) error {
	if err := s.unschedule(sub.ID); err != nil {
		return err
	}

	subID := sub.ID

	job, err := s.inner.NewJob(
		gocron.CronJob(sub.Schedule, false),
		gocron.NewTask(func() {
			s.runner(subID)
		}),
	)
	if err != nil {
		return err
	}

	s.jobs[sub.ID] = scheduledJob{id: job.ID(), schedule: sub.Schedule}

	return nil
}

func (s *Scheduler) unschedule(subID uuid.UUID) error {
	existing, ok := s.jobs[subID]
	if !ok {
		return nil
	}

	if err := s.inner.RemoveJob(existing.id); err != nil && !errors.Is(err, gocron.ErrJobNotFound) {
		return err
	}

	delete(s.jobs, subID)

	return nil
}
