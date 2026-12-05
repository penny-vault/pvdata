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
package data_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/penny-vault/pvdata/data"
)

var _ = Describe("IntradayKey DataType", func() {
	It("is registered in DataTypes", func() {
		Expect(data.DataTypes).To(HaveKey(data.IntradayKey))
	})

	It("is routed to the ClickHouse backend", func() {
		dt := data.DataTypes[data.IntradayKey]
		Expect(dt.Backend).To(Equal(data.BackendClickHouse))
		Expect(dt.IsPartitioned).To(BeFalse())
		Expect(dt.DateColumn).To(Equal("event_date"))
	})

	It("renders ClickHouse DDL with ReplacingMergeTree and yearly partitions", func() {
		dt := data.DataTypes[data.IntradayKey]
		sql := dt.ExpandedSchema("intraday_bar_eodhd_abc12")
		Expect(sql).To(ContainSubstring("intraday_bar_eodhd_abc12"))
		Expect(sql).To(ContainSubstring("ENGINE = ReplacingMergeTree"))
		Expect(sql).To(ContainSubstring("PARTITION BY toYear(event_date)"))
		Expect(sql).To(ContainSubstring("ORDER BY (composite_figi, event_date)"))
		// no Postgres-specific syntax should leak in
		Expect(strings.Contains(sql, "PARTITION BY RANGE")).To(BeFalse())
		Expect(strings.Contains(sql, "DOUBLE PRECISION")).To(BeFalse())
		Expect(strings.Contains(sql, "PRIMARY KEY")).To(BeFalse())
	})

	It("stores OHLC and volume as Decimal64(6) with Delta and ZSTD(3)", func() {
		dt := data.DataTypes[data.IntradayKey]
		sql := dt.ExpandedSchema("intraday_bar_eodhd_abc12")
		Expect(sql).To(ContainSubstring("event_date      DateTime CODEC(DoubleDelta, ZSTD)"))
		Expect(sql).To(ContainSubstring("open            Decimal64(6) CODEC(Delta, ZSTD(3))"))
		Expect(sql).To(ContainSubstring("high            Decimal64(6) CODEC(Delta, ZSTD(3))"))
		Expect(sql).To(ContainSubstring("low             Decimal64(6) CODEC(Delta, ZSTD(3))"))
		Expect(sql).To(ContainSubstring("close           Decimal64(6) CODEC(Delta, ZSTD(3))"))
		Expect(sql).To(ContainSubstring("volume          Decimal64(6) CODEC(Delta, ZSTD(3))"))
		Expect(sql).To(ContainSubstring("composite_figi  FixedString(12) CODEC(ZSTD)"))
		Expect(sql).NotTo(ContainSubstring("Gorilla"))
		Expect(sql).NotTo(ContainSubstring("Float64"))
	})

	It("merges each year an hour after its last write so duplicate bars are removed", func() {
		dt := data.DataTypes[data.IntradayKey]
		sql := dt.ExpandedSchema("intraday_bar_eodhd_abc12")
		Expect(sql).To(ContainSubstring(
			"SETTINGS min_age_to_force_merge_seconds = 3600, min_age_to_force_merge_on_partition_only = 1"))
	})
})
