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
	"fmt"
	"math"
	"math/big"
	mrand "math/rand"
	"sync"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// shapedInteger returns an integer of exactly bitLen bits whose digits take
// one of the forms that stress a leading-digit approximation.
func shapedInteger(r *mrand.Rand, bitLen int) *big.Int {
	one := big.NewInt(1)
	top := new(big.Int).Lsh(one, uint(bitLen-1))
	var x *big.Int
	kind := r.Intn(8)
	if bitLen < 200 && kind == 4 {
		kind = 0
	}
	switch kind {
	case 0: // random
		x = new(big.Int).Rand(r, top)
		x.Or(x, top)
	case 1: // all ones
		x = new(big.Int).Sub(new(big.Int).Lsh(one, uint(bitLen)), one)
	case 2: // power of two
		x = top
	case 3: // power of two plus one
		x = new(big.Int).Add(top, one)
	case 4: // leading ones, random tail
		x = new(big.Int).Rand(r, top)
		ones := new(big.Int).Sub(new(big.Int).Lsh(one, 140), one)
		x.Or(x, ones.Lsh(ones, uint(bitLen-140)))
	case 5: // random with trailing zeros
		zeros := r.Intn(max(1, min(300, bitLen-1)))
		x = plainInteger(r, bitLen-zeros)
		x.Lsh(x, uint(zeros))
	case 6: // top bit and a small tail
		x = new(big.Int).Add(top, big.NewInt(int64(r.Intn(5))))
	default: // just below a power of two
		x = new(big.Int).Sub(new(big.Int).Lsh(one, uint(bitLen)), big.NewInt(int64(1+r.Intn(1000))))
	}
	if x.BitLen() != bitLen {
		x.Rsh(x, uint(max(0, x.BitLen()-bitLen)))
		x.SetBit(x, bitLen-1, 1)
	}
	if r.Intn(2) == 0 {
		x.Neg(x)
	}
	return x
}

// plainInteger returns a random positive integer of exactly bitLen bits.
func plainInteger(r *mrand.Rand, bitLen int) *big.Int {
	top := new(big.Int).Lsh(big.NewInt(1), uint(bitLen-1))
	x := new(big.Int).Rand(r, top)
	return x.Or(x, top)
}

// operandBitLens are sizes at and around the thresholds the approximation and
// the cost model care about: the deferral threshold, multiples of 64 and of
// the approximation width, and one large size.
var operandBitLens = []int{
	deferMinBits, deferMinBits + 1, deferMinBits + 63, deferMinBits + 64,
	deferMinBits + 65, 8193 + 127, 9000, 9984, 9985, 12345, 16384, 16385,
	approxBits * 100, approxBits*100 + 1, 20000, 40001, 65536, 65537,
}

func deferredOf(tb testing.TB, a, b *big.Int) *deferredInteger {
	tb.Helper()
	d := newDeferredProduct(integerOperand{value: a}, integerOperand{value: b})
	if d == nil {
		tb.Fatalf("product of %d and %d bits was not deferred", a.BitLen(), b.BitLen())
	}
	return d
}

func checkDeferredMatches(tb testing.TB, d *deferredInteger, want *big.Int) {
	tb.Helper()
	if d.bitLen != want.BitLen() {
		tb.Fatalf("bit length = %d, want %d", d.bitLen, want.BitLen())
	}
	if d.neg != (want.Sign() < 0) {
		tb.Fatalf("negative = %v, want %v", d.neg, want.Sign() < 0)
	}
	wantInteger := &syn.Integer{}
	wantInteger.SetInner(want)
	if d.exMem != wantInteger.ExMemWords() {
		tb.Fatalf("exMem = %d, want %d", d.exMem, wantInteger.ExMemWords())
	}
}

// TestDeferredProductSizeMatchesBigInt checks the sign, bit length and cost
// size of a deferred product against math/big for operands of every shape,
// including products whose bit length is the sum of the operands' or one less.
func TestDeferredProductSizeMatchesBigInt(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(1))
	var deferred, declined, sumLen, sumLenMinusOne int
	for range 6000 {
		la := operandBitLens[r.Intn(len(operandBitLens))]
		lb := operandBitLens[r.Intn(len(operandBitLens))]
		a, b := shapedInteger(r, la), shapedInteger(r, lb)
		want := new(big.Int).Mul(a, b)
		d := newDeferredProduct(integerOperand{value: a}, integerOperand{value: b})
		if d == nil {
			declined++
			continue
		}
		deferred++
		checkDeferredMatches(t, d, want)
		if d.bitLen == la+lb {
			sumLen++
		} else if d.bitLen == la+lb-1 {
			sumLenMinusOne++
		} else {
			t.Fatalf("bit length %d is neither %d nor %d", d.bitLen, la+lb, la+lb-1)
		}
	}
	// Most operand pairs are determined; both outcomes of the sum-length
	// ambiguity must be exercised and declined pairs must be the exception.
	if sumLen < 500 || sumLenMinusOne < 500 {
		t.Fatalf("outcomes la+lb: %d, la+lb-1: %d", sumLen, sumLenMinusOne)
	}
	if declined > deferred/2 {
		t.Fatalf("declined %d of %d", declined, declined+deferred)
	}
}

// TestDeferredProductSizeChained checks the bit length of products of
// products, where the bounds widen at every level, against the eager value.
func TestDeferredProductSizeChained(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(2))
	for range 300 {
		acc := integerOperand{value: shapedInteger(r, operandBitLens[r.Intn(len(operandBitLens))])}
		want := new(big.Int).Set(acc.value)
		for range 1 + r.Intn(8) {
			other := shapedInteger(r, operandBitLens[r.Intn(len(operandBitLens))])
			if r.Intn(3) == 0 {
				other = shapedInteger(r, 1+r.Intn(200))
			}
			operand := integerOperand{value: other}
			next := newDeferredProduct(acc, operand)
			product := new(big.Int).Mul(want, other)
			if r.Intn(2) == 0 {
				next = newDeferredProduct(operand, acc)
			}
			if next == nil {
				break
			}
			want = product
			checkDeferredMatches(t, next, want)
			acc = integerOperand{def: next}
		}
		if acc.def != nil {
			got := acc.def.force().Constant.(*syn.Integer).Inner
			if got.Cmp(want) != 0 {
				t.Fatal("forced product differs from math/big")
			}
		}
	}
}

// TestDeferredPowerOfTwoStaysExact checks that products of powers of two keep
// exact bounds however deep the chain, so they are never declined.
func TestDeferredPowerOfTwoStaysExact(t *testing.T) {
	t.Parallel()
	acc := integerOperand{value: new(big.Int).Lsh(big.NewInt(1), deferMinBits)}
	exp := deferMinBits
	for i := range deferMaxDepth {
		d := newDeferredProduct(acc, acc)
		if d == nil {
			t.Fatalf("square %d of a power of two was declined", i)
		}
		exp *= 2
		if d.bitLen != exp+1 || d.neg {
			t.Fatalf("square %d: bit length %d, want %d", i, d.bitLen, exp+1)
		}
		acc = integerOperand{def: d}
		if exp > 1<<40 {
			break
		}
	}
}

// TestDeferredProductDeclines covers the products that are computed.
func TestDeferredProductDeclines(t *testing.T) {
	t.Parallel()
	big8192 := new(big.Int).Lsh(big.NewInt(3), deferMinBits-2)
	small := new(big.Int).Lsh(big.NewInt(3), deferMinBits-3)
	if big8192.BitLen() != deferMinBits || small.BitLen() != deferMinBits-1 {
		t.Fatalf("setup: %d and %d bits", big8192.BitLen(), small.BitLen())
	}
	zero := new(big.Int)
	d := deferredOf(t, big8192, big8192)
	for name, tc := range map[string]struct{ a, b integerOperand }{
		"below the threshold":  {integerOperand{value: big8192}, integerOperand{value: small}},
		"small operands":       {integerOperand{value: big.NewInt(7)}, integerOperand{value: big.NewInt(9)}},
		"zero":                 {integerOperand{value: big8192}, integerOperand{value: zero}},
		"zero with a deferred": {integerOperand{def: d}, integerOperand{value: zero}},
		// 2^9000-1 times 2^9000 is 2^18000-2^9000 of 18000 bits, though the
		// leading digits allow 18001 as well.
		"ambiguous length": {integerOperand{value: allOnes(9000)}, integerOperand{value: new(big.Int).Lsh(big.NewInt(1), 9000)}},
	} {
		if got := newDeferredProduct(tc.a, tc.b); got != nil {
			t.Errorf("%s: product was deferred", name)
		}
	}
	// The operand lengths settle a product of all-ones operands.
	ones := allOnes(9000)
	checkDeferredMatches(t, deferredOf(t, ones, ones), new(big.Int).Mul(ones, ones))
	// A deferred operand makes a small partner worth deferring.
	if newDeferredProduct(integerOperand{def: d}, integerOperand{value: big.NewInt(-5)}) == nil {
		t.Error("deferred times small was computed")
	}
}

func allOnes(bitLen int) *big.Int {
	return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(bitLen)), big.NewInt(1))
}

// TestDeferredProductBounds checks the bounds on the chain and on the memory a
// product keeps alive.
func TestDeferredProductBounds(t *testing.T) {
	t.Parallel()
	x := plainInteger(mrand.New(mrand.NewSource(3)), 9000)
	acc := integerOperand{def: deferredOf(t, x, x)}
	two := integerOperand{value: big.NewInt(2)}
	depth := 1
	for {
		next := newDeferredProduct(acc, two)
		if next == nil {
			break
		}
		depth++
		acc = integerOperand{def: next}
		if depth > deferMaxDepth+1 {
			t.Fatal("chain of deferred products is unbounded")
		}
	}
	if depth != deferMaxDepth {
		t.Fatalf("chain depth = %d, want %d", depth, deferMaxDepth)
	}

	// Operands whose digits exceed the budget are multiplied, not kept.
	words := deferMaxHeldWords/2 + 1
	huge := new(big.Int).Lsh(big.NewInt(1), uint(words*64-1))
	hugeToo := new(big.Int).Set(huge)
	if got := newDeferredProduct(integerOperand{value: huge}, integerOperand{value: hugeToo}); got != nil {
		t.Fatal("product holding more than the budget was deferred")
	}
	words = deferMaxHeldWords / 2
	fit := new(big.Int).Lsh(big.NewInt(1), uint(words*64-1))
	fitToo := new(big.Int).Set(fit)
	if got := newDeferredProduct(integerOperand{value: fit}, integerOperand{value: fitToo}); got == nil {
		t.Fatal("product holding exactly the budget was computed")
	}
}

// TestDeferredProductLengthDoesNotOverflow squares a deferred product until it
// is declined. Each square doubles the bit length, so without a bound the
// length overflows int long before the chain reaches its depth limit. Every
// product that is deferred must have the length an exact square has.
func TestDeferredProductLengthDoesNotOverflow(t *testing.T) {
	t.Parallel()
	acc := integerOperand{value: new(big.Int).Lsh(big.NewInt(1), deferMinBits-1)}
	for i := range deferMaxDepth {
		d := newDeferredProduct(acc, acc)
		if d == nil {
			return
		}
		want := 2*acc.bitLen() - 1
		if acc.bitLen() > math.MaxInt/2 || d.bitLen != want || d.exMem != integerWords(want) {
			t.Fatalf("square %d of %d bits: bit length %d, exMem %d",
				i, acc.bitLen(), d.bitLen, d.exMem)
		}
		acc = integerOperand{def: d}
	}
}

// TestDeferredProductForce checks that forcing returns the eager product once,
// releases the operands and computes nothing before it is asked for.
func TestDeferredProductForce(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(4))
	a, b, c := plainInteger(r, 9001), plainInteger(r, 12000), plainInteger(r, 9100)
	inner := deferredOf(t, a, b)
	outer := newDeferredProduct(integerOperand{def: inner}, integerOperand{value: c})
	if outer == nil {
		t.Fatal("chained product was computed")
	}
	if inner.result.Load() != nil || outer.result.Load() != nil {
		t.Fatal("a product was computed when it was built")
	}
	want := new(big.Int).Mul(new(big.Int).Mul(a, b), c)
	checkDeferredMatches(t, outer, want)
	if inner.result.Load() != nil || outer.result.Load() != nil {
		t.Fatal("reading the size computed a product")
	}
	first := outer.force()
	if got := first.Constant.(*syn.Integer).Inner; got.Cmp(want) != 0 {
		t.Fatal("forced product differs from math/big")
	}
	if outer.force() != first {
		t.Fatal("forcing again returned another constant")
	}
	if outer.a != (integerOperand{}) || outer.b != (integerOperand{}) {
		t.Fatal("a computed product still holds its operands")
	}
	if inner.result.Load() == nil {
		t.Fatal("forcing did not compute the operand")
	}
}

// TestDeferredProductForceConcurrently forces one shared product from many
// goroutines; under the race detector it also checks for unsynchronised access.
func TestDeferredProductForceConcurrently(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(5))
	a, b, c := plainInteger(r, 20000), plainInteger(r, 20001), plainInteger(r, 9000)
	inner := deferredOf(t, a, b)
	outer := newDeferredProduct(integerOperand{def: inner}, integerOperand{value: c})
	if outer == nil {
		t.Fatal("product was computed")
	}
	want := new(big.Int).Mul(new(big.Int).Mul(a, b), c)
	const workers = 16
	results := make([]*Constant, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if i%2 == 0 {
				results[i] = outer.force()
			} else {
				results[i] = inner.force()
				results[i] = outer.force()
			}
		}()
	}
	close(start)
	wg.Wait()
	for i, got := range results {
		if got != results[0] {
			t.Fatalf("worker %d got another constant", i)
		}
	}
	if results[0].Constant.(*syn.Integer).Inner.Cmp(want) != 0 {
		t.Fatal("forced product differs from math/big")
	}
}

// TestCompareIntegersMatchesBigInt checks every ordering decided from sign and
// bit length against Cmp, and that equal signs and lengths are left to the
// digits.
func TestCompareIntegersMatchesBigInt(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(6))
	var decided, undecided int
	for range 4000 {
		a, b := shapedInteger(r, 9000+r.Intn(80)), shapedInteger(r, 9000+r.Intn(80))
		switch r.Intn(6) {
		case 0:
			b = new(big.Int)
		case 1:
			b = big.NewInt(int64(r.Intn(3)) - 1)
		case 2:
			b = new(big.Int).Set(a)
		}
		got, ok := compareIntegers(integerOperand{value: a}, integerOperand{value: b})
		want := a.Cmp(b)
		if !ok {
			undecided++
			if a.Sign() == b.Sign() && a.BitLen() != b.BitLen() {
				t.Fatalf("not decided though the signs and lengths differ")
			}
			continue
		}
		decided++
		if got != want {
			t.Fatalf("compare = %d, want %d (%d and %d bits)", got, want, a.BitLen(), b.BitLen())
		}
	}
	if decided < 500 || undecided < 500 {
		t.Fatalf("decided %d, undecided %d", decided, undecided)
	}
	d := deferredOf(t, plainInteger(r, 9000), plainInteger(r, 9000))
	zero := integerOperand{value: new(big.Int)}
	got, ok := compareIntegers(integerOperand{def: d}, zero)
	if !ok || got != d.sign() {
		t.Fatalf("compare with zero = %d, %v", got, ok)
	}
	if d.result.Load() != nil {
		t.Fatal("comparing with zero computed the product")
	}
}

// TestDeferredInSignedBitRange checks the range test against the eager one at
// and around the bound, where only a negative power of two is in range.
func TestDeferredInSignedBitRange(t *testing.T) {
	t.Parallel()
	one := big.NewInt(1)
	half := deferMinBits
	pow := func(n int) *big.Int { return new(big.Int).Lsh(one, uint(n)) }
	const n = 2 * deferMinBits
	cases := map[string][2]*big.Int{
		"2^n":                       {pow(half), pow(half)},
		"-2^n":                      {new(big.Int).Neg(pow(half)), pow(half)},
		"-2^n minus 2^half":         {new(big.Int).Neg(pow(half)), new(big.Int).Add(pow(half), pow(half-1))},
		"-(2^n-2^(n-half)) shorter": {new(big.Int).Neg(pow(half - 1)), pow(half)},
		"above":                     {pow(half + 3), pow(half)},
		"-above":                    {new(big.Int).Neg(pow(half + 3)), pow(half)},
		"2^n-1 shape":               {allOnes(half), allOnes(half + 1)},
	}
	for name, ops := range cases {
		a, b := ops[0], ops[1]
		want := new(big.Int).Mul(a, b)
		d := newDeferredProduct(integerOperand{value: a}, integerOperand{value: b})
		if d == nil {
			continue
		}
		for _, bound := range []int{n - 1, n, n + 1, n + 2} {
			if got, eager := d.inSignedBitRange(bound), inSignedBitRange(want, bound); got != eager {
				t.Fatalf("%s: bound %d: deferred %v, eager %v", name, bound, got, eager)
			}
		}
	}
	// The exact boundary values must be reached, not skipped as declined.
	a, b := new(big.Int).Neg(pow(half)), pow(half)
	d := deferredOf(t, a, b)
	if !d.inSignedBitRange(n) || d.inSignedBitRange(n-1) {
		t.Fatal("-2^n is in range of n bits and not of n-1")
	}
	if p := deferredOf(t, pow(half), pow(half)); p.inSignedBitRange(n) {
		t.Fatal("2^n is not in range of n bits")
	}
}

// TestDeferredBuiltinArgsMatchComputed applies every builtin to a deferred
// integer in each argument position, through the machine's fast paths and
// through the builtin function, and requires the same value, error and cost
// as when the argument is the computed constant. No builtin may observe an
// uncomputed product. The fast paths are entered as the stack machine enters
// them, with each argument passed through forceDeferredArgument.
func TestDeferredBuiltinArgsMatchComputed(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(7))
	x, y := plainInteger(r, 9000), plainInteger(r, 9100)
	product := new(big.Int).Mul(x, y)
	fillers := []func() Value[syn.DeBruijn]{
		func() Value[syn.DeBruijn] { return int64Constant(3) },
		func() Value[syn.DeBruijn] { return int64Constant(0) },
		func() Value[syn.DeBruijn] { return &Constant{&syn.ByteString{Inner: []byte{1, 2, 3}}} },
		func() Value[syn.DeBruijn] { return boolConstant(true) },
		func() Value[syn.DeBruijn] { return &Constant{&syn.Integer{Inner: new(big.Int).Set(x)}} },
	}
	newDeferred := func() Value[syn.DeBruijn] { return deferredOf(t, x, y) }
	computed := func() Value[syn.DeBruijn] {
		i := &syn.Integer{}
		i.SetInner(new(big.Int).Set(product))
		return &Constant{i}
	}
	outcome := func(fn builtin.DefaultFunction, args []Value[syn.DeBruijn], fast bool) string {
		m := newTestMachine()
		m.ExBudget = ExBudget{Cpu: 1 << 60, Mem: 1 << 60}
		// The machine that built a deferred product has noted it; this one
		// is handed the product, so it is told the same.
		m.largeSeen = true
		var (
			value Value[syn.DeBruijn]
			err   error
		)
		if fast {
			// The stack machine hands a builtin its arguments through
			// forceDeferredArgument as each is applied.
			args = append([]Value[syn.DeBruijn](nil), args...)
			for i := range args {
				args[i] = forceDeferredArgument[syn.DeBruijn](fn, args[i])
			}
		}
		if fast && len(args) == 1 {
			value, _, err = m.evalUnaryBuiltinFast(fn, args[0])
		} else if fast && len(args) == 2 {
			value, _, err = m.evalBinaryBuiltinFast(fn, args[0], args[1])
		} else if fast && len(args) == 3 {
			value, _, err = m.evalTernaryBuiltinFast(fn, args[0], args[1], args[2])
		} else {
			b := newTestBuiltin(fn)
			for _, arg := range args {
				b = b.ApplyArg(arg)
			}
			value, err = m.evalBuiltinApp(b)
		}
		if err != nil {
			return fmt.Sprintf("error %v cpu %d mem %d", err, m.ExBudget.Cpu, m.ExBudget.Mem)
		}
		if value == nil {
			return fmt.Sprintf("handled nothing cpu %d mem %d", m.ExBudget.Cpu, m.ExBudget.Mem)
		}
		if _, ok := value.(*deferredInteger); ok && fn != builtin.MultiplyInteger {
			return "ESCAPED"
		}
		term, err := dischargeValueContext[syn.DeBruijn](t.Context(), false, value)
		if err != nil {
			return fmt.Sprintf("discharge error %v", err)
		}
		return fmt.Sprintf("%s cpu %d mem %d", syn.PrettyTerm[syn.DeBruijn](term), m.ExBudget.Cpu, m.ExBudget.Mem)
	}
	tested := 0
	for fn := builtin.DefaultFunction(0); fn < builtin.TotalBuiltinCount; fn++ {
		arity := int(newTestMachine().builtinArity(fn))
		if arity == 0 || arity > 6 {
			continue
		}
		for pos := range arity {
			for _, fill := range fillers {
				mk := func(first func() Value[syn.DeBruijn]) []Value[syn.DeBruijn] {
					args := make([]Value[syn.DeBruijn], arity)
					for i := range args {
						args[i] = fill()
					}
					args[pos] = first()
					return args
				}
				for _, fast := range []bool{false, true} {
					if fast && arity > 3 {
						continue
					}
					want := outcome(fn, mk(computed), fast)
					got := outcome(fn, mk(newDeferred), fast)
					if fn == builtin.MultiplyInteger && !fast {
						// The function form returns the product itself.
						if got != want {
							t.Errorf("%v pos %d: %s != %s", fn, pos, got, want)
						}
						tested++
						continue
					}
					if got != want {
						t.Errorf("%v pos %d fast=%v:\n deferred: %.200s\n computed: %.200s", fn, pos, fast, got, want)
					}
					tested++
				}
			}
		}
	}
	if tested < 1000 {
		t.Fatalf("tested %d applications", tested)
	}
}

// TestFastMultiplyDefersAndComparisonDoesNotForce checks the machine's
// integer builtins: a large product is deferred, a sign test and an ordering
// decided by size leave it uncomputed, and anything else computes it.
func TestFastMultiplyDefersAndComparisonDoesNotForce(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(8))
	x, y := plainInteger(r, 9000), plainInteger(r, 9100)
	cx, cy := &Constant{&syn.Integer{Inner: x}}, &Constant{&syn.Integer{Inner: y}}
	m := newTestMachine()
	m.ExBudget = ExBudget{Cpu: 1 << 60, Mem: 1 << 60}
	product, handled, err := m.evalBinaryBuiltinFast(builtin.MultiplyInteger, cx, cy)
	if err != nil || !handled {
		t.Fatalf("multiply: handled %v, error %v", handled, err)
	}
	d, ok := product.(*deferredInteger)
	if !ok {
		t.Fatalf("product is %T, want a deferred integer", product)
	}
	zero := int64Constant(0)
	want := new(big.Int).Mul(x, y)
	for fn, expect := range map[builtin.DefaultFunction]bool{
		builtin.LessThanInteger:       want.Sign() < 0,
		builtin.LessThanEqualsInteger: want.Sign() <= 0,
		builtin.EqualsInteger:         false,
	} {
		got, _, err := m.evalBinaryBuiltinFast(fn, d, zero)
		if err != nil || got != Value[syn.DeBruijn](boolConstant(expect)) {
			t.Fatalf("%v: %v, %v; want %v", fn, got, err, expect)
		}
		got, _, err = m.evalBinaryBuiltinFast(fn, zero, d)
		wantReverse := map[builtin.DefaultFunction]bool{
			builtin.LessThanInteger:       want.Sign() > 0,
			builtin.LessThanEqualsInteger: want.Sign() >= 0,
			builtin.EqualsInteger:         false,
		}[fn]
		if err != nil || got != Value[syn.DeBruijn](boolConstant(wantReverse)) {
			t.Fatalf("%v reversed: %v, %v; want %v", fn, got, err, wantReverse)
		}
	}
	// An integer of another size is ordered by size.
	got, _, err := m.evalBinaryBuiltinFast(builtin.LessThanInteger, d, cx)
	if err != nil || got != Value[syn.DeBruijn](boolConstant(want.Cmp(x) < 0)) {
		t.Fatalf("compare with a shorter integer: %v, %v", got, err)
	}
	if d.result.Load() != nil {
		t.Fatal("sign and size comparisons computed the product")
	}
	// The sum is not decided by size, so it computes the product.
	sum, _, err := m.evalBinaryBuiltinFast(builtin.AddInteger, d, int64Constant(1))
	if err != nil {
		t.Fatal(err)
	}
	if d.result.Load() == nil {
		t.Fatal("addition did not compute the product")
	}
	if got := sum.(*Constant).Constant.(*syn.Integer).Inner; got.Cmp(new(big.Int).Add(want, big.NewInt(1))) != 0 {
		t.Fatal("sum differs from math/big")
	}
}

// TestDeferredBoundedArgumentMatchesComputed checks the bound on integer
// arguments, which a product is subject to once it is an argument, at and
// around 2^262143 for every sign, against the check of the computed integer.
func TestDeferredBoundedArgumentMatchesComputed(t *testing.T) {
	t.Parallel()
	m := NewMachine[syn.DeBruijn](
		lang.LanguageVersionV3,
		vanRossemProtoMajorVersion,
		NewDefaultEvalContext(
			lang.LanguageVersionV3,
			ProtoVersion{Major: vanRossemProtoMajorVersion},
		),
	)
	if m.boundedArgsFor(builtin.AddInteger).integers == 0 {
		t.Fatal("setup: integer arguments are not bounded")
	}
	one := big.NewInt(1)
	pow := func(n int) *big.Int { return new(big.Int).Lsh(one, uint(n)) }
	// Operands of 2^k-1 and 2^k+1 shape so that products straddle the bound
	// in both directions, and exact powers for the boundary integers.
	var operands []*big.Int
	for _, n := range []int{131070, 131071, 131072, 131073} {
		operands = append(operands, pow(n), new(big.Int).Sub(pow(n), one), new(big.Int).Add(pow(n), one))
	}
	checked, bounded := 0, 0
	for _, a := range operands {
		for _, b := range operands {
			for _, signs := range [][2]int{{1, 1}, {-1, 1}} {
				x := new(big.Int).Mul(a, big.NewInt(int64(signs[0])))
				y := new(big.Int).Mul(b, big.NewInt(int64(signs[1])))
				d := newDeferredProduct(integerOperand{value: x}, integerOperand{value: y})
				if d == nil {
					continue
				}
				product := new(big.Int).Mul(x, y)
				computed := &syn.Integer{}
				computed.SetInner(product)
				for _, fn := range []builtin.DefaultFunction{builtin.AddInteger, builtin.LessThanInteger} {
					for pos := range 2 {
						args := [2]Value[syn.DeBruijn]{int64Constant(1), int64Constant(1)}
						want := args
						args[pos], want[pos] = d, &Constant{computed}
						gotErr := m.checkBoundedArgs2(fn, args[0], args[1])
						wantErr := m.checkBoundedArgs2(fn, want[0], want[1])
						if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) {
							t.Fatalf("%v pos %d (%d bits): deferred %v, computed %v", fn, pos, product.BitLen(), gotErr, wantErr)
						}
						checked++
						if wantErr != nil {
							bounded++
						}
					}
				}
			}
		}
	}
	if checked < 200 || bounded < 50 || bounded > checked-50 {
		t.Fatalf("checked %d, out of bounds %d", checked, bounded)
	}
}

// TestDeferProductNotesLargeInteger checks that building a deferred product
// marks the run as holding large integers, which is what makes every consumer
// that cannot take one compute it first.
func TestDeferProductNotesLargeInteger(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(9))
	a, b := plainInteger(r, 9000), plainInteger(r, 9000)
	m := newTestMachine()
	if m.largeSeen {
		t.Fatal("setup: a new machine has seen a large integer")
	}
	if m.deferProduct(integerOperand{value: a}, integerOperand{value: b}) == nil {
		t.Fatal("product was computed")
	}
	if !m.largeSeen {
		t.Fatal("deferring a product did not mark the run")
	}
	if !isLargeIntegerValue[syn.DeBruijn](deferredOf(t, a, b)) {
		t.Fatal("a deferred product is not treated as a large integer")
	}
}

// TestMaterializeDeferredProduct checks that the generic conversion of a
// value to a constant computes a deferred product.
func TestMaterializeDeferredProduct(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(10))
	a, b := plainInteger(r, 9000), plainInteger(r, 9100)
	constant, ok, err := materializeConstantValue[syn.DeBruijn](deferredOf(t, a, b))
	if err != nil || !ok {
		t.Fatalf("materialize: %v, %v", ok, err)
	}
	if got := constant.(*syn.Integer).Inner; got.Cmp(new(big.Int).Mul(a, b)) != 0 {
		t.Fatal("materialised product differs from math/big")
	}
}
