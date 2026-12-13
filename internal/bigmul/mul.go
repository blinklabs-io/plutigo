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
// splits both operands into b-bit digits and convolves them with a
// number-theoretic transform over the Goldilocks prime; an operand much
// longer than the other is cut into chunks that share the smaller operand's
// transform. The digit width is chosen so that no convolution coefficient
// reaches the prime, which makes the result exact and independent of how the
// work is scheduled. Unbalanced pairs below the limit are cut the same way
// and multiplied with math/big on several goroutines.
package bigmul

import (
	"math/big"
	"math/bits"
	"sync"
	"sync/atomic"
)

// useTransform reports whether multiplying operands of m <= large words is
// faster with the transform than with math/big. The limits are where the
// transform started to win in benchmarks, on one core as well as several; a
// larger operand lets the transform multiply it in chunks, which lowers the
// size of the smaller operand at which it pays.
func useTransform(m, large int) bool {
	switch {
	case m >= 4096:
		return true
	case m >= 1024:
		return large >= 6*m
	}
	return false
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
	if !useTransform(small, large) {
		return mulChunked(z, x, y, xw, yw)
	}
	neg := x.Sign() != y.Sign()
	var res []big.Word
	if x == y || (len(xw) == len(yw) && x.CmpAbs(y) == 0) {
		res = square(xw)
	} else {
		res = product(xw, yw)
	}
	z.SetBits(res)
	if neg {
		z.Neg(z)
	}
	return z
}

// digitBits returns the largest digit width b such that a convolution
// coefficient, at most min(na, nb) products of b-bit digits, stays below the
// modulus.
func digitBits(bitsA, bitsB int) int {
	for b := 32; b > 1; b-- {
		n := min((bitsA+b-1)/b, (bitsB+b-1)/b)
		if hi, lo := bits.Mul64(uint64(n), (1<<b-1)*(1<<b-1)); hi == 0 && lo < modulus {
			return b
		}
	}
	return 1
}

func bitLen(w []big.Word) int {
	return len(w)*bits.UintSize - bits.LeadingZeros64(uint64(w[len(w)-1]))
}

// digits unpacks count b-bit digits of w, starting at digit first, into
// dst, which must be zeroed. Digits beyond the end of w stay zero.
func digits(dst []uint64, w []big.Word, b, first, count int) {
	mask := uint64(1)<<b - 1
	total := bitLen(w)
	for i, off := 0, first*b; i < count && off < total; i, off = i+1, off+b {
		idx, shift := off/64, uint(off%64)
		v := uint64(w[idx]) >> shift
		if shift != 0 && idx+1 < len(w) {
			v |= uint64(w[idx+1]) << (64 - shift)
		}
		dst[i] = v & mask
	}
}

// digitsParallel is digits spread over workers; every digit is independent.
func digitsParallel(workers int, dst []uint64, w []big.Word, b, first, count int) {
	if count < 1<<15 {
		digits(dst, w, b, first, count)
		return
	}
	parallelFor(workers, count, func(lo, hi int) {
		digits(dst[lo:], w, b, first+lo, hi-lo)
	})
}

// packRange adds sum(c[i] << ((first+i)*b)) for lo <= i < hi into dst, whose
// first word is word dstWord of the full result; dst must reach two words past
// the sum. The coefficients are the output of inverse: c[i] is at
// a[(len(a)-i) mod len(a)].
func packRange(dst []big.Word, dstWord int, a []uint64, lo, hi, b, first int) {
	mask := len(a) - 1
	for i := lo; i < hi; i++ {
		v := canonical(a[(len(a)-i)&mask])
		off := (first+i)*b - dstWord*64
		idx, shift := off/64, uint(off%64)
		low := v << shift
		high := v >> (64 - shift)
		if shift == 0 {
			high = 0
		}
		sum, carry := bits.Add64(uint64(dst[idx]), low, 0)
		dst[idx] = big.Word(sum)
		sum, carry = bits.Add64(uint64(dst[idx+1]), high, carry)
		dst[idx+1] = big.Word(sum)
		for k := idx + 2; carry != 0; k++ {
			sum, carry = bits.Add64(uint64(dst[k]), 0, carry)
			dst[k] = big.Word(sum)
		}
	}
}

// pack adds the first count coefficients in a into res, which the caller
// sizes for the final sum plus two guard words. With several workers each
// packs a range of coefficients into a buffer of its own, and the buffers are
// then added at their offsets, so the sum is the same as a serial pack.
func pack(res []big.Word, a []uint64, count, b, first, workers int) {
	if workers <= 1 || count < 1<<15 {
		packRange(res, 0, a, 0, count, b, first)
		return
	}
	parts := make([][]big.Word, workers)
	starts := make([]int, workers)
	parallelFor(workers, workers, func(lo, hi int) {
		for w := lo; w < hi; w++ {
			from, to := w*count/workers, (w+1)*count/workers
			startWord := (first + from) * b / 64
			endWord := (first+to)*b/64 + 3
			part := make([]big.Word, endWord-startWord)
			packRange(part, startWord, a, from, to, b, first)
			parts[w], starts[w] = part, startWord
		}
	})
	for w, part := range parts {
		n := len(part)
		for n > 0 && part[n-1] == 0 {
			n--
		}
		addAt(res, part[:n], starts[w])
	}
}

func transformLog(count int) int {
	logN := 0
	for 1<<logN < count {
		logN++
	}
	return logN
}

// plan picks the transform size for multiplying nx digits by ny <= nx
// digits. The larger operand is cut into chunks of N-ny+1 digits, each
// multiplied with the whole smaller operand in a transform of size N, whose
// forward transform is shared. Cost is the elapsed work for the given number
// of workers, in elements times stages: a single chunk spreads its three
// transforms over the workers, several chunks run in rounds of one chunk per
// worker. It only chooses among exact methods, so the result of a product
// does not depend on it.
func plan(nx, ny, workers int) (logN, chunk int) {
	best := -1
	first := transformLog(ny + 1)
	for l := first; l <= max(first, transformLog(nx+ny-1)); l++ {
		n := 1 << l
		c := n - ny + 1
		chunks := (nx + c - 1) / c
		unit := n * l
		var cost int
		if chunks == 1 {
			cost = 3 * unit / min(workers, 2)
		} else {
			rounds := (chunks + workers - 1) / workers
			cost = unit/min(workers, 2) + 2*rounds*unit
		}
		cost += n
		if best < 0 || cost < best {
			best, logN, chunk = cost, l, c
		}
	}
	return logN, chunk
}

func product(xw, yw []big.Word) []big.Word {
	if len(xw) < len(yw) {
		xw, yw = yw, xw
	}
	bitsX, bitsY := bitLen(xw), bitLen(yw)
	b := digitBits(bitsX, bitsY)
	nx, ny := (bitsX+b-1)/b, (bitsY+b-1)/b
	parallelism := min(maxParallelism(), maxWorkers)
	logN, chunk := plan(nx, ny, parallelism)
	n := 1 << logN
	tw := newTwiddles(logN)
	scale := powMod(uint64(n), modulus-2)
	res := make([]big.Word, len(xw)+len(yw)+2)

	fy := make([]uint64, n)
	digitsParallel(parallelism, fy, yw, b, 0, ny)
	chunks := (nx + chunk - 1) / chunk
	if chunks == 1 {
		fx := make([]uint64, n)
		done := make(chan struct{})
		go func() {
			forward(fy, logN, parallelism/2, tw)
			close(done)
		}()
		digitsParallel(parallelism, fx, xw, b, 0, nx)
		forward(fx, logN, (parallelism+1)/2, tw)
		<-done
		parallelFor(parallelism, n, func(lo, hi int) {
			for i := lo; i < hi; i++ {
				fx[i] = mulMod(mulMod(fx[i], fy[i]), scale)
			}
		})
		inverse(fx, logN, parallelism, tw)
		pack(res, fx, nx+ny-1, b, 0, parallelism)
		return res[:len(xw)+len(yw)]
	}

	forward(fy, logN, parallelism, tw)
	var mu sync.Mutex
	var next atomic.Int64
	work := func() {
		buf := make([]uint64, n)
		for {
			i := int(next.Add(1)) - 1
			if i >= chunks {
				return
			}
			clear(buf)
			count := min(chunk, nx-i*chunk)
			digits(buf, xw, b, i*chunk, count)
			forward(buf, logN, 1, tw)
			for j := range buf {
				buf[j] = mulMod(mulMod(buf[j], fy[j]), scale)
			}
			inverse(buf, logN, 1, tw)
			mu.Lock()
			pack(res, buf, count+ny-1, b, i*chunk, 1)
			mu.Unlock()
		}
	}
	var wg sync.WaitGroup
	for range min(parallelism, maxWorkers, chunks) - 1 {
		wg.Go(work)
	}
	work()
	wg.Wait()
	return res[:len(xw)+len(yw)]
}

func square(xw []big.Word) []big.Word {
	bitsX := bitLen(xw)
	b := digitBits(bitsX, bitsX)
	nx := (bitsX + b - 1) / b
	logN := transformLog(2*nx - 1)
	n := 1 << logN
	tw := newTwiddles(logN)
	fx := make([]uint64, n)
	parallelism := min(maxParallelism(), maxWorkers)
	digitsParallel(parallelism, fx, xw, b, 0, nx)
	forward(fx, logN, parallelism, tw)
	scale := powMod(uint64(n), modulus-2)
	parallelFor(parallelism, n, func(lo, hi int) {
		for i := lo; i < hi; i++ {
			fx[i] = mulMod(mulMod(fx[i], fx[i]), scale)
		}
	})
	inverse(fx, logN, parallelism, tw)
	res := make([]big.Word, 2*len(xw)+2)
	pack(res, fx, 2*nx-1, b, 0, parallelism)
	return res[:2*len(xw)]
}

// minChunkedWork is the product of word counts from which math/big's
// quadratic-leaning multiplication of an unbalanced pair is split across
// goroutines; below it a split costs more than it saves.
const minChunkedWork = 1 << 20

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
	pieces := min(maxParallelism(), maxWorkers, len(xw)/len(yw))
	if pieces < 2 {
		return z.Mul(x, y)
	}
	neg := x.Sign() != y.Sign()
	size := (len(xw) + pieces - 1) / pieces
	products := make([]big.Int, pieces)
	var wg sync.WaitGroup
	for i := range pieces {
		lo, hi := i*size, min((i+1)*size, len(xw))
		wg.Go(func() {
			var piece big.Int
			piece.SetBits(xw[lo:hi:hi])
			products[i].Mul(&piece, y)
		})
	}
	wg.Wait()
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
