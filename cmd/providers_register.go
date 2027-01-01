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
package cmd

// Blank imports to trigger init() registration for provider sub-packages.
import (
	_ "github.com/penny-vault/pvdata/provider/catalog"
	_ "github.com/penny-vault/pvdata/provider/eodhd"
	_ "github.com/penny-vault/pvdata/provider/fred"
	_ "github.com/penny-vault/pvdata/provider/fundfee"
	_ "github.com/penny-vault/pvdata/provider/ishares"
	_ "github.com/penny-vault/pvdata/provider/legacy"
	_ "github.com/penny-vault/pvdata/provider/massive"
	_ "github.com/penny-vault/pvdata/provider/nasdaq"
	_ "github.com/penny-vault/pvdata/provider/pvanalytics"
	_ "github.com/penny-vault/pvdata/provider/pvindex"
	_ "github.com/penny-vault/pvdata/provider/scf"
	_ "github.com/penny-vault/pvdata/provider/sec"
	_ "github.com/penny-vault/pvdata/provider/secfundholdings"
	_ "github.com/penny-vault/pvdata/provider/sharadar"
	_ "github.com/penny-vault/pvdata/provider/tiingo"
	_ "github.com/penny-vault/pvdata/provider/tradingview"
	_ "github.com/penny-vault/pvdata/provider/zacks"
)
