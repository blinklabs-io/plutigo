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
	"math"
	"math/big"
	"testing"
)

var numBytesBenchmarkResult ExMem

func TestNumBytesAsWordsBoundaries(t *testing.T) {
	values := []*big.Int{
		big.NewInt(0), big.NewInt(1), big.NewInt(8), big.NewInt(9),
		big.NewInt(-1), big.NewInt(-8), big.NewInt(-9),
		big.NewInt(math.MaxInt64), big.NewInt(math.MinInt64),
		new(big.Int).Lsh(big.NewInt(1), 34),
		new(big.Int).Lsh(big.NewInt(1), 35),
		new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 35)),
		new(big.Int).Lsh(big.NewInt(1), 64),
		new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 66), big.NewInt(8)),
		new(big.Int).Lsh(big.NewInt(1), 66),
		new(big.Int).Lsh(big.NewInt(1), 160),
	}
	for _, maxInt := range []int{math.MaxInt32, math.MaxInt} {
		for _, n := range values {
			abs := new(big.Int).Abs(n)
			want := new(big.Int).Add(abs, big.NewInt(7))
			want.Rsh(want, 3)
			if want.Cmp(big.NewInt(int64(maxInt))) > 0 {
				want.SetInt64(int64(maxInt))
			}
			if got := numBytesAsWordsValue(n, maxInt); got != ExMem(want.Int64()) {
				t.Errorf("limit=%d n=%s: got %d, want %d", maxInt, n, got, want.Int64())
			}
			if maxInt == math.MaxInt {
				if got := numBytesAsWordsExMem(n)(); got != ExMem(want.Int64()) {
					t.Errorf("n=%s: got %d, want %d", n, got, want.Int64())
				}
			}
		}
	}
}

func BenchmarkNumBytesAsWords(b *testing.B) {
	for _, tc := range []struct {
		name string
		n    *big.Int
	}{
		{"small", big.NewInt(32)},
		{"negative", big.NewInt(-4096)},
		{"saturated", new(big.Int).Lsh(big.NewInt(1), 160)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			cost := numBytesAsWordsExMem(tc.n)
			b.ReportAllocs()
			for b.Loop() {
				numBytesBenchmarkResult = cost()
			}
		})
	}
}
