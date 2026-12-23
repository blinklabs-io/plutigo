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

package tests

import (
	"fmt"
	"math"
	"math/big"
	mrand "math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/cek"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// A large product is evaluated lazily by the machine's integer builtins. These
// tests run each program on a machine that does so and on one that does not
// (a machine collecting metrics evaluates every builtin eagerly) and require
// the same result and error, and the same charged budget when it succeeds.

// deferralOutcome is everything observable about one evaluation.
type deferralOutcome struct {
	result string
	err    string
	cpu    int64
	mem    int64
}

func (o deferralOutcome) summary() string {
	return fmt.Sprintf(
		"result=%d bytes err=%q cpu=%d mem=%d",
		len(o.result), o.err, o.cpu, o.mem,
	)
}

// describeResult renders a result completely: every digit of every integer,
// and every lambda body and constructor field. Two results are the same term
// exactly when their renderings are equal. A result that cannot be rendered
// within the limits panics rather than comparing equal to another one that
// cannot.
func describeResult(term syn.Term[syn.DeBruijn]) string {
	out, err := syn.PrettyTermWithLimits[syn.DeBruijn](term, syn.PrettyLimits{
		MaxDepth:       1 << 20,
		MaxOutputBytes: 1 << 30,
	})
	if err != nil {
		panic(fmt.Sprintf("render result: %v", err))
	}
	return out
}

// describeMismatch locates the first difference between two renderings, so a
// failure on a result of tens of thousands of digits stays readable.
func describeMismatch(lazy, eager string) string {
	at := 0
	for at < len(lazy) && at < len(eager) && lazy[at] == eager[at] {
		at++
	}
	excerpt := func(s string) string {
		return s[min(at, len(s)):min(at+40, len(s))]
	}
	return fmt.Sprintf(
		"results differ at byte %d (lazy %d bytes, eager %d bytes): lazy %q, eager %q",
		at, len(lazy), len(eager), excerpt(lazy), excerpt(eager),
	)
}

func runDeferralOutcome(
	version lang.LanguageVersion,
	proto uint,
	budget cek.ExBudget,
	term syn.Term[syn.DeBruijn],
	deferred bool,
) deferralOutcome {
	machine := cek.NewMachine[syn.DeBruijn](
		version,
		200,
		cek.NewDefaultEvalContext(version, cek.ProtoVersion{Major: proto}),
	)
	if !deferred {
		machine.EnableMetrics()
	}
	machine.ExBudget = budget
	result, err := machine.Run(term)
	consumed := budget.Sub(&machine.ExBudget)
	out := deferralOutcome{cpu: consumed.Cpu, mem: consumed.Mem}
	if err != nil {
		out.err = err.Error()
		return out
	}
	out.result = describeResult(result)
	return out
}

func requireSameOutcome(
	t *testing.T,
	name string,
	version lang.LanguageVersion,
	proto uint,
	budget cek.ExBudget,
	term syn.Term[syn.DeBruijn],
) {
	t.Helper()
	got := runDeferralOutcome(version, proto, budget, term, true)
	want := runDeferralOutcome(version, proto, budget, term, false)
	if got.err != "" || want.err != "" {
		// The two engines check the first argument of a builtin at different
		// points, so a program that fails has spent a different amount by
		// then. The failure itself must be the same.
		got.cpu, got.mem, want.cpu, want.mem = 0, 0, 0, 0
	}
	if got != want {
		if got.result != want.result {
			t.Fatalf("%s: %s", name, describeMismatch(got.result, want.result))
		}
		t.Fatalf("%s:\n lazy:  %s\n eager: %s", name, got.summary(), want.summary())
	}
}

// TestDeferredIntegerMatchesEagerOnConformanceCorpus evaluates every
// conformance case that loads on both machines.
func TestDeferredIntegerMatchesEagerOnConformanceCorpus(t *testing.T) {
	t.Parallel()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not get caller information")
	}
	root := filepath.Join(filepath.Dir(filename), "conformance")
	cases, err := discoverConformanceCases(root)
	if err != nil {
		t.Fatal(err)
	}
	compared := 0
	for _, testCase := range cases {
		if isUnreleasedBuiltinTest(testCase.inputPath) {
			continue
		}
		input, err := os.ReadFile(testCase.inputPath)
		if err != nil {
			t.Fatal(err)
		}
		program, _, err := decodeConformanceProgram(testCase.format, input)
		if err != nil {
			continue
		}
		version, proto := conformanceLanguageForPath(testCase.inputPath)
		if program.Version[0] > 1 || program.Version[0] == 1 && program.Version[1] >= 2 {
			proto = max(proto, 12)
		}
		budget := cek.ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
		requireSameOutcome(t, testCase.inputPath, version, proto, budget, program.Term)
		compared++
	}
	if compared < 1000 {
		t.Fatalf("compared %d programs", compared)
	}
}

// TestDeferredIntegerMatchesEagerOnUseCases evaluates the use-case programs on
// both machines.
func TestDeferredIntegerMatchesEagerOnUseCases(t *testing.T) {
	t.Parallel()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not get caller information")
	}
	root := filepath.Join(filepath.Dir(filename), "bench")
	files, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	compared := 0
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".flat") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(root, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		program, err := syn.Decode[syn.DeBruijn](content)
		if err != nil {
			t.Fatalf("decode %s: %v", file.Name(), err)
		}
		requireSameOutcome(
			t,
			file.Name(),
			benchmarkLanguage,
			benchmarkProgramContext.ProtocolMajor,
			cek.DefaultExBudget,
			program.Term,
		)
		compared++
	}
	if compared < 20 {
		t.Fatalf("compared %d programs", compared)
	}
}

// TestDeferredIntegerBigMulProgramMatchesEager checks the pow program of the
// benchmark, whose products are all consumed by the cost model and a sign
// test.
func TestDeferredIntegerBigMulProgramMatchesEager(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(bigMulProgram)
	if err != nil {
		t.Fatal(err)
	}
	program, err := syn.DecodeDeBruijnWithContext(content, syn.ProgramContext{
		LedgerLanguage: lang.LanguageVersionV2,
		ProtocolMajor:  8,
	})
	if err != nil {
		t.Fatal(err)
	}
	budget := cek.ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
	got := runDeferralOutcome(lang.LanguageVersionV2, 8, budget, program.Term, true)
	if got.err != "" || got.cpu != bigMulBudget.Cpu || got.mem != bigMulBudget.Mem {
		t.Fatalf("lazy: %s, want budget %v", got.summary(), bigMulBudget)
	}
}

// integerProgramGenerator builds random integer programs over large
// constants: sums, products, quotients, orderings and conditionals.
type integerProgramGenerator struct {
	r *mrand.Rand
}

func (g integerProgramGenerator) integer(bitLen int) *big.Int {
	one := big.NewInt(1)
	top := new(big.Int).Lsh(one, uint(bitLen-1))
	var x *big.Int
	switch g.r.Intn(9) {
	case 0:
		x = new(big.Int).Sub(new(big.Int).Lsh(one, uint(bitLen)), one)
	case 1:
		x = top
	case 2:
		x = new(big.Int).Add(top, one)
	case 3:
		x = new(big.Int).Sub(new(big.Int).Lsh(one, uint(bitLen)), big.NewInt(int64(1+g.r.Intn(100))))
	case 4:
		x = new(big.Int).Lsh(big.NewInt(int64(1+g.r.Intn(7))), uint(g.r.Intn(bitLen)))
	default:
		x = new(big.Int).Rand(g.r, top)
		x.Or(x, top)
	}
	if g.r.Intn(3) == 0 {
		x.Neg(x)
	}
	return x
}

var generatorBitLens = []int{
	1, 2, 63, 64, 65, 200, 4000, 8191, 8192, 8193, 8256, 9000, 12000, 20000,
	40000, 65536, 65537, 131072, 131073,
}

func (g integerProgramGenerator) constant() syn.Term[syn.DeBruijn] {
	var x *big.Int
	switch g.r.Intn(12) {
	case 0:
		x = big.NewInt(int64(g.r.Intn(5)) - 2)
	default:
		x = g.integer(generatorBitLens[g.r.Intn(len(generatorBitLens))])
	}
	i := &syn.Integer{}
	i.SetInner(x)
	return &syn.Constant{Con: i}
}

func apply2(fn builtin.DefaultFunction, a, b syn.Term[syn.DeBruijn]) syn.Term[syn.DeBruijn] {
	return &syn.Apply[syn.DeBruijn]{
		Function: &syn.Apply[syn.DeBruijn]{
			Function: &syn.Builtin{DefaultFunction: fn},
			Argument: a,
		},
		Argument: b,
	}
}

var generatorBinary = []builtin.DefaultFunction{
	builtin.MultiplyInteger, builtin.MultiplyInteger, builtin.MultiplyInteger,
	builtin.AddInteger, builtin.SubtractInteger, builtin.DivideInteger,
	builtin.QuotientInteger, builtin.RemainderInteger, builtin.ModInteger,
}

var generatorOrderings = []builtin.DefaultFunction{
	builtin.LessThanInteger, builtin.LessThanEqualsInteger, builtin.EqualsInteger,
}

// expression returns a term of integer type.
func (g integerProgramGenerator) expression(depth int) syn.Term[syn.DeBruijn] {
	if depth == 0 || g.r.Intn(5) == 0 {
		return g.constant()
	}
	if g.r.Intn(6) == 0 {
		return &syn.Apply[syn.DeBruijn]{
			Function: &syn.Apply[syn.DeBruijn]{
				Function: &syn.Apply[syn.DeBruijn]{
					Function: &syn.Force[syn.DeBruijn]{
						Term: &syn.Builtin{DefaultFunction: builtin.IfThenElse},
					},
					Argument: g.ordering(depth - 1),
				},
				Argument: g.expression(depth - 1),
			},
			Argument: g.expression(depth - 1),
		}
	}
	fn := generatorBinary[g.r.Intn(len(generatorBinary))]
	return apply2(fn, g.expression(depth-1), g.expression(depth-1))
}

// ordering returns a term of boolean type.
func (g integerProgramGenerator) ordering(depth int) syn.Term[syn.DeBruijn] {
	fn := generatorOrderings[g.r.Intn(len(generatorOrderings))]
	switch g.r.Intn(4) {
	case 0:
		// The same product written two ways has the same sign and size.
		a, b := g.expression(depth), g.expression(depth)
		other := apply2(builtin.MultiplyInteger, b, a)
		if g.r.Intn(2) == 0 {
			one := &syn.Integer{}
			one.SetInner(big.NewInt(1))
			other = apply2(builtin.AddInteger, other, &syn.Constant{Con: one})
		}
		return apply2(fn, apply2(builtin.MultiplyInteger, a, b), other)
	case 1:
		zero := &syn.Integer{}
		zero.SetInner(new(big.Int))
		return apply2(fn, g.expression(depth), &syn.Constant{Con: zero})
	}
	return apply2(fn, g.expression(depth), g.expression(depth))
}

// caseOnExpression scrutinises an integer, which selects a branch only for a
// small non-negative one and fails for any other, as the product of large
// integers usually is.
func (g integerProgramGenerator) caseOnExpression(depth int) syn.Term[syn.DeBruijn] {
	branch := func(n int64) syn.Term[syn.DeBruijn] {
		i := &syn.Integer{}
		i.SetInner(big.NewInt(n))
		return &syn.Constant{Con: i}
	}
	large := func() syn.Term[syn.DeBruijn] {
		i := &syn.Integer{}
		i.SetInner(g.integer(generatorBitLens[8+g.r.Intn(len(generatorBitLens)-8)]))
		return &syn.Constant{Con: i}
	}
	// A product of large integers, which the machine leaves deferred.
	scrutinee := apply2(builtin.MultiplyInteger, large(), large())
	if g.r.Intn(3) == 0 {
		scrutinee = apply2(builtin.MultiplyInteger, scrutinee, g.expression(depth))
	}
	if g.r.Intn(4) == 0 {
		// Dividing it by itself leaves a small non-negative scrutinee.
		scrutinee = apply2(builtin.QuotientInteger, scrutinee, scrutinee)
	}
	return &syn.Case[syn.DeBruijn]{
		Constr:   scrutinee,
		Branches: []syn.Term[syn.DeBruijn]{branch(10), branch(11), branch(12)},
	}
}

// consumer applies a builtin that reads the digits, or rejects the type, of
// an integer expression, as an argument in each position the machine's
// builtin application handles separately.
func (g integerProgramGenerator) consumer(depth int) syn.Term[syn.DeBruijn] {
	unary := func(fn builtin.DefaultFunction, arg syn.Term[syn.DeBruijn]) syn.Term[syn.DeBruijn] {
		return &syn.Apply[syn.DeBruijn]{
			Function: &syn.Builtin{DefaultFunction: fn},
			Argument: arg,
		}
	}
	bytes := &syn.Constant{Con: &syn.ByteString{Inner: []byte{1, 2, 3}}}
	e := g.expression(depth)
	switch g.r.Intn(9) {
	case 0:
		// Data holds the integer itself.
		return unary(builtin.UnIData, unary(builtin.IData, e))
	case 1:
		return unary(builtin.LengthOfByteString, unary(builtin.SerialiseData, unary(builtin.IData, e)))
	case 2:
		// Three arguments, the integer last.
		return unary(builtin.LengthOfByteString, &syn.Apply[syn.DeBruijn]{
			Function: apply2(
				builtin.IntegerToByteString,
				&syn.Constant{Con: &syn.Bool{Inner: g.r.Intn(2) == 0}},
				&syn.Constant{Con: func() *syn.Integer {
					i := &syn.Integer{}
					i.SetInner(big.NewInt(0))
					return i
				}()},
			),
			Argument: e,
		})
	case 3:
		// The integer is the first argument of a builtin of higher arity.
		return apply2(builtin.AppendByteString, e, bytes)
	case 4:
		return apply2(builtin.AppendByteString, bytes, e)
	case 5:
		return unary(builtin.LengthOfByteString, e)
	case 7:
		// A type error names the type of the argument it was given.
		return unary(builtin.UnIData, e)
	case 8:
		return unary(builtin.UnBData, e)
	}
	return apply2(builtin.EqualsData, unary(builtin.IData, e), unary(builtin.IData, g.expression(depth)))
}

// TestDeferredIntegerMatchesEagerOnRandomPrograms compares the machines on
// random programs over operands of every shape, at sizes around the deferral
// threshold and the bound on integer arguments.
func TestDeferredIntegerMatchesEagerOnRandomPrograms(t *testing.T) {
	t.Parallel()
	configs := []struct {
		version lang.LanguageVersion
		proto   uint
	}{
		{lang.LanguageVersionV2, 8},
		{lang.LanguageVersionV3, 11},
		{lang.LanguageVersionV3, 12},
	}
	for ci, config := range configs {
		t.Run(fmt.Sprintf("%v-%d", config.version, config.proto), func(t *testing.T) {
			t.Parallel()
			g := integerProgramGenerator{r: mrand.New(mrand.NewSource(int64(100 + ci)))}
			budgets := []cek.ExBudget{
				{Cpu: math.MaxInt64, Mem: math.MaxInt64},
				// A budget that some programs exhaust partway.
				{Cpu: 30_000_000, Mem: 100_000},
			}
			for i := range 400 {
				var term syn.Term[syn.DeBruijn]
				switch g.r.Intn(7) {
				case 5, 6:
					term = g.consumer(1 + g.r.Intn(4))
				case 0, 1:
					term = g.expression(1 + g.r.Intn(4))
				case 2:
					term = g.caseOnExpression(1 + g.r.Intn(4))
				default:
					term = g.ordering(1 + g.r.Intn(4))
				}
				budget := budgets[g.r.Intn(len(budgets))]
				requireSameOutcome(t, fmt.Sprintf("program %d", i), config.version, config.proto, budget, term)
			}
		})
	}
}

// TestDescribeResultIsComplete checks that results differing only where a
// partial summary would not look are rendered differently: the middle digits
// of an integer, a lambda body, and a constructor field.
func TestDescribeResultIsComplete(t *testing.T) {
	t.Parallel()
	integer := func(v *big.Int) syn.Term[syn.DeBruijn] {
		i := &syn.Integer{}
		i.SetInner(v)
		return &syn.Constant{Con: i}
	}
	a := new(big.Int).Lsh(big.NewInt(1), 8999)
	a1 := new(big.Int).Add(a, big.NewInt(1))
	square := new(big.Int).Mul(a, a)
	nearSquare := new(big.Int).Mul(a1, a)
	if square.BitLen() != nearSquare.BitLen() {
		t.Fatal("fixture products must have the same bit length")
	}
	if describeResult(integer(square)) == describeResult(integer(nearSquare)) {
		t.Fatal("integers differing in the middle digits render the same")
	}
	lambda := func(body syn.Term[syn.DeBruijn]) syn.Term[syn.DeBruijn] {
		return &syn.Lambda[syn.DeBruijn]{Body: body}
	}
	if describeResult(lambda(integer(big.NewInt(1)))) == describeResult(lambda(integer(big.NewInt(2)))) {
		t.Fatal("lambdas with different bodies render the same")
	}
	constr := func(field syn.Term[syn.DeBruijn]) syn.Term[syn.DeBruijn] {
		return &syn.Constr[syn.DeBruijn]{Tag: 0, Fields: []syn.Term[syn.DeBruijn]{field}}
	}
	if describeResult(constr(integer(big.NewInt(1)))) == describeResult(constr(integer(big.NewInt(2)))) {
		t.Fatal("constructors with different fields render the same")
	}
}
