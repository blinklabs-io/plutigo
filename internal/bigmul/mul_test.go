// Copyright 2026 Blink Labs Software
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package bigmul

import (
	"fmt"
	"math/big"
	"math/rand"
	"testing"
	"time"
)

func randomBits(r *rand.Rand, bitCount int) *big.Int {
	if bitCount == 0 {
		return new(big.Int)
	}
	x := new(big.Int).Rand(r, new(big.Int).Lsh(big.NewInt(1), uint(bitCount)))
	return x.SetBit(x, bitCount-1, 1)
}

func allOnes(bitCount int) *big.Int {
	x := new(big.Int).Lsh(big.NewInt(1), uint(bitCount))
	return x.Sub(x, big.NewInt(1))
}

func powerOfTwo(bitCount int) *big.Int {
	return new(big.Int).Lsh(big.NewInt(1), uint(bitCount))
}

func requireProduct(t *testing.T, x, y *big.Int) {
	t.Helper()
	want := new(big.Int).Mul(x, y)
	xCopy, yCopy := new(big.Int).Set(x), new(big.Int).Set(y)
	got := Mul(new(big.Int), x, y)
	if got.Cmp(want) != 0 {
		t.Fatalf(
			"Mul of %d-bit and %d-bit operands differs from math/big",
			x.BitLen(), y.BitLen(),
		)
	}
	if x.Cmp(xCopy) != 0 || y.Cmp(yCopy) != 0 {
		t.Fatalf("Mul modified an operand")
	}
	// z aliasing an operand must not corrupt the result.
	aliasX := new(big.Int).Set(x)
	if Mul(aliasX, aliasX, y).Cmp(want) != 0 {
		t.Fatalf("Mul with z aliasing x differs from math/big")
	}
	aliasY := new(big.Int).Set(y)
	if Mul(aliasY, x, aliasY).Cmp(want) != 0 {
		t.Fatalf("Mul with z aliasing y differs from math/big")
	}
}

// Operand sizes in words around each limit of useTransform.
func TestMulMatchesBigInt(t *testing.T) {
	t.Parallel()
	const w = 64
	shapes := [][2]int{
		{0, 0}, {1, 1}, {63, 64}, {1, 4000 * w},
		{1023 * w, 6*1023*w + 5}, {1024 * w, 6*1024*w - 1},
		{1024 * w, 6 * 1024 * w}, {1024 * w, 6*1024*w + 70},
		{1500 * w, 9000 * w}, {2000 * w, 2000 * w},
		{4095 * w, 4095 * w}, {4096 * w, 4096 * w},
		{4096 * w, 4096*w + 1}, {6145 * w, 9000 * w},
		{4096 * w, 40000 * w}, {20000 * w, 20000 * w},
		{1100*w + 1, 6700*w - 1}, {23000, 3600000}, {367966, 2943725},
	}
	r := rand.New(rand.NewSource(1))
	for _, shape := range shapes {
		for _, sign := range [][2]int64{{1, 1}, {1, -1}, {-1, 1}, {-1, -1}} {
			x := randomBits(r, shape[0])
			y := randomBits(r, shape[1])
			x.Mul(x, big.NewInt(sign[0]))
			y.Mul(y, big.NewInt(sign[1]))
			requireProduct(t, x, y)
		}
	}
}

func TestMulEdgeOperands(t *testing.T) {
	t.Parallel()
	const bitCount = 4096*64 + 17
	r := rand.New(rand.NewSource(2))
	operands := map[string]*big.Int{
		"zero":       new(big.Int),
		"one":        big.NewInt(1),
		"minus one":  big.NewInt(-1),
		"power of 2": powerOfTwo(bitCount),
		"all ones":   allOnes(bitCount),
		"neg ones":   new(big.Int).Neg(allOnes(bitCount)),
		"random":     randomBits(r, bitCount),
		"one word":   new(big.Int).SetUint64(^uint64(0)),
	}
	for xName, x := range operands {
		for yName, y := range operands {
			t.Run(xName+"*"+yName, func(t *testing.T) {
				t.Parallel()
				requireProduct(t, x, y)
			})
		}
	}
}

// The largest coefficients of a convolution occur when every digit is at its
// maximum, which is what an operand of all one bits is.
func TestMulAllOnesAtDigitWidthLimits(t *testing.T) {
	t.Parallel()
	for _, bitCount := range []int{
		4096 * 64, 4096*64 + 1, 100000, 262144, 524288, 1<<20 + 1,
	} {
		x := allOnes(bitCount)
		requireProduct(t, x, x)
		requireProduct(t, x, new(big.Int).Neg(allOnes(bitCount-1)))
	}
}

func TestSquareOfEqualOperands(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(3))
	x := randomBits(r, 4096*64+5)
	same := new(big.Int).Set(x)
	negated := new(big.Int).Neg(x)
	requireProduct(t, x, x)
	requireProduct(t, x, same)
	requireProduct(t, x, negated)
	requireProduct(t, negated, negated)
}

// The transform and the chunked fallback must agree with math/big on shapes
// small enough to hit every digit-packing boundary, which Mul only reaches
// through the size limits.
func TestTransformAndChunkedSmallShapes(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(4))
	for xBits := 1; xBits <= 700; xBits += 37 {
		for yBits := 1; yBits <= 700; yBits += 53 {
			x, y := randomBits(r, xBits), randomBits(r, yBits)
			want := new(big.Int).Mul(x, y)
			got := new(big.Int).SetBits(product(x.Bits(), y.Bits()))
			if got.Cmp(want) != 0 {
				t.Fatalf("product(%d bits, %d bits) differs", xBits, yBits)
			}
		}
		x := randomBits(r, xBits)
		got := new(big.Int).SetBits(square(x.Bits()))
		if got.Cmp(new(big.Int).Mul(x, x)) != 0 {
			t.Fatalf("square(%d bits) differs", xBits)
		}
	}
	for _, shape := range [][2]int{{300, 40000}, {2000, 90000}, {5000, 5000}} {
		x, y := randomBits(r, shape[0]*64), randomBits(r, shape[1]*64)
		want := new(big.Int).Mul(x, y)
		got := mulChunked(new(big.Int), x, y, x.Bits(), y.Bits())
		if got.Cmp(want) != 0 {
			t.Fatalf("mulChunked(%d words, %d words) differs", shape[0], shape[1])
		}
		y.Neg(y)
		want.Neg(want)
		got = mulChunked(new(big.Int), x, y, x.Bits(), y.Bits())
		if got.Cmp(want) != 0 {
			t.Fatalf("mulChunked sign differs")
		}
	}
}

// digitBits must return the widest digit that keeps every convolution
// coefficient below the modulus: a wider one lets a coefficient wrap and
// corrupts the product.
func TestDigitBitsIsWidestSafe(t *testing.T) {
	t.Parallel()
	safe := func(b, bitsA, bitsB int) bool {
		n := min((bitsA+b-1)/b, (bitsB+b-1)/b)
		coefficient := new(big.Int).Lsh(big.NewInt(1), uint(b))
		coefficient.Sub(coefficient, big.NewInt(1))
		coefficient.Mul(coefficient, coefficient)
		coefficient.Mul(coefficient, big.NewInt(int64(n)))
		return coefficient.Cmp(new(big.Int).SetUint64(modulus)) < 0
	}
	for _, bitCount := range []int{
		1, 64, 1000, 1 << 17, 4096 * 64, 1<<22 + 3, 1 << 26, 1<<30 + 1,
	} {
		b := digitBits(bitCount, bitCount)
		if !safe(b, bitCount, bitCount) {
			t.Fatalf("digitBits(%d) = %d is unsafe", bitCount, b)
		}
		if b < 32 && safe(b+1, bitCount, bitCount) {
			t.Fatalf("digitBits(%d) = %d is not the widest", bitCount, b)
		}
	}
}

// Small products are almost every multiplication a script makes, so they
// must cost no more than math/big: no allocation into a z with capacity.
func TestMulSmallOperandsDoNotAllocate(t *testing.T) {
	x := new(big.Int).Lsh(big.NewInt(3), 200)
	y := big.NewInt(-987654321)
	z := new(big.Int).Mul(x, y)
	allocs := testing.AllocsPerRun(100, func() {
		Mul(z, x, y)
	})
	if allocs != 0 {
		t.Fatalf("Mul of small operands made %v allocations, want 0", allocs)
	}
}

func TestUseTransformLimits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		small, large int
		want         bool
	}{
		{4095, 4095, false},
		{4096, 4096, true},
		{1023, 100000, false},
		{1024, 6*1024 - 1, false},
		{1024, 6 * 1024, true},
		{100, 1 << 20, false},
	} {
		if got := useTransform(tc.small, tc.large); got != tc.want {
			t.Errorf(
				"useTransform(%d, %d) = %v, want %v",
				tc.small, tc.large, got, tc.want,
			)
		}
	}
}

// Not t.Parallel: the assertion is a wall-clock ratio, which sibling tests
// running at the same time would skew.
func TestMulFasterThanMathBigAtScale(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("timing comparison needs an uninstrumented, full run")
	}
	r := rand.New(rand.NewSource(5))
	x := randomBits(r, 1<<21)
	best := func(f func()) time.Duration {
		fastest := time.Duration(1<<63 - 1)
		for range 3 {
			start := time.Now()
			f()
			fastest = min(fastest, time.Since(start))
		}
		return fastest
	}
	var z big.Int
	reference := best(func() { z.Mul(x, x) })
	fast := best(func() { Mul(&z, x, x) })
	if fast*3 > reference*2 {
		t.Fatalf(
			"Mul of a 2Mbit square took %v, math/big took %v: want at most 2/3",
			fast, reference,
		)
	}
}

func BenchmarkMul(b *testing.B) {
	r := rand.New(rand.NewSource(1))
	shapes := [][2]int{
		{64, 64},
		{2048 * 64, 2048 * 64},
		{4096 * 64, 4096 * 64},
		{1 << 20, 1 << 20},
		{367966, 2943725},
		{91992, 3495674},
		{1 << 20, 0},
		{2943725, 0},
	}
	for _, shape := range shapes {
		x := randomBits(r, shape[0])
		y := x
		if shape[1] != 0 {
			y = randomBits(r, shape[1])
		}
		name := fmt.Sprintf("%dx%d", shape[0], shape[1])
		var z big.Int
		b.Run("big/"+name, func(b *testing.B) {
			for b.Loop() {
				z.Mul(x, y)
			}
		})
		b.Run("bigmul/"+name, func(b *testing.B) {
			for b.Loop() {
				Mul(&z, x, y)
			}
		})
	}
}
