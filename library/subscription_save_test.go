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
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/penny-vault/pvdata/library"
)

// insertRecorder keeps the arguments of the subscription insert.
type insertRecorder struct {
	pgx.Tx

	args []any
}

func (r *insertRecorder) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(sql, "INSERT INTO subscriptions") {
		r.args = args
	}

	return pgconn.CommandTag{}, nil
}

var _ = Describe("Subscription.SaveWithTx", func() {
	It("stores empty settings when a subscription has none", func() {
		tx := &insertRecorder{}

		Expect((&library.Subscription{Name: "No settings"}).SaveWithTx(context.Background(), tx)).To(Succeed())
		Expect(tx.args).To(ContainElement(Equal(map[string]string{})))
	})
})
