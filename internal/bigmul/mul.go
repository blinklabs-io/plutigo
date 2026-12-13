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

// Package bigmul multiplies big integers faster than math/big once the
// operands are large enough for a transform-based product to win.
//
// math/big multiplies with Karatsuba only, which is slow for the multi-megabit
// operands a repeated-squaring script can build. Above a size limit, Mul
// splits both operands into word-aligned pieces and convolves them with a
// Schoenhage-Strassen transform in the ring of integers modulo 2^M+1, where
// the roots of unity are powers of two and the transform needs only shifts,
// additions and subtractions of M-bit numbers. The pieces are sized so that no
// coefficient of the convolution reaches the modulus, which makes the result
// exact and independent of how the work is scheduled. An operand much longer
// than the other is cut into chunks that share the smaller operand's
// transform. Unbalanced pairs for which the transform does not pay are cut the
// same way and multiplied with math/big on several goroutines.
package bigmul

import (
	"math/big"
	"math/bits"
	"runtime"
	"sync/atomic"
)

// maxWorkers bounds the goroutines one product fans out to.
const maxWorkers = 8

func maxParallelism() int {
	return runtime.GOMAXPROCS(0)
}

// parallelFor runs fn over [0, n) split into contiguous ranges that up to
// workers goroutines claim as they become free. The split does not affect
// results: every range writes disjoint elements. It returns once every range
// has been run; a goroutine that the scheduler starts late finds nothing left
// to claim and exits without being waited for.
func parallelFor(workers, n int, fn func(lo, hi int)) {
	if workers <= 1 || n <= 1 {
		fn(0, n)
		return
	}
	workers = min(workers, n)
	ranges := min(n, 4*workers)
	var next, done atomic.Int64
	claim := func() {
		for {
			r := int(next.Add(1)) - 1
			if r >= ranges {
				return
			}
			fn(r*n/ranges, (r+1)*n/ranges)
			done.Add(1)
		}
	}
	for w := 1; w < workers; w++ {
		go claim()
	}
	claim()
	for done.Load() < int64(ranges) {
		runtime.Gosched()
	}
}

// Mul sets z to x*y and returns z, exactly as z.Mul(x, y) does. z may alias
// x or y.
func Mul(z, x, y *big.Int) *big.Int {
	if bits.UintSize != 64 {
		return z.Mul(x, y)
	}
	xw, yw := x.Bits(), y.Bits()
	small, large := min(len(xw), len(yw)), max(len(xw), len(yw))
	// Nearly every multiplication a script makes returns here. Neither the
	// transform nor a split pays below minChunkedWork, and reaching
	// mulChunked costs a heap allocation for its goroutine closures.
	if small*large < minChunkedWork {
		return z.Mul(x, y)
	}
	workers := min(maxParallelism(), maxWorkers)
	square := x == y || (len(xw) == len(yw) && x.CmpAbs(y) == 0)
	plan, estimate := ssaPlanFor(large, small, square, workers)
	if estimate >= bigEstimate(large, small, workers) {
		return mulChunked(z, x, y, xw, yw)
	}
	neg := x.Sign() != y.Sign()
	if len(xw) < len(yw) {
		xw, yw = yw, xw
	}
	z.SetBits(ssaProduct(xw, yw, plan, workers, square))
	if neg {
		z.Neg(z)
	}
	return z
}

// minChunkedWork is the product of word counts from which math/big's
// quadratic-leaning multiplication of an unbalanced pair is split across
// goroutines; below it a split costs more than it saves.
const minChunkedWork = 1 << 18

// mulChunked sets z to x*y with math/big, cutting the longer operand into
// pieces that are multiplied concurrently. Each piece is an exact product and
// the pieces are summed at fixed offsets, so the result does not depend on how
// many goroutines ran.
func mulChunked(z, x, y *big.Int, xw, yw []big.Word) *big.Int {
	if len(xw) < len(yw) {
		x, y, xw, yw = y, x, yw, xw
	}
	// Test the sizes before maxParallelism: runtime.GOMAXPROCS takes a
	// process-wide lock.
	if len(xw) < 2*len(yw) || len(xw)*len(yw) < minChunkedWork {
		return z.Mul(x, y)
	}
	workers := min(maxParallelism(), maxWorkers)
	pieces := min(4*workers, len(xw)/len(yw))
	if workers < 2 || pieces < 2 {
		return z.Mul(x, y)
	}
	neg := x.Sign() != y.Sign()
	size := (len(xw) + pieces - 1) / pieces
	products := make([]big.Int, pieces)
	parallelFor(workers, pieces, func(lo, hi int) {
		for i := lo; i < hi; i++ {
			from, to := i*size, min((i+1)*size, len(xw))
			var piece big.Int
			piece.SetBits(xw[from:to:to])
			products[i].Mul(&piece, y)
		}
	})
	res := make([]big.Word, len(xw)+len(yw)+1)
	for i := range products {
		addAt(res, products[i].Bits(), i*size)
	}
	z.SetBits(res)
	if neg {
		z.Neg(z)
	}
	return z
}

// addAt adds src into dst starting at word offset off. dst must have room for
// the carry.
func addAt(dst, src []big.Word, off int) {
	var carry uint
	for i, v := range src {
		sum, c1 := bits.Add64(uint64(dst[off+i]), uint64(v), uint64(carry))
		dst[off+i] = big.Word(sum)
		carry = uint(c1)
	}
	for k := off + len(src); carry != 0; k++ {
		sum, c := bits.Add64(uint64(dst[k]), 0, uint64(carry))
		dst[k] = big.Word(sum)
		carry = uint(c)
	}
}
