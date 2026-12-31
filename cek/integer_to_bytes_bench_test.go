// Copyright 2026 Blink Labs Software
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cek

import (
	"math/big"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/syn"
)

var integerToByteStringBenchmarkResult []byte

func BenchmarkIntegerToByteString(b *testing.B) {
	value := new(big.Int).Lsh(big.NewInt(1), 2047)
	for _, tc := range []struct {
		name      string
		bigEndian bool
		size      int64
	}{
		{"big/padded", true, 320},
		{"little/padded", false, 320},
		{"big/automatic", true, 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			m := newTestMachine()
			call := newTestBuiltin(builtin.IntegerToByteString).
				ApplyArg(&Constant{Constant: &syn.Bool{Inner: tc.bigEndian}}).
				ApplyArg(&Constant{Constant: &syn.Integer{Inner: big.NewInt(tc.size)}}).
				ApplyArg(&Constant{Constant: &syn.Integer{Inner: value}})
			b.ReportAllocs()
			for b.Loop() {
				m.ExBudget = DefaultExBudget
				result, err := integerToByteString(m, call)
				if err != nil {
					b.Fatal(err)
				}
				integerToByteStringBenchmarkResult = result.(*Constant).Constant.(*syn.ByteString).Inner
			}
		})
	}
}
