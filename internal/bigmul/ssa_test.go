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
	"math/big"
	"math/bits"
	"math/rand"
	"testing"
)

func ringModulus(nw int) *big.Int {
	m := new(big.Int).Lsh(big.NewInt(1), uint(64*nw))
	return m.Add(m, big.NewInt(1))
}

// ringOperands returns elements that stress the carry and borrow chains.
func ringOperands(r *rand.Rand, nw int) [][]uint64 {
	mk := func(f func(i int) uint64) []uint64 {
		x := make([]uint64, nw+1)
		for i := range nw {
			x[i] = f(i)
		}
		return x
	}
	ones := ^uint64(0)
	out := [][]uint64{
		mk(func(int) uint64 { return 0 }),
		mk(func(i int) uint64 {
			if i == 0 {
				return 1
			}
			return 0
		}),
		mk(func(int) uint64 { return ones }),
		mk(func(i int) uint64 {
			if i == nw-1 {
				return 1 << 63
			}
			return 0
		}),
		mk(func(i int) uint64 {
			if i == 0 {
				return ones
			}
			return 0
		}),
		mk(func(i int) uint64 {
			if i == nw-1 {
				return ones
			}
			return 0
		}),
		mk(func(i int) uint64 { return 0x8000000000000001 }),
	}
	minusOne := make([]uint64, nw+1)
	minusOne[nw] = 1
	out = append(out, minusOne)
	for range 6 {
		out = append(out, mk(func(int) uint64 { return r.Uint64() }))
	}
	return out
}

func TestRingElementOperations(t *testing.T) {
	t.Parallel()
	skipUnlessWords64(t)
	r := rand.New(rand.NewSource(7))
	for _, nw := range []int{1, 2, 3, 5, 16} {
		m := ringModulus(nw)
		ops := ringOperands(r, nw)
		shifts := []int{0, 1, 63, 64, 65, 64*nw - 1, 64*nw - 64, 64*nw - 65, 64 * nw / 2}
		for range 10 {
			shifts = append(shifts, r.Intn(64*nw))
		}
		for _, a := range ops {
			for _, b := range ops {
				for _, s := range shifts {
					if s < 0 || s >= 64*nw {
						continue
					}
					av, bv := elemValue(a), elemValue(b)
					tv := new(big.Int).Lsh(bv, uint(s))
					wantSum := new(big.Int).Add(av, tv)
					wantSum.Mod(wantSum, m)
					wantDiff := new(big.Int).Sub(av, tv)
					wantDiff.Mod(wantDiff, m)
					for _, swap := range []bool{false, true} {
						u := append([]uint64(nil), a...)
						v := append([]uint64(nil), b...)
						tmp := make([]uint64, nw+1)
						butterflyDIT(u, v, tmp, s, swap)
						ws, wd := wantSum, wantDiff
						if swap {
							ws, wd = wd, ws
						}
						if elemValue(u).Cmp(ws) != 0 || elemValue(v).Cmp(wd) != 0 {
							t.Fatalf("nw=%d shift=%d swap=%v a=%x b=%x: butterfly differs", nw, s, swap, a, b)
						}
						u2 := append([]uint64(nil), a...)
						v2 := append([]uint64(nil), b...)
						butterflyDIF(u2, v2, tmp, s, swap)
						wantU := new(big.Int).Add(av, bv)
						wantU.Mod(wantU, m)
						wantV := new(big.Int).Sub(av, bv)
						if swap {
							wantV.Neg(wantV)
						}
						wantV.Lsh(wantV, uint(s))
						wantV.Mod(wantV, m)
						if elemValue(u2).Cmp(wantU) != 0 || elemValue(v2).Cmp(wantV) != 0 {
							t.Fatalf("nw=%d shift=%d negate=%v a=%x b=%x: DIF butterfly differs", nw, s, swap, a, b)
						}
						if u[nw] > 1 || v[nw] > 1 || (u[nw] == 1 && elemValue(u).Cmp(new(big.Int).Lsh(big.NewInt(1), uint(64*nw))) != 0) {
							t.Fatalf("nw=%d: result not in canonical form", nw)
						}
					}
				}
			}
		}
	}
}

// The pointwise product divides by K as well; operands of the overflow word
// take its slow path.
func TestPointwiseProductDividesByTransformSize(t *testing.T) {
	t.Parallel()
	skipUnlessWords64(t)
	r := rand.New(rand.NewSource(19))
	for _, nw := range []int{1, 2, 5, 12} {
		m := ringModulus(nw)
		ops := ringOperands(r, nw)
		for _, k := range []int{3, 7, 11} {
			pw := newPointwise(nw, k)
			scale := new(big.Int).Lsh(big.NewInt(1), uint(k))
			for _, x := range ops {
				for _, y := range ops {
					dst := make([]uint64, nw+1)
					pw.mul(dst, x, y)
					got := new(big.Int).Mul(elemValue(dst), scale)
					got.Mod(got, m)
					want := new(big.Int).Mul(elemValue(x), elemValue(y))
					want.Mod(want, m)
					if got.Cmp(want) != 0 {
						t.Fatalf("nw=%d k=%d x=%x y=%x: result times 2^k is not x*y", nw, k, x, y)
					}
				}
			}
		}
	}
}

func ssaTestProduct(t *testing.T, x, y *big.Int, p ssaPlan, workers int, square bool) *big.Int {
	t.Helper()
	xw, yw := x.Bits(), y.Bits()
	if len(xw) < len(yw) {
		xw, yw = yw, xw
	}
	return new(big.Int).SetBits(ssaProduct(xw, yw, p, workers, square))
}

// ssaPlanIsValid checks the arithmetic conditions that make a plan exact,
// without running it: the pieces cover both operands, one chunk's
// convolution fits the transform, no coefficient can reach the modulus, and
// every root of unity is a whole shift.
func ssaPlanIsValid(p ssaPlan, wx, wy int) bool {
	size := 1 << p.k
	ny := (wy + p.lw - 1) / p.lw
	chunkPieces := min(p.cx, (wx+p.lw-1)/p.lw)
	coefficientBits := 128*p.lw + bits.Len(uint(min(ny, chunkPieces)))
	return p.lw >= 1 &&
		p.cx >= 1 &&
		ny+chunkPieces-1 <= size &&
		coefficientBits <= 64*p.nw &&
		(64*p.nw*2)%size == 0
}

func TestSSAPlansAreValid(t *testing.T) {
	t.Parallel()
	shapes := [][2]int{
		{1, 1},
		{3, 2},
		{40, 40},
		{300, 90},
		{1000, 1000},
		{2875, 51746},
		{4097, 4097},
		{5750, 45996},
		{45996, 45996},
		{56058, 360},
		{56597, 12},
		{200000, 3000},
		{1 << 20, 1 << 20},
	}
	for _, shape := range shapes {
		for _, workers := range []int{1, 2, 4, 8} {
			for _, square := range []bool{false, true} {
				wx, wy := shape[0], shape[1]
				if square {
					wy = wx
				}
				p, estimate := ssaPlanFor(wx, wy, square, workers)
				if !ssaPlanIsValid(p, wx, wy) {
					t.Fatalf("plan %+v for %dx%d words square=%v workers=%d is not exact", p, wx, wy, square, workers)
				}
				if square && p.cx*p.lw < wx {
					t.Fatalf("square plan %+v for %d words does not cover the operand in one chunk", p, wx)
				}
				if estimate <= 0 {
					t.Fatalf("plan %+v for %dx%d words has estimate %v", p, wx, wy, estimate)
				}
			}
		}
	}
}

func TestSSAProductMatchesBigInt(t *testing.T) {
	t.Parallel()
	skipUnlessWords64(t)
	r := rand.New(rand.NewSource(11))
	shapes := [][2]int{
		{3, 3},
		{17, 5},
		{100, 100},
		{257, 31},
		{1000, 1000},
		{5000, 80},
		{4096, 4096},
		{9000, 1500},
		{1, 40},
		{30000, 7000},
	}
	for _, shape := range shapes {
		wx, wy := shape[0], shape[1]
		x := randomBits(r, wx*64-r.Intn(64))
		y := randomBits(r, wy*64-r.Intn(64))
		want := new(big.Int).Mul(x, y)
		wantSquare := new(big.Int).Mul(x, x)
		var first *big.Int
		for _, workers := range []int{1, 2, 3, 4, 8} {
			p, _ := ssaPlanFor(max(wx, wy), min(wx, wy), false, workers)
			got := ssaTestProduct(t, x, y, p, workers, false)
			if got.Cmp(want) != 0 {
				t.Fatalf("%dx%d words workers=%d plan=%+v: product differs", wx, wy, workers, p)
			}
			if first == nil {
				first = got
			} else if got.Cmp(first) != 0 {
				t.Fatalf("%dx%d words: product depends on workers", wx, wy)
			}
			ps, _ := ssaPlanFor(wx, wx, true, workers)
			if ssaTestProduct(t, x, x, ps, workers, true).Cmp(wantSquare) != 0 {
				t.Fatalf("%d words squared workers=%d plan=%+v: differs", wx, workers, ps)
			}
		}
	}
}

// Plans whose transforms are larger than one cached block run the later
// stages by residue; plans with several chunks run the chunks in turn or on
// separate goroutines.
func TestSSAGroupedAndChunkedPlans(t *testing.T) {
	t.Parallel()
	skipUnlessWords64(t)
	r := rand.New(rand.NewSource(13))
	for _, c := range []struct{ k, nw, wx, wy int }{
		{9, 96, 9000, 8000},
		{10, 96, 20000, 18000},
		{8, 160, 6000, 5000},
		{8, 48, 20000, 1500},
		{7, 40, 12000, 600},
		{6, 24, 9000, 100},
	} {
		p, ok := ssaFits(c.k, c.nw, c.wx, c.wy)
		if !ok || !ssaPlanIsValid(p, c.wx, c.wy) {
			t.Fatalf("plan %+v is not valid", c)
		}
		chunks := (c.wx + p.cx*p.lw - 1) / (p.cx * p.lw)
		grouped := ssaBlockLog(p.k, p.stride()) < p.k
		if !grouped && chunks == 1 {
			t.Fatalf("plan %+v exercises neither grouped stages nor chunks", c)
		}
		x := randomBits(r, c.wx*64)
		y := randomBits(r, c.wy*64)
		want := new(big.Int).Mul(x, y)
		for _, workers := range []int{1, 2, chunks, chunks + 1, 8} {
			if ssaTestProduct(t, x, y, p, workers, false).Cmp(want) != 0 {
				t.Fatalf("plan %+v (%d chunks) workers=%d: product differs", p, chunks, workers)
			}
		}
	}
}

// Operands of few set bits put powers of two into the transform, which make
// ring elements land on 2^M, the one value with an overflow word.
func TestSSAProductSparseOperands(t *testing.T) {
	t.Parallel()
	skipUnlessWords64(t)
	r := rand.New(rand.NewSource(17))
	sparse := func(bitCount, ones int) *big.Int {
		x := new(big.Int)
		for range ones {
			x.SetBit(x, r.Intn(bitCount), 1)
		}
		return x.SetBit(x, bitCount-1, 1)
	}
	for _, words := range []int{40, 200, 1500} {
		for _, ones := range []int{1, 2, 3, 8} {
			x := sparse(words*64, ones)
			y := sparse(words*64-100, ones)
			want := new(big.Int).Mul(x, y)
			for _, workers := range []int{1, 4} {
				p, _ := ssaPlanFor(len(x.Bits()), len(y.Bits()), false, workers)
				if ssaTestProduct(t, x, y, p, workers, false).Cmp(want) != 0 {
					t.Fatalf("%d words %d bits set workers=%d: product differs", words, ones, workers)
				}
			}
		}
	}
}

// The largest coefficient of a convolution is reached when every piece is at
// its maximum, which an operand of all one bits is.
func TestSSAProductAllOnes(t *testing.T) {
	t.Parallel()
	skipUnlessWords64(t)
	for _, shape := range [][2]int{{500, 500}, {3000, 700}, {12000, 12000}} {
		x, y := allOnes(shape[0]*64), allOnes(shape[1]*64)
		want := new(big.Int).Mul(x, y)
		p, _ := ssaPlanFor(shape[0], shape[1], false, 4)
		if ssaTestProduct(t, x, y, p, 4, false).Cmp(want) != 0 {
			t.Fatalf("%dx%d words of ones: product differs", shape[0], shape[1])
		}
	}
}
