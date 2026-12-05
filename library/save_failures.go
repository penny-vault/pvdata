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

package library

import (
	"sync"

	"github.com/google/uuid"
	"github.com/penny-vault/pvdata/data"
	"github.com/rs/zerolog/log"
)

// SaveFailures counts, per subscription, the observations SaveObservations
// could not store. A nil *SaveFailures ignores every call.
type SaveFailures struct {
	mu     sync.Mutex
	counts map[uuid.UUID]int
}

func NewSaveFailures() *SaveFailures {
	return &SaveFailures{counts: make(map[uuid.UUID]int)}
}

// Add records n observations for the subscription that could not be stored.
func (f *SaveFailures) Add(subscriptionID uuid.UUID, n int) {
	if f == nil || n <= 0 {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.counts[subscriptionID] += n
}

// Count returns how many observations for the subscription could not be stored.
func (f *SaveFailures) Count(subscriptionID uuid.UUID) int {
	if f == nil {
		return 0
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	return f.counts[subscriptionID]
}

// Apply marks a successful run as failed when any of its observations could
// not be stored. Call it only after SaveObservations has finished.
func (f *SaveFailures) Apply(summary *data.RunSummary) {
	failed := f.Count(summary.SubscriptionID)
	if failed == 0 || summary.Status != data.RunSuccess {
		return
	}

	log.Error().
		Str("SubscriptionID", summary.SubscriptionID.String()).
		Str("SubscriptionName", summary.SubscriptionName).
		Int("FailedObservations", failed).
		Msg("observations could not be saved; marking run as failed")

	summary.Status = data.RunFailed
}
