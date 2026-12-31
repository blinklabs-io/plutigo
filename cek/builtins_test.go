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
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math"
	"math/big"
	mrand "math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
	"github.com/btcsuite/btcd/btcec/v2"
	bls "github.com/consensys/gnark-crypto/ecc/bls12-381"
)

func hexDecode(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex decode %q: %v", s, err)
	}
	return b
}

// Helper functions to reduce test code duplication

func newTestMachine() *Machine[syn.DeBruijn] {
	return NewMachine[syn.DeBruijn](
		lang.LanguageVersionV3,
		0,
		testEvalContext(),
	)
}

func newTestMachineV4() *Machine[syn.DeBruijn] {
	return NewMachine[syn.DeBruijn](
		lang.LanguageVersionV4,
		0,
		testEvalContext(),
	)
}

func newTestBuiltin(fn builtin.DefaultFunction) *Builtin[syn.DeBruijn] {
	return &Builtin[syn.DeBruijn]{
		Func:     fn,
		ArgCount: 0,
		Forces:   0,
	}
}

func evalBuiltin(
	t *testing.T,
	m *Machine[syn.DeBruijn],
	b *Builtin[syn.DeBruijn],
) Value[syn.DeBruijn] {
	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}
	return val
}

func evalBuiltinWithError(
	t *testing.T,
	m *Machine[syn.DeBruijn],
	b *Builtin[syn.DeBruijn],
) (Value[syn.DeBruijn], error) {
	t.Helper()
	return m.evalBuiltinApp(b)
}

func expectConstant(t *testing.T, val Value[syn.DeBruijn]) *Constant {
	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}
	return constVal
}

func expectInteger(t *testing.T, constVal *Constant) *syn.Integer {
	i, ok := constVal.Constant.(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer constant, got %T", constVal.Constant)
	}
	return i
}

func expectBool(t *testing.T, constVal *Constant) *syn.Bool {
	bl, ok := constVal.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal.Constant)
	}
	return bl
}

func expectByteString(t *testing.T, constVal *Constant) *syn.ByteString {
	bs, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}
	return bs
}

func expectString(t *testing.T, constVal *Constant) *syn.String {
	str, ok := constVal.Constant.(*syn.String)
	if !ok {
		t.Fatalf("expected String constant, got %T", constVal.Constant)
	}
	return str
}

func expectData(t *testing.T, constVal *Constant) *syn.Data {
	dataConst, ok := constVal.Constant.(*syn.Data)
	if !ok {
		t.Fatalf("expected Data constant, got %T", constVal.Constant)
	}
	return dataConst
}

func expectProtoList(t *testing.T, constVal *Constant) *syn.ProtoList {
	list, ok := constVal.Constant.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList constant, got %T", constVal.Constant)
	}
	return list
}

func expectProtoPair(t *testing.T, constVal *Constant) *syn.ProtoPair {
	pair, ok := constVal.Constant.(*syn.ProtoPair)
	if !ok {
		t.Fatalf("expected ProtoPair constant, got %T", constVal.Constant)
	}
	return pair
}

func expectMaterializedConstant(
	t *testing.T,
	val Value[syn.DeBruijn],
) syn.IConstant {
	t.Helper()
	constVal, ok, err := materializeConstantValue[syn.DeBruijn](val)
	if err != nil {
		t.Fatalf("failed to materialize constant result: %v", err)
	}
	if !ok {
		t.Fatalf("expected materializable constant result, got %T", val)
	}
	return constVal
}

func expectMaterializedData(
	t *testing.T,
	val Value[syn.DeBruijn],
) *syn.Data {
	t.Helper()
	constant := expectMaterializedConstant(t, val)
	dataConst, ok := constant.(*syn.Data)
	if !ok {
		t.Fatalf("expected Data constant, got %T", constant)
	}
	return dataConst
}

func expectMaterializedProtoList(
	t *testing.T,
	val Value[syn.DeBruijn],
) *syn.ProtoList {
	t.Helper()
	constant := expectMaterializedConstant(t, val)
	list, ok := constant.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList constant, got %T", constant)
	}
	return list
}

func expectMaterializedProtoPair(
	t *testing.T,
	val Value[syn.DeBruijn],
) *syn.ProtoPair {
	t.Helper()
	constant := expectMaterializedConstant(t, val)
	pair, ok := constant.(*syn.ProtoPair)
	if !ok {
		t.Fatalf("expected ProtoPair constant, got %T", constant)
	}
	return pair
}

func TestAddIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.AddInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(32)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(42)) != 0 {
		t.Fatalf("expected 42, got %v", i.Inner)
	}
}

func TestAddIntegerBuiltinFastPathMatchesBigInt(t *testing.T) {
	tests := []struct {
		name  string
		left  int64
		right int64
	}{
		{name: "zero_zero", left: 0, right: 0},
		{name: "mixed_signs_pos_neg", left: 123, right: -45},
		{name: "mixed_signs_neg_pos", left: -123, right: 45},
		{name: "max_plus_zero", left: math.MaxInt64, right: 0},
		{name: "min_plus_zero", left: math.MinInt64, right: 0},
		{name: "max_minus_one", left: math.MaxInt64, right: -1},
		{name: "min_plus_one", left: math.MinInt64, right: 1},
		{name: "max_plus_one_overflow", left: math.MaxInt64, right: 1},
		{name: "min_minus_one_overflow", left: math.MinInt64, right: -1},
		{name: "near_max_no_overflow", left: math.MaxInt64 - 1, right: 1},
		{name: "near_min_no_overflow", left: math.MinInt64 + 1, right: -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.AddInteger)

			left := &Constant{&syn.Integer{Inner: big.NewInt(tt.left)}}
			right := &Constant{&syn.Integer{Inner: big.NewInt(tt.right)}}
			b = b.ApplyArg(left)
			b = b.ApplyArg(right)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			i := expectInteger(t, constVal)

			expected := new(
				big.Int,
			).Add(big.NewInt(tt.left), big.NewInt(tt.right))
			if i.Inner.Cmp(expected) != 0 {
				t.Fatalf(
					"addInteger(%d, %d) = %v, want %v",
					tt.left,
					tt.right,
					i.Inner,
					expected,
				)
			}

			resultInfo, err := unwrapIntegerInfo[syn.DeBruijn](constVal)
			if err != nil {
				t.Fatalf("unwrapIntegerInfo returned error: %v", err)
			}
			if expected.IsInt64() && expected.Int64() >= cachedIntMin &&
				expected.Int64() <= cachedIntMax {
				if constVal != int64Constant(expected.Int64()) {
					t.Fatalf(
						"expected cached int64Constant(%d) result",
						expected.Int64(),
					)
				}
				if !resultInfo.isInt64 ||
					resultInfo.int64Val != expected.Int64() {
					t.Fatalf(
						"result integer info = %+v, want int64Val=%d",
						resultInfo,
						expected.Int64(),
					)
				}
			}
		})
	}
}

func TestCostAccounting(t *testing.T) {
	m := newTestMachine()
	orig := m.ExBudget

	// Call CostOne with a function that returns 1
	fn := builtin.IfThenElse
	err := m.CostOne(&fn, func() ExMem { return ExMem(1) })
	if err != nil {
		t.Fatalf("CostOne returned error: %v", err)
	}

	if m.ExBudget.Cpu >= orig.Cpu && m.ExBudget.Mem >= orig.Mem {
		t.Fatalf(
			"expected budget to decrease from %+v to %+v",
			orig,
			m.ExBudget,
		)
	}

	// Exhaust budget
	m.ExBudget = ExBudget{Mem: 0, Cpu: 0}
	fn2 := builtin.IfThenElse
	err = m.CostOne(&fn2, func() ExMem { return ExMem(1000) })
	if err == nil {
		t.Fatalf("expected out of budget error, got nil")
	}
}

func TestSubtractIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.SubtractInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(3)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(7)) != 0 {
		t.Fatalf("expected 7, got %v", i.Inner)
	}
}

func TestSubtractIntegerBuiltinOverflowFallback(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.SubtractInteger)

	left := new(big.Int).SetInt64(math.MinInt64)
	right := big.NewInt(1)

	b = b.ApplyArg(&Constant{&syn.Integer{Inner: left}})
	b = b.ApplyArg(&Constant{&syn.Integer{Inner: right}})

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	expected := new(big.Int).Sub(left, right)
	if i.Inner.Cmp(expected) != 0 {
		t.Fatalf("expected %v, got %v", expected, i.Inner)
	}
}

func TestMultiplyIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MultiplyInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(6)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(7)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(42)) != 0 {
		t.Fatalf("expected 42, got %v", i.Inner)
	}
}

// TestMultiplyIntegerBuiltinLargeOperandsMatchBigInt checks multiplyInteger on
// operands large enough for the transform-based product, including the
// square of equal operands and mixed signs, and that the arguments are left
// unchanged.
func TestMultiplyIntegerBuiltinLargeOperandsMatchBigInt(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(7))
	random := func(bitCount int) *big.Int {
		x := new(big.Int).Rand(r, new(big.Int).Lsh(big.NewInt(1), uint(bitCount)))
		return x.SetBit(x, bitCount-1, 1)
	}
	a := random(500_000)
	b := random(700_000)
	for _, tc := range []struct {
		name        string
		left, right *big.Int
	}{
		{"balanced", a, b},
		{"square", a, new(big.Int).Set(a)},
		{"negative square", a, new(big.Int).Neg(a)},
		{"mixed signs", new(big.Int).Neg(b), a},
		{"unbalanced transform", random(70_400), random(450_000)},
		{"unbalanced chunked", random(40_000), random(1_200_000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			left := new(big.Int).Set(tc.left)
			right := new(big.Int).Set(tc.right)
			fn := newTestBuiltin(builtin.MultiplyInteger)
			fn = fn.ApplyArg(&Constant{&syn.Integer{Inner: left}})
			fn = fn.ApplyArg(&Constant{&syn.Integer{Inner: right}})
			m := newTestMachine()
			m.ExBudget = ExBudget{Cpu: 1 << 62, Mem: 1 << 62}
			got := expectInteger(
				t,
				expectConstant(t, evalBuiltin(t, m, fn)),
			).Inner
			if want := new(big.Int).Mul(tc.left, tc.right); got.Cmp(want) != 0 {
				t.Fatalf("multiplyInteger result differs from math/big")
			}
			if left.Cmp(tc.left) != 0 || right.Cmp(tc.right) != 0 {
				t.Fatalf("multiplyInteger modified its arguments")
			}
		})
	}
}

func TestDivideIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.DivideInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(2)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(5)) != 0 {
		t.Fatalf("expected 5, got %v", i.Inner)
	}
}

// TestDivideIntegerBuiltinFloorsLargeOperands checks divideInteger's floor
// semantics on operands beyond int64, where it takes the big.Int path: the
// quotient q of a by b satisfies q*b <= a < (q+1)*b for b > 0 and
// q*b >= a > (q+1)*b for b < 0, and the arguments are left unchanged.
func TestDivideIntegerBuiltinFloorsLargeOperands(t *testing.T) {
	big1, _ := new(big.Int).SetString("123456789012345678901234567890123", 10)
	big2, _ := new(big.Int).SetString("98765432109876543210987", 10)
	exact := new(big.Int).Mul(big2, big.NewInt(1_000_003))
	values := []*big.Int{big1, big2, exact, big.NewInt(7), big.NewInt(3)}
	for _, a := range values {
		for _, b := range values {
			for _, signs := range [][2]int64{{1, 1}, {1, -1}, {-1, 1}, {-1, -1}} {
				left := new(big.Int).Mul(a, big.NewInt(signs[0]))
				right := new(big.Int).Mul(b, big.NewInt(signs[1]))
				if left.IsInt64() && right.IsInt64() {
					continue
				}
				leftCopy, rightCopy := new(
					big.Int,
				).Set(left),
					new(
						big.Int,
					).Set(right)
				m := newTestMachine()
				fn := newTestBuiltin(builtin.DivideInteger)
				fn = fn.ApplyArg(&Constant{&syn.Integer{Inner: left}})
				fn = fn.ApplyArg(&Constant{&syn.Integer{Inner: right}})
				q := expectInteger(
					t,
					expectConstant(t, evalBuiltin(t, m, fn)),
				).Inner

				low := new(big.Int).Mul(q, right)
				high := new(big.Int).Add(low, right)
				ok := low.Cmp(left) <= 0 && left.Cmp(high) < 0
				if right.Sign() < 0 {
					ok = low.Cmp(left) >= 0 && left.Cmp(high) > 0
				}
				if !ok {
					t.Fatalf(
						"divideInteger(%v, %v) = %v, not the floor",
						left,
						right,
						q,
					)
				}
				if left.Cmp(leftCopy) != 0 || right.Cmp(rightCopy) != 0 {
					t.Fatalf("divideInteger modified its arguments")
				}
			}
		}
	}
}

func TestDivideIntegerByZero(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.DivideInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(0)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	_, err := evalBuiltinWithError(t, m, b)
	if err == nil {
		t.Fatalf("expected division by zero error, got nil")
	}
	if !IsBuiltinError(err) {
		t.Fatalf("expected BuiltinError, got %T: %v", err, err)
	}
	code, ok := GetErrorCode(err)
	if !ok || code != ErrCodeDivisionByZero {
		t.Fatalf("expected ErrCodeDivisionByZero, got %v", code)
	}
}

func TestQuotientIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.QuotientInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(3)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(3)) != 0 {
		t.Fatalf("expected 3, got %v", i.Inner)
	}
}

func TestRemainderIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.RemainderInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(3)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected 1, got %v", i.Inner)
	}
}

func TestModIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.ModInteger)

	v1 := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	v2 := &Constant{&syn.Integer{Inner: big.NewInt(3)}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected 1, got %v", i.Inner)
	}
}

func TestIntegerDivisionEdgeCases(t *testing.T) {
	tests := []struct {
		name     string
		fn       builtin.DefaultFunction
		left     int64
		right    int64
		expected string
	}{
		{
			name:     "divide_neg_pos",
			fn:       builtin.DivideInteger,
			left:     -10,
			right:    3,
			expected: "-4",
		},
		{
			name:     "divide_pos_neg",
			fn:       builtin.DivideInteger,
			left:     10,
			right:    -3,
			expected: "-4",
		},
		{
			name:     "divide_minint_fallback",
			fn:       builtin.DivideInteger,
			left:     math.MinInt64,
			right:    -1,
			expected: "9223372036854775808",
		},
		{
			name:     "quotient_neg_pos",
			fn:       builtin.QuotientInteger,
			left:     -10,
			right:    3,
			expected: "-3",
		},
		{
			name:     "quotient_pos_neg",
			fn:       builtin.QuotientInteger,
			left:     10,
			right:    -3,
			expected: "-3",
		},
		{
			name:     "quotient_minint_fallback",
			fn:       builtin.QuotientInteger,
			left:     math.MinInt64,
			right:    -1,
			expected: "9223372036854775808",
		},
		{
			name:     "remainder_neg_pos",
			fn:       builtin.RemainderInteger,
			left:     -10,
			right:    3,
			expected: "-1",
		},
		{
			name:     "remainder_pos_neg",
			fn:       builtin.RemainderInteger,
			left:     10,
			right:    -3,
			expected: "1",
		},
		{
			name:     "remainder_minint",
			fn:       builtin.RemainderInteger,
			left:     math.MinInt64,
			right:    -1,
			expected: "0",
		},
		{
			name:     "mod_neg_pos",
			fn:       builtin.ModInteger,
			left:     -10,
			right:    3,
			expected: "2",
		},
		{
			name:     "mod_pos_neg",
			fn:       builtin.ModInteger,
			left:     10,
			right:    -3,
			expected: "-2",
		},
		{
			name:     "mod_minint",
			fn:       builtin.ModInteger,
			left:     math.MinInt64,
			right:    -1,
			expected: "0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(tt.fn)
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(tt.left)}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(tt.right)}})

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			integer := expectInteger(t, constVal)

			if got := integer.Inner.String(); got != tt.expected {
				t.Fatalf(
					"%s(%d, %d) = %s, want %s",
					tt.fn,
					tt.left,
					tt.right,
					got,
					tt.expected,
				)
			}
		})
	}
}

func TestChooseDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.ChooseData)

	// Create a Constr data
	constrData := data.NewConstr(1, data.NewInteger(big.NewInt(42)))
	dataVal := &Constant{&syn.Data{Inner: constrData}}

	// Create 6 branch values
	constrBranch := &Constant{&syn.String{Inner: "constr"}}
	mapBranch := &Constant{&syn.String{Inner: "map"}}
	listBranch := &Constant{&syn.String{Inner: "list"}}
	integerBranch := &Constant{&syn.String{Inner: "integer"}}
	bytesBranch := &Constant{&syn.String{Inner: "bytes"}}

	b = b.ApplyArg(dataVal)
	b = b.ApplyArg(constrBranch)
	b = b.ApplyArg(mapBranch)
	b = b.ApplyArg(listBranch)
	b = b.ApplyArg(integerBranch)
	b = b.ApplyArg(bytesBranch)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	str := expectString(t, constVal)

	if str.Inner != "constr" {
		t.Fatalf("expected 'constr', got %v", str.Inner)
	}
}

// TestChooseDataBuiltinV4SixArguments pins the reference denotation: the
// builtin takes the same six arguments (data plus five branches) under every
// language version, including Plutus V4.
func TestChooseDataBuiltinV4SixArguments(t *testing.T) {
	t.Parallel()

	m := newTestMachineV4()
	b := m.allocBuiltin(
		builtin.ChooseData,
		builtin.ChooseData.ForceCount(),
		0,
		nil,
	)
	dataVal := &Constant{&syn.Data{Inner: data.NewInteger(big.NewInt(1))}}
	branches := []Value[syn.DeBruijn]{
		&Constant{&syn.String{Inner: "constr"}},
		&Constant{&syn.String{Inner: "map"}},
		&Constant{&syn.String{Inner: "list"}},
		&Constant{&syn.String{Inner: "integer"}},
		&Constant{&syn.String{Inner: "bytes"}},
	}
	b = b.ApplyArg(dataVal)
	for _, branch := range branches {
		b = b.ApplyArg(branch)
	}
	if !b.IsReady() {
		t.Fatalf("V4 ChooseData not ready after %d args", b.ArgCount)
	}

	str := expectString(t, expectConstant(t, evalBuiltin(t, m, b)))
	if str.Inner != "integer" {
		t.Fatalf("expected 'integer', got %v", str.Inner)
	}
}

func TestChooseDataBuiltinArityMatchesLanguageVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		newMachine func() *Machine[syn.DeBruijn]
	}{
		{name: "V3", newMachine: newTestMachine},
		{name: "V4", newMachine: newTestMachineV4},
	}
	arg := &Constant{&syn.String{Inner: "arg"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			value := tt.newMachine().allocBuiltin(
				builtin.ChooseData,
				builtin.ChooseData.ForceCount(),
				0,
				nil,
			)
			for i := uint(0); i < builtin.ChooseData.Arity(); i++ {
				value = value.ApplyArg(arg)
			}
			if !value.IsReady() || value.IsArrow() {
				t.Fatalf(
					"ChooseData after %d args: ready=%v arrow=%v, want ready=true arrow=false",
					value.ArgCount,
					value.IsReady(),
					value.IsArrow(),
				)
			}
		})
	}
}

// TestChooseDataProgramV4CaseSaturates evaluates a program in which case
// applies the five branches and the data to chooseData; with six arguments
// the builtin is saturated and yields the branch, instead of staying a
// partial application that case rejects.
func TestChooseDataProgramV4CaseSaturates(t *testing.T) {
	t.Parallel()

	const src = `(program 1.1.0
		(case
			(constr 0
				(con data (I 1))
				(con integer 10)
				(con integer 11)
				(con integer 12)
				(con integer 13)
				(con integer 14))
			(force (builtin chooseData))))`
	for _, tt := range []struct {
		name     string
		language lang.LanguageVersion
	}{
		{"V3", lang.LanguageVersionV3},
		{"V4", lang.LanguageVersionV4},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := runTextProgramIn(t, tt.language, src, 12)
			if err != nil {
				t.Fatalf("evaluate: %v", err)
			}
			want, err := runTextProgramIn(
				t,
				tt.language,
				`(program 1.1.0 (con integer 13))`,
				12,
			)
			if err != nil {
				t.Fatalf("evaluate expected result: %v", err)
			}
			if got != want {
				t.Fatalf("result = %s, want %s", got, want)
			}
		})
	}
}

func TestLengthOfArrayBuiltin(t *testing.T) {
	m := newTestMachineV4() // V4 builtin
	b := newTestBuiltin(builtin.LengthOfArray)

	// Create an array with 3 elements.
	list := []syn.IConstant{
		&syn.Integer{Inner: big.NewInt(1)},
		&syn.Integer{Inner: big.NewInt(2)},
		&syn.Integer{Inner: big.NewInt(3)},
	}
	array := &syn.ProtoArray{ATyp: &syn.TInteger{}, Array: list}
	arrayVal := &Constant{array}

	b = b.ApplyArg(arrayVal)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(3)) != 0 {
		t.Fatalf("expected 3, got %v", i.Inner)
	}
}

func TestExpModIntegerBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.ExpModInteger)

	// Test case: 2^3 mod 5 = 8 mod 5 = 3
	base := &Constant{&syn.Integer{Inner: big.NewInt(2)}}
	exponent := &Constant{&syn.Integer{Inner: big.NewInt(3)}}
	modulus := &Constant{&syn.Integer{Inner: big.NewInt(5)}}

	b = b.ApplyArg(base)
	b = b.ApplyArg(exponent)
	b = b.ApplyArg(modulus)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(3)) != 0 {
		t.Fatalf("expected 3, got %v", i.Inner)
	}
}

func TestEqualsIntegerBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		int1     int64
		int2     int64
		expected bool
	}{
		{"equal positive", 5, 5, true},
		{"equal zero", 0, 0, true},
		{"equal negative", -3, -3, true},
		{"unequal positive", 5, 7, false},
		{"unequal with zero", 0, 1, false},
		{"unequal negative", -3, -5, false},
		{"positive vs negative", 3, -3, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.EqualsInteger)

			v1 := &Constant{&syn.Integer{Inner: big.NewInt(tt.int1)}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.int2)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bl := expectBool(t, constVal)

			if bl.Inner != tt.expected {
				t.Fatalf("expected %v, got %v", tt.expected, bl.Inner)
			}
		})
	}
}

func TestEqualsIntegerBuiltinBigInts(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.EqualsInteger)

	left := new(big.Int).Lsh(big.NewInt(1), 80)
	right := new(big.Int).Lsh(big.NewInt(1), 80)

	b = b.ApplyArg(&Constant{&syn.Integer{Inner: left}})
	b = b.ApplyArg(&Constant{&syn.Integer{Inner: right}})

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	bl := expectBool(t, constVal)

	if !bl.Inner {
		t.Fatalf("expected big integers to compare equal")
	}
}

func TestAppendByteStringBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.AppendByteString)

	v1 := &Constant{&syn.ByteString{Inner: []byte("hello")}}
	v2 := &Constant{&syn.ByteString{Inner: []byte("world")}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	bs := expectByteString(t, constVal)

	expected := []byte("helloworld")
	if !bytes.Equal(bs.Inner, expected) {
		t.Fatalf("expected %v, got %v", expected, bs.Inner)
	}
}

func TestEqualsByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		bs1      []byte
		bs2      []byte
		expected bool
	}{
		{"equal byte strings", []byte("test"), []byte("test"), true},
		{"unequal byte strings", []byte("test"), []byte("different"), false},
		{"empty byte strings", []byte(""), []byte(""), true},
		{"one empty", []byte("test"), []byte(""), false},
		{"different lengths", []byte("abc"), []byte("abcd"), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.EqualsByteString)

			v1 := &Constant{&syn.ByteString{Inner: tt.bs1}}
			v2 := &Constant{&syn.ByteString{Inner: tt.bs2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bl := expectBool(t, constVal)

			if bl.Inner != tt.expected {
				t.Fatalf("expected %v, got %v", tt.expected, bl.Inner)
			}
		})
	}
}

func TestLengthOfByteStringBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.LengthOfByteString)

	v1 := &Constant{&syn.ByteString{Inner: []byte("abc")}}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Int64() != 3 {
		t.Fatalf("expected 3, got %v", i.Inner)
	}
}

func TestEqualsDataBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.EqualsData,
		ArgCount: 0,
		Forces:   0,
	}

	// Create two identical integer data
	d1 := &syn.Data{Inner: &data.Integer{Inner: big.NewInt(123)}}
	d2 := &syn.Data{Inner: &data.Integer{Inner: big.NewInt(123)}}

	v1 := &Constant{d1}
	v2 := &Constant{d2}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	bl, ok := constVal.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal.Constant)
	}

	if !bl.Inner {
		t.Fatalf("expected true, got %v", bl.Inner)
	}
}

func TestUnConstrDataBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.UnConstrData,
		ArgCount: 0,
		Forces:   0,
	}

	// Create a constr data
	constr := data.WrapConstr(big.NewInt(1), []data.PlutusData{&data.Integer{Inner: big.NewInt(99)}})
	d := &syn.Data{Inner: constr}

	v1 := &Constant{d}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	// UnConstrData may use a lazy runtime pair, but it must materialize to the
	// same ProtoPair constant shape.
	constVal, ok, err := materializeConstantValue[syn.DeBruijn](val)
	if err != nil {
		t.Fatalf("failed to materialize pair-like constant result: %v", err)
	}
	if !ok {
		t.Fatalf("expected pair-like constant result, got %T", val)
	}

	pair, ok := constVal.(*syn.ProtoPair)
	if !ok {
		t.Fatalf("expected ProtoPair constant, got %T", constVal)
	}

	if pair.FstType == nil || pair.SndType == nil {
		t.Fatal("expected non-nil types in pair")
	}

	tagConst, ok := pair.First.(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer tag, got %T", pair.First)
	}
	if tagConst.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected constructor tag 1, got %v", tagConst.Inner)
	}

	fieldsConst, ok := pair.Second.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList fields, got %T", pair.Second)
	}
	if len(fieldsConst.List()) != 1 {
		t.Fatalf("expected 1 field, got %d", len(fieldsConst.List()))
	}

	fieldData, ok := fieldsConst.List()[0].(*syn.Data)
	if !ok {
		t.Fatalf("expected Data field, got %T", fieldsConst.List()[0])
	}
	fieldInt, ok := fieldData.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected Integer field payload, got %T", fieldData.Inner)
	}
	if fieldInt.Inner.Cmp(big.NewInt(99)) != 0 {
		t.Fatalf("expected field payload 99, got %v", fieldInt.Inner)
	}
}

func TestUnConstrDataBuiltinZeroValueConstr(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())
	b := (&Builtin[syn.DeBruijn]{
		Func: builtin.UnConstrData,
	}).ApplyArg(&Constant{
		&syn.Data{Inner: &data.Constr{}},
	})

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}
	constVal, ok, err := materializeConstantValue[syn.DeBruijn](val)
	if err != nil {
		t.Fatalf("failed to materialize pair-like constant result: %v", err)
	}
	if !ok {
		t.Fatalf("expected pair-like constant result, got %T", val)
	}
	pair, ok := constVal.(*syn.ProtoPair)
	if !ok {
		t.Fatalf("expected ProtoPair constant, got %T", constVal)
	}
	tag, ok := pair.First.(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer tag, got %T", pair.First)
	}
	if tag.Inner.Sign() != 0 {
		t.Fatalf("expected constructor tag 0, got %s", tag.Inner)
	}
}

func TestAppendStringBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.AppendString,
		ArgCount: 0,
		Forces:   0,
	}

	v1 := &Constant{&syn.String{Inner: "hello"}}
	v2 := &Constant{&syn.String{Inner: " world"}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	str, ok := constVal.Constant.(*syn.String)
	if !ok {
		t.Fatalf("expected String constant, got %T", constVal.Constant)
	}

	if str.Inner != "hello world" {
		t.Fatalf("expected 'hello world', got %v", str.Inner)
	}
}

func TestEqualsStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		str1     string
		str2     string
		expected bool
	}{
		{"equal strings", "test", "test", true},
		{"unequal strings", "test", "different", false},
		{"empty strings", "", "", true},
		{"one empty", "test", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.EqualsString)

			v1 := &Constant{&syn.String{Inner: tt.str1}}
			v2 := &Constant{&syn.String{Inner: tt.str2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bl := expectBool(t, constVal)

			if bl.Inner != tt.expected {
				t.Fatalf("expected %v, got %v", tt.expected, bl.Inner)
			}
		})
	}
}

func TestSha2_256Builtin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Sha2_256,
		ArgCount: 0,
		Forces:   0,
	}

	input := []byte("hello world")
	v1 := &Constant{&syn.ByteString{Inner: input}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	bs, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}

	// SHA256 of "hello world" should be 32 bytes
	if len(bs.Inner) != 32 {
		t.Fatalf("expected 32-byte hash, got %d bytes", len(bs.Inner))
	}

	// Test with empty string
	b2 := &Builtin[syn.DeBruijn]{
		Func:     builtin.Sha2_256,
		ArgCount: 0,
		Forces:   0,
	}

	v2 := &Constant{&syn.ByteString{Inner: []byte("")}}
	b2 = b2.ApplyArg(v2)

	val2, err := m.evalBuiltinApp(b2)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal2, ok := val2.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val2)
	}

	bs2, ok := constVal2.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal2.Constant)
	}

	if len(bs2.Inner) != 32 {
		t.Fatalf("expected 32-byte hash, got %d bytes", len(bs2.Inner))
	}
}

func TestSha3_256Builtin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Sha3_256,
		ArgCount: 0,
		Forces:   0,
	}

	input := []byte("hello world")
	v1 := &Constant{&syn.ByteString{Inner: input}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	bs, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}

	// SHA3-256 should be 32 bytes
	if len(bs.Inner) != 32 {
		t.Fatalf("expected 32-byte hash, got %d bytes", len(bs.Inner))
	}
}

func TestHeadListBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.HeadList,
		ArgCount: 0,
		Forces:   0,
	}

	// Create a list with two integers: [1, 2]
	list := syn.WrapProtoList(&syn.TInteger{},
		[]syn.IConstant{
			&syn.Integer{Inner: big.NewInt(1)},
			&syn.Integer{Inner: big.NewInt(2)},
		})

	v1 := &Constant{list}
	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	intConst, ok := constVal.Constant.(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer constant, got %T", constVal.Constant)
	}

	if intConst.Inner.Int64() != 1 {
		t.Fatalf("expected 1, got %v", intConst.Inner)
	}
}

func TestHeadListBuiltinOnConstantDataList(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.HeadList)

	list := syn.WrapProtoList(&syn.TData{},
		[]syn.IConstant{
			&syn.Data{Inner: &data.Integer{Inner: big.NewInt(1)}},
			&syn.Data{Inner: &data.Integer{Inner: big.NewInt(2)}},
		})

	b = b.ApplyArg(&Constant{list})

	val := evalBuiltin(t, m, b)
	dataConst := expectMaterializedData(t, val)
	intData, ok := dataConst.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected Integer data, got %T", dataConst.Inner)
	}
	if intData.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected 1, got %v", intData.Inner)
	}
}

func TestTailListBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.TailList,
		ArgCount: 0,
		Forces:   0,
	}

	// Create a list with three integers: [1, 2, 3]
	list := syn.WrapProtoList(&syn.TInteger{},
		[]syn.IConstant{
			&syn.Integer{Inner: big.NewInt(1)},
			&syn.Integer{Inner: big.NewInt(2)},
			&syn.Integer{Inner: big.NewInt(3)},
		})

	v1 := &Constant{list}
	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	tailList, ok := constVal.Constant.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList constant, got %T", constVal.Constant)
	}

	if len(tailList.List()) != 2 {
		t.Fatalf("expected list with 2 elements, got %d", len(tailList.List()))
	}

	elem1, ok := tailList.List()[0].(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer element, got %T", tailList.List()[0])
	}
	if elem1.Inner.Int64() != 2 {
		t.Fatalf("expected first element to be 2, got %v", elem1.Inner)
	}

	elem2, ok := tailList.List()[1].(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer element, got %T", tailList.List()[1])
	}
	if elem2.Inner.Int64() != 3 {
		t.Fatalf("expected second element to be 3, got %v", elem2.Inner)
	}
}

func TestNullListBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	// Test with non-empty list
	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.NullList,
		ArgCount: 0,
		Forces:   0,
	}

	list := syn.WrapProtoList(&syn.TInteger{},
		[]syn.IConstant{
			&syn.Integer{Inner: big.NewInt(1)},
		})

	v1 := &Constant{list}
	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	bl, ok := constVal.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal.Constant)
	}

	if bl.Inner {
		t.Fatalf("expected false for non-empty list, got %v", bl.Inner)
	}

	// Test with empty list
	b2 := &Builtin[syn.DeBruijn]{
		Func:     builtin.NullList,
		ArgCount: 0,
		Forces:   0,
	}

	emptyList := syn.WrapProtoList(&syn.TInteger{},
		[]syn.IConstant{})

	v2 := &Constant{emptyList}
	b2 = b2.ApplyArg(v2)

	val2, err := m.evalBuiltinApp(b2)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal2, ok := val2.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val2)
	}

	bl2, ok := constVal2.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal2.Constant)
	}

	if !bl2.Inner {
		t.Fatalf("expected true for empty list, got %v", bl2.Inner)
	}
}

func TestBlake2b_256Builtin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Blake2b_256,
		ArgCount: 0,
		Forces:   0,
	}

	input := []byte("hello world")
	v1 := &Constant{&syn.ByteString{Inner: input}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	bs, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}

	// BLAKE2b-256 should be 32 bytes
	if len(bs.Inner) != 32 {
		t.Fatalf("expected 32-byte hash, got %d bytes", len(bs.Inner))
	}
}

func TestIfThenElseBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	// Test with true condition - should return "then" branch
	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.IfThenElse,
		ArgCount: 0,
		Forces:   0,
	}

	cond := &Constant{&syn.Bool{Inner: true}}
	thenVal := &Constant{&syn.String{Inner: "then"}}
	elseVal := &Constant{&syn.String{Inner: "else"}}

	b = b.ApplyArg(cond)
	b = b.ApplyArg(thenVal)
	b = b.ApplyArg(elseVal)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	str, ok := constVal.Constant.(*syn.String)
	if !ok {
		t.Fatalf("expected String constant, got %T", constVal.Constant)
	}

	if str.Inner != "then" {
		t.Fatalf("expected 'then', got %v", str.Inner)
	}

	// Test with false condition - should return "else" branch
	b2 := &Builtin[syn.DeBruijn]{
		Func:     builtin.IfThenElse,
		ArgCount: 0,
		Forces:   0,
	}

	cond2 := &Constant{&syn.Bool{Inner: false}}
	thenVal2 := &Constant{&syn.String{Inner: "then"}}
	elseVal2 := &Constant{&syn.String{Inner: "else"}}

	b2 = b2.ApplyArg(cond2)
	b2 = b2.ApplyArg(thenVal2)
	b2 = b2.ApplyArg(elseVal2)

	val2, err := m.evalBuiltinApp(b2)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal2, ok := val2.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val2)
	}

	str2, ok := constVal2.Constant.(*syn.String)
	if !ok {
		t.Fatalf("expected String constant, got %T", constVal2.Constant)
	}

	if str2.Inner != "else" {
		t.Fatalf("expected 'else', got %v", str2.Inner)
	}
}

func TestChooseUnitBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.ChooseUnit,
		ArgCount: 0,
		Forces:   0,
	}

	// ChooseUnit takes a unit value and returns the second argument
	unitVal := &Constant{&syn.Unit{}}
	resultVal := &Constant{&syn.String{Inner: "chosen"}}

	b = b.ApplyArg(unitVal)
	b = b.ApplyArg(resultVal)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	str, ok := constVal.Constant.(*syn.String)
	if !ok {
		t.Fatalf("expected String constant, got %T", constVal.Constant)
	}

	if str.Inner != "chosen" {
		t.Fatalf("expected 'chosen', got %v", str.Inner)
	}
}

func TestFstPairBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.FstPair,
		ArgCount: 0,
		Forces:   0,
	}

	// Create a pair (1, "second")
	pair := &syn.ProtoPair{
		First:  &syn.Integer{Inner: big.NewInt(1)},
		Second: &syn.String{Inner: "second"},
	}

	v1 := &Constant{pair}
	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	intConst, ok := constVal.Constant.(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer constant, got %T", constVal.Constant)
	}

	if intConst.Inner.Int64() != 1 {
		t.Fatalf("expected 1, got %v", intConst.Inner)
	}
}

func TestFstPairBuiltinOnConstantDataPair(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.FstPair)

	pair := &syn.ProtoPair{
		FstType: &syn.TData{},
		SndType: &syn.TData{},
		First:   &syn.Data{Inner: &data.Integer{Inner: big.NewInt(1)}},
		Second:  &syn.Data{Inner: &data.ByteString{Inner: []byte("two")}},
	}

	b = b.ApplyArg(&Constant{pair})

	val := evalBuiltin(t, m, b)
	dataConst := expectMaterializedData(t, val)
	intData, ok := dataConst.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected Integer data, got %T", dataConst.Inner)
	}
	if intData.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected 1, got %v", intData.Inner)
	}
}

func TestSndPairBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.SndPair,
		ArgCount: 0,
		Forces:   0,
	}

	// Create a pair (1, "second")
	pair := &syn.ProtoPair{
		First:  &syn.Integer{Inner: big.NewInt(1)},
		Second: &syn.String{Inner: "second"},
	}

	v1 := &Constant{pair}
	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	str, ok := constVal.Constant.(*syn.String)
	if !ok {
		t.Fatalf("expected String constant, got %T", constVal.Constant)
	}

	if str.Inner != "second" {
		t.Fatalf("expected 'second', got %v", str.Inner)
	}
}

func TestSndPairBuiltinOnConstantDataPair(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.SndPair)

	pair := &syn.ProtoPair{
		FstType: &syn.TData{},
		SndType: &syn.TData{},
		First:   &syn.Data{Inner: &data.Integer{Inner: big.NewInt(1)}},
		Second:  &syn.Data{Inner: &data.ByteString{Inner: []byte("two")}},
	}

	b = b.ApplyArg(&Constant{pair})

	val := evalBuiltin(t, m, b)
	dataConst := expectMaterializedData(t, val)
	bytesData, ok := dataConst.Inner.(*data.ByteString)
	if !ok {
		t.Fatalf("expected ByteString data, got %T", dataConst.Inner)
	}
	if string(bytesData.Inner) != "two" {
		t.Fatalf("expected two, got %q", string(bytesData.Inner))
	}
}

func TestConstrDataBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.ConstrData,
		ArgCount: 0,
		Forces:   0,
	}

	// ConstrData takes a constructor index and a list of data arguments
	index := &Constant{&syn.Integer{Inner: big.NewInt(0)}}
	dataList := syn.WrapProtoList(&syn.TData{},
		[]syn.IConstant{
			&syn.Data{Inner: &data.Integer{Inner: big.NewInt(42)}},
		})

	listArg := &Constant{dataList}

	b = b.ApplyArg(index)
	b = b.ApplyArg(listArg)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	dataConst := expectMaterializedData(t, val)

	// Should be a constructor data type
	constrData, ok := dataConst.Inner.(*data.Constr)
	if !ok {
		t.Fatalf("expected Constr data, got %T", dataConst.Inner)
	}

	if constrData.Tag.Cmp(big.NewInt(0)) != 0 {
		t.Fatalf("expected constructor 0, got %d", constrData.Tag)
	}
}

func TestConstrDataTagSemantics(t *testing.T) {
	twoTo64 := new(big.Int).Lsh(big.NewInt(1), 64)
	twoTo80 := new(big.Int).Lsh(big.NewInt(1), 80)
	maxWord64 := new(big.Int).Sub(new(big.Int).Set(twoTo64), big.NewInt(1))
	tests := []struct {
		name      string
		semantics SemanticsVariant
		tag       *big.Int
		wantCode  ErrorCode
	}{
		{
			name:      "variant A accepts negative",
			semantics: SemanticsVariantA,
			tag:       big.NewInt(-1),
		},
		{
			name:      "variant A accepts unbounded",
			semantics: SemanticsVariantA,
			tag:       twoTo80,
		},
		{
			name:      "variant B accepts negative",
			semantics: SemanticsVariantB,
			tag:       big.NewInt(-1),
		},
		{
			name:      "variant B accepts unbounded",
			semantics: SemanticsVariantB,
			tag:       twoTo80,
		},
		{
			name:      "variant C accepts negative",
			semantics: SemanticsVariantC,
			tag:       big.NewInt(-1),
		},
		{
			name:      "variant C accepts unbounded",
			semantics: SemanticsVariantC,
			tag:       twoTo80,
		},
		{
			name:      "variant D accepts Word64 max",
			semantics: SemanticsVariantD,
			tag:       maxWord64,
		},
		{
			name:      "variant D rejects negative",
			semantics: SemanticsVariantD,
			tag:       big.NewInt(-1),
			wantCode:  ErrCodeInvalidArgument,
		},
		{
			name:      "variant D rejects above Word64",
			semantics: SemanticsVariantD,
			tag:       twoTo64,
			wantCode:  ErrCodeOverflow,
		},
		{
			name:      "variant E accepts Word64 max",
			semantics: SemanticsVariantE,
			tag:       maxWord64,
		},
		{
			name:      "variant E rejects negative",
			semantics: SemanticsVariantE,
			tag:       big.NewInt(-1),
			wantCode:  ErrCodeInvalidArgument,
		},
		{
			name:      "variant E rejects above Word64",
			semantics: SemanticsVariantE,
			tag:       twoTo64,
			wantCode:  ErrCodeOverflow,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &EvalContext{
				CostModel:        DefaultCostModel,
				SemanticsVariant: tt.semantics,
			}
			m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, ctx)
			constructed := &syn.Apply[syn.DeBruijn]{
				Function: &syn.Apply[syn.DeBruijn]{
					Function: &syn.Builtin{DefaultFunction: builtin.ConstrData},
					Argument: &syn.Constant{
						Con: &syn.Integer{Inner: new(big.Int).Set(tt.tag)},
					},
				},
				Argument: &syn.Constant{
					Con: &syn.ProtoList{LTyp: &syn.TData{}},
				},
			}
			term := &syn.Apply[syn.DeBruijn]{
				Function: &syn.Builtin{DefaultFunction: builtin.UnConstrData},
				Argument: constructed,
			}

			value, err := m.Run(term)
			if tt.wantCode != 0 {
				if err == nil {
					t.Fatalf("expected error code %v", tt.wantCode)
				}
				builtinErr, ok := err.(*BuiltinError)
				if !ok {
					t.Fatalf("expected BuiltinError, got %T: %v", err, err)
				}
				if builtinErr.Code != tt.wantCode {
					t.Fatalf(
						"error code = %v, want %v",
						builtinErr.Code,
						tt.wantCode,
					)
				}
				return
			}
			if err != nil {
				t.Fatalf("Run returned error: %v", err)
			}
			constant, ok := value.(*syn.Constant)
			if !ok {
				t.Fatalf("Run result has type %T, want *syn.Constant", value)
			}
			pair, ok := constant.Con.(*syn.ProtoPair)
			if !ok {
				t.Fatalf(
					"Run constant has type %T, want *syn.ProtoPair",
					constant.Con,
				)
			}
			gotTag, ok := pair.First.(*syn.Integer)
			if !ok {
				t.Fatalf(
					"constructor tag result has type %T, want *syn.Integer",
					pair.First,
				)
			}
			if gotTag.Inner.Cmp(tt.tag) != 0 {
				t.Fatalf("constructor tag = %s, want %s", gotTag.Inner, tt.tag)
			}
		})
	}
}

// TestSerialiseDataOutOfRangeConstrTag checks that serialiseData encodes a
// constructor whose tag constrData accepted outside the Word64 range, as
// PlutusCore.Data.encodeData does, instead of failing the script.
func TestSerialiseDataOutOfRangeConstrTag(t *testing.T) {
	tests := []struct {
		name      string
		semantics SemanticsVariant
		tag       *big.Int
		wantHex   string
	}{
		{"variant A negative", SemanticsVariantA, big.NewInt(-1), "d866822080"},
		{"variant B negative", SemanticsVariantB, big.NewInt(-1), "d866822080"},
		{"variant C negative", SemanticsVariantC, big.NewInt(-1), "d866822080"},
		{
			"variant C above Word64",
			SemanticsVariantC,
			new(big.Int).Lsh(big.NewInt(1), 64),
			"d86682c24901000000000000000080",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &EvalContext{
				CostModel:        DefaultCostModel,
				SemanticsVariant: tt.semantics,
			}
			m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, ctx)
			term := &syn.Apply[syn.DeBruijn]{
				Function: &syn.Builtin{DefaultFunction: builtin.SerialiseData},
				Argument: &syn.Apply[syn.DeBruijn]{
					Function: &syn.Apply[syn.DeBruijn]{
						Function: &syn.Builtin{DefaultFunction: builtin.ConstrData},
						Argument: &syn.Constant{
							Con: &syn.Integer{Inner: new(big.Int).Set(tt.tag)},
						},
					},
					Argument: &syn.Constant{
						Con: &syn.ProtoList{LTyp: &syn.TData{}},
					},
				},
			}
			value, err := m.Run(term)
			if err != nil {
				t.Fatalf("Run returned error: %v", err)
			}
			constant, ok := value.(*syn.Constant)
			if !ok {
				t.Fatalf("Run result has type %T, want *syn.Constant", value)
			}
			bs, ok := constant.Con.(*syn.ByteString)
			if !ok {
				t.Fatalf("Run constant has type %T, want *syn.ByteString", constant.Con)
			}
			if got := hex.EncodeToString(bs.Inner); got != tt.wantHex {
				t.Fatalf("serialiseData = %s, want %s", got, tt.wantHex)
			}
		})
	}
}

func TestIDataBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.IData,
		ArgCount: 0,
		Forces:   0,
	}

	intVal := &Constant{&syn.Integer{Inner: big.NewInt(123)}}
	b = b.ApplyArg(intVal)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	dataConst := expectMaterializedData(t, val)

	// Should be an integer data type
	intData, ok := dataConst.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected Integer data, got %T", dataConst.Inner)
	}

	if intData.Inner.Int64() != 123 {
		t.Fatalf("expected 123, got %v", intData.Inner)
	}
}

func TestBDataBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.BData,
		ArgCount: 0,
		Forces:   0,
	}

	bsVal := &Constant{&syn.ByteString{Inner: []byte("hello")}}
	b = b.ApplyArg(bsVal)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	dataConst := expectMaterializedData(t, val)

	// Should be a byte string data type
	bsData, ok := dataConst.Inner.(*data.ByteString)
	if !ok {
		t.Fatalf("expected ByteString data, got %T", dataConst.Inner)
	}

	if string(bsData.Inner) != "hello" {
		t.Fatalf("expected 'hello', got %v", string(bsData.Inner))
	}
}

func TestListDataBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.ListData,
		ArgCount: 0,
		Forces:   0,
	}

	// Create a list of data values
	dataList := syn.WrapProtoList(&syn.TData{},
		[]syn.IConstant{
			&syn.Data{Inner: &data.Integer{Inner: big.NewInt(1)}},
			&syn.Data{Inner: &data.Integer{Inner: big.NewInt(2)}},
		})

	listArg := &Constant{dataList}

	b = b.ApplyArg(listArg)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	dataConst := expectMaterializedData(t, val)

	// Should be a list data type
	listData, ok := dataConst.Inner.(*data.List)
	if !ok {
		t.Fatalf("expected List data, got %T", dataConst.Inner)
	}

	if len(listData.Items()) != 2 {
		t.Fatalf("expected 2 items, got %d", len(listData.Items()))
	}
}

func TestKeccak_256Builtin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Keccak_256,
		ArgCount: 0,
		Forces:   0,
	}

	input := []byte("hello world")
	v1 := &Constant{&syn.ByteString{Inner: input}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	bs, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}

	// Keccak-256 should be 32 bytes
	if len(bs.Inner) != 32 {
		t.Fatalf("expected 32-byte hash, got %d bytes", len(bs.Inner))
	}
}

func TestMkConsBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.MkCons,
		ArgCount: 0,
		Forces:   0,
	}

	// MkCons takes an element and a list, returns a new list with the element prepended
	elem := &Constant{&syn.Integer{Inner: big.NewInt(0)}}
	list := syn.WrapProtoList(&syn.TInteger{},
		[]syn.IConstant{
			&syn.Integer{Inner: big.NewInt(1)},
			&syn.Integer{Inner: big.NewInt(2)},
		})

	listArg := &Constant{list}

	b = b.ApplyArg(elem)
	b = b.ApplyArg(listArg)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	// mkCons returns a cons cell; its contiguous form is the ProtoList.
	if _, ok := val.(*consConstList[syn.DeBruijn]); !ok {
		t.Fatalf("expected cons cell result, got %T", val)
	}
	constVal, ok := flattenLazyList[syn.DeBruijn](val).(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	resultList, ok := constVal.Constant.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList constant, got %T", constVal.Constant)
	}

	if len(resultList.List()) != 3 {
		t.Fatalf("expected list with 3 elements, got %d", len(resultList.List()))
	}

	// Check that 0 was prepended
	firstElem, ok := resultList.List()[0].(*syn.Integer)
	if !ok {
		t.Fatalf("expected Integer element, got %T", resultList.List()[0])
	}
	if firstElem.Inner.Int64() != 0 {
		t.Fatalf("expected first element to be 0, got %v", firstElem.Inner)
	}
}

func TestDivideIntegerByZeroBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())
	origBudget := m.ExBudget

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.DivideInteger,
		ArgCount: 0,
		Forces:   0,
	}

	dividend := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	divisor := &Constant{&syn.Integer{Inner: big.NewInt(0)}}

	b = b.ApplyArg(dividend)
	b = b.ApplyArg(divisor)

	_, err := m.evalBuiltinApp(b)
	if err == nil {
		t.Fatal("expected division by zero error, got nil")
	}
	if m.ExBudget == origBudget {
		t.Fatal("expected divideInteger to charge budget before failing")
	}
}

func TestQuotientIntegerByZeroBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())
	origBudget := m.ExBudget

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.QuotientInteger,
		ArgCount: 0,
		Forces:   0,
	}

	dividend := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	divisor := &Constant{&syn.Integer{Inner: big.NewInt(0)}}

	b = b.ApplyArg(dividend)
	b = b.ApplyArg(divisor)

	_, err := m.evalBuiltinApp(b)
	if err == nil {
		t.Fatal("expected division by zero error, got nil")
	}
	if m.ExBudget == origBudget {
		t.Fatal("expected quotientInteger to charge budget before failing")
	}
}

func TestRemainderIntegerByZeroBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())
	origBudget := m.ExBudget

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.RemainderInteger,
		ArgCount: 0,
		Forces:   0,
	}

	dividend := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	divisor := &Constant{&syn.Integer{Inner: big.NewInt(0)}}

	b = b.ApplyArg(dividend)
	b = b.ApplyArg(divisor)

	_, err := m.evalBuiltinApp(b)
	if err == nil {
		t.Fatal("expected division by zero error, got nil")
	}
	if m.ExBudget == origBudget {
		t.Fatal("expected remainderInteger to charge budget before failing")
	}
}

func TestModIntegerByZeroBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())
	origBudget := m.ExBudget

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.ModInteger,
		ArgCount: 0,
		Forces:   0,
	}

	dividend := &Constant{&syn.Integer{Inner: big.NewInt(10)}}
	divisor := &Constant{&syn.Integer{Inner: big.NewInt(0)}}

	b = b.ApplyArg(dividend)
	b = b.ApplyArg(divisor)

	_, err := m.evalBuiltinApp(b)
	if err == nil {
		t.Fatal("expected division by zero error, got nil")
	}
	if m.ExBudget == origBudget {
		t.Fatal("expected modInteger to charge budget before failing")
	}
}

func TestBls12_381_G1_AddBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G1_Add,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	g1Gen, _, _, _ := bls.Generators()

	// Create two G1 generator points
	g1 := new(bls.G1Jac).Set(&g1Gen)
	g1_2 := new(bls.G1Jac).Set(&g1Gen)

	v1 := &Constant{&syn.Bls12_381G1Element{Inner: g1}}
	v2 := &Constant{&syn.Bls12_381G1Element{Inner: g1_2}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bls12_381G1Element)
	if !ok {
		t.Fatalf(
			"expected Bls12_381G1Element constant, got %T",
			constVal.Constant,
		)
	}

	// G1 + G1 should equal 2*G1
	expected := new(bls.G1Jac).Set(&g1Gen)
	expected.Double(expected)

	if !result.Inner.Equal(expected) {
		t.Fatalf("expected G1 + G1 = 2*G1, but got different result")
	}
}

func TestBls12_381_G1_EqualBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G1_Equal,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	g1Gen, _, _, _ := bls.Generators()

	// Test equal points
	g1 := new(bls.G1Jac).Set(&g1Gen)
	g1_2 := new(bls.G1Jac).Set(&g1Gen)

	v1 := &Constant{&syn.Bls12_381G1Element{Inner: g1}}
	v2 := &Constant{&syn.Bls12_381G1Element{Inner: g1_2}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal.Constant)
	}

	if !result.Inner {
		t.Fatalf("expected equal G1 points to return true, got false")
	}

	// Test unequal points
	b2 := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G1_Equal,
		ArgCount: 0,
		Forces:   0,
	}

	g1_diff := new(bls.G1Jac).Set(&g1Gen)
	g1_diff.Double(&g1Gen) // 2*G1

	v3 := &Constant{&syn.Bls12_381G1Element{Inner: g1}}
	v4 := &Constant{&syn.Bls12_381G1Element{Inner: g1_diff}}

	b2 = b2.ApplyArg(v3)
	b2 = b2.ApplyArg(v4)

	val2, err := m.evalBuiltinApp(b2)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal2, ok := val2.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val2)
	}

	result2, ok := constVal2.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal2.Constant)
	}

	if result2.Inner {
		t.Fatalf("expected unequal G1 points to return false, got true")
	}
}

func TestBls12_381_G1_CompressBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G1_Compress,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	g1Gen, _, _, _ := bls.Generators()

	g1 := new(bls.G1Jac).Set(&g1Gen)
	v1 := &Constant{&syn.Bls12_381G1Element{Inner: g1}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}

	// G1 compression should result in 48 bytes
	if len(result.Inner) != 48 {
		t.Fatalf(
			"expected 48-byte compressed G1 point, got %d bytes",
			len(result.Inner),
		)
	}
}

func TestBls12_381_G1_NegBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G1_Neg,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	g1Gen, _, _, _ := bls.Generators()

	g1 := new(bls.G1Jac).Set(&g1Gen)
	v1 := &Constant{&syn.Bls12_381G1Element{Inner: g1}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bls12_381G1Element)
	if !ok {
		t.Fatalf(
			"expected Bls12_381G1Element constant, got %T",
			constVal.Constant,
		)
	}

	// Test that negating twice gives the original point
	negAgain := new(bls.G1Jac).Set(result.Inner)
	negAgain.Neg(negAgain)

	if !g1.Equal(negAgain) {
		t.Fatalf("expected -(-G1) = G1, but got different result")
	}
}

func TestBls12_381_G2_AddBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G2_Add,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	_, g2Gen, _, _ := bls.Generators()

	// Create two G2 generator points
	g2 := new(bls.G2Jac).Set(&g2Gen)
	g2_2 := new(bls.G2Jac).Set(&g2Gen)

	v1 := &Constant{&syn.Bls12_381G2Element{Inner: g2}}
	v2 := &Constant{&syn.Bls12_381G2Element{Inner: g2_2}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bls12_381G2Element)
	if !ok {
		t.Fatalf(
			"expected Bls12_381G2Element constant, got %T",
			constVal.Constant,
		)
	}

	// G2 + G2 should equal 2*G2
	expected := new(bls.G2Jac).Set(&g2Gen)
	expected.Double(&g2Gen)

	if !result.Inner.Equal(expected) {
		t.Fatalf("expected G2 + G2 = 2*G2, but got different result")
	}
}

func TestBls12_381_G2_EqualBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G2_Equal,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	_, g2Gen, _, _ := bls.Generators()

	// Test equal points
	g2 := new(bls.G2Jac).Set(&g2Gen)
	g2_2 := new(bls.G2Jac).Set(&g2Gen)

	v1 := &Constant{&syn.Bls12_381G2Element{Inner: g2}}
	v2 := &Constant{&syn.Bls12_381G2Element{Inner: g2_2}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal.Constant)
	}

	if !result.Inner {
		t.Fatalf("expected equal G2 points to return true, got false")
	}

	// Test unequal points
	b2 := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G2_Equal,
		ArgCount: 0,
		Forces:   0,
	}

	g2_diff := new(bls.G2Jac).Set(&g2Gen)
	g2_diff.Double(&g2Gen) // 2*G2

	v3 := &Constant{&syn.Bls12_381G2Element{Inner: g2}}
	v4 := &Constant{&syn.Bls12_381G2Element{Inner: g2_diff}}

	b2 = b2.ApplyArg(v3)
	b2 = b2.ApplyArg(v4)

	val2, err := m.evalBuiltinApp(b2)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal2, ok := val2.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val2)
	}

	result2, ok := constVal2.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal2.Constant)
	}

	if result2.Inner {
		t.Fatalf("expected unequal G2 points to return false, got true")
	}
}

func TestBls12_381_G2_CompressBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G2_Compress,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	_, g2Gen, _, _ := bls.Generators()

	g2 := new(bls.G2Jac).Set(&g2Gen)
	v1 := &Constant{&syn.Bls12_381G2Element{Inner: g2}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.ByteString)
	if !ok {
		t.Fatalf("expected ByteString constant, got %T", constVal.Constant)
	}

	// G2 compression should result in 96 bytes
	if len(result.Inner) != 96 {
		t.Fatalf(
			"expected 96-byte compressed G2 point, got %d bytes",
			len(result.Inner),
		)
	}
}

func TestBls12_381_G2_NegBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_G2_Neg,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	_, g2Gen, _, _ := bls.Generators()

	g2 := new(bls.G2Jac).Set(&g2Gen)
	v1 := &Constant{&syn.Bls12_381G2Element{Inner: g2}}

	b = b.ApplyArg(v1)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bls12_381G2Element)
	if !ok {
		t.Fatalf(
			"expected Bls12_381G2Element constant, got %T",
			constVal.Constant,
		)
	}

	// Test that negating twice gives the original point
	negAgain := new(bls.G2Jac).Set(result.Inner)
	negAgain.Neg(negAgain)

	if !g2.Equal(negAgain) {
		t.Fatalf("expected -(-G2) = G2, but got different result")
	}
}

func TestBls12_381_MillerLoopBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_MillerLoop,
		ArgCount: 0,
		Forces:   0,
	}

	// Get generator points
	g1Gen, g2Gen, _, _ := bls.Generators()

	v1 := &Constant{&syn.Bls12_381G1Element{Inner: &g1Gen}}
	v2 := &Constant{&syn.Bls12_381G2Element{Inner: &g2Gen}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bls12_381MlResult)
	if !ok {
		t.Fatalf(
			"expected Bls12_381MlResult constant, got %T",
			constVal.Constant,
		)
	}

	// The result should be a valid Miller loop result (GT element)
	if result.Inner == nil {
		t.Fatalf("expected non-nil Miller loop result")
	}
}

func TestBls12_381_MulMlResultBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_MulMlResult,
		ArgCount: 0,
		Forces:   0,
	}

	// First create two Miller loop results
	// Create first Miller loop result using generators
	g1Gen, g2Gen, _, _ := bls.Generators()
	var g1Affine bls.G1Affine
	g1Affine.FromJacobian(&g1Gen)
	var g2Affine bls.G2Affine
	g2Affine.FromJacobian(&g2Gen)
	ml1, err := bls.MillerLoop(
		[]bls.G1Affine{g1Affine},
		[]bls.G2Affine{g2Affine},
	)
	if err != nil {
		t.Fatalf("failed to create Miller loop result: %v", err)
	}

	// Create second Miller loop result (identity)
	ml2 := new(bls.GT).SetOne()

	v1 := &Constant{&syn.Bls12_381MlResult{Inner: &ml1}}
	v2 := &Constant{&syn.Bls12_381MlResult{Inner: ml2}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bls12_381MlResult)
	if !ok {
		t.Fatalf(
			"expected Bls12_381MlResult constant, got %T",
			constVal.Constant,
		)
	}

	// The result should be a valid GT element
	if result.Inner == nil {
		t.Fatalf("expected non-nil MulMlResult")
	}
}

func TestBls12_381_FinalVerifyBuiltin(t *testing.T) {
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, testEvalContext())

	b := &Builtin[syn.DeBruijn]{
		Func:     builtin.Bls12_381_FinalVerify,
		ArgCount: 0,
		Forces:   0,
	}

	// Create two Miller loop results for verification
	// First result: identity element
	gt1 := new(bls.GT).SetOne()

	// Second result: also identity element (so verification should pass)
	gt2 := new(bls.GT).SetOne()

	v1 := &Constant{&syn.Bls12_381MlResult{Inner: gt1}}
	v2 := &Constant{&syn.Bls12_381MlResult{Inner: gt2}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val, err := m.evalBuiltinApp(b)
	if err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}

	constVal, ok := val.(*Constant)
	if !ok {
		t.Fatalf("expected Constant result, got %T", val)
	}

	result, ok := constVal.Constant.(*syn.Bool)
	if !ok {
		t.Fatalf("expected Bool constant, got %T", constVal.Constant)
	}

	// Final verification of two identity elements should return true
	if !result.Inner {
		t.Fatalf(
			"expected final verification of identity elements to return true, got false",
		)
	}
}

func TestLessThanIntegerBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		arg1     int64
		arg2     int64
		expected bool
	}{
		{"less than true", 5, 10, true},
		{"less than false", 10, 5, false},
		{"equal", 5, 5, false},
		{"negative numbers", -10, -5, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.LessThanInteger)

			v1 := &Constant{&syn.Integer{Inner: big.NewInt(tt.arg1)}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.arg2)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			boolVal := expectBool(t, constVal)

			if boolVal.Inner != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, boolVal.Inner)
			}
		})
	}
}

func TestLessThanEqualsIntegerBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		arg1     int64
		arg2     int64
		expected bool
	}{
		{"less than true", 5, 10, true},
		{"less than false", 10, 5, false},
		{"equal", 5, 5, true},
		{"negative numbers", -10, -5, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.LessThanEqualsInteger)

			v1 := &Constant{&syn.Integer{Inner: big.NewInt(tt.arg1)}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.arg2)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			boolVal := expectBool(t, constVal)

			if boolVal.Inner != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, boolVal.Inner)
			}
		})
	}
}

func TestConsByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		byte     uint8
		bs       []byte
		expected []byte
	}{
		{"prepend to empty", 0x42, []byte{}, []byte{0x42}},
		{
			"prepend to non-empty",
			0x01,
			[]byte{0x02, 0x03},
			[]byte{0x01, 0x02, 0x03},
		},
		{"prepend zero", 0x00, []byte{0x01}, []byte{0x00, 0x01}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ConsByteString)

			v1 := &Constant{&syn.Integer{Inner: big.NewInt(int64(tt.byte))}}
			v2 := &Constant{&syn.ByteString{Inner: tt.bs}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bsVal := expectByteString(t, constVal)

			if !bytes.Equal(bsVal.Inner, tt.expected) {
				t.Errorf("expected %v, got %v", tt.expected, bsVal.Inner)
			}
		})
	}
}

// TestTypedErrorsBuiltinValidation tests that each builtin error path that was
// previously returning bare fmt.Errorf values now returns a typed *BuiltinError.
func TestTypedErrorsBuiltinValidation(t *testing.T) {
	// verifyEd25519Signature: invalid public key length (line ~1227)
	t.Run("verifyEd25519Signature/invalid_pubkey_length", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.VerifyEd25519Signature)

		// Use a 10-byte public key (not 32)
		shortKey := make([]byte, 10)
		msg := []byte("hello")
		sig := make([]byte, ed25519.SignatureSize)

		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: shortKey}})
		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: msg}})
		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: sig}})

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for invalid public key length, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	// verifyEd25519Signature: invalid signature length (line ~1234)
	t.Run(
		"verifyEd25519Signature/invalid_signature_length",
		func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.VerifyEd25519Signature)

			validKey := make([]byte, ed25519.PublicKeySize)
			msg := []byte("hello")
			shortSig := make([]byte, 10) // not 64

			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: validKey}})
			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: msg}})
			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: shortSig}})

			_, err := evalBuiltinWithError(t, m, b)
			if err == nil {
				t.Fatal("expected error for invalid signature length, got nil")
			}
			var builtinErr *BuiltinError
			if !errors.As(err, &builtinErr) {
				t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
			}
			if builtinErr.Code != ErrCodeInvalidArgument {
				t.Fatalf(
					"expected ErrCodeInvalidArgument, got %v",
					builtinErr.Code,
				)
			}
		},
	)

	// verifySchnorrSecp256k1Signature: schnorr.ParsePubKey returns raw error (line ~1469)
	t.Run("verifySchnorrSecp256k1Signature/invalid_pubkey", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.VerifySchnorrSecp256k1Signature)

		// 32-byte key that is invalid (all zeros is not a valid Schnorr pubkey)
		invalidKey := make([]byte, 32)
		msg := []byte("hello")
		sig := make([]byte, 64)

		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: invalidKey}})
		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: msg}})
		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: sig}})

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for invalid Schnorr public key, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	// integerToByteString: negative input (line ~2974)
	t.Run("integerToByteString/negative_input", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.IntegerToByteString)

		b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
		b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(4)}})
		b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(-1)}})

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for negative input, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	t.Run(
		"integerToByteString/large_negative_input_is_metered_before_error",
		func(t *testing.T) {
			m := newTestMachine()
			m.ExBudget = ExBudget{}
			b := newTestBuiltin(builtin.IntegerToByteString)
			large := new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 4096))

			b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(4)}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: large}})

			_, err := evalBuiltinWithError(t, m, b)
			var budgetErr *BudgetError
			if !errors.As(err, &budgetErr) {
				t.Fatalf(
					"expected cost failure before invalid-input error, got %T: %v",
					err,
					err,
				)
			}
		},
	)

	t.Run(
		"integerToByteString/large_negative_input_error_is_bounded",
		func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.IntegerToByteString)
			large := new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 4096))

			b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(4)}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: large}})

			_, err := evalBuiltinWithError(t, m, b)
			var builtinErr *BuiltinError
			if !errors.As(err, &builtinErr) {
				t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
			}
			want := "negative input (sign=-1, bit length=4097)"
			if builtinErr.Message != want {
				t.Fatalf("message = %q, want %q", builtinErr.Message, want)
			}
		},
	)

	// integerToByteString: negative size (line ~2989)
	t.Run("integerToByteString/negative_size", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.IntegerToByteString)

		b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
		b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(-1)}})
		b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(5)}})

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for negative size, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	// integerToByteString: zero size with large input (line ~3028)
	t.Run("integerToByteString/zero_size_large_input", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.IntegerToByteString)

		// Build a number that requires more than max bytes
		// IntegerToByteStringMaximumOutputLength is 8192 bytes = 65536 bits
		// So we need a number with more than 65536 bits
		large := new(
			big.Int,
		).Lsh(big.NewInt(1), 8*IntegerToByteStringMaximumOutputLength)

		b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(0)}},
		) // size=0 means auto
		b = b.ApplyArg(&Constant{&syn.Integer{Inner: large}})

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal(
				"expected error for zero-size with too-large input, got nil",
			)
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeOverflow {
			t.Fatalf("expected ErrCodeOverflow, got %v", builtinErr.Code)
		}
	})

	// integerToByteString: size too small for input (line ~3048)
	t.Run("integerToByteString/size_too_small", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.IntegerToByteString)

		b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(1)}},
		) // size=1
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(0xABCD)}},
		) // needs 2 bytes

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for size too small, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	// writeBits: non-integer in indices list (line ~3486)
	t.Run("writeBits/non_integer_in_list", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.WriteBits)

		bs := []byte{0xFF}
		// Create a list containing a non-integer element (a ByteString instead)
		indices := syn.WrapProtoList(&syn.TInteger{},
			[]syn.IConstant{
				&syn.ByteString{Inner: []byte{0x01}}, // wrong type!
			})

		b = b.ApplyArg(&Constant{&syn.ByteString{Inner: bs}})
		b = b.ApplyArg(&Constant{indices})
		b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for non-integer in list, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	// replicateByte: byte value out of range (line ~3586)
	t.Run("replicateByte/byte_out_of_range", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.ReplicateByte)

		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(4)}},
		) // size=4
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(256)}},
		) // byte=256, out of range

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for byte value out of range, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	t.Run(
		"replicateByte/cost_is_charged_before_invalid_byte_error",
		func(t *testing.T) {
			m := newTestMachine()
			m.ExBudget = ExBudget{}
			b := newTestBuiltin(builtin.ReplicateByte)

			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(4)}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(256)}})

			_, err := evalBuiltinWithError(t, m, b)
			var budgetErr *BudgetError
			if !errors.As(err, &budgetErr) {
				t.Fatalf(
					"expected cost failure before invalid-input error, got %T: %v",
					err,
					err,
				)
			}
		},
	)

	t.Run(
		"replicateByte/large_byte_value_error_is_bounded",
		func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ReplicateByte)
			large := new(big.Int).Lsh(big.NewInt(1), 4096)

			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(4)}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: large}})

			_, err := evalBuiltinWithError(t, m, b)
			var builtinErr *BuiltinError
			if !errors.As(err, &builtinErr) {
				t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
			}
			want := "byte value out of bounds (sign=1, bit length=4097; want 0-255)"
			if builtinErr.Message != want {
				t.Fatalf("message = %q, want %q", builtinErr.Message, want)
			}
		},
	)

	// expModInteger: 0^negative is undefined (line ~3952)
	t.Run("expModInteger/zero_to_negative_exponent", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.ExpModInteger)

		b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(0)}}) // base=0
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(-1)}},
		) // exponent=-1
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(5)}},
		) // modulus=5

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for 0^(-1), got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	// expModInteger: base not invertible modulo m (line ~3964)
	t.Run("expModInteger/not_invertible", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.ExpModInteger)

		// 2^(-1) mod 4 is undefined because gcd(2,4) = 2 != 1
		b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(2)}}) // base=2
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(-1)}},
		) // exponent=-1
		b = b.ApplyArg(
			&Constant{&syn.Integer{Inner: big.NewInt(4)}},
		) // modulus=4

		_, err := evalBuiltinWithError(t, m, b)
		if err == nil {
			t.Fatal("expected error for non-invertible base, got nil")
		}
		var builtinErr *BuiltinError
		if !errors.As(err, &builtinErr) {
			t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
		}
		if builtinErr.Code != ErrCodeInvalidArgument {
			t.Fatalf("expected ErrCodeInvalidArgument, got %v", builtinErr.Code)
		}
	})

	t.Run(
		"expModInteger/large_invalid_integer_errors_are_bounded",
		func(t *testing.T) {
			large := new(big.Int).Lsh(big.NewInt(1), 4096)
			for _, tt := range []struct {
				name string
				base *big.Int
				exp  *big.Int
				mod  *big.Int
			}{
				{name: "zero base", base: big.NewInt(0), exp: new(big.Int).Neg(large), mod: big.NewInt(5)},
				{name: "non-invertible", base: new(big.Int).Lsh(big.NewInt(1), 4096), exp: big.NewInt(-1), mod: new(big.Int).Lsh(big.NewInt(1), 4000)},
			} {
				t.Run(tt.name, func(t *testing.T) {
					m := newTestMachine()
					b := newTestBuiltin(builtin.ExpModInteger)
					b = b.ApplyArg(&Constant{&syn.Integer{Inner: tt.base}})
					b = b.ApplyArg(&Constant{&syn.Integer{Inner: tt.exp}})
					b = b.ApplyArg(&Constant{&syn.Integer{Inner: tt.mod}})

					_, err := evalBuiltinWithError(t, m, b)
					var builtinErr *BuiltinError
					if !errors.As(err, &builtinErr) {
						t.Fatalf("expected *BuiltinError, got %T: %v", err, err)
					}
					if len(builtinErr.Message) > 160 {
						t.Fatalf(
							"error message is not bounded (%d bytes): %q",
							len(builtinErr.Message),
							builtinErr.Message,
						)
					}
					if !strings.Contains(builtinErr.Message, "bit length=") {
						t.Fatalf(
							"error message lacks bounded integer metadata: %q",
							builtinErr.Message,
						)
					}
				})
			}
		},
	)
}

func TestSliceByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		skip     int64
		take     int64
		bs       []byte
		expected []byte
	}{
		{
			"full slice",
			0,
			3,
			[]byte{0x01, 0x02, 0x03},
			[]byte{0x01, 0x02, 0x03},
		},
		{"skip 1 take 1", 1, 1, []byte{0x01, 0x02, 0x03}, []byte{0x02}},
		{"take 0", 1, 0, []byte{0x01, 0x02, 0x03}, []byte{}},
		{"out of bounds", 0, 10, []byte{0x01, 0x02}, []byte{0x01, 0x02}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.SliceByteString)

			v1 := &Constant{&syn.Integer{Inner: big.NewInt(tt.skip)}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.take)}}
			v3 := &Constant{&syn.ByteString{Inner: tt.bs}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)
			b = b.ApplyArg(v3)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bsVal := expectByteString(t, constVal)

			if !bytes.Equal(bsVal.Inner, tt.expected) {
				t.Errorf("expected %v, got %v", tt.expected, bsVal.Inner)
			}
		})
	}
}

func TestIndexByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		bs       []byte
		index    int64
		expected uint8
	}{
		{"first byte", []byte{0x01, 0x02, 0x03}, 0, 0x01},
		{"middle byte", []byte{0x01, 0x02, 0x03}, 1, 0x02},
		{"last byte", []byte{0x01, 0x02, 0x03}, 2, 0x03},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.IndexByteString)

			v1 := &Constant{&syn.ByteString{Inner: tt.bs}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.index)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			intVal := expectInteger(t, constVal)

			if intVal.Inner.Uint64() != uint64(tt.expected) {
				t.Errorf(
					"expected %v, got %v",
					tt.expected,
					intVal.Inner.Uint64(),
				)
			}
		})
	}
}

func TestLessThanEqualsByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		arg1     []byte
		arg2     []byte
		expected bool
	}{
		{"less than true", []byte{1, 2}, []byte{1, 3}, true},
		{"less than false", []byte{1, 3}, []byte{1, 2}, false},
		{"equal", []byte{1, 2}, []byte{1, 2}, true},
		{"different lengths", []byte{1}, []byte{1, 2}, true},
		{"empty vs non-empty", []byte{}, []byte{1}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.LessThanEqualsByteString)

			v1 := &Constant{&syn.ByteString{Inner: tt.arg1}}
			v2 := &Constant{&syn.ByteString{Inner: tt.arg2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			boolVal := expectBool(t, constVal)

			if boolVal.Inner != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, boolVal.Inner)
			}
		})
	}
}

func TestVerifyEd25519SignatureBuiltin(t *testing.T) {
	// Generate a key pair
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("failed to generate ed25519 key: %v", err)
	}

	message := []byte("test message")
	signature := ed25519.Sign(privateKey, message)

	// Test valid signature
	t.Run("valid signature", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.VerifyEd25519Signature)

		v1 := &Constant{&syn.ByteString{Inner: publicKey}}
		v2 := &Constant{&syn.ByteString{Inner: message}}
		v3 := &Constant{&syn.ByteString{Inner: signature}}

		b = b.ApplyArg(v1)
		b = b.ApplyArg(v2)
		b = b.ApplyArg(v3)

		val := evalBuiltin(t, m, b)
		constVal := expectConstant(t, val)
		boolVal := expectBool(t, constVal)

		if !boolVal.Inner {
			t.Errorf("expected true for valid signature, got false")
		}
	})

	// Test invalid signature
	t.Run("invalid signature", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.VerifyEd25519Signature)

		invalidSig := make([]byte, ed25519.SignatureSize)
		copy(invalidSig, signature)
		invalidSig[0] ^= 1 // Flip a bit

		v1 := &Constant{&syn.ByteString{Inner: publicKey}}
		v2 := &Constant{&syn.ByteString{Inner: message}}
		v3 := &Constant{&syn.ByteString{Inner: invalidSig}}

		b = b.ApplyArg(v1)
		b = b.ApplyArg(v2)
		b = b.ApplyArg(v3)

		val := evalBuiltin(t, m, b)
		constVal := expectConstant(t, val)
		boolVal := expectBool(t, constVal)

		if boolVal.Inner {
			t.Errorf("expected false for invalid signature, got true")
		}
	})

	// Test wrong public key
	t.Run("wrong public key", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.VerifyEd25519Signature)

		wrongPubKey := make([]byte, ed25519.PublicKeySize)
		copy(wrongPubKey, publicKey)
		wrongPubKey[0] ^= 1

		v1 := &Constant{&syn.ByteString{Inner: wrongPubKey}}
		v2 := &Constant{&syn.ByteString{Inner: message}}
		v3 := &Constant{&syn.ByteString{Inner: signature}}

		b = b.ApplyArg(v1)
		b = b.ApplyArg(v2)
		b = b.ApplyArg(v3)

		val := evalBuiltin(t, m, b)
		constVal := expectConstant(t, val)
		boolVal := expectBool(t, constVal)

		if boolVal.Inner {
			t.Errorf("expected false for wrong public key, got true")
		}
	})
}

func TestBlake2B224Builtin(t *testing.T) {
	tests := []struct {
		name        string
		input       []byte
		expectedLen int
	}{
		{"empty", []byte{}, 28},
		{"hello", []byte("hello"), 28},
		{"long input", []byte("this is a longer input for hashing"), 28},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.Blake2b_224)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bs := expectByteString(t, constVal)

			if len(bs.Inner) != tt.expectedLen {
				t.Errorf(
					"expected hash length %d, got %d",
					tt.expectedLen,
					len(bs.Inner),
				)
			}
		})
	}
}

func TestEncodeUtf8Builtin(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected []byte
	}{
		{"empty", "", []byte{}},
		{"ascii", "hello", []byte("hello")},
		{"unicode", "héllo", []byte("héllo")},
		{"emoji", "🚀", []byte("🚀")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.EncodeUtf8)

			v1 := &Constant{&syn.String{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bs := expectByteString(t, constVal)

			if !bytes.Equal(bs.Inner, tt.expected) {
				t.Errorf("expected %v, got %v", tt.expected, bs.Inner)
			}
		})
	}
}

func TestDecodeUtf8Builtin(t *testing.T) {
	tests := []struct {
		name       string
		input      []byte
		expected   string
		shouldFail bool
	}{
		{"empty", []byte{}, "", false},
		{"ascii", []byte("hello"), "hello", false},
		{"unicode", []byte("héllo"), "héllo", false},
		{"emoji", []byte("🚀"), "🚀", false},
		{"invalid utf8", []byte{0xff, 0xfe, 0xfd}, "", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.DecodeUtf8)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val, err := m.evalBuiltinApp(b)
			if tt.shouldFail {
				if err == nil {
					t.Errorf("expected error for invalid UTF-8, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("evalBuiltinApp returned error: %v", err)
			}

			constVal := expectConstant(t, val)
			str := expectString(t, constVal)

			if str.Inner != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, str.Inner)
			}
		})
	}
}

func TestTraceBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.Trace)

	message := "debug message"
	returnValue := &Constant{&syn.Integer{Inner: big.NewInt(42)}}

	v1 := &Constant{&syn.String{Inner: message}}
	v2 := returnValue

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	i := expectInteger(t, constVal)

	if i.Inner.Cmp(big.NewInt(42)) != 0 {
		t.Errorf("expected 42, got %v", i.Inner)
	}

	if len(m.Logs) != 1 || m.Logs[0] != message {
		t.Errorf("expected log %q, got %v", message, m.Logs)
	}
}

func TestTraceBuiltinPreservesEscapes(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.Trace)

	message := `debug\nmessage`
	returnValue := &Constant{&syn.Integer{Inner: big.NewInt(42)}}

	b = b.ApplyArg(&Constant{&syn.String{Inner: message}})
	b = b.ApplyArg(returnValue)

	if _, err := m.evalBuiltinApp(b); err != nil {
		t.Fatalf("evalBuiltinApp returned error: %v", err)
	}
	if len(m.Logs) != 1 || m.Logs[0] != message {
		t.Fatalf("expected raw log %q, got %v", message, m.Logs)
	}
}

func TestChooseListBuiltin(t *testing.T) {
	emptyBranch := &Constant{&syn.String{Inner: "empty"}}
	otherwiseBranch := &Constant{&syn.String{Inner: "not empty"}}

	t.Run("empty list", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.ChooseList)

		emptyList := &Constant{syn.WrapProtoList(nil, []syn.IConstant{})}
		v1 := emptyList
		v2 := emptyBranch
		v3 := otherwiseBranch

		b = b.ApplyArg(v1)
		b = b.ApplyArg(v2)
		b = b.ApplyArg(v3)

		val := evalBuiltin(t, m, b)
		if val != emptyBranch {
			t.Errorf("expected empty branch, got %v", val)
		}
	})

	t.Run("non-empty list", func(t *testing.T) {
		m := newTestMachine()
		b := newTestBuiltin(builtin.ChooseList)

		nonEmptyList := &Constant{syn.WrapProtoList(nil, []syn.IConstant{&syn.Integer{Inner: big.NewInt(1)}})}
		v1 := nonEmptyList
		v2 := emptyBranch
		v3 := otherwiseBranch

		b = b.ApplyArg(v1)
		b = b.ApplyArg(v2)
		b = b.ApplyArg(v3)

		val := evalBuiltin(t, m, b)
		if val != otherwiseBranch {
			t.Errorf("expected otherwise branch, got %v", val)
		}
	})
}

func TestRipemd160Builtin(t *testing.T) {
	tests := []struct {
		name        string
		input       []byte
		expectedLen int
	}{
		{"empty", []byte{}, 20},
		{"hello", []byte("hello"), 20},
		{"long input", []byte("this is a longer input for hashing"), 20},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.Ripemd_160)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			bs := expectByteString(t, constVal)

			if len(bs.Inner) != tt.expectedLen {
				t.Errorf(
					"expected hash length %d, got %d",
					tt.expectedLen,
					len(bs.Inner),
				)
			}
		})
	}
}

func TestMkNilDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MkNilData)

	unit := &Constant{&syn.Unit{}}

	b = b.ApplyArg(unit)

	val := evalBuiltin(t, m, b)
	list := expectMaterializedProtoList(t, val)

	if len(list.List()) != 0 {
		t.Errorf("expected empty list, got %d elements", len(list.List()))
	}

	// Check that it's a data list
	if _, ok := list.LTyp.(*syn.TData); !ok {
		t.Errorf("expected data type, got %T", list.LTyp)
	}
}

func TestMkNilPairDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MkNilPairData)

	unit := &Constant{&syn.Unit{}}

	b = b.ApplyArg(unit)

	val := evalBuiltin(t, m, b)
	list := expectMaterializedProtoList(t, val)

	if len(list.List()) != 0 {
		t.Errorf("expected empty list, got %d elements", len(list.List()))
	}

	// Check that it's a pair[data,data] list
	if pairType, ok := list.LTyp.(*syn.TPair); ok {
		if _, ok1 := pairType.First.(*syn.TData); !ok1 {
			t.Errorf("expected first type data, got %T", pairType.First)
		}
		if _, ok2 := pairType.Second.(*syn.TData); !ok2 {
			t.Errorf("expected second type data, got %T", pairType.Second)
		}
	} else {
		t.Errorf("expected pair type, got %T", list.LTyp)
	}
}

func TestMkPairDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MkPairData)

	// Create two data values
	data1 := &syn.Data{Inner: &data.Integer{Inner: big.NewInt(42)}}
	data2 := &syn.Data{Inner: &data.ByteString{Inner: []byte("hello")}}

	v1 := &Constant{data1}
	v2 := &Constant{data2}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)

	val := evalBuiltin(t, m, b)
	pair := expectMaterializedProtoPair(t, val)

	// Check the values
	fstData, ok := pair.First.(*syn.Data)
	if !ok {
		t.Fatalf("expected *syn.Data for first, got %T", pair.First)
	}
	sndData, ok := pair.Second.(*syn.Data)
	if !ok {
		t.Fatalf("expected *syn.Data for second, got %T", pair.Second)
	}

	fstInt, ok := fstData.Inner.(*data.Integer)
	if !ok {
		t.Fatalf(
			"expected *data.Integer for first inner, got %T",
			fstData.Inner,
		)
	}
	if fstInt.Inner.Cmp(big.NewInt(42)) != 0 {
		t.Errorf("expected first value 42, got %v", fstInt.Inner)
	}

	sndBS, ok := sndData.Inner.(*data.ByteString)
	if !ok {
		t.Fatalf(
			"expected *data.ByteString for second inner, got %T",
			sndData.Inner,
		)
	}
	if string(sndBS.Inner) != "hello" {
		t.Errorf("expected second value 'hello', got %s", string(sndBS.Inner))
	}
}

func TestSerialiseDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.SerialiseData)

	// Create a data value
	dataVal := &syn.Data{Inner: &data.Integer{Inner: big.NewInt(42)}}

	v1 := &Constant{dataVal}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	bs := expectByteString(t, constVal)

	// The result should be valid CBOR encoding
	if len(bs.Inner) == 0 {
		t.Errorf("expected non-empty byte string")
	}

	// We can verify by decoding it back
	decoded, err := data.Decode(bs.Inner)
	if err != nil {
		t.Errorf("failed to decode serialized data: %v", err)
	}

	if intData, ok := decoded.(*data.Integer); ok {
		if intData.Inner.Cmp(big.NewInt(42)) != 0 {
			t.Errorf("expected 42, got %v", intData.Inner)
		}
	} else {
		t.Errorf("expected Integer, got %T", decoded)
	}
}

func TestUnIDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.UnIData)

	// Create a data value containing an integer
	dataVal := &syn.Data{Inner: &data.Integer{Inner: big.NewInt(123)}}

	v1 := &Constant{dataVal}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	integer := expectInteger(t, constVal)

	if integer.Inner.Cmp(big.NewInt(123)) != 0 {
		t.Errorf("expected 123, got %v", integer.Inner)
	}
}

func TestUnBDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.UnBData)

	// Create a data value containing a byte string
	dataVal := &syn.Data{Inner: &data.ByteString{Inner: []byte("hello")}}

	v1 := &Constant{dataVal}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	bs := expectByteString(t, constVal)

	if string(bs.Inner) != "hello" {
		t.Errorf("expected 'hello', got %s", string(bs.Inner))
	}
}

func TestUnListDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.UnListData)

	// Create a data value containing a list
	list := data.WrapList([]data.PlutusData{
		&data.Integer{Inner: big.NewInt(1)},
		&data.Integer{Inner: big.NewInt(2)},
		&data.Integer{Inner: big.NewInt(3)},
	})

	dataVal := &syn.Data{Inner: list}

	v1 := &Constant{dataVal}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	constVal, ok, err := materializeConstantValue[syn.DeBruijn](val)
	if err != nil {
		t.Fatalf("failed to materialize list-like constant result: %v", err)
	}
	if !ok {
		t.Fatalf("expected list-like constant result, got %T", val)
	}
	protoList, ok := constVal.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList constant, got %T", constVal)
	}

	if len(protoList.List()) != 3 {
		t.Errorf("expected list of length 3, got %d", len(protoList.List()))
	}

	// Check first element
	if data1, ok := protoList.List()[0].(*syn.Data); ok {
		if intData, ok := data1.Inner.(*data.Integer); ok {
			if intData.Inner.Cmp(big.NewInt(1)) != 0 {
				t.Errorf("expected first element 1, got %v", intData.Inner)
			}
		} else {
			t.Errorf("expected first element to be Integer, got %T", data1.Inner)
		}
	} else {
		t.Errorf("expected first element to be Data, got %T", protoList.List()[0])
	}
}

func TestUnMapDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.UnMapData)

	// Create a data value containing a map
	dataMap := data.WrapMap([][2]data.PlutusData{
		{
			&data.Integer{Inner: big.NewInt(1)},
			&data.ByteString{Inner: []byte("one")},
		},
		{
			&data.Integer{Inner: big.NewInt(2)},
			&data.ByteString{Inner: []byte("two")},
		},
	})

	dataVal := &syn.Data{Inner: dataMap}

	v1 := &Constant{dataVal}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	constVal, ok, err := materializeConstantValue[syn.DeBruijn](val)
	if err != nil {
		t.Fatalf("failed to materialize list-like constant result: %v", err)
	}
	if !ok {
		t.Fatalf("expected list-like constant result, got %T", val)
	}
	protoList, ok := constVal.(*syn.ProtoList)
	if !ok {
		t.Fatalf("expected ProtoList constant, got %T", constVal)
	}

	if len(protoList.List()) != 2 {
		t.Errorf("expected list of length 2, got %d", len(protoList.List()))
	}

	// Check first pair
	if pair, ok := protoList.List()[0].(*syn.ProtoPair); ok {
		if keyData, ok := pair.First.(*syn.Data); ok {
			if keyInt, ok := keyData.Inner.(*data.Integer); ok {
				if keyInt.Inner.Cmp(big.NewInt(1)) != 0 {
					t.Errorf("expected key 1, got %v", keyInt.Inner)
				}
			} else {
				t.Errorf("expected key to be Integer, got %T", keyData.Inner)
			}
		} else {
			t.Errorf("expected first to be Data, got %T", pair.First)
		}

		if valData, ok := pair.Second.(*syn.Data); ok {
			if valBS, ok := valData.Inner.(*data.ByteString); ok {
				if string(valBS.Inner) != "one" {
					t.Errorf(
						"expected value 'one', got %s",
						string(valBS.Inner),
					)
				}
			} else {
				t.Errorf("expected value to be ByteString, got %T", valData.Inner)
			}
		} else {
			t.Errorf("expected second to be Data, got %T", pair.Second)
		}
	} else {
		t.Errorf("expected first element to be ProtoPair, got %T", protoList.List()[0])
	}
}

func TestMkConsBuiltinOnDataListValue(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MkCons)

	head := m.allocDataValue(&data.Integer{Inner: big.NewInt(0)})
	tail := m.allocDataListValue([]data.PlutusData{
		&data.Integer{Inner: big.NewInt(1)},
		&data.Integer{Inner: big.NewInt(2)},
	})

	b = b.ApplyArg(head)
	b = b.ApplyArg(tail)

	val := evalBuiltin(t, m, b)
	protoList := expectMaterializedProtoList(t, val)
	if len(protoList.List()) != 3 {
		t.Fatalf("expected list with 3 elements, got %d", len(protoList.List()))
	}
	first, ok := protoList.List()[0].(*syn.Data)
	if !ok {
		t.Fatalf("expected first element Data, got %T", protoList.List()[0])
	}
	firstInt, ok := first.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected first inner Integer, got %T", first.Inner)
	}
	if firstInt.Inner.Cmp(big.NewInt(0)) != 0 {
		t.Fatalf("expected first value 0, got %v", firstInt.Inner)
	}
}

// TestMkConsDataValueOntoConstantList reproduces a regression where a dataValue
// (optimized PlutusData wrapper) is consed onto a regular Constant ProtoList.
// The unwrapConstant function must handle dataValue, not just *Constant.
func TestMkConsDataValueOntoConstantList(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MkCons)

	// Left: a dataValue (the optimized type)
	head := m.allocDataValue(&data.Integer{Inner: big.NewInt(42)})

	// Right: a regular Constant ProtoList of Data
	tail := &Constant{
		syn.WrapProtoList(&syn.TData{},
			[]syn.IConstant{
				&syn.Data{Inner: &data.Integer{Inner: big.NewInt(1)}},
				&syn.Data{Inner: &data.Integer{Inner: big.NewInt(2)}},
			}),
	}

	b = b.ApplyArg(head)
	b = b.ApplyArg(tail)

	val := evalBuiltin(t, m, b)
	resultList := expectMaterializedProtoList(t, val)

	expectedValues := []int64{42, 1, 2}
	if len(resultList.List()) != len(expectedValues) {
		t.Fatalf(
			"expected list with %d elements, got %d",
			len(expectedValues),
			len(resultList.List()),
		)
	}

	for i, expectedValue := range expectedValues {
		dataElem, ok := resultList.List()[i].(*syn.Data)
		if !ok {
			t.Fatalf(
				"expected element %d to be Data, got %T",
				i,
				resultList.List()[i],
			)
		}
		intElem, ok := dataElem.Inner.(*data.Integer)
		if !ok {
			t.Fatalf(
				"expected element %d inner to be Integer, got %T",
				i,
				dataElem.Inner,
			)
		}
		if intElem.Inner.Cmp(big.NewInt(expectedValue)) != 0 {
			t.Fatalf(
				"expected element %d value %d, got %v",
				i,
				expectedValue,
				intElem.Inner,
			)
		}
	}
}

func TestHeadListBuiltinOnDataMapValue(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.HeadList)

	mapList := m.allocDataMapValue([][2]data.PlutusData{
		{
			&data.Integer{Inner: big.NewInt(1)},
			&data.ByteString{Inner: []byte("one")},
		},
		{
			&data.Integer{Inner: big.NewInt(2)},
			&data.ByteString{Inner: []byte("two")},
		},
	})

	b = b.ApplyArg(mapList)

	val := evalBuiltin(t, m, b)
	pair := expectMaterializedProtoPair(t, val)

	keyData, ok := pair.First.(*syn.Data)
	if !ok {
		t.Fatalf("expected first to be Data, got %T", pair.First)
	}
	keyInt, ok := keyData.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected key to be Integer, got %T", keyData.Inner)
	}
	if keyInt.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected key 1, got %v", keyInt.Inner)
	}

	valData, ok := pair.Second.(*syn.Data)
	if !ok {
		t.Fatalf("expected second to be Data, got %T", pair.Second)
	}
	valBS, ok := valData.Inner.(*data.ByteString)
	if !ok {
		t.Fatalf("expected value to be ByteString, got %T", valData.Inner)
	}
	if string(valBS.Inner) != "one" {
		t.Fatalf("expected value 'one', got %q", string(valBS.Inner))
	}
}

func TestTailListBuiltinOnDataMapValue(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.TailList)

	mapList := m.allocDataMapValue([][2]data.PlutusData{
		{
			&data.Integer{Inner: big.NewInt(1)},
			&data.ByteString{Inner: []byte("one")},
		},
		{
			&data.Integer{Inner: big.NewInt(2)},
			&data.ByteString{Inner: []byte("two")},
		},
	})

	b = b.ApplyArg(mapList)

	val := evalBuiltin(t, m, b)
	protoList := expectMaterializedProtoList(t, val)
	if len(protoList.List()) != 1 {
		t.Fatalf("expected tail list of length 1, got %d", len(protoList.List()))
	}

	pair, ok := protoList.List()[0].(*syn.ProtoPair)
	if !ok {
		t.Fatalf("expected pair element, got %T", protoList.List()[0])
	}
	keyData, ok := pair.First.(*syn.Data)
	if !ok {
		t.Fatalf("expected first to be Data, got %T", pair.First)
	}
	keyInt, ok := keyData.Inner.(*data.Integer)
	if !ok {
		t.Fatalf("expected key to be Integer, got %T", keyData.Inner)
	}
	if keyInt.Inner.Cmp(big.NewInt(2)) != 0 {
		t.Fatalf("expected key 2, got %v", keyInt.Inner)
	}
}

func TestMapDataBuiltinOnDataMapValue(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MapData)

	mapList := m.allocDataMapValue([][2]data.PlutusData{
		{
			&data.Integer{Inner: big.NewInt(1)},
			&data.ByteString{Inner: []byte("one")},
		},
		{
			&data.Integer{Inner: big.NewInt(2)},
			&data.ByteString{Inner: []byte("two")},
		},
	})

	b = b.ApplyArg(mapList)

	val := evalBuiltin(t, m, b)
	dataConst := expectMaterializedData(t, val)
	dataMap, ok := dataConst.Inner.(*data.Map)
	if !ok {
		t.Fatalf("expected Data Map, got %T", dataConst.Inner)
	}
	if len(dataMap.Pairs()) != 2 {
		t.Fatalf("expected map with 2 pairs, got %d", len(dataMap.Pairs()))
	}

	keyInt, ok := dataMap.Pairs()[0][0].(*data.Integer)
	if !ok {
		t.Fatalf("expected first key Integer, got %T", dataMap.Pairs()[0][0])
	}
	if keyInt.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("expected first key 1, got %v", keyInt.Inner)
	}
}

func TestMapDataBuiltin(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.MapData)

	// Create a list of pairs (each pair contains two Data values)
	pair1 := &syn.ProtoPair{
		FstType: &syn.TData{},
		SndType: &syn.TData{},
		First:   &syn.Data{Inner: &data.Integer{Inner: big.NewInt(1)}},
		Second:  &syn.Data{Inner: &data.ByteString{Inner: []byte("one")}},
	}
	pair2 := &syn.ProtoPair{
		FstType: &syn.TData{},
		SndType: &syn.TData{},
		First:   &syn.Data{Inner: &data.Integer{Inner: big.NewInt(2)}},
		Second:  &syn.Data{Inner: &data.ByteString{Inner: []byte("two")}},
	}

	protoList := syn.WrapProtoList(&syn.TPair{
		First:  &syn.TData{},
		Second: &syn.TData{},
	},
		[]syn.IConstant{pair1, pair2})

	v1 := &Constant{protoList}

	b = b.ApplyArg(v1)

	val := evalBuiltin(t, m, b)
	resultData := expectMaterializedData(t, val)
	resultMap, ok := resultData.Inner.(*data.Map)
	if !ok {
		t.Fatalf("expected Map, got %T", resultData.Inner)
	}

	if len(resultMap.Pairs()) != 2 {
		t.Errorf("expected map with 2 pairs, got %d", len(resultMap.Pairs()))
	}

	// Check first pair
	keyInt, ok := resultMap.Pairs()[0][0].(*data.Integer)
	if !ok {
		t.Fatalf(
			"expected *data.Integer for key, got %T",
			resultMap.Pairs()[0][0],
		)
	}
	if keyInt.Inner.Cmp(big.NewInt(1)) != 0 {
		t.Errorf(
			"expected key 1, got %v",
			keyInt.Inner,
		)
	}
	valBS, ok := resultMap.Pairs()[0][1].(*data.ByteString)
	if !ok {
		t.Fatalf(
			"expected *data.ByteString for value, got %T",
			resultMap.Pairs()[0][1],
		)
	}
	if string(valBS.Inner) != "one" {
		t.Errorf(
			"expected value 'one', got %s",
			string(valBS.Inner),
		)
	}
}

func TestAndByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		pad      bool
		arg1     []byte
		arg2     []byte
		expected []byte
	}{
		{
			name:     "no padding, equal length",
			pad:      false,
			arg1:     []byte{0xFF, 0x0F},
			arg2:     []byte{0xF0, 0xFF},
			expected: []byte{0xF0, 0x0F},
		},
		{
			name:     "no padding, different length",
			pad:      false,
			arg1:     []byte{0xFF, 0x0F, 0xAA},
			arg2:     []byte{0xF0, 0xFF},
			expected: []byte{0xF0, 0x0F},
		},
		{
			name:     "with padding, equal length",
			pad:      true,
			arg1:     []byte{0xFF, 0x0F},
			arg2:     []byte{0xF0, 0xFF},
			expected: []byte{0xF0, 0x0F},
		},
		{
			name:     "with padding, arg1 longer",
			pad:      true,
			arg1:     []byte{0xFF, 0x0F, 0xAA},
			arg2:     []byte{0xF0, 0xFF},
			expected: []byte{0xF0, 0x0F, 0xAA},
		},
		{
			name:     "with padding, arg2 longer",
			pad:      true,
			arg1:     []byte{0xFF, 0x0F},
			arg2:     []byte{0xF0, 0xFF, 0xBB},
			expected: []byte{0xF0, 0x0F, 0xBB},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.AndByteString)

			v1 := &Constant{&syn.Bool{Inner: tt.pad}}
			v2 := &Constant{&syn.ByteString{Inner: tt.arg1}}
			v3 := &Constant{&syn.ByteString{Inner: tt.arg2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)
			b = b.ApplyArg(v3)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectByteString(t, constVal)

			if !bytes.Equal(result.Inner, tt.expected) {
				t.Errorf("expected %x, got %x", tt.expected, result.Inner)
			}
		})
	}
}

func TestOrByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		pad      bool
		arg1     []byte
		arg2     []byte
		expected []byte
	}{
		{
			name:     "no padding, equal length",
			pad:      false,
			arg1:     []byte{0xF0, 0x0F},
			arg2:     []byte{0x0F, 0xF0},
			expected: []byte{0xFF, 0xFF},
		},
		{
			name:     "with padding, arg1 longer",
			pad:      true,
			arg1:     []byte{0xF0, 0x0F, 0xAA},
			arg2:     []byte{0x0F, 0xF0},
			expected: []byte{0xFF, 0xFF, 0xAA},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.OrByteString)

			v1 := &Constant{&syn.Bool{Inner: tt.pad}}
			v2 := &Constant{&syn.ByteString{Inner: tt.arg1}}
			v3 := &Constant{&syn.ByteString{Inner: tt.arg2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)
			b = b.ApplyArg(v3)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectByteString(t, constVal)

			if !bytes.Equal(result.Inner, tt.expected) {
				t.Errorf("expected %x, got %x", tt.expected, result.Inner)
			}
		})
	}
}

func TestXorByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		pad      bool
		arg1     []byte
		arg2     []byte
		expected []byte
	}{
		{
			name:     "no padding, equal length",
			pad:      false,
			arg1:     []byte{0xFF, 0x0F},
			arg2:     []byte{0xF0, 0xFF},
			expected: []byte{0x0F, 0xF0},
		},
		{
			name:     "with padding, arg1 longer",
			pad:      true,
			arg1:     []byte{0xFF, 0x0F, 0xAA},
			arg2:     []byte{0xF0, 0xFF},
			expected: []byte{0x0F, 0xF0, 0xAA},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.XorByteString)

			v1 := &Constant{&syn.Bool{Inner: tt.pad}}
			v2 := &Constant{&syn.ByteString{Inner: tt.arg1}}
			v3 := &Constant{&syn.ByteString{Inner: tt.arg2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)
			b = b.ApplyArg(v3)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectByteString(t, constVal)

			if !bytes.Equal(result.Inner, tt.expected) {
				t.Errorf("expected %x, got %x", tt.expected, result.Inner)
			}
		})
	}
}

func TestIntegerToByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name      string
		endian    bool
		size      int64
		input     int64
		expected  []byte
		shouldErr bool
	}{
		{
			name:      "big-endian, exact size",
			endian:    true,
			size:      2,
			input:     0xABCD,
			expected:  []byte{0xAB, 0xCD},
			shouldErr: false,
		},
		{
			name:      "little-endian, exact size",
			endian:    false,
			size:      2,
			input:     0xABCD,
			expected:  []byte{0xCD, 0xAB},
			shouldErr: false,
		},
		{
			name:      "big-endian, padding",
			endian:    true,
			size:      4,
			input:     0xABCD,
			expected:  []byte{0x00, 0x00, 0xAB, 0xCD},
			shouldErr: false,
		},
		{
			name:      "zero input",
			endian:    true,
			size:      2,
			input:     0,
			expected:  []byte{0x00, 0x00},
			shouldErr: false,
		},
		{
			name:      "negative size",
			endian:    true,
			size:      -1,
			input:     0xABCD,
			expected:  nil,
			shouldErr: true,
		},
		{
			name:      "negative input",
			endian:    true,
			size:      2,
			input:     -1,
			expected:  nil,
			shouldErr: true,
		},
		{
			name:      "input too large for size",
			endian:    true,
			size:      1,
			input:     0xABCD,
			expected:  nil,
			shouldErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.IntegerToByteString)

			v1 := &Constant{&syn.Bool{Inner: tt.endian}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.size)}}
			v3 := &Constant{&syn.Integer{Inner: big.NewInt(tt.input)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)
			b = b.ApplyArg(v3)

			val, err := evalBuiltinWithError(t, m, b)
			if tt.shouldErr {
				if err == nil {
					t.Errorf("expected error but got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			constVal := expectConstant(t, val)
			result := expectByteString(t, constVal)

			if !bytes.Equal(result.Inner, tt.expected) {
				t.Errorf("expected %x, got %x", tt.expected, result.Inner)
			}
		})
	}
}

// TestIntegerToByteStringRejectsUnrepresentableSize verifies that a size
// outside int64 is rejected before it can be narrowed to int. The ordering is
// required for 32-bit targets, where narrowing first would turn a large size
// into a small value and could incorrectly produce an output.
func TestIntegerToByteStringRejectsUnrepresentableSize(t *testing.T) {
	// The reference charges before it checks the size: the width is costed
	// as (|w|-1)/8+1 words (here 2^60), so with a ledger-sized budget the
	// call runs out of budget (as cardano-node 11.1.3 does for w = 2^62),
	// and only a budget that covers the charge reaches the size check.
	tests := []struct {
		name       string
		budget     ExBudget
		wantBudget bool
	}{
		{"ledger budget", DefaultExBudget, true},
		{
			"budget covers the charge",
			ExBudget{Mem: math.MaxInt64, Cpu: math.MaxInt64},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			m.ExBudget = tt.budget
			b := newTestBuiltin(builtin.IntegerToByteString)
			b = b.ApplyArg(&Constant{&syn.Bool{Inner: true}})
			b = b.ApplyArg(&Constant{&syn.Integer{
				Inner: new(big.Int).Lsh(big.NewInt(1), 63),
			}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: big.NewInt(1)}})

			value, err := evalBuiltinWithError(t, m, b)
			if value != nil {
				t.Fatalf("expected no value, got %v", value)
			}
			if tt.wantBudget {
				var budgetErr *BudgetError
				if !errors.As(err, &budgetErr) {
					t.Fatalf("expected BudgetError, got %T: %v", err, err)
				}
				if budgetErr.Requested.Mem != 1<<60 {
					t.Fatalf(
						"requested mem = %d, want 2^60",
						budgetErr.Requested.Mem,
					)
				}
				if got := budgetErr.Available.Sub(&budgetErr.Requested); m.ExBudget != got {
					t.Fatalf("remaining = %+v, want %+v", m.ExBudget, got)
				}
				return
			}
			var builtinErr *BuiltinError
			if !errors.As(err, &builtinErr) {
				t.Fatalf("expected BuiltinError, got %T: %v", err, err)
			}
			if builtinErr.Code != ErrCodeOverflow {
				t.Fatalf(
					"error code = %v, want %v",
					builtinErr.Code,
					ErrCodeOverflow,
				)
			}
		})
	}
}

func TestByteStringToIntegerBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		endian   bool
		input    []byte
		expected int64
	}{
		{
			name:     "big-endian",
			endian:   true,
			input:    []byte{0xAB, 0xCD},
			expected: 0xABCD,
		},
		{
			name:     "little-endian",
			endian:   false,
			input:    []byte{0xCD, 0xAB},
			expected: 0xABCD,
		},
		{
			name:     "zero bytes",
			endian:   true,
			input:    []byte{},
			expected: 0,
		},
		{
			name:     "single byte",
			endian:   true,
			input:    []byte{0x42},
			expected: 0x42,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ByteStringToInteger)

			v1 := &Constant{&syn.Bool{Inner: tt.endian}}
			v2 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectInteger(t, constVal)

			if result.Inner.Cmp(big.NewInt(tt.expected)) != 0 {
				t.Errorf("expected %d, got %v", tt.expected, result.Inner)
			}
		})
	}
}

func TestByteStringToIntegerBuiltinLittleEndianSizes(t *testing.T) {
	for _, size := range []int{255, 256, 257, 300} {
		input := make([]byte, size)
		for i := range input {
			input[i] = byte(i*7 + 1)
		}
		// Little-endian input: the big-endian form is the reverse
		reversed := make([]byte, size)
		for i := range input {
			reversed[size-1-i] = input[i]
		}
		expected := new(big.Int).SetBytes(reversed)

		t.Run(strconv.Itoa(size)+" bytes", func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ByteStringToInteger)
			b = b.ApplyArg(&Constant{&syn.Bool{Inner: false}})
			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: input}})

			val := evalBuiltin(t, m, b)
			result := expectInteger(t, expectConstant(t, val))
			if result.Inner.Cmp(expected) != 0 {
				t.Errorf("expected %v, got %v", expected, result.Inner)
			}
		})
	}
}

func TestCountSetBitsBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		input    []byte
		expected int64
	}{
		{
			name:     "empty bytes",
			input:    []byte{},
			expected: 0,
		},
		{
			name:     "single byte with 4 bits set",
			input:    []byte{0b10101010}, // 170 = 0xAA
			expected: 4,
		},
		{
			name:     "multiple bytes",
			input:    []byte{0xFF, 0x00, 0x0F}, // 8 + 0 + 4 = 12
			expected: 12,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.CountSetBits)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectInteger(t, constVal)

			if result.Inner.Cmp(big.NewInt(tt.expected)) != 0 {
				t.Errorf("expected %d, got %v", tt.expected, result.Inner)
			}
		})
	}
}

func TestFindFirstSetBitBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		input    []byte
		expected int64
	}{
		{
			name:     "empty bytes",
			input:    []byte{},
			expected: -1,
		},
		{
			name:     "first bit set in first byte",
			input:    []byte{0b00000001}, // bit 0 set
			expected: 0,
		},
		{
			name:     "bit 6 set in first byte",
			input:    []byte{0b01000000}, // bit 6 set
			expected: 6,
		},
		{
			name: "last bit set in first byte",
			input: []byte{
				0b10000000,
			}, // bit 7 set
			expected: 7,
		},
		{
			name:     "bit set in second byte",
			input:    []byte{0x00, 0b00000001}, // bit 0 in second byte = bit 0
			expected: 0,
		},
		{
			name:     "all zeros",
			input:    []byte{0x00, 0x00},
			expected: -1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.FindFirstSetBit)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectInteger(t, constVal)

			if result.Inner.Cmp(big.NewInt(tt.expected)) != 0 {
				t.Errorf("expected %d, got %v", tt.expected, result.Inner)
			}
		})
	}
}

func TestComplementByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		input    []byte
		expected []byte
	}{
		{
			name:     "empty bytes",
			input:    []byte{},
			expected: []byte{},
		},
		{
			name:     "single byte",
			input:    []byte{0xAA}, // 10101010
			expected: []byte{0x55}, // 01010101
		},
		{
			name:     "multiple bytes",
			input:    []byte{0x00, 0xFF, 0x0F},
			expected: []byte{0xFF, 0x00, 0xF0},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ComplementByteString)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}

			b = b.ApplyArg(v1)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			result := expectByteString(t, constVal)

			if !bytes.Equal(result.Inner, tt.expected) {
				t.Errorf("expected %x, got %x", tt.expected, result.Inner)
			}
		})
	}
}

func TestReadBitBuiltin(t *testing.T) {
	tests := []struct {
		name      string
		input     []byte
		bitIndex  int64
		expected  bool
		shouldErr bool
	}{
		{
			name:      "read bit 0 from single byte",
			input:     []byte{0b00000001}, // bit 0 set
			bitIndex:  0,
			expected:  true,
			shouldErr: false,
		},
		{
			name:      "read bit 7 from single byte",
			input:     []byte{0b10000000}, // bit 7 set
			bitIndex:  7,
			expected:  true,
			shouldErr: false,
		},
		{
			name: "read bit 0 from second byte",
			input: []byte{
				0b00000001,
				0x00,
			}, // bit 8 set (bit 0 of first byte in little-endian)
			bitIndex:  8,
			expected:  true,
			shouldErr: false,
		},
		{
			name:      "read unset bit",
			input:     []byte{0b11111110}, // all bits except 0 set
			bitIndex:  0,
			expected:  false,
			shouldErr: false,
		},
		{
			name:      "bit index out of bounds",
			input:     []byte{0xFF},
			bitIndex:  8,
			expected:  false,
			shouldErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ReadBit)

			v1 := &Constant{&syn.ByteString{Inner: tt.input}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.bitIndex)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val, err := evalBuiltinWithError(t, m, b)
			if tt.shouldErr {
				if err == nil {
					t.Errorf("expected error but got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			constVal := expectConstant(t, val)
			result := expectBool(t, constVal)

			if result.Inner != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result.Inner)
			}
		})
	}
}

func TestReplicateByteBuiltin(t *testing.T) {
	tests := []struct {
		name      string
		size      int64
		byteVal   int64
		expected  []byte
		shouldErr bool
	}{
		{
			name:      "replicate 0xFF three times",
			size:      3,
			byteVal:   0xFF,
			expected:  []byte{0xFF, 0xFF, 0xFF},
			shouldErr: false,
		},
		{
			name:      "replicate 0x00 five times",
			size:      5,
			byteVal:   0x00,
			expected:  []byte{0x00, 0x00, 0x00, 0x00, 0x00},
			shouldErr: false,
		},
		{
			name:      "size zero",
			size:      0,
			byteVal:   0x42,
			expected:  []byte{},
			shouldErr: false,
		},
		{
			name:      "byte value out of bounds",
			size:      2,
			byteVal:   256,
			expected:  nil,
			shouldErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.ReplicateByte)

			v1 := &Constant{&syn.Integer{Inner: big.NewInt(tt.size)}}
			v2 := &Constant{&syn.Integer{Inner: big.NewInt(tt.byteVal)}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val, err := evalBuiltinWithError(t, m, b)
			if tt.shouldErr {
				if err == nil {
					t.Errorf("expected error but got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			constVal := expectConstant(t, val)
			result := expectByteString(t, constVal)

			if !bytes.Equal(result.Inner, tt.expected) {
				t.Errorf("expected %x, got %x", tt.expected, result.Inner)
			}
		})
	}
}

func TestLessThanByteStringBuiltin(t *testing.T) {
	tests := []struct {
		name     string
		arg1     []byte
		arg2     []byte
		expected bool
	}{
		{"less than true", []byte{1, 2}, []byte{1, 3}, true},
		{"less than false", []byte{1, 3}, []byte{1, 2}, false},
		{"equal", []byte{1, 2}, []byte{1, 2}, false},
		{"different lengths", []byte{1}, []byte{1, 2}, true},
		{"empty vs non-empty", []byte{}, []byte{1}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.LessThanByteString)

			v1 := &Constant{&syn.ByteString{Inner: tt.arg1}}
			v2 := &Constant{&syn.ByteString{Inner: tt.arg2}}

			b = b.ApplyArg(v1)
			b = b.ApplyArg(v2)

			val := evalBuiltin(t, m, b)
			constVal := expectConstant(t, val)
			boolVal := expectBool(t, constVal)

			if boolVal.Inner != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, boolVal.Inner)
			}
		})
	}
}

func TestBuiltinArgsIter(t *testing.T) {
	val1 := Constant{Constant: &syn.Integer{Inner: big.NewInt(1)}}
	val2 := Constant{Constant: &syn.Integer{Inner: big.NewInt(2)}}
	val3 := Constant{Constant: &syn.Integer{Inner: big.NewInt(3)}}

	args := &BuiltinArgs[syn.DeBruijn]{data: val1, next: nil}
	args = &BuiltinArgs[syn.DeBruijn]{data: val2, next: args}
	args = &BuiltinArgs[syn.DeBruijn]{data: val3, next: args}

	var collected []Value[syn.DeBruijn]
	for v := range args.Iter() {
		collected = append(collected, v)
	}

	expected := []Value[syn.DeBruijn]{val1, val2, val3}
	if len(collected) != len(expected) {
		t.Fatalf("expected %d values, got %d", len(expected), len(collected))
	}
	for i, v := range collected {
		collectedInt := v.(Constant).Constant.(*syn.Integer)
		expectedInt := expected[i].(Constant).Constant.(*syn.Integer)
		if collectedInt.Inner.Cmp(expectedInt.Inner) != 0 {
			t.Errorf(
				"at index %d, expected %v, got %v",
				i,
				expectedInt.Inner,
				collectedInt.Inner,
			)
		}
	}
}

func TestBuiltinArgsExtract(t *testing.T) {
	val1 := Constant{Constant: &syn.Integer{Inner: big.NewInt(1)}}
	val2 := Constant{Constant: &syn.Integer{Inner: big.NewInt(2)}}
	val3 := Constant{Constant: &syn.Integer{Inner: big.NewInt(3)}}

	args := &BuiltinArgs[syn.DeBruijn]{data: val1, next: nil}
	args = &BuiltinArgs[syn.DeBruijn]{data: val2, next: args}
	args = &BuiltinArgs[syn.DeBruijn]{data: val3, next: args}

	var holder argHolder[syn.DeBruijn]
	args.Extract(&holder, 3)

	expected := []Value[syn.DeBruijn]{val1, val2, val3}
	for i, want := range expected {
		got := holder[i].(Constant).Constant.(*syn.Integer)
		wantInt := want.(Constant).Constant.(*syn.Integer)
		if got.Inner.Cmp(wantInt.Inner) != 0 {
			t.Fatalf(
				"at index %d, expected %v, got %v",
				i,
				wantInt.Inner,
				got.Inner,
			)
		}
	}
}

// TestVerifyEcdsaSecp256k1HighS verifies that high-s ECDSA signatures are
// rejected, matching libsecp256k1's verification contract.
func TestVerifyEcdsaSecp256k1HighS(t *testing.T) {
	// Static test vector from conformance test-vector-03 (OpenSSL-generated).
	// Same keypair and message as test-vector-01, but with high-s.
	pubKeyBytes := hexDecode(
		t,
		"032e433589dce61863199171f4d1e3fa946a5832621fcd29559940a0950f96fb6f",
	)
	rawSig := hexDecode(
		t,
		"603e6e7bf67152188204f76f6274d38c477bdbc3954cdaa44e4ef49691a517de"+
			"d5eaad30c2e69e3e9b124bcc48fa0e4d0aa0dfdb4ca9d537ea1dcd46c94b8f56",
	)
	// The message is sha2_256("") = e3b0c442...
	message := hexDecode(
		t,
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	)

	// Verify s is actually high (over half the curve order)
	s := new(btcec.ModNScalar)
	s.SetByteSlice(rawSig[32:])
	if !s.IsOverHalfOrder() {
		t.Fatal("test vector s should be over half order (high-s)")
	}

	// Now test through the builtin — it must return false.
	m := newTestMachine()
	b := newTestBuiltin(builtin.VerifyEcdsaSecp256k1Signature)

	v1 := &Constant{&syn.ByteString{Inner: pubKeyBytes}}
	v2 := &Constant{&syn.ByteString{Inner: message}}
	v3 := &Constant{&syn.ByteString{Inner: rawSig}}

	b = b.ApplyArg(v1)
	b = b.ApplyArg(v2)
	b = b.ApplyArg(v3)

	val := evalBuiltin(t, m, b)
	constVal := expectConstant(t, val)
	boolVal := expectBool(t, constVal)

	if boolVal.Inner {
		t.Error("high-s ECDSA signature must be rejected")
	}
}

func TestBLSMSMScalarBounds(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 4095)
	tests := []struct {
		name   string
		scalar *big.Int
		want   bool
	}{
		{
			"maximum",
			new(big.Int).Sub(new(big.Int).Set(limit), big.NewInt(1)),
			true,
		},
		{"above maximum", new(big.Int).Set(limit), false},
		{"minimum", new(big.Int).Neg(new(big.Int).Set(limit)), true},
		{
			"below minimum",
			new(
				big.Int,
			).Sub(new(big.Int).Neg(new(big.Int).Set(limit)), big.NewInt(1)),
			false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := validBLSMSMScalar(tt.scalar); got != tt.want {
				t.Fatalf(
					"validBLSMSMScalar(%s) = %v, want %v",
					tt.scalar,
					got,
					tt.want,
				)
			}
		})
	}
}

func TestBLSMultiScalarMulValidatesUnpairedScalar(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 4095)
	g1Gen, g2Gen, _, _ := bls.Generators()
	tests := []struct {
		name        string
		builtinFunc builtin.DefaultFunction
		builtinName string
		elemType    syn.Typ
		elem        syn.IConstant
		checkResult func(*testing.T, Value[syn.DeBruijn])
	}{
		{
			name:        "G1",
			builtinFunc: builtin.Bls12_381_G1_MultiScalarMul,
			builtinName: "bls12_381_G1_multiScalarMul",
			elemType:    &syn.TBls12_381G1Element{},
			elem:        &syn.Bls12_381G1Element{Inner: &g1Gen},
			checkResult: func(t *testing.T, val Value[syn.DeBruijn]) {
				t.Helper()
				got, ok := expectConstant(t, val).Constant.(*syn.Bls12_381G1Element)
				if !ok {
					t.Fatalf("expected G1 result, got %T", val)
				}
				if !got.Inner.Equal(&g1Gen) {
					t.Fatal(
						"valid length mismatch should use the paired G1 prefix",
					)
				}
			},
		},
		{
			name:        "G2",
			builtinFunc: builtin.Bls12_381_G2_MultiScalarMul,
			builtinName: "bls12_381_G2_multiScalarMul",
			elemType:    &syn.TBls12_381G2Element{},
			elem:        &syn.Bls12_381G2Element{Inner: &g2Gen},
			checkResult: func(t *testing.T, val Value[syn.DeBruijn]) {
				t.Helper()
				got, ok := expectConstant(t, val).Constant.(*syn.Bls12_381G2Element)
				if !ok {
					t.Fatalf("expected G2 result, got %T", val)
				}
				if !got.Inner.Equal(&g2Gen) {
					t.Fatal(
						"valid length mismatch should use the paired G2 prefix",
					)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evaluate := func(secondScalar syn.IConstant) (Value[syn.DeBruijn], error) {
				b := newTestBuiltin(tt.builtinFunc)
				b = b.ApplyArg(&Constant{
					syn.WrapProtoList(&syn.TInteger{},
						[]syn.IConstant{
							&syn.Integer{Inner: big.NewInt(1)},
							secondScalar,
						}),
				})
				b = b.ApplyArg(&Constant{
					syn.WrapProtoList(tt.elemType,
						[]syn.IConstant{tt.elem}),
				})
				return evalBuiltinWithError(t, newTestMachineV4(), b)
			}

			val, err := evaluate(&syn.Integer{Inner: big.NewInt(2)})
			if err != nil {
				t.Fatalf("valid length mismatch returned error: %v", err)
			}
			tt.checkResult(t, val)

			_, err = evaluate(&syn.Integer{Inner: limit})
			var builtinErr *BuiltinError
			if !errors.As(err, &builtinErr) {
				t.Fatalf(
					"expected BuiltinError for unpaired out-of-range scalar, got %v",
					err,
				)
			}
			if builtinErr.Code != ErrCodeInvalidArgument {
				t.Fatalf(
					"expected ErrCodeInvalidArgument, got %d",
					builtinErr.Code,
				)
			}
			if builtinErr.Builtin != tt.builtinName {
				t.Fatalf(
					"expected builtin %q, got %q",
					tt.builtinName,
					builtinErr.Builtin,
				)
			}
			if builtinErr.Message != "scalar is outside the signed 4096-bit range" {
				t.Fatalf("unexpected error message: %q", builtinErr.Message)
			}

			_, err = evaluate(&syn.Integer{})
			builtinErr = nil
			if !errors.As(err, &builtinErr) {
				t.Fatalf(
					"expected BuiltinError for unpaired malformed scalar, got %v",
					err,
				)
			}
			if builtinErr.Code != ErrCodeInvalidArgument {
				t.Fatalf(
					"expected ErrCodeInvalidArgument, got %d",
					builtinErr.Code,
				)
			}
			if builtinErr.Builtin != tt.builtinName {
				t.Fatalf(
					"expected builtin %q, got %q",
					tt.builtinName,
					builtinErr.Builtin,
				)
			}
			if builtinErr.Message != "expected integer list" {
				t.Fatalf("unexpected error message: %q", builtinErr.Message)
			}
		})
	}
}

// TestDataBuiltinsRejectMalformedElements verifies constrData/listData/mapData
// return a typed error rather than panicking when handed a list whose declared
// element type is Data (or pair-of-Data) but whose actual elements are not.
// unwrapList only validates the declared list type, so element-level type
// assertions must be guarded.
func TestDataBuiltinsRejectMalformedElements(t *testing.T) {
	intElem := &syn.Integer{Inner: big.NewInt(1)}

	// list declared as (list data) but containing an integer element
	badDataList := &Constant{
		syn.WrapProtoList(&syn.TData{},
			[]syn.IConstant{intElem}),
	}

	// list declared as (list (pair data data)) but containing an integer element
	badPairList := &Constant{
		syn.WrapProtoList(&syn.TPair{First: &syn.TData{}, Second: &syn.TData{}},
			[]syn.IConstant{intElem}),
	}

	tests := []struct {
		name        string
		builtinFunc builtin.DefaultFunction
		args        []Value[syn.DeBruijn]
	}{
		{
			name:        "constrData",
			builtinFunc: builtin.ConstrData,
			args: []Value[syn.DeBruijn]{
				&Constant{&syn.Integer{Inner: big.NewInt(0)}},
				badDataList,
			},
		},
		{
			name:        "listData",
			builtinFunc: builtin.ListData,
			args:        []Value[syn.DeBruijn]{badDataList},
		},
		{
			name:        "mapData",
			builtinFunc: builtin.MapData,
			args:        []Value[syn.DeBruijn]{badPairList},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(tt.builtinFunc)
			for _, arg := range tt.args {
				b = b.ApplyArg(arg)
			}
			if _, err := evalBuiltinWithError(t, m, b); err == nil {
				t.Fatal("expected error, got nil")
			} else {
				var typeErr *TypeError
				if !errors.As(err, &typeErr) {
					t.Fatalf("expected TypeError, got %T: %v", err, err)
				}
				if typeErr.Code != ErrCodeTypeMismatch {
					t.Fatalf("expected ErrCodeTypeMismatch, got %d", typeErr.Code)
				}
			}
		})
	}
}

// newValueDataBoundaryInput builds a normalized value with one policy and the
// requested number of distinct token entries. The count matches Plutus's
// totalSize, which is the number of (policy, token) pairs.
func newValueDataBoundaryInput(tokenCount int) *Constant {
	tokens := make([]syn.IConstant, tokenCount)
	for i := range tokens {
		tokens[i] = &syn.ProtoPair{
			FstType: &syn.TByteString{},
			SndType: &syn.TInteger{},
			First: &syn.ByteString{Inner: []byte{
				byte(i >> 24),
				byte(i >> 16),
				byte(i >> 8),
				byte(i),
			}},
			Second: &syn.Integer{Inner: big.NewInt(1)},
		}
	}

	value, err := syn.NewValue([]syn.IConstant{
		&syn.ProtoPair{
			FstType: &syn.TByteString{},
			SndType: &syn.TList{Typ: &syn.TPair{
				First:  &syn.TByteString{},
				Second: &syn.TInteger{},
			}},
			First: &syn.ByteString{Inner: []byte{}},
			Second: syn.WrapProtoList(&syn.TPair{
				First:  &syn.TByteString{},
				Second: &syn.TInteger{},
			},
				tokens),
		},
	})
	if err != nil {
		panic(err)
	}
	return &Constant{value}
}

// TestValueDataEntryLimit follows the upstream Plutus boundary: valueData
// accepts exactly 40,000 entries and rejects larger values. The reference
// implementation is PlutusCore.Value.valueDataMaxSize/valueData:
// https://github.com/IntersectMBO/plutus/blob/master/plutus-core/plutus-core/src/PlutusCore/Value.hs
func TestValueDataEntryLimit(t *testing.T) {
	const maxEntries = 40_000
	tests := []struct {
		name       string
		entries    int
		wantErr    bool
		wantOutput int
	}{
		{
			name:       "below limit",
			entries:    maxEntries - 1,
			wantOutput: maxEntries - 1,
		},
		{name: "at limit", entries: maxEntries, wantOutput: maxEntries},
		{name: "above limit", entries: maxEntries + 1, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachineV4()
			b := newTestBuiltin(builtin.ValueData)
			b = b.ApplyArg(newValueDataBoundaryInput(tt.entries))

			val, err := evalBuiltinWithError(t, m, b)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected oversized valueData input to fail")
				}
				var builtinErr *BuiltinError
				if !errors.As(err, &builtinErr) {
					t.Fatalf("expected BuiltinError, got %T: %v", err, err)
				}
				if builtinErr.Code != ErrCodeInvalidArgument {
					t.Fatalf(
						"expected ErrCodeInvalidArgument, got %d",
						builtinErr.Code,
					)
				}
				return
			}

			if err != nil {
				t.Fatalf(
					"valueData(%d entries) returned error: %v",
					tt.entries,
					err,
				)
			}
			result := expectMaterializedData(t, val)
			resultMap, ok := result.Inner.(*data.Map)
			if !ok {
				t.Fatalf("expected data map, got %T", result.Inner)
			}
			if len(resultMap.Pairs()) != 1 {
				t.Fatalf(
					"expected one policy entry, got %d",
					len(resultMap.Pairs()),
				)
			}
			tokens, ok := resultMap.Pairs()[0][1].(*data.Map)
			if !ok {
				t.Fatalf(
					"expected token data map, got %T",
					resultMap.Pairs()[0][1],
				)
			}
			if len(tokens.Pairs()) != tt.wantOutput {
				t.Fatalf(
					"expected %d token entries, got %d",
					tt.wantOutput,
					len(tokens.Pairs()),
				)
			}
		})
	}
}

func TestValueDataEntryLimitChargesCostFirst(t *testing.T) {
	oversizedValue := newValueDataBoundaryInput(valueDataMaxSize + 1)
	tests := []struct {
		name       string
		version    lang.LanguageVersion
		protoMajor uint
	}{
		{name: "V1 PV11", version: lang.LanguageVersionV1, protoMajor: 11},
		{name: "V2 PV11", version: lang.LanguageVersionV2, protoMajor: 11},
		{name: "V3 PV11", version: lang.LanguageVersionV3, protoMajor: 11},
		{name: "V4 PV12", version: lang.LanguageVersionV4, protoMajor: 12},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := NewDefaultEvalContext(
				tt.version,
				ProtoVersion{Major: tt.protoMajor},
			)
			m := NewMachine[syn.DeBruijn](tt.version, 0, ctx)
			m.ExBudget = ExBudget{}
			b := newTestBuiltin(builtin.ValueData).ApplyArg(oversizedValue)

			_, err := evalBuiltinWithError(t, m, b)
			if err == nil {
				t.Fatal(
					"expected insufficient budget to reject oversized valueData input",
				)
			}
			var budgetErr *BudgetError
			if !errors.As(err, &budgetErr) {
				t.Fatalf(
					"expected valueData cost to be charged before the size check, got %T: %v",
					err,
					err,
				)
			}
			if budgetErr.Code != ErrCodeBudgetExhausted {
				t.Fatalf(
					"expected ErrCodeBudgetExhausted, got %d",
					budgetErr.Code,
				)
			}
			if budgetErr.Requested.Cpu <= 0 || budgetErr.Requested.Mem <= 0 {
				t.Fatalf(
					"expected positive valueData cost, got %+v",
					budgetErr.Requested,
				)
			}
			if budgetErr.Available != (ExBudget{}) {
				t.Fatalf(
					"expected zero available budget, got %+v",
					budgetErr.Available,
				)
			}
		})
	}
}

// TestAssetCountHasNoValueDataLimit verifies that assetCount accepts values
// larger than the limit used only by valueData and unValueData.
func TestAssetCountHasNoValueDataLimit(t *testing.T) {
	tests := []struct {
		name    string
		entries int
	}{
		{name: "below limit", entries: valueDataMaxSize - 1},
		{name: "at limit", entries: valueDataMaxSize},
		{name: "above limit", entries: valueDataMaxSize + 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachineV4()
			b := newTestBuiltin(builtin.AssetCount).
				ApplyArg(newValueDataBoundaryInput(tt.entries))

			val, err := assetCount(m, b)
			if err != nil {
				t.Fatalf(
					"assetCount(%d entries) returned error: %v",
					tt.entries,
					err,
				)
			}
			got := expectInteger(t, expectConstant(t, val))
			if got.Inner.Int64() != int64(tt.entries) {
				t.Fatalf("assetCount = %v, want %d", got.Inner, tt.entries)
			}
		})
	}
}

func TestAssetCountRejectsUncachedValueBeforeCosting(t *testing.T) {
	m := newTestMachineV4()
	m.ExBudget = ExBudget{}
	uncached := &syn.Value{}
	b := newTestBuiltin(builtin.AssetCount).ApplyArg(&Constant{uncached})

	_, err := assetCount(m, b)
	if err == nil {
		t.Fatal("expected uncached Value to fail")
	}
	var builtinErr *BuiltinError
	if !errors.As(err, &builtinErr) {
		t.Fatalf("expected BuiltinError before costing, got %T: %v", err, err)
	}
	if builtinErr.Code != ErrCodeInvalidArgument {
		t.Fatalf("expected ErrCodeInvalidArgument, got %d", builtinErr.Code)
	}
}

func TestBigIntMod256Byte(t *testing.T) {
	hugePlus5 := new(big.Int).Lsh(big.NewInt(1), 4096)
	hugePlus5.Add(hugePlus5, big.NewInt(5))
	negHugePlus5 := new(big.Int).Neg(hugePlus5)

	hugeMultiple := new(big.Int).Lsh(big.NewInt(1), 4096)
	negHugeMultiple := new(big.Int).Neg(hugeMultiple)

	tests := []struct {
		name     string
		input    *big.Int
		expected byte
	}{
		{name: "nil", input: nil, expected: 0},
		{name: "zero", input: big.NewInt(0), expected: 0},
		{name: "positive small", input: big.NewInt(255), expected: 255},
		{name: "positive wraps", input: big.NewInt(257), expected: 1},
		{name: "negative one", input: big.NewInt(-1), expected: 255},
		{name: "negative wraps", input: big.NewInt(-257), expected: 255},
		{name: "huge positive", input: hugePlus5, expected: 5},
		{name: "huge negative", input: negHugePlus5, expected: 251},
		{name: "huge positive multiple", input: hugeMultiple, expected: 0},
		{name: "huge negative multiple", input: negHugeMultiple, expected: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := bigIntMod256Byte(tt.input); got != tt.expected {
				t.Fatalf(
					"bigIntMod256Byte(%v) = %d, want %d",
					tt.input,
					got,
					tt.expected,
				)
			}
		})
	}
}

// TestConsByteStringVariantABDBigInt verifies that under the V1/V2 semantics
// variants (A/B/D), consByteString reduces an arbitrarily large first argument
// modulo 256 (floored), rather than failing because it does not fit in an
// int64. The V3+ variants (C/E) still require the value to be in 0-255.
func TestConsByteStringVariantABDBigInt(t *testing.T) {
	twoPow64Plus5, _ := new(
		big.Int,
	).SetString("18446744073709551621", 10)
	// 2^64 + 5
	negTwoPow64Plus5, _ := new(
		big.Int,
	).SetString("-18446744073709551621", 10)
	// -(2^64 + 5)
	twoPow4096Plus5 := new(big.Int).Lsh(big.NewInt(1), 4096)
	twoPow4096Plus5.Add(twoPow4096Plus5, big.NewInt(5))
	negTwoPow4096Plus5 := new(big.Int).Neg(twoPow4096Plus5)

	tests := []struct {
		name      string
		variant   SemanticsVariant
		first     *big.Int
		rest      []byte
		expected  []byte
		expectErr bool
	}{
		{
			name:     "variant B reduces large positive mod 256",
			variant:  SemanticsVariantB,
			first:    twoPow64Plus5,
			rest:     []byte{0xff},
			expected: []byte{0x05, 0xff},
		},
		{
			name:     "variant A floored-reduces large negative mod 256",
			variant:  SemanticsVariantA,
			first:    negTwoPow64Plus5,
			rest:     []byte{0xff},
			expected: []byte{0xfb, 0xff},
		},
		{
			name:     "variant D reduces large positive mod 256",
			variant:  SemanticsVariantD,
			first:    twoPow64Plus5,
			rest:     []byte{0xff},
			expected: []byte{0x05, 0xff},
		},
		{
			name:     "variant D floored-reduces large negative mod 256",
			variant:  SemanticsVariantD,
			first:    negTwoPow64Plus5,
			rest:     []byte{0xff},
			expected: []byte{0xfb, 0xff},
		},
		{
			name:     "variant B reduces huge positive mod 256",
			variant:  SemanticsVariantB,
			first:    twoPow4096Plus5,
			rest:     []byte{0xff},
			expected: []byte{0x05, 0xff},
		},
		{
			name:     "variant A floored-reduces huge negative mod 256",
			variant:  SemanticsVariantA,
			first:    negTwoPow4096Plus5,
			rest:     []byte{0xff},
			expected: []byte{0xfb, 0xff},
		},
		{
			name:      "variant C rejects out-of-range",
			variant:   SemanticsVariantC,
			first:     twoPow64Plus5,
			rest:      []byte{0xff},
			expectErr: true,
		},
		{
			name:      "variant E rejects out-of-range",
			variant:   SemanticsVariantE,
			first:     twoPow64Plus5,
			rest:      []byte{0xff},
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMachine[syn.DeBruijn](
				lang.LanguageVersionV1,
				0,
				&EvalContext{
					CostModel:        DefaultCostModel,
					SemanticsVariant: tt.variant,
				},
			)
			b := newTestBuiltin(builtin.ConsByteString)
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: tt.first}})
			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: tt.rest}})

			val, err := evalBuiltinWithError(t, m, b)
			if tt.expectErr {
				if err == nil {
					t.Fatalf("expected error, got %v", val)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			bs := expectByteString(t, expectConstant(t, val))
			if !bytes.Equal(bs.Inner, tt.expected) {
				t.Fatalf("expected %x, got %x", tt.expected, bs.Inner)
			}
		})
	}
}

// TestSliceByteStringClamping verifies sliceByteString clamps out-of-range
// skip/take values within the Int64 range exactly like the Plutus reference
// (BS.take n (BS.drop k xs)), instead of overflowing skip+take into a
// negative slice bound and panicking. The huge-take case below previously
// produced "slice bounds out of range [:-9223372036854775808]". Arguments
// outside the Int64 range fail: the reference unlifts both as Int.
func TestSliceByteStringClamping(t *testing.T) {
	maxInt64 := new(big.Int).SetInt64(math.MaxInt64)
	aboveMaxInt64 := new(big.Int).Add(maxInt64, big.NewInt(1))
	huge, _ := new(big.Int).SetString("123456789123456789", 10)

	tests := []struct {
		name     string
		skip     *big.Int
		take     *big.Int
		input    []byte
		expected []byte
	}{
		{
			name:     "small skip, huge take overflows skip+take",
			skip:     big.NewInt(1),
			take:     maxInt64,
			input:    []byte{0x54, 0x68},
			expected: []byte{0x68},
		},
		{
			name:     "skip and take both huge (conformance-05)",
			skip:     huge,
			take:     huge,
			input:    hexDecode(t, "54686543616B654973414C6965"),
			expected: []byte{},
		},
		{
			name:     "normal slice (conformance-04)",
			skip:     big.NewInt(5),
			take:     big.NewInt(3),
			input:    hexDecode(t, "54686543616B654973414C6965"),
			expected: hexDecode(t, "6b6549"),
		},
		{
			name:     "negative skip clamps to zero",
			skip:     big.NewInt(-5),
			take:     big.NewInt(3),
			input:    []byte{0x01, 0x02, 0x03, 0x04},
			expected: []byte{0x01, 0x02, 0x03},
		},
		{
			name:     "negative take yields empty",
			skip:     big.NewInt(1),
			take:     big.NewInt(-1),
			input:    []byte{0x01, 0x02, 0x03},
			expected: []byte{},
		},
		{
			name:     "take past end clamps to remaining",
			skip:     big.NewInt(2),
			take:     maxInt64,
			input:    []byte{0x01, 0x02, 0x03, 0x04},
			expected: []byte{0x03, 0x04},
		},
		{
			name:  "non-int64 take fails",
			skip:  big.NewInt(10),
			take:  aboveMaxInt64,
			input: []byte{0x01, 0x02, 0x03},
		},
		{
			name:  "non-int64 skip fails",
			skip:  aboveMaxInt64,
			take:  big.NewInt(1),
			input: []byte{0x01, 0x02, 0x03},
		},
		{
			name: "skip below int64 fails",
			skip: new(
				big.Int,
			).Sub(new(big.Int).SetInt64(math.MinInt64), big.NewInt(1)),
			take:  big.NewInt(1),
			input: []byte{0x01, 0x02, 0x03},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.SliceByteString)
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: tt.skip}})
			b = b.ApplyArg(&Constant{&syn.Integer{Inner: tt.take}})
			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: tt.input}})

			val, err := evalBuiltinWithError(t, m, b)
			if tt.expected == nil {
				if err == nil {
					t.Fatalf("expected an error, got %v", val)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			bs := expectByteString(t, expectConstant(t, val))
			if !bytes.Equal(bs.Inner, tt.expected) {
				t.Fatalf("expected %x, got %x", tt.expected, bs.Inner)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// dropList characterization tests
//
// dropList must charge the exact same budget regardless of whether its list
// argument is a materialized *syn.ProtoList constant or one of the
// data-backed representations (*dataListValue / *dataMapValue) produced by
// unListData / unMapData / unConstrData. dataListValue.toExMem and
// dataMapValue.toExMem are defined to be equal to listExMem of the
// materialized equivalent, which is what makes data-backed fast paths
// consensus-safe (the same mechanism headList/tailList/nullList rely on).
//
// The exact budget numbers pinned below were captured from the
// implementation that always materialized via unwrapList, BEFORE any
// data-backed fast path existed. They must not change without a
// corresponding cost-model change.
// ----------------------------------------------------------------------------

// newPV11TestMachine returns a machine where dropList is available
// (dropList requires protocol version >= 11).
func newPV11TestMachine() *Machine[syn.DeBruijn] {
	ctx := NewDefaultEvalContext(
		lang.LanguageVersionV3,
		ProtoVersion{Major: 11},
	)
	return NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, ctx)
}

func dropListCharItems() []data.PlutusData {
	return []data.PlutusData{
		data.NewInteger(big.NewInt(1)),
		data.NewByteString(bytes.Repeat([]byte{0xab}, 24)),
		data.NewList(
			data.NewInteger(big.NewInt(2)),
			data.NewInteger(big.NewInt(3)),
		),
		data.NewConstr(0, data.NewInteger(big.NewInt(5))),
		data.NewInteger(new(big.Int).Lsh(big.NewInt(1), 100)),
	}
}

func dropListCharPairs() [][2]data.PlutusData {
	return [][2]data.PlutusData{
		{
			data.NewByteString([]byte("key-one")),
			data.NewInteger(big.NewInt(42)),
		},
		{
			data.NewInteger(big.NewInt(7)),
			data.NewList(data.NewByteString([]byte{0x01, 0x02})),
		},
		{
			data.NewByteString([]byte("k3")),
			data.NewConstr(1, data.NewInteger(big.NewInt(9))),
		},
	}
}

// dropListTestBudget is the initial budget used by the dropList
// characterization tests unless a case overrides it.
var dropListTestBudget = ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}

// evalDropListConsumed evaluates dropList with the given argument values on a
// fresh machine and returns the result, the exact consumed budget, and any
// evaluation error.
func evalDropListConsumed(
	t *testing.T,
	initial ExBudget,
	nArg Value[syn.DeBruijn],
	listArg Value[syn.DeBruijn],
) (Value[syn.DeBruijn], ExBudget, error) {
	t.Helper()
	m := newPV11TestMachine()
	m.ExBudget = initial
	b := newTestBuiltin(builtin.DropList)
	b = b.ApplyArg(nArg)
	b = b.ApplyArg(listArg)
	val, err := m.evalBuiltinApp(b)
	consumed := initial.Sub(&m.ExBudget)
	return val, consumed, err
}

func materializeForTest(
	t *testing.T,
	val Value[syn.DeBruijn],
) syn.IConstant {
	t.Helper()
	c, ok, err := materializeConstantValue[syn.DeBruijn](val)
	if err != nil {
		t.Fatalf("materializeConstantValue failed: %v", err)
	}
	if !ok || c == nil {
		t.Fatalf("could not materialize %T", val)
	}
	return c
}

// runDropListCharacterization runs dropList over the data-backed
// representation and the materialized ProtoList equivalent, asserting that
// both charge byte-for-byte identical budgets (pinned to wantBudget) and
// produce identical results / errors.
func runDropListCharacterization(
	t *testing.T,
	initial ExBudget,
	n *big.Int,
	fastArg Value[syn.DeBruijn],
	slowArg Value[syn.DeBruijn],
	wantBudget ExBudget,
	wantBudgetErr bool,
) {
	t.Helper()

	fastN := &Constant{&syn.Integer{Inner: new(big.Int).Set(n)}}
	slowN := &Constant{&syn.Integer{Inner: new(big.Int).Set(n)}}

	fastVal, fastBudget, fastErr := evalDropListConsumed(
		t,
		initial,
		fastN,
		fastArg,
	)
	slowVal, slowBudget, slowErr := evalDropListConsumed(
		t,
		initial,
		slowN,
		slowArg,
	)

	if fastBudget != slowBudget {
		t.Fatalf(
			"budget mismatch between representations: data-backed=%+v materialized=%+v",
			fastBudget,
			slowBudget,
		)
	}
	if fastBudget != wantBudget {
		t.Fatalf(
			"budget characterization changed: got %+v, want %+v",
			fastBudget,
			wantBudget,
		)
	}

	if wantBudgetErr {
		var fastBudgetErr, slowBudgetErr *BudgetError
		if !errors.As(fastErr, &fastBudgetErr) {
			t.Fatalf(
				"expected BudgetError for data-backed arg, got %v",
				fastErr,
			)
		}
		if !errors.As(slowErr, &slowBudgetErr) {
			t.Fatalf(
				"expected BudgetError for materialized arg, got %v",
				slowErr,
			)
		}
		return
	}

	if fastErr != nil {
		t.Fatalf("unexpected error for data-backed arg: %v", fastErr)
	}
	if slowErr != nil {
		t.Fatalf("unexpected error for materialized arg: %v", slowErr)
	}

	fastConst := materializeForTest(t, fastVal)
	slowConst := materializeForTest(t, slowVal)
	if !reflect.DeepEqual(fastConst, slowConst) {
		t.Fatalf(
			"result mismatch: data-backed=%v materialized=%v",
			fastConst,
			slowConst,
		)
	}
}

func TestDropListDataListBudgetCharacterization(t *testing.T) {
	items := dropListCharItems()

	tests := []struct {
		name          string
		initial       ExBudget
		n             *big.Int
		wantBudget    ExBudget
		wantBudgetErr bool
	}{
		{
			"zero",
			dropListTestBudget,
			big.NewInt(0),
			ExBudget{Mem: 4, Cpu: 116711},
			false,
		},
		{
			"negative",
			dropListTestBudget,
			big.NewInt(-3),
			ExBudget{Mem: 4, Cpu: 122582},
			false,
		},
		{
			"drop two",
			dropListTestBudget,
			big.NewInt(2),
			ExBudget{Mem: 4, Cpu: 120625},
			false,
		},
		{
			"exact length",
			dropListTestBudget,
			big.NewInt(int64(len(items))),
			ExBudget{Mem: 4, Cpu: 126496},
			false,
		},
		{
			"beyond length",
			dropListTestBudget,
			big.NewInt(9),
			ExBudget{Mem: 4, Cpu: 134324},
			false,
		},
		{
			"large int64",
			dropListTestBudget,
			new(big.Int).Lsh(big.NewInt(1), 39),
			ExBudget{Mem: 4, Cpu: 1075872127895527},
			false,
		},
		{
			// The reference charges intercept + slope*|n| in SatInt
			// arithmetic, which saturates at MaxInt64; with a MaxInt64
			// starting budget the spend still succeeds and everything is
			// dropped.
			"huge non-int64",
			dropListTestBudget,
			new(big.Int).Lsh(big.NewInt(1), 70),
			ExBudget{Mem: 4, Cpu: math.MaxInt64},
			false,
		},
		{
			// With a small starting budget the saturated charge overdraws.
			// It is one charge, and the remaining budget includes it, as
			// cardano-node 11.1.3 reports for n = ±2^62.
			"huge non-int64 out of budget",
			ExBudget{Mem: 1_000_000, Cpu: 1_000_000},
			new(big.Int).Lsh(big.NewInt(1), 70),
			ExBudget{Mem: 4, Cpu: math.MaxInt64},
			true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runDropListCharacterization(
				t,
				tt.initial,
				tt.n,
				&dataListValue[syn.DeBruijn]{items: items},
				&Constant{materializeDataListConstant(items)},
				tt.wantBudget,
				tt.wantBudgetErr,
			)
		})
	}
}

func TestDropListDataMapBudgetCharacterization(t *testing.T) {
	pairs := dropListCharPairs()

	tests := []struct {
		name          string
		initial       ExBudget
		n             *big.Int
		wantBudget    ExBudget
		wantBudgetErr bool
	}{
		{
			"zero",
			dropListTestBudget,
			big.NewInt(0),
			ExBudget{Mem: 4, Cpu: 116711},
			false,
		},
		{
			"negative",
			dropListTestBudget,
			big.NewInt(-2),
			ExBudget{Mem: 4, Cpu: 120625},
			false,
		},
		{
			"drop one",
			dropListTestBudget,
			big.NewInt(1),
			ExBudget{Mem: 4, Cpu: 118668},
			false,
		},
		{
			"exact length",
			dropListTestBudget,
			big.NewInt(int64(len(pairs))),
			ExBudget{Mem: 4, Cpu: 122582},
			false,
		},
		{
			"beyond length",
			dropListTestBudget,
			big.NewInt(7),
			ExBudget{Mem: 4, Cpu: 130410},
			false,
		},
		{
			// Saturated reference charge; see the list variant above.
			"huge non-int64",
			dropListTestBudget,
			new(big.Int).Lsh(big.NewInt(1), 70),
			ExBudget{Mem: 4, Cpu: math.MaxInt64},
			false,
		},
		{
			"huge non-int64 out of budget",
			ExBudget{Mem: 1_000_000, Cpu: 1_000_000},
			new(big.Int).Lsh(big.NewInt(1), 70),
			ExBudget{Mem: 4, Cpu: math.MaxInt64},
			true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runDropListCharacterization(
				t,
				tt.initial,
				tt.n,
				&dataMapValue[syn.DeBruijn]{items: pairs},
				&Constant{materializeDataMapConstant(pairs)},
				tt.wantBudget,
				tt.wantBudgetErr,
			)
		})
	}
}

// TestDropListTypeErrorCharacterization pins error behavior for wrong
// argument types: a TypeError with zero budget consumed, identically for
// data-backed and materialized list arguments.
func TestDropListTypeErrorCharacterization(t *testing.T) {
	items := dropListCharItems()

	t.Run("non-integer count", func(t *testing.T) {
		badN := &Constant{&syn.String{Inner: "nope"}}
		listArgs := []Value[syn.DeBruijn]{
			&dataListValue[syn.DeBruijn]{items: items},
			&dataMapValue[syn.DeBruijn]{items: dropListCharPairs()},
			&Constant{materializeDataListConstant(items)},
		}
		for _, listArg := range listArgs {
			_, consumed, err := evalDropListConsumed(
				t,
				dropListTestBudget,
				badN,
				listArg,
			)
			var typeErr *TypeError
			if !errors.As(err, &typeErr) {
				t.Fatalf("expected TypeError for %T, got %v", listArg, err)
			}
			if consumed != (ExBudget{}) {
				t.Fatalf(
					"expected zero budget consumed for %T, got %+v",
					listArg,
					consumed,
				)
			}
		}
	})

	t.Run("non-list argument", func(t *testing.T) {
		nArg := &Constant{&syn.Integer{Inner: big.NewInt(1)}}
		badLists := []Value[syn.DeBruijn]{
			&Constant{&syn.Integer{Inner: big.NewInt(2)}},
			&dataValue[syn.DeBruijn]{item: data.NewInteger(big.NewInt(3))},
		}
		for _, badList := range badLists {
			_, consumed, err := evalDropListConsumed(
				t,
				dropListTestBudget,
				nArg,
				badList,
			)
			var typeErr *TypeError
			if !errors.As(err, &typeErr) {
				t.Fatalf("expected TypeError for %T, got %v", badList, err)
			}
			if consumed != (ExBudget{}) {
				t.Fatalf(
					"expected zero budget consumed for %T, got %+v",
					badList,
					consumed,
				)
			}
		}
	})
}

// TestDropListUnListDataEndToEnd pins the result and total consumed budget
// of a full program where a data-backed list (from unListData) flows into
// dropList through normal machine evaluation.
func TestDropListUnListDataEndToEnd(t *testing.T) {
	src := `(program 1.1.0
 [
  [ (force (builtin dropList)) (con integer 2) ]
   [ (builtin unListData) (con data (List [I 11, I 22, I 33, I 44])) ]
  ]
)`

	program, err := syn.Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	dProgram, err := syn.NameToDeBruijn(program)
	if err != nil {
		t.Fatalf("NameToDeBruijn failed: %v", err)
	}

	machine := newPV11TestMachine()
	initial := ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
	machine.ExBudget = initial

	result, err := machine.Run(dProgram.Term)
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	expectedSrc := `(program 1.1.0 (con (list data) [I 33, I 44]))`
	expected, err := syn.Parse(expectedSrc)
	if err != nil {
		t.Fatalf("Parse of expected failed: %v", err)
	}
	dExpected, err := syn.NameToDeBruijn(expected)
	if err != nil {
		t.Fatalf("NameToDeBruijn of expected failed: %v", err)
	}

	prettyResult := syn.PrettyTerm[syn.DeBruijn](result)
	prettyExpected := syn.PrettyTerm[syn.DeBruijn](dExpected.Term)
	if prettyResult != prettyExpected {
		t.Fatalf(
			"result mismatch\ngot:\n%s\nwant:\n%s",
			prettyResult,
			prettyExpected,
		)
	}

	// Budget pinned from the pre-fast-path implementation; must never change.
	consumed := initial.Sub(&machine.ExBudget)
	wantConsumed := ExBudget{Mem: 936, Cpu: 274658}
	if consumed != wantConsumed {
		t.Fatalf(
			"consumed budget characterization changed: got %+v, want %+v",
			consumed,
			wantConsumed,
		)
	}
}

// TestSerialiseDataBuiltinChunksBignum drives the serialiseData builtin, the
// path a validator uses, over an integer whose magnitude exceeds
// MaxByteStringLeafSize. The magnitude must be emitted as an
// indefinite-length byte string of 64-byte chunks, matching the reference
// implementation.
func TestSerialiseDataBuiltinChunksBignum(t *testing.T) {
	m := newTestMachine()
	b := newTestBuiltin(builtin.SerialiseData)

	// 2^512, whose magnitude is 65 bytes.
	n := new(big.Int).Lsh(big.NewInt(1), 512)
	b = b.ApplyArg(&Constant{&syn.Data{Inner: &data.Integer{Inner: n}}})

	val := evalBuiltin(t, m, b)
	bs := expectByteString(t, expectConstant(t, val))

	const want = "c25f5840010000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000004100ff"
	if got := hex.EncodeToString(bs.Inner); got != want {
		t.Fatalf("serialiseData(2^512):\n got %s\nwant %s", got, want)
	}
}

// BIP-340 test vector 1 from bips/bip-0340/test-vectors.csv (index 1).
const (
	bip340PubKey = "DFF1D77F2A671C5F36183726DB2341BE58FEAE1DA2DECED843240F7B502BA659"
	bip340Msg    = "243F6A8885A308D313198A2E03707344A4093822299F31D0082EFA98EC4E6C89"
	bip340Sig    = "6896BD60EEAE296DB48A229FF71DFE071BDE413E6D43F917DC8DCF8C78DE3341" +
		"8906D11AC976ABCCB20B091292BFF4EA897EFCB639EA871CFA95F6DE339E4B0A"
)

// secp256k1 field prime and group order, the exclusive upper bounds BIP-340
// verification places on r and s.
const (
	secp256k1FieldPrime = "FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEFFFFFC2F"
	secp256k1GroupOrder = "FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFEBAAEDCE6AF48A03BBFD25E8CD0364141"
	allOnes256          = "FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF"
)

// TestVerifySchnorrSecp256k1SignatureRange covers the BIP-340 range bounds on r
// and s. Out-of-range values are a verification failure rather than an
// evaluation failure, so the builtin must return False and no *BuiltinError;
// verifyEcdsaSecp256k1Signature is the one that errors on the same condition.
func TestVerifySchnorrSecp256k1SignatureRange(t *testing.T) {
	withR := func(t *testing.T, hexVal string) []byte {
		sig := hexDecode(t, bip340Sig)
		copy(sig[0:32], hexDecode(t, hexVal))
		return sig
	}
	withS := func(t *testing.T, hexVal string) []byte {
		sig := hexDecode(t, bip340Sig)
		copy(sig[32:64], hexDecode(t, hexVal))
		return sig
	}

	tests := []struct {
		name string
		sig  func(*testing.T) []byte
		want bool
	}{
		{
			name: "valid",
			sig:  func(t *testing.T) []byte { return hexDecode(t, bip340Sig) },
			want: true,
		},
		{
			name: "r_equals_field_prime",
			sig:  func(t *testing.T) []byte { return withR(t, secp256k1FieldPrime) },
		},
		{
			name: "r_max",
			sig:  func(t *testing.T) []byte { return withR(t, allOnes256) },
		},
		{
			name: "s_equals_group_order",
			sig:  func(t *testing.T) []byte { return withS(t, secp256k1GroupOrder) },
		},
		{
			name: "s_max",
			sig:  func(t *testing.T) []byte { return withS(t, allOnes256) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestMachine()
			b := newTestBuiltin(builtin.VerifySchnorrSecp256k1Signature)
			b = b.ApplyArg(
				&Constant{&syn.ByteString{Inner: hexDecode(t, bip340PubKey)}},
			)
			b = b.ApplyArg(
				&Constant{&syn.ByteString{Inner: hexDecode(t, bip340Msg)}},
			)
			b = b.ApplyArg(&Constant{&syn.ByteString{Inner: tt.sig(t)}})

			val, err := evalBuiltinWithError(t, m, b)
			if err != nil {
				t.Fatalf("expected a boolean result, got error: %v", err)
			}
			if got := expectBool(t, expectConstant(t, val)).Inner; got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// TestMkConsOntoEmptyDataListStartsDataList checks that consing data onto an
// empty list(data) or list(pair data data) constant produces the data-list
// representation, whose later conses stay on the data path, with the same
// materialized result as before, and that heads of the wrong type still
// fail.
func TestMkConsOntoEmptyDataListStartsDataList(t *testing.T) {
	dataType := &syn.TData{}
	pairType := &syn.TPair{First: &syn.TData{}, Second: &syn.TData{}}
	emptyOf := func(typ syn.Typ) *Constant {
		return &Constant{syn.WrapProtoList(typ, []syn.IConstant{})}
	}
	one := &data.Integer{Inner: big.NewInt(1)}
	two := &data.Integer{Inner: big.NewInt(2)}
	cons := func(m *Machine[syn.DeBruijn], head, tail Value[syn.DeBruijn]) (Value[syn.DeBruijn], error) {
		b := newTestBuiltin(builtin.MkCons).ApplyArg(head).ApplyArg(tail)
		return evalBuiltinWithError(t, m, b)
	}

	t.Run("data", func(t *testing.T) {
		m := newTestMachine()
		for _, head := range []Value[syn.DeBruijn]{
			m.allocDataValue(one),
			&Constant{&syn.Data{Inner: one}},
		} {
			val, err := cons(m, head, emptyOf(dataType))
			if err != nil {
				t.Fatalf("mkCons: %v", err)
			}
			if _, ok := val.(*consDataList[syn.DeBruijn]); !ok {
				t.Fatalf("got %T, want a data list", val)
			}
			val, err = cons(m, m.allocDataValue(two), val)
			if err != nil {
				t.Fatalf("mkCons: %v", err)
			}
			if _, ok := val.(*consDataList[syn.DeBruijn]); !ok {
				t.Fatalf("got %T, want a data list", val)
			}
			list := expectMaterializedProtoList(t, val)
			if !reflect.DeepEqual(list.LTyp, syn.Typ(dataType)) {
				t.Fatalf("list type %T", list.LTyp)
			}
			if want := []syn.IConstant{&syn.Data{Inner: two}, &syn.Data{Inner: one}}; !reflect.DeepEqual(
				list.List(),
				want,
			) {
				t.Fatalf("list = %v, want %v", list.List(), want)
			}
		}
	})

	t.Run("map", func(t *testing.T) {
		m := newTestMachine()
		for _, head := range []Value[syn.DeBruijn]{
			m.allocPairValue(m.allocDataValue(one), m.allocDataValue(two)),
			&Constant{&syn.ProtoPair{
				FstType: &syn.TData{}, SndType: &syn.TData{},
				First: &syn.Data{Inner: one}, Second: &syn.Data{Inner: two},
			}},
		} {
			val, err := cons(m, head, emptyOf(pairType))
			if err != nil {
				t.Fatalf("mkCons: %v", err)
			}
			if _, ok := val.(*consDataMap[syn.DeBruijn]); !ok {
				t.Fatalf("got %T, want a data map", val)
			}
			list := expectMaterializedProtoList(t, val)
			if len(list.List()) != 1 {
				t.Fatalf("list has %d items, want 1", len(list.List()))
			}
			pair, ok := list.List()[0].(*syn.ProtoPair)
			if !ok {
				t.Fatalf("item is %T, want a pair", list.List()[0])
			}
			if !reflect.DeepEqual(
				pair.First,
				syn.IConstant(&syn.Data{Inner: one}),
			) ||
				!reflect.DeepEqual(
					pair.Second,
					syn.IConstant(&syn.Data{Inner: two}),
				) {
				t.Fatalf("pair = (%v, %v)", pair.First, pair.Second)
			}
		}
	})

	t.Run("wrong head type", func(t *testing.T) {
		m := newTestMachine()
		integer := &Constant{&syn.Integer{Inner: big.NewInt(1)}}
		_, err := cons(m, integer, emptyOf(dataType))
		if err == nil {
			t.Fatal("mkCons accepted a head of the wrong type")
		}
		mixed := m.allocPairValue(m.allocDataValue(one), integer)
		_, err = cons(m, mixed, emptyOf(pairType))
		if err == nil {
			t.Fatal("mkCons accepted a head of the wrong type")
		}
		mistyped := &Constant{&syn.ProtoPair{
			FstType: &syn.TInteger{}, SndType: &syn.TData{},
			First: &syn.Data{Inner: one}, Second: &syn.Data{Inner: two},
		}}
		if _, err = cons(m, mistyped, emptyOf(pairType)); err == nil {
			t.Fatal("mkCons accepted a pair whose declared types are not data")
		}
		started, err := cons(m, m.allocDataValue(one), emptyOf(dataType))
		if err != nil {
			t.Fatalf("mkCons: %v", err)
		}
		_, err = cons(m, integer, started)
		var typeErr *TypeError
		if !errors.As(err, &typeErr) {
			t.Fatalf("got %v, want a TypeError", err)
		}
	})
}
