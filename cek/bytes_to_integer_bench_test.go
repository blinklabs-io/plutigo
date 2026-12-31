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

var byteStringToIntegerBenchmarkResult *big.Int

func BenchmarkByteStringToInteger(b *testing.B) {
	for _, tc := range []struct {
		name      string
		size      int
		bigEndian bool
	}{
		{"little/32", 32, false},
		{"big/32", 32, true},
		{"little/256", 256, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			m := newTestMachine()
			input := make([]byte, tc.size)
			input[0] = 1
			call := newTestBuiltin(builtin.ByteStringToInteger).
				ApplyArg(&Constant{Constant: &syn.Bool{Inner: tc.bigEndian}}).
				ApplyArg(&Constant{Constant: &syn.ByteString{Inner: input}})
			b.ReportAllocs()
			for b.Loop() {
				m.ExBudget = DefaultExBudget
				result, err := byteStringToInteger(m, call)
				if err != nil {
					b.Fatal(err)
				}
				byteStringToIntegerBenchmarkResult = result.(*Constant).Constant.(*syn.Integer).Inner
			}
		})
	}
}
