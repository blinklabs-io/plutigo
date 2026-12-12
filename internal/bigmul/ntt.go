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

package bigmul

import (
	"math/bits"
	"runtime"
	"sync"
)

// The transform works in the field of integers modulo the Goldilocks prime
// p = 2^64 - 2^32 + 1, which has a 2^32-th root of unity and a reduction that
// needs no division.
const (
	modulus    uint64 = 0xFFFFFFFF00000001
	negModulus uint64 = 0xFFFFFFFF // 2^64 mod p
	maxLogN           = 32
	// generator is a primitive root of the multiplicative group modulo p.
	generator uint64 = 7
	// blockLog is the log2 size of the sub-transforms that fit in cache and
	// are run to completion by one goroutine.
	blockLog = 11
	// parallelLog is the smallest log2 transform size worth fanning out.
	parallelLog = 15
	maxWorkers  = 8
	// fillBlock is how many twiddles one worker computes in sequence.
	fillBlock = 1 << 13
)

// Field elements are any uint64 congruent to the value they represent: the
// operations below skip the final subtraction of the modulus and only fold
// 2^64 = 2^32 - 1 back in, and canonical reduces at the end. They are
// branch-free because the operands are digits whose carries a branch
// predictor cannot learn.

// canonical returns the value of a in [0, modulus).
func canonical(a uint64) uint64 {
	t, borrow := bits.Sub64(a, modulus, 0)
	return t + modulus&-borrow
}

func addMod(a, b uint64) uint64 {
	s, c := bits.Add64(a, b, 0)
	// A wrap leaves s at most 2^64-2, so the second fold can wrap only to a
	// value below 2^33, which cannot wrap again.
	s, c = bits.Add64(s, negModulus&-c, 0)
	return s + negModulus&-c
}

func subMod(a, b uint64) uint64 {
	d, borrow := bits.Sub64(a, b, 0)
	d, borrow = bits.Sub64(d, negModulus&-borrow, 0)
	return d - negModulus&-borrow
}

func mulMod(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	// 2^64 = 2^32 - 1 and 2^96 = -1 (mod p).
	t, borrow := bits.Sub64(lo, hi>>32, 0)
	t -= negModulus & -borrow
	r, carry := bits.Add64(t, (hi&negModulus)*negModulus, 0)
	return r + negModulus&-carry
}

func powMod(base, exp uint64) uint64 {
	result := uint64(1)
	for exp > 0 {
		if exp&1 == 1 {
			result = mulMod(result, base)
		}
		base = mulMod(base, base)
		exp >>= 1
	}
	return result
}

// newTwiddles returns, for a transform of size 1<<logN, the powers w_2h^j
// (j < h) of the primitive 2h-th root of unity at index h+j for each
// power-of-two half-size h below the transform size. They are rebuilt for
// each product rather than cached: a table for the largest transforms is
// megabytes, and a process-wide cache would keep it alive between scripts.
func newTwiddles(logN int) []uint64 {
	tw := make([]uint64, 1<<logN)
	fillTwiddles(tw, powMod(generator, (modulus-1)>>uint(logN)))
	return tw
}

// fillTwiddles fills tw, whose length is the transform size n, from the
// primitive n-th root of unity root.
func fillTwiddles(tw []uint64, root uint64) {
	n := len(tw)
	if n < 2 {
		return
	}
	half := n / 2
	parallelFor(workerCount(bits.Len(uint(n))-1, maxParallelism()), half/fillBlock+1, func(lo, hi int) {
		for blk := lo; blk < hi; blk++ {
			start := blk * fillBlock
			end := min(start+fillBlock, half)
			w := powMod(root, uint64(start))
			for j := start; j < end; j++ {
				tw[half+j] = w
				w = mulMod(w, root)
			}
		}
	})
	for h := half / 2; h >= 1; h /= 2 {
		for j := range h {
			tw[h+j] = tw[2*h+2*j]
		}
	}
}

// workerCount returns how many goroutines to fan a transform of size 1<<logN
// across, given the budget the caller has for it.
func workerCount(logN, budget int) int {
	if logN < parallelLog {
		return 1
	}
	return min(budget, maxWorkers)
}

func maxParallelism() int {
	return runtime.GOMAXPROCS(0)
}

// parallelFor runs fn over [0, n) split into at most workers contiguous
// ranges. The split does not affect results: every range writes disjoint
// elements.
func parallelFor(workers, n int, fn func(lo, hi int)) {
	if workers <= 1 || n <= 1 {
		fn(0, n)
		return
	}
	workers = min(workers, n)
	var wg sync.WaitGroup
	for w := 1; w < workers; w++ {
		lo, hi := w*n/workers, (w+1)*n/workers
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(lo, hi)
		}()
	}
	fn(0, n/workers)
	wg.Wait()
}

// difStage runs the butterflies [kLo, kHi) of the decimation-in-frequency
// stage with half-size h. Butterfly k pairs elements j and j+h of block k/h,
// where j = k mod h.
func difStage(a, tw []uint64, h, kLo, kHi int) {
	for k := kLo; k < kHi; {
		j := k % h
		base := k - j
		end := min(h, j+kHi-k)
		lo := a[2*base+j : 2*base+end]
		hiPart := a[2*base+h+j : 2*base+h+end]
		w := tw[h+j : h+end]
		hiPart = hiPart[:len(lo)]
		w = w[:len(lo)]
		for i := range lo {
			u, v := lo[i], hiPart[i]
			lo[i] = addMod(u, v)
			hiPart[i] = mulMod(subMod(u, v), w[i])
		}
		k += end - j
	}
}

// ditStage is the decimation-in-time counterpart of difStage.
func ditStage(a, tw []uint64, h, kLo, kHi int) {
	for k := kLo; k < kHi; {
		j := k % h
		base := k - j
		end := min(h, j+kHi-k)
		lo := a[2*base+j : 2*base+end]
		hiPart := a[2*base+h+j : 2*base+h+end]
		w := tw[h+j : h+end]
		hiPart = hiPart[:len(lo)]
		w = w[:len(lo)]
		for i := range lo {
			u := lo[i]
			v := mulMod(hiPart[i], w[i])
			lo[i] = addMod(u, v)
			hiPart[i] = subMod(u, v)
		}
		k += end - j
	}
}

// forward transforms a (length 1<<logN) in place; the output is in
// bit-reversed order, which pointwise products and inverse do not mind.
func forward(a []uint64, logN, budget int, tw []uint64) {
	n := 1 << logN
	workers := workerCount(logN, budget)
	size := min(n, 1<<blockLog)
	for h := n / 2; h >= size; h /= 2 {
		parallelFor(workers, n/2, func(lo, hi int) {
			difStage(a, tw, h, lo, hi)
		})
	}
	blocks := n / size
	parallelFor(workers, blocks, func(lo, hi int) {
		for b := lo; b < hi; b++ {
			blk := a[b*size : (b+1)*size]
			for hh := size / 2; hh >= 1; hh /= 2 {
				difStage(blk, tw, hh, 0, size/2)
			}
		}
	})
}

// inverse undoes forward without the 1/n scaling, using the forward
// twiddles: it computes the transform with the root of unity instead of its
// inverse, which returns the coefficients in reversed index order (element i
// at index (n-i) mod n, see pack).
func inverse(a []uint64, logN, budget int, tw []uint64) {
	n := 1 << logN
	workers := workerCount(logN, budget)
	size := min(n, 1<<blockLog)
	blocks := n / size
	parallelFor(workers, blocks, func(lo, hi int) {
		for b := lo; b < hi; b++ {
			blk := a[b*size : (b+1)*size]
			for hh := 1; hh <= size/2; hh *= 2 {
				ditStage(blk, tw, hh, 0, size/2)
			}
		}
	})
	for h := size; h <= n/2; h *= 2 {
		parallelFor(workers, n/2, func(lo, hi int) {
			ditStage(a, tw, h, lo, hi)
		})
	}
}
