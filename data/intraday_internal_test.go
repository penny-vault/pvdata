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

package data

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("intradayDecimal", func() {
	It("keeps values with up to 6 decimal places exactly", func() {
		for _, value := range []float64{1.025, 1.005, 36.527854, 806102.81, 47802207.003623, 0, 280} {
			Expect(intradayDecimal(value).InexactFloat64()).To(Equal(value))
		}

		Expect(intradayDecimal(1.025).String()).To(Equal("1.025"))
		Expect(intradayDecimal(47802207.003623).String()).To(Equal("47802207.003623"))
	})

	It("rounds values with more than 6 decimal places instead of cutting them off", func() {
		Expect(intradayDecimal(1.0000005).String()).To(Equal("1.000001"))
		Expect(intradayDecimal(2.12345649).String()).To(Equal("2.123456"))
		Expect(intradayDecimal(-3.9999999).String()).To(Equal("-4"))
	})
})

var _ = Describe("IntradayBar.isFinite", func() {
	It("accepts a bar whose values are all finite", func() {
		bar := IntradayBar{Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 100}
		Expect(bar.isFinite()).To(BeTrue())
	})

	It("rejects a bar with NaN or infinity in any value", func() {
		for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
			Expect((&IntradayBar{Open: bad}).isFinite()).To(BeFalse())
			Expect((&IntradayBar{High: bad}).isFinite()).To(BeFalse())
			Expect((&IntradayBar{Low: bad}).isFinite()).To(BeFalse())
			Expect((&IntradayBar{Close: bad}).isFinite()).To(BeFalse())
			Expect((&IntradayBar{Volume: bad}).isFinite()).To(BeFalse())
		}
	})
})
