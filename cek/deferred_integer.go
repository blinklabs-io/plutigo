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
	"math/bits"
	"sync"
	"sync/atomic"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/internal/bigmul"
	"github.com/blinklabs-io/plutigo/syn"
)

// A large product is not always needed. The cost model charges for the size
// of a multiplyInteger result, and a comparison against a smaller or
// differently signed integer needs only its sign and size, so a script that
// builds a huge power and tests its sign pays for digits nobody reads. A
// deferredInteger stands for such a product: it knows the exact sign and bit
// length, from which the charged size follows, and computes the digits only
// when something needs them.
//
// Every observation other than sign, size and the ordering decided by them
// goes through force, which returns the same integer an eager multiplication
// returns. Nothing outside this file reads the digits of an unforced value:
// the type has no exported field and no accessor that returns the digits
// without forcing.
const (
	// deferMinBits is the size both operands of a product must reach before
	// the product is deferred, unless one operand is already deferred.
	// Ordinary scripts never reach it.
	deferMinBits = 8192
	// deferMaxDepth bounds a chain of deferred products, so that forcing one
	// recurses a bounded number of times.
	deferMaxDepth = 128
	// deferMaxHeldWords bounds the digits of materialised integers a
	// deferred product keeps alive until it is forced. Past it the product
	// is computed.
	deferMaxHeldWords = 1 << 18
	// deferMaxBits bounds the bit length of an operand of a deferred
	// product, so that the sum of two operands' lengths cannot overflow.
	// A budget that can pay for an integer this long cannot be represented,
	// so the bound only keeps the arithmetic exact.
	deferMaxBits = math.MaxInt / 4
	// approxBits is the width of the leading digits tracked for the
	// bit length of a product.
	approxBits = 128
)

// intApprox bounds the magnitude of an integer: lo*2^exp <= |x| <= hi*2^exp.
// The bounds are exact (lo == hi) when no digit was dropped.
type intApprox struct {
	lo, hi big.Int
	exp    int
}

// setBig sets a to the bounds of |x| from its leading digits.
func (a *intApprox) setBig(x *big.Int) {
	bitLen := x.BitLen()
	if bitLen <= approxBits {
		a.lo.Abs(x)
		a.hi.Set(&a.lo)
		a.exp = 0
		return
	}
	shift := bitLen - approxBits
	words := x.Bits()
	var top big.Int
	top.SetBits(words[shift/bits.UintSize:])
	a.lo.Rsh(&top, uint(shift%bits.UintSize))
	a.exp = shift
	if x.TrailingZeroBits() >= uint(shift) {
		a.hi.Set(&a.lo)
	} else {
		a.hi.Add(&a.lo, bigIntOne)
	}
}

// setMul sets a to the bounds of the product of the integers bounded by x
// and y.
func (a *intApprox) setMul(x, y *intApprox) {
	a.lo.Mul(&x.lo, &y.lo)
	a.hi.Mul(&x.hi, &y.hi)
	a.exp = x.exp + y.exp
	if bl := a.lo.BitLen(); bl > approxBits {
		shift := uint(bl - approxBits)
		exactHi := a.hi.TrailingZeroBits() >= shift
		a.lo.Rsh(&a.lo, shift)
		a.hi.Rsh(&a.hi, shift)
		if !exactHi {
			a.hi.Add(&a.hi, bigIntOne)
		}
		a.exp += int(shift)
	}
}

// bitLenRange returns the bit lengths of the smallest and the largest
// integer a allows.
func (a *intApprox) bitLenRange() (int, int) {
	return a.lo.BitLen() + a.exp, a.hi.BitLen() + a.exp
}

// integerWords is the size the cost model charges for an integer of bitLen
// bits, as syn.Integer.ExMemWords computes it.
func integerWords(bitLen int) int64 {
	if bitLen == 0 {
		return 1
	}
	return int64((bitLen-1)/64 + 1)
}

// deferredInteger is the product of two integers, not yet computed. It is
// immutable apart from the memoised result, and safe for concurrent use.
type deferredInteger struct {
	neg    bool
	bitLen int
	exMem  int64
	depth  int
	// held bounds the number of digit words of materialised operands this
	// product keeps alive until forced. A product of two nodes that share
	// operands counts the shared ones once for each node holding them, so it
	// overstates and never understates.
	held   int
	approx intApprox

	// result is the product once computed; the operands are then released.
	result atomic.Pointer[Constant]
	mu     sync.Mutex
	a, b   integerOperand
}

func (*deferredInteger) isValue() {}

func (d *deferredInteger) toExMem() ExMem { return ExMem(d.exMem) }

func (d *deferredInteger) String() string { return d.force().String() }

// sign returns -1, or 1: a deferred product is never zero.
func (d *deferredInteger) sign() int {
	if d.neg {
		return -1
	}
	return 1
}

// integerOperand is an operand of a deferred product: a materialised integer
// or another deferred product.
type integerOperand struct {
	value *big.Int
	def   *deferredInteger
}

// sameAs reports whether both operands are the one integer, as in a square.
func (o integerOperand) sameAs(p integerOperand) bool {
	return o.def != nil && o.def == p.def || o.value != nil && o.value == p.value
}

func (o integerOperand) sign() int {
	if o.def != nil {
		return o.def.sign()
	}
	return o.value.Sign()
}

func (o integerOperand) bitLen() int {
	if o.def != nil {
		return o.def.bitLen
	}
	return o.value.BitLen()
}

func (o integerOperand) depth() int {
	if o.def != nil {
		return o.def.depth
	}
	return 0
}

// heldWords is the number of digit words the operand adds to what a product
// of it keeps alive.
func (o integerOperand) heldWords() int {
	if o.def != nil {
		return o.def.held
	}
	return len(o.value.Bits())
}

func (o integerOperand) setApprox(a *intApprox) {
	if o.def != nil {
		a.lo.Set(&o.def.approx.lo)
		a.hi.Set(&o.def.approx.hi)
		a.exp = o.def.approx.exp
		return
	}
	a.setBig(o.value)
}

// bigValue returns the operand's digits, computing them if need be.
func (o integerOperand) bigValue() *big.Int {
	if o.def != nil {
		return o.def.force().Constant.(*syn.Integer).Inner
	}
	return o.value
}

// newDeferredProduct returns the deferred product of a and b, or nil when
// the product should be computed instead: an operand is zero, the product is
// too small to be worth deferring, the chain or the memory it would keep is
// too large, or the leading digits and the operand lengths do not determine the bit length.
func newDeferredProduct(a, b integerOperand) *deferredInteger {
	sa, sb := a.sign(), b.sign()
	if sa == 0 || sb == 0 {
		return nil
	}
	if a.def == nil && b.def == nil &&
		(a.bitLen() < deferMinBits || b.bitLen() < deferMinBits) {
		return nil
	}
	// The product's bit length and the exponent of its bounds are at most
	// the sum of the operands' bit lengths, which must fit in an int.
	if a.bitLen() > deferMaxBits || b.bitLen() > deferMaxBits {
		return nil
	}
	depth := max(a.depth(), b.depth()) + 1
	held := a.heldWords()
	if !a.sameAs(b) {
		held += b.heldWords()
	}
	if depth > deferMaxDepth || held > deferMaxHeldWords {
		return nil
	}
	var x, y intApprox
	a.setApprox(&x)
	b.setApprox(&y)
	d := &deferredInteger{
		neg:   sa != sb,
		depth: depth,
		held:  held,
		a:     a,
		b:     b,
	}
	d.approx.setMul(&x, &y)
	// The factors' lengths bound the product's from above as well: |a| <
	// 2^la and |b| < 2^lb, so |ab| < 2^(la+lb). The leading digits keep the
	// leading bit, so the lower bound already holds the product's bit length
	// to la+lb-1 or more.
	least, most := d.approx.bitLenRange()
	most = min(most, a.bitLen()+b.bitLen())
	if least != most {
		return nil
	}
	bitLen := least
	d.bitLen = bitLen
	d.exMem = integerWords(bitLen)
	return d
}

// deferProduct is newDeferredProduct for a machine. Noting that a deferred
// product exists is what makes the machine compute it before any code that
// cannot take one reads it, so every deferred product is built here.
func (m *Machine[T]) deferProduct(a, b integerOperand) *deferredInteger {
	d := newDeferredProduct(a, b)
	if d != nil {
		m.largeSeen = true
	}
	return d
}

// force returns the product as a constant, computing it on first use. The
// result is what an eager multiplication of the operands returns.
func (d *deferredInteger) force() *Constant {
	if c := d.result.Load(); c != nil {
		return c
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.result.Load(); c != nil {
		return c
	}
	var product big.Int
	bigmul.Mul(&product, d.a.bigValue(), d.b.bigValue())
	if product.BitLen() != d.bitLen || (product.Sign() < 0) != d.neg {
		panic(fmt.Sprintf(
			"deferred integer product mismatch: bit length %d, want %d",
			product.BitLen(),
			d.bitLen,
		))
	}
	integer := &syn.Integer{}
	integer.SetInner(&product)
	c := &Constant{Constant: integer}
	d.result.Store(c)
	d.a, d.b = integerOperand{}, integerOperand{}
	return c
}

// forceDeferred returns the constant a deferred integer stands for, and any
// other value unchanged.
func forceDeferred[T syn.Eval](v Value[T]) Value[T] {
	if d, ok := v.(*deferredInteger); ok {
		return d.force()
	}
	return v
}

// compareIntegers orders two integers by sign and bit length alone. It
// returns false when the digits are needed, which includes equal integers.
func compareIntegers(a, b integerOperand) (int, bool) {
	sa, sb := a.sign(), b.sign()
	if sa != sb {
		if sa < sb {
			return -1, true
		}
		return 1, true
	}
	la, lb := a.bitLen(), b.bitLen()
	if la == lb {
		return 0, false
	}
	// Equal signs: the longer magnitude is the larger when positive and the
	// smaller when negative.
	if (la < lb) == (sa > 0) {
		return -1, true
	}
	return 1, true
}

// forceDeferredArgument is the argument a builtin is applied to: the
// constant a deferred product stands for, unless the builtin takes the
// product itself. Every builtin application goes through here, so a builtin
// other than those that evaluate deferred products never holds one.
func forceDeferredArgument[T syn.Eval](
	fn builtin.DefaultFunction,
	arg Value[T],
) Value[T] {
	if d, ok := arg.(*deferredInteger); ok && !evaluatesDeferredIntegers(fn) {
		return d.force()
	}
	return arg
}

// evalDeferredIntegerBuiltin continues evalBinaryIntegerBuiltin when an
// operand is not a constant integer: err is why, and it stands unless an
// operand is a deferred product. The result is that of the builtin on the
// constants the products stand for, without computing one unless the builtin
// needs its digits.
func (m *Machine[T]) evalDeferredIntegerBuiltin(
	fn builtin.DefaultFunction,
	leftVal, rightVal Value[T],
	err error,
) (Value[T], bool, error) {
	left, leftDeferred := leftVal.(*deferredInteger)
	right, rightDeferred := rightVal.(*deferredInteger)
	if !leftDeferred && !rightDeferred {
		return nil, true, err
	}
	// A product already computed is the constant it stands for.
	if leftDeferred {
		if c := left.result.Load(); c != nil {
			leftVal, leftDeferred = c, false
		}
	}
	if rightDeferred {
		if c := right.result.Load(); c != nil {
			rightVal, rightDeferred = c, false
		}
	}
	if !leftDeferred && !rightDeferred {
		return m.evalBinaryIntegerBuiltin(fn, leftVal, rightVal)
	}
	var (
		a, b       integerOperand
		memA, memB ExMem
		info       integerInfo
	)
	if leftDeferred {
		a, memA = integerOperand{def: left}, ExMem(left.exMem)
	} else {
		if info, err = unwrapIntegerInfo[T](leftVal); err != nil {
			return nil, true, err
		}
		a, memA = integerOperand{value: info.value}, info.exMem
	}
	if rightDeferred {
		b, memB = integerOperand{def: right}, ExMem(right.exMem)
	} else {
		if info, err = unwrapIntegerInfo[T](rightVal); err != nil {
			return nil, true, err
		}
		b, memB = integerOperand{value: info.value}, info.exMem
	}
	if result := m.decideDeferredInteger(fn, a, b); result != nil {
		if err := m.CostTwoExMem(&fn, memA, memB); err != nil {
			return nil, true, err
		}
		return result, true, nil
	}
	// The digits are needed.
	return m.evalBinaryIntegerBuiltin(
		fn,
		forceDeferred[T](leftVal),
		forceDeferred[T](rightVal),
	)
}

// decideDeferredInteger returns the result of an integer builtin one of whose
// operands is a deferred product when it can be had without the digits, and
// nil otherwise.
func (m *Machine[T]) decideDeferredInteger(
	fn builtin.DefaultFunction,
	a, b integerOperand,
) Value[T] {
	switch fn {
	case builtin.MultiplyInteger:
		if d := m.deferProduct(a, b); d != nil {
			return d
		}
	case builtin.EqualsInteger:
		if c, ok := compareIntegers(a, b); ok {
			return boolConstant(c == 0)
		}
	case builtin.LessThanInteger:
		if c, ok := compareIntegers(a, b); ok {
			return boolConstant(c < 0)
		}
	case builtin.LessThanEqualsInteger:
		if c, ok := compareIntegers(a, b); ok {
			return boolConstant(c <= 0)
		}
	}
	return nil
}

// inSignedBitRange reports whether -(2^n) <= d <= 2^n-1, as the package
// function does for a computed integer. Only the one negative value of bit
// length n+1 that can be in range needs the digits.
func (d *deferredInteger) inSignedBitRange(n int) bool {
	if d.bitLen <= n {
		return true
	}
	if !d.neg || d.bitLen != n+1 {
		return false
	}
	// -(2^n) is the one in-range value of bit length n+1.
	return inSignedBitRange(d.force().Constant.(*syn.Integer).Inner, n)
}

// evaluatesDeferredIntegers reports whether the builtin's implementation
// accepts a deferred product as an integer argument. Every other builtin
// receives computed arguments only.
func evaluatesDeferredIntegers(fn builtin.DefaultFunction) bool {
	switch fn {
	case builtin.MultiplyInteger,
		builtin.EqualsInteger,
		builtin.LessThanInteger,
		builtin.LessThanEqualsInteger:
		return true
	}
	return false
}

// forceBuiltinArgs replaces each deferred argument of a builtin application
// by the constant it stands for. Both denote the same integer, so a partial
// application sharing the node is unaffected.
func forceBuiltinArgs[T syn.Eval](args *BuiltinArgs[T]) {
	for ; args != nil; args = args.next {
		args.data = forceDeferred[T](args.data)
	}
}
