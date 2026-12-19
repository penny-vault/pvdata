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

package library

import (
	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/penny-vault/pvdata/data"
)

var _ = Describe("incompleteFiles", func() {
	It("holds back only the file and subscription with a failed portfolio", func() {
		files := incompleteFiles{}
		subA, subB := uuid.New(), uuid.New()

		files.add(subA, &data.FundPortfolio{SourceFile: "2026q2"})

		Expect(files.has(subA, "2026q2")).To(BeTrue())
		Expect(files.has(subA, "2026q3")).To(BeFalse())
		Expect(files.has(subB, "2026q2")).To(BeFalse())
	})

	It("ignores a failed portfolio that came from no bulk file", func() {
		files := incompleteFiles{}
		files.add(uuid.New(), &data.FundPortfolio{})
		Expect(files).To(BeEmpty())
	})
})
