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
	"math"
	"math/big"
	"math/bits"
	"sync"
	"sync/atomic"
	"unsafe"
)

// The transform works in the ring of integers modulo 2^M+1, where M = 64*nw.
// In it 2 has multiplicative order 2M, so 2^(2M/K) is a K-th root of unity
// for K a power of two dividing 2M, and multiplying by a power of two is a
// shift. The transform therefore needs only shifts, additions and
// subtractions of M-bit numbers, which math/big runs a word at a time, and
// full multiplications only for the K pointwise products.
//
// A ring element is stride = nw+1 words: the nw low words and one overflow
// word that is 1 only for the value 2^M itself (which is -1), with the low
// words then zero. Every other element has an overflow word of 0. The
// operations below keep that form and send the rare operands that do not
// fit the fast loops to a slow path built on math/big, so results are exact
// for every input.

// increment adds 1 to the element x, whose overflow word is 0, modulo 2^M+1.
func increment(x []uint64) {
	nw := len(x) - 1
	for i := range nw {
		x[i]++
		if x[i] != 0 {
			return
		}
	}
	x[nw] = 1
}

// decrement subtracts 1 from the element x, whose overflow word is 0.
func decrement(x []uint64) {
	nw := len(x) - 1
	i := 0
	for i < nw && x[i] == 0 {
		i++
	}
	if i == nw {
		x[nw] = 1
		return
	}
	x[i]--
	for j := range i {
		x[j] = ^uint64(0)
	}
}

// bigWords views x as math/big words without copying. Only the 64-bit code
// paths reach it, where big.Word and uint64 have the same layout.
func bigWords(x []uint64) []big.Word {
	if len(x) == 0 {
		return nil
	}
	return unsafe.Slice((*big.Word)(unsafe.Pointer(&x[0])), len(x))
}

// elemValue returns the integer an element stands for.
func elemValue(x []uint64) *big.Int {
	nw := len(x) - 1
	v := new(big.Int).Set(new(big.Int).SetBits(bigWords(x[:nw])))
	if x[nw] != 0 {
		v.SetBit(v, 64*nw, 1)
	}
	return v
}

// setElem stores v, reduced modulo 2^M+1, into x.
func setElem(x []uint64, v *big.Int) {
	nw := len(x) - 1
	mod := new(big.Int).Lsh(big.NewInt(1), uint(64*nw))
	mod.Add(mod, big.NewInt(1))
	v.Mod(v, mod)
	clear(x)
	for i, w := range v.Bits() {
		if i < nw {
			x[i] = uint64(w)
		} else {
			x[nw] = uint64(w)
		}
	}
}

// rotate sets dst to src*2^s modulo 2^M+1 for 0 <= s < M, where M is the
// bit width of the low words. dst and src must not overlap.
//
// With src = v, the product is (v<<s mod 2^M) - (v>>(M-s)), because 2^M is
// -1: the bits shifted out of the top return at the bottom with a minus
// sign.
func rotate(dst, src []uint64, s int) {
	nw := len(src) - 1
	if src[nw] != 0 {
		rotateSlow(dst, src, s)
		return
	}
	if s == 0 {
		copy(dst, src)
		return
	}
	q, r := s>>6, uint(s&63)
	dst = dst[:nw+1]
	src = src[:nw+1]
	var borrow uint64
	if r == 0 {
		for i := range q {
			dst[i], borrow = bits.Sub64(0, src[nw-q+i], borrow)
		}
		for i := q; i < nw; i++ {
			dst[i], borrow = bits.Sub64(src[i-q], 0, borrow)
		}
	} else {
		sr := 64 - r
		sq := nw - q - 1
		// Four words per iteration: the borrow stays in the flags across
		// the four subtractions, where a one-word loop saves and restores
		// it around every word.
		i := 0
		for ; i+4 <= q; i += 4 {
			w := src[sq+i : sq+i+5 : sq+i+5]
			b0 := w[0]>>sr | w[1]<<r
			b1 := w[1]>>sr | w[2]<<r
			b2 := w[2]>>sr | w[3]<<r
			b3 := w[3]>>sr | w[4]<<r
			d := dst[i : i+4 : i+4]
			d[0], borrow = bits.Sub64(0, b0, borrow)
			d[1], borrow = bits.Sub64(0, b1, borrow)
			d[2], borrow = bits.Sub64(0, b2, borrow)
			d[3], borrow = bits.Sub64(0, b3, borrow)
		}
		for ; i < q; i++ {
			b := src[sq+i]>>sr | src[sq+i+1]<<r
			dst[i], borrow = bits.Sub64(0, b, borrow)
		}
		dst[q], borrow = bits.Sub64(src[0]<<r, src[nw-1]>>sr, borrow)
		i = q + 1
		for ; i+4 <= nw; i += 4 {
			w := src[i-q-1 : i-q+4 : i-q+4]
			a0 := w[1]<<r | w[0]>>sr
			a1 := w[2]<<r | w[1]>>sr
			a2 := w[3]<<r | w[2]>>sr
			a3 := w[4]<<r | w[3]>>sr
			d := dst[i : i+4 : i+4]
			d[0], borrow = bits.Sub64(a0, 0, borrow)
			d[1], borrow = bits.Sub64(a1, 0, borrow)
			d[2], borrow = bits.Sub64(a2, 0, borrow)
			d[3], borrow = bits.Sub64(a3, 0, borrow)
		}
		for ; i < nw; i++ {
			a := src[i-q]<<r | src[i-q-1]>>sr
			dst[i], borrow = bits.Sub64(a, 0, borrow)
		}
	}
	dst[nw] = 0
	// The difference is low - borrow*2^M, which is low + borrow.
	if borrow != 0 {
		increment(dst)
	}
}

func rotateSlow(dst, src []uint64, s int) {
	v := elemValue(src)
	v.Lsh(v, uint(s))
	setElem(dst, v)
}

// addSubTo sets sum to a+b and diff to a-b modulo 2^M+1. Either destination
// may be a or b: every word is read before it is written. Elements whose
// overflow word is 1 take the slow path.
func addSubTo(sum, diff, a, b []uint64) {
	nw := len(a) - 1
	if a[nw]|b[nw] != 0 {
		av, bv := elemValue(a), elemValue(b)
		s := new(big.Int).Add(av, bv)
		d := new(big.Int).Sub(av, bv)
		setElem(sum, s)
		setElem(diff, d)
		return
	}
	a, b = a[:nw], b[:nw]
	sum, diff = sum[:nw+1], diff[:nw+1]
	var carry, borrow uint64
	// Four words per iteration, as in rotate. Every input word is read
	// before any output word is written, so sum and diff may alias a or b.
	i := 0
	for ; i+4 <= nw; i += 4 {
		a4, b4 := a[i:i+4:i+4], b[i:i+4:i+4]
		x0, x1, x2, x3 := a4[0], a4[1], a4[2], a4[3]
		y0, y1, y2, y3 := b4[0], b4[1], b4[2], b4[3]
		var s0, s1, s2, s3, d0, d1, d2, d3 uint64
		s0, carry = bits.Add64(x0, y0, carry)
		s1, carry = bits.Add64(x1, y1, carry)
		s2, carry = bits.Add64(x2, y2, carry)
		s3, carry = bits.Add64(x3, y3, carry)
		d0, borrow = bits.Sub64(x0, y0, borrow)
		d1, borrow = bits.Sub64(x1, y1, borrow)
		d2, borrow = bits.Sub64(x2, y2, borrow)
		d3, borrow = bits.Sub64(x3, y3, borrow)
		s4, d4 := sum[i:i+4:i+4], diff[i:i+4:i+4]
		s4[0], s4[1], s4[2], s4[3] = s0, s1, s2, s3
		d4[0], d4[1], d4[2], d4[3] = d0, d1, d2, d3
	}
	for ; i < nw; i++ {
		x, y := a[i], b[i]
		var s, d uint64
		s, carry = bits.Add64(x, y, carry)
		d, borrow = bits.Sub64(x, y, borrow)
		sum[i], diff[i] = s, d
	}
	sum[nw], diff[nw] = 0, 0
	// The sum is low + carry*2^M, which is low - carry; the difference is
	// low - borrow*2^M, which is low + borrow.
	if carry != 0 {
		decrement(sum)
	}
	if borrow != 0 {
		increment(diff)
	}
}

// butterflyDIT sets u, v to u+v*2^s and u-v*2^s modulo 2^M+1, in place; with
// swap set the two results are exchanged. tmp is scratch of one element.
func butterflyDIT(u, v, tmp []uint64, s int, swap bool) {
	sum, diff := u, v
	if swap {
		sum, diff = v, u
	}
	if s == 0 {
		addSubTo(sum, diff, u, v)
		return
	}
	rotate(tmp, v, s)
	addSubTo(sum, diff, u, tmp)
}

// butterflyDIF sets u, v to u+v and (u-v)*2^s modulo 2^M+1, in place; with
// negate set the second is (v-u)*2^s instead. tmp is scratch of one element.
func butterflyDIF(u, v, tmp []uint64, s int, negate bool) {
	a, b := u, v
	if negate {
		a, b = v, u
	}
	if s == 0 {
		addSubTo(u, v, a, b)
		return
	}
	addSubTo(u, tmp, a, b)
	rotate(v, tmp, s)
}

// ssaPlan describes one transform-based product: transforms of K = 1<<k
// elements of nw+1 words, operands cut into pieces of lw words, and the
// larger operand cut into chunks of cx pieces.
type ssaPlan struct {
	k, nw, lw, cx int
}

func (p ssaPlan) stride() int { return p.nw + 1 }

// ssaFits returns the plan with the given k and element width nw for
// operands of wx >= wy words, or false if the pieces cannot be covered. The
// pieces are as long as the width allows: a coefficient of the product is a
// sum of at most min(pieces of y, cx) <= K products of two pieces of 64*lw
// bits, which stays below 2^M while 128*lw + k + 1 <= M. The larger operand
// is cut into chunks of cx pieces, so that a chunk's product, ny+cx-1 pieces,
// fits the K elements.
func ssaFits(k, nw, wx, wy int) (ssaPlan, bool) {
	size := 1 << k
	lw := (64*nw - k - 1) / 128
	if lw < 1 {
		return ssaPlan{}, false
	}
	ny := (wy + lw - 1) / lw
	cx := min(size-ny+1, (wx+lw-1)/lw)
	if cx < 1 {
		return ssaPlan{}, false
	}
	return ssaPlan{k: k, nw: nw, lw: lw, cx: cx}, true
}

// ssaStep is the granularity of the element width: M must be a multiple of
// the word size and of K/2, so that the roots of unity are whole shifts.
func ssaStep(k int) int {
	return max(1, (1<<k)/128)
}

// The estimates below are in nanoseconds on the machine the constants were
// fitted on. They only rank methods against each other, and every method is
// exact, so a poor estimate costs time and never correctness.

// ssaButterflyNS is the time of one butterfly on elements of nw words.
func ssaButterflyNS(nw int) float64 { return 2.4*float64(nw) + 18 }

// ssaPointNS is the time of one pointwise product, with the reduction and
// the scaling shift, of elements of nw words.
func ssaPointNS(nw int, square bool) float64 {
	n := float64(nw)
	var mul float64
	if nw <= 40 {
		mul = 0.66 * n * n
	} else {
		mul = 1.1 * 0.66 * 1600 * math.Pow(n/40, 1.585)
	}
	if square {
		mul *= 0.7
	}
	return mul + 2.6*n + 60
}

// Parallel efficiency: a transform shared by several goroutines gains less
// than independent work does, and each synchronized phase costs a start-up
// delay.
const ssaPhaseNS = 70000

func ssaTransformSpeedup(workers int) float64   { return 1 + 0.55*float64(workers-1) }
func ssaIndependentSpeedup(workers int) float64 { return 0.85 * float64(workers) }

// ssaEstimate estimates the time of a plan for operands of wx >= wy words.
func ssaEstimate(p ssaPlan, wx, wy int, square bool, workers int) float64 {
	size := float64(int(1) << p.k)
	stride := float64(p.stride())
	transform := size / 2 * float64(p.k) * ssaButterflyNS(p.nw)
	point := size * ssaPointNS(p.nw, square)
	clearNS := size * stride * 0.15
	pack := float64(min(p.nw, 2*p.lw+1)) * 1.2
	if workers <= 1 {
		if square {
			return 2*transform + point + clearNS + size*pack
		}
		chunks := float64((wx + p.cx*p.lw - 1) / (p.cx * p.lw))
		return transform + clearNS + chunks*(2*transform+point+clearNS+size*pack)
	}
	tSpeed, iSpeed := ssaTransformSpeedup(workers), ssaIndependentSpeedup(workers)
	if square {
		return 2*transform/tSpeed + point/iSpeed + 5*ssaPhaseNS + clearNS + size*pack
	}
	chunks := (wx + p.cx*p.lw - 1) / (p.cx * p.lw)
	total := transform/tSpeed + 2*ssaPhaseNS + clearNS
	if chunks >= workers {
		rounds := float64((chunks + workers - 1) / workers)
		return total + rounds*(2*transform+point+clearNS)/0.9 + float64(chunks)*size*pack
	}
	return total + float64(chunks)*(2*transform/tSpeed+point/iSpeed+5*ssaPhaseNS+clearNS+size*pack)
}

// bigEstimate estimates the time of z.Mul, or of mulChunked when the pair is
// large enough for it to split the work, for operands of wx >= wy words.
func bigEstimate(wx, wy, workers int) float64 {
	n := float64(wy)
	kara := 280000 * math.Pow(n/1200, 1.585)
	if wy < 40 {
		kara = 0.66 * n * n
	}
	serial := float64(wx) / n * kara
	if wx*wy < minChunkedWork || wx < 2*wy || workers <= 1 {
		return serial
	}
	pieces := float64(min(workers, maxWorkers, wx/wy))
	if pieces < 2 {
		return serial
	}
	return serial/(0.9*pieces) + float64(wx+wy)*1.5
}

// bitReverse returns the k low bits of i in reverse order.
func bitReverse(i, k int) int {
	return int(bits.Reverse64(uint64(i)) >> (64 - uint(k)))
}

// ssaBlockLog returns the log2 number of elements whose transform one
// goroutine finishes while they sit in cache.
const ssaBlockBytes = 96 << 10

func ssaBlockLog(k, stride int) int {
	bl := 1
	for bl < k && (2<<bl)*stride*8 <= ssaBlockBytes {
		bl++
	}
	return min(bl, k)
}

// ssaButterflyAt runs the butterfly of the element at position p with the
// element h places on, where j = p mod h. The forward transform is
// decimation in time and multiplies by 2^(j*M/h). The inverse is decimation
// in frequency and multiplies by 2^(-j*M/h) = -2^(M-j*M/h), whose sign is
// taken by exchanging the operands of the difference.
func ssaButterflyAt(a, tmp []uint64, nw, p, h, j int, inverse bool) {
	stride := nw + 1
	m := 64 * nw
	u := a[p*stride : (p+1)*stride]
	v := a[(p+h)*stride : (p+h+1)*stride]
	switch {
	case j == 0 && inverse:
		butterflyDIF(u, v, tmp, 0, false)
	case j == 0:
		butterflyDIT(u, v, tmp, 0, false)
	case inverse:
		butterflyDIF(u, v, tmp, m-j*(m/h), true)
	default:
		butterflyDIT(u, v, tmp, j*(m/h), false)
	}
}

// ssaBlockStage runs the stage with half-size h on the run of block elements
// that starts at element base; h < block.
func ssaBlockStage(a, tmp []uint64, nw, base, block, h int, inverse bool) {
	for i := range block / 2 {
		j := i & (h - 1)
		ssaButterflyAt(a, tmp, nw, base+(i-j)*2+j, h, j, inverse)
	}
}

// ssaGroupStage runs the stage with half-size h >= block on the elements
// whose position is g modulo block: butterfly i of the residue pairs its
// elements at t and t+h/block, counted in steps of block.
func ssaGroupStage(a, tmp []uint64, nw, size, block, g, h int, inverse bool) {
	hh := h / block
	for i := range size / 2 / block {
		jj := i & (hh - 1)
		t := (i-jj)*2 + jj
		ssaButterflyAt(a, tmp, nw, g+t*block, h, g+jj*block, inverse)
	}
}

// ssaFillSlots zeroes the element slots [lo, hi) of a and stores into them the pieces of w they stand for: the transform takes its input in
// bit-reversed order, so slot s holds piece bitReverse(s) of the count pieces
// that start at piece first.
func ssaFillSlots(a []uint64, p ssaPlan, w []big.Word, first, count, lo, hi int) {
	stride := p.stride()
	clear(a[lo*stride : hi*stride])
	for s := lo; s < hi; s++ {
		i := bitReverse(s, p.k)
		if i >= count {
			continue
		}
		from := (first + i) * p.lw
		if from >= len(w) {
			continue
		}
		to := min(from+p.lw, len(w))
		dst := a[s*stride : s*stride+to-from]
		for j := range dst {
			dst[j] = uint64(w[from+j])
		}
	}
}

// ssaMode selects how far ssaConvolve takes the elements it is given.
type ssaMode int

const (
	// ssaForwardOnly leaves the transform of the input.
	ssaForwardOnly ssaMode = iota
	// ssaSquare squares the transform pointwise and transforms back.
	ssaSquare
	// ssaMultiply multiplies the transform pointwise by another transform of
	// the same size and transforms back.
	ssaMultiply
)

// ssaConvolve fills a (K zeroed elements) with fill, transforms it, and, as
// mode says, multiplies it pointwise by fy and divides by K and transforms
// back. The forward transform takes bit-reversed input and gives natural
// order; the inverse takes natural order and gives bit-reversed order, so the
// pointwise product needs no permutation.
//
// The stages with half-size below block finish inside each run of block
// elements, which sit in cache. The other stages only ever combine elements
// whose positions agree modulo block, so each residue is an independent
// transform of K/block elements, and a goroutine takes whole residues. The
// elements of a residue are final after the forward stages, so the pointwise
// product and the first inverse stages run on them while they are still in
// cache. That leaves three synchronization points in all.
func ssaConvolve(a, fy []uint64, p ssaPlan, tm *team, mode ssaMode, fill func(lo, hi int)) {
	size := 1 << p.k
	nw, stride := p.nw, p.stride()
	bl := ssaBlockLog(p.k, stride)
	block := 1 << bl
	blocks := size / block
	tm.run(blocks, func(lo, hi int) {
		tmp := make([]uint64, stride)
		for b := lo; b < hi; b++ {
			fill(b*block, (b+1)*block)
			for h := 1; h < block; h <<= 1 {
				ssaBlockStage(a, tmp, nw, b*block, block, h, false)
			}
		}
	})
	if mode == ssaForwardOnly && blocks == 1 {
		return
	}
	tm.run(block, func(lo, hi int) {
		tmp := make([]uint64, stride)
		var pw *pointwise
		if mode != ssaForwardOnly {
			pw = newPointwise(nw, p.k)
		}
		for g := lo; g < hi; g++ {
			for h := block; h < size; h <<= 1 {
				ssaGroupStage(a, tmp, nw, size, block, g, h, false)
			}
			if mode == ssaForwardOnly {
				continue
			}
			for t := range blocks {
				xi := a[(g+t*block)*stride : (g+t*block+1)*stride]
				yi := xi
				if mode == ssaMultiply {
					yi = fy[(g+t*block)*stride : (g+t*block+1)*stride]
				}
				pw.mul(xi, xi, yi)
			}
			for h := size / 2; h >= block; h >>= 1 {
				ssaGroupStage(a, tmp, nw, size, block, g, h, true)
			}
		}
	})
	if mode == ssaForwardOnly {
		return
	}
	tm.run(blocks, func(lo, hi int) {
		tmp := make([]uint64, stride)
		for b := lo; b < hi; b++ {
			for h := block / 2; h >= 1; h >>= 1 {
				ssaBlockStage(a, tmp, nw, b*block, block, h, true)
			}
		}
	})
}

type pointwise struct {
	nw, k   int
	diff    []uint64
	product []big.Word
}

func newPointwise(nw, k int) *pointwise {
	return &pointwise{
		nw: nw, k: k,
		diff:    make([]uint64, nw+1),
		product: make([]big.Word, 2*nw+8),
	}
}

// mul sets dst to x*y/2^k modulo 2^M+1. The product of the low words is
// lo + hi*2^M, which is lo - hi; dividing by 2^k is multiplying by
// 2^(2M-k) = -2^(M-k), so the difference is taken as hi - lo.
func (pw *pointwise) mul(dst, x, y []uint64) {
	nw := pw.nw
	if x[nw]|y[nw] != 0 {
		v := elemValue(x)
		v.Mul(v, elemValue(y))
		v.Lsh(v, uint(128*nw-pw.k))
		setElem(dst, v)
		return
	}
	var xi, yi, zi big.Int
	xi.SetBits(bigWords(x[:nw]))
	yi.SetBits(bigWords(y[:nw]))
	zi.SetBits(pw.product[:0])
	if &x[0] == &y[0] {
		zi.Mul(&xi, &xi)
	} else {
		zi.Mul(&xi, &yi)
	}
	prod := zi.Bits()
	diff := pw.diff
	var borrow uint64
	for i := range nw {
		var lo, hi uint64
		if i < len(prod) {
			lo = uint64(prod[i])
		}
		if nw+i < len(prod) {
			hi = uint64(prod[nw+i])
		}
		diff[i], borrow = bits.Sub64(hi, lo, borrow)
	}
	diff[nw] = 0
	if borrow != 0 {
		increment(diff)
	}
	rotate(dst, diff, 64*nw-pw.k)
}

// ssaPlanFor picks the plan with the lowest estimated time for operands of
// wx >= wy words, and returns that time. It chooses among exact methods only,
// so the product does not depend on it.
func ssaPlanFor(wx, wy int, square bool, workers int) (ssaPlan, float64) {
	var best ssaPlan
	bestTime := math.Inf(1)
	total := wx + wy
	kLo := max(5, bits.Len(uint(2*total/256)))
	kHi := max(kLo, min(28, bits.Len(uint(2*total/12))+1))
	for k := kLo; k <= kHi; k++ {
		step := ssaStep(k)
		for j := 1; ; {
			nw := j * step
			p, ok := ssaFits(k, nw, wx, wy)
			if ok && square && p.cx*p.lw < wx {
				ok = false
			}
			if ok {
				if t := ssaEstimate(p, wx, wy, square, workers); t < bestTime {
					best, bestTime = p, t
				}
				if p.cx*p.lw >= wx {
					break
				}
			}
			if nw > 1<<12 {
				break
			}
			if j < 8 {
				j++
			} else {
				j += j / 8
			}
		}
	}
	return best, bestTime
}

// ssaProduct multiplies xw by yw (wx >= wy) with the transform plan p. When
// squared is set, yw is xw.
func ssaProduct(xw, yw []big.Word, p ssaPlan, workers int, squared bool) []big.Word {
	size := 1 << p.k
	stride := p.stride()
	wx, wy := len(xw), len(yw)
	ny := (wy + p.lw - 1) / p.lw
	res := make([]big.Word, wx+wy+3*p.lw+8)
	var mu sync.Mutex

	fy := buffers.get(size * stride)
	defer buffers.put(fy)
	fillY := func(lo, hi int) { ssaFillSlots(fy, p, yw, 0, ny, lo, hi) }
	tm := startTeam(workers)
	defer tm.stop()
	if squared {
		ssaConvolve(fy, nil, p, tm, ssaSquare, fillY)
		ssaPack(res, fy, p, 0, ny+ny-1, &mu)
		return res[:wx+wy]
	}
	ssaConvolve(fy, nil, p, tm, ssaForwardOnly, fillY)

	chunkWords := p.cx * p.lw
	chunks := (wx + chunkWords - 1) / chunkWords
	run := func(buf []uint64, i int, tm *team) {
		first := i * p.cx
		count := min(p.cx, (wx+p.lw-1)/p.lw-first)
		ssaConvolve(buf, fy, p, tm, ssaMultiply, func(lo, hi int) {
			ssaFillSlots(buf, p, xw, first, count, lo, hi)
		})
		ssaPack(res, buf, p, first, count+ny-1, &mu)
	}
	if chunks < workers || workers <= 1 {
		buf := buffers.get(size * stride)
		defer buffers.put(buf)
		for i := range chunks {
			run(buf, i, tm)
		}
		return res[:wx+wy]
	}
	// Enough chunks to keep every worker busy: each takes whole chunks, which
	// scale better than the phases of one shared transform.
	tm.stop()
	var next atomic.Int64
	parallelFor(workers, workers, func(lo, hi int) {
		// A goroutine that starts after the chunks are gone takes no buffer.
		var buf []uint64
		for {
			i := int(next.Add(1)) - 1
			if i >= chunks {
				break
			}
			if buf == nil {
				buf = buffers.get(size * stride)
				defer buffers.put(buf)
			}
			run(buf, i, nil)
		}
	})
	return res[:wx+wy]
}

// ssaPack adds the first count coefficients in a (natural order, each below
// 2^M) into res at piece offset first. Concurrent chunks pack under mu.
func ssaPack(res []big.Word, a []uint64, p ssaPlan, first, count int, mu *sync.Mutex) {
	stride := p.stride()
	width := min(p.nw, 2*p.lw+1)
	mu.Lock()
	defer mu.Unlock()
	for j := range count {
		slot := bitReverse(j, p.k)
		c := a[slot*stride : slot*stride+width]
		off := (first + j) * p.lw
		var carry uint64
		dst := res[off : off+width]
		for i, v := range c {
			var sum uint64
			sum, carry = bits.Add64(uint64(dst[i]), v, carry)
			dst[i] = big.Word(sum)
		}
		for k := off + width; carry != 0; k++ {
			var sum uint64
			sum, carry = bits.Add64(uint64(res[k]), 0, carry)
			res[k] = big.Word(sum)
		}
	}
}
