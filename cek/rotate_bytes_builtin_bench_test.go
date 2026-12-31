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

var rotateByteStringBenchmarkResult []byte

func BenchmarkRotateByteStringBuiltin(b *testing.B) {
	for _, tc := range []struct {
		name  string
		shift int64
	}{
		{"one", 1},
		{"negative", -1},
		{"zero", 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			m := newTestMachine()
			input := make([]byte, 32)
			input[0] = 1
			call := newTestBuiltin(builtin.RotateByteString).
				ApplyArg(&Constant{Constant: &syn.ByteString{Inner: input}}).
				ApplyArg(&Constant{Constant: &syn.Integer{Inner: big.NewInt(tc.shift)}})
			b.ReportAllocs()
			for b.Loop() {
				m.ExBudget = DefaultExBudget
				result, err := rotateByteString(m, call)
				if err != nil {
					b.Fatal(err)
				}
				rotateByteStringBenchmarkResult = result.(*Constant).Constant.(*syn.ByteString).Inner
			}
		})
	}
}
