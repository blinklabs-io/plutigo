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
	"crypto/ed25519"
	"fmt"
	"math/big"
	mrand "math/rand"
	"sync/atomic"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

var (
	benchmarkValueSink Value[syn.DeBruijn]
	benchmarkBoolSink  bool
	benchmarkTermSink  syn.Term[syn.DeBruijn]
)

func BenchmarkEnvLookupDepth(b *testing.B) {
	depths := []int{1, 4, 8, 16, 32, 64}

	for _, depth := range depths {
		env := buildBenchmarkEnv(depth)
		target := max(1, depth/2)

		b.Run(fmt.Sprintf("depth=%d", depth), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				v, ok := env.Lookup(target)
				benchmarkValueSink = v
				benchmarkBoolSink = ok
			}
		})
	}
}

func BenchmarkMachineLambdaChain(b *testing.B) {
	for _, depth := range []int{4, 8, 16, 32} {
		term := mustBenchmarkTerm(b, buildLambdaChainProgram(depth))
		// Reuse one machine per case so the benchmark measures steady-state
		// evaluation rather than repeated machine construction.
		machine := NewMachine[syn.DeBruijn](
			lang.LanguageVersionV3,
			200,
			testEvalContext(),
		)

		b.Run(fmt.Sprintf("depth=%d", depth), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				machine.ExBudget = DefaultExBudget
				result, err := machine.Run(term)
				if err != nil {
					b.Fatalf("Run failed: %v", err)
				}
				benchmarkTermSink = result
			}
		})
	}
}

func BenchmarkMachineBuiltinHeavy(b *testing.B) {
	for _, count := range []int{8, 32, 128, 256} {
		term := mustBenchmarkTerm(b, buildBuiltinHeavyProgram(count))
		// Reuse one machine per case so the benchmark measures steady-state
		// evaluation rather than repeated machine construction.
		machine := NewMachine[syn.DeBruijn](
			lang.LanguageVersionV3,
			200,
			testEvalContext(),
		)

		b.Run(fmt.Sprintf("ops=%d", count-1), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				machine.ExBudget = DefaultExBudget
				result, err := machine.Run(term)
				if err != nil {
					b.Fatalf("Run failed: %v", err)
				}
				benchmarkTermSink = result
			}
		})
	}
}

// BenchmarkMachineMetrics measures what opting in to metrics costs on the
// builtin-heavy workload: "off" is the default machine, "on" has metrics
// enabled.
func BenchmarkMachineMetrics(b *testing.B) {
	term := mustBenchmarkTerm(b, buildBuiltinHeavyProgram(128))
	for _, enabled := range []bool{false, true} {
		machine := NewMachine[syn.DeBruijn](
			lang.LanguageVersionV3,
			0,
			testEvalContext(),
		)
		name := "off"
		if enabled {
			machine.EnableMetrics()
			name = "on"
		}

		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				machine.ExBudget = DefaultExBudget
				result, err := machine.Run(term)
				if err != nil {
					b.Fatalf("Run failed: %v", err)
				}
				benchmarkTermSink = result
			}
		})
	}
}

func BenchmarkDischarge(b *testing.B) {
	for _, depth := range []int{4, 8, 16, 32} {
		value := buildDischargeValue(depth)

		b.Run(fmt.Sprintf("depth=%d", depth), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				discharged, err := dischargeValue[syn.DeBruijn](value)
				if err != nil {
					b.Fatalf("dischargeValue failed: %v", err)
				}
				benchmarkTermSink = discharged
			}
		})
	}
}

func BenchmarkBuiltinIntegerOps(b *testing.B) {
	benchmarks := []struct {
		name string
		fn   builtin.DefaultFunction
		args []int64
	}{
		{
			name: "AddSmall",
			fn:   builtin.AddInteger,
			args: []int64{123, 456},
		},
		{
			name: "SubtractSmall",
			fn:   builtin.SubtractInteger,
			args: []int64{456, 123},
		},
		{
			name: "EqualsSmall",
			fn:   builtin.EqualsInteger,
			args: []int64{456, 456},
		},
		{
			name: "LessThanSmall",
			fn:   builtin.LessThanInteger,
			args: []int64{123, 456},
		},
		{
			name: "LessThanEqualsSmall",
			fn:   builtin.LessThanEqualsInteger,
			args: []int64{123, 123},
		},
	}

	for _, bench := range benchmarks {
		b.Run(bench.name, func(b *testing.B) {
			b.ReportAllocs()

			machine := NewMachine[syn.DeBruijn](
				lang.LanguageVersionV3,
				0,
				testEvalContext(),
			)
			builtinValue := &Builtin[syn.DeBruijn]{
				Func: bench.fn,
			}
			for _, arg := range bench.args {
				builtinValue = builtinValue.ApplyArg(benchmarkIntValue(arg))
			}

			b.ResetTimer()

			for b.Loop() {
				machine.ExBudget = ExBudget{
					Cpu: 1 << 62,
					Mem: 1 << 62,
				}
				result, err := machine.evalBuiltinApp(builtinValue)
				if err != nil {
					b.Fatalf("evalBuiltinApp failed: %v", err)
				}
				benchmarkValueSink = result
			}
		})
	}
}

func BenchmarkEd25519VerifyCacheHitParallel(b *testing.B) {
	keys := buildBenchmarkEd25519VerifyCacheKeys(b, 1024)

	previousCache := ed25519VerifyCache
	ed25519VerifyCache = newEd25519VerifyCacheStore()
	b.Cleanup(func() {
		ed25519VerifyCache = previousCache
	})

	for i := range keys {
		ed25519VerifyCache.store(&keys[i], true)
	}

	var misses uint64
	var nextWorker uint64
	mask := len(keys) - 1

	b.ReportAllocs()
	b.ResetTimer()

	b.RunParallel(func(pb *testing.PB) {
		index := int(atomic.AddUint64(&nextWorker, 1)) * 17
		for pb.Next() {
			value, ok := ed25519VerifyCache.get(&keys[index&mask])
			if !ok || !value {
				atomic.AddUint64(&misses, 1)
			}
			index++
		}
	})

	if misses := atomic.LoadUint64(&misses); misses != 0 {
		b.Fatalf("ed25519VerifyCache misses = %d", misses)
	}
}

func buildBenchmarkEnv(depth int) *Env[syn.DeBruijn] {
	var env *Env[syn.DeBruijn]

	for i := 0; i < depth; i++ {
		value := benchmarkIntValue(int64(i))
		if env == nil {
			env = (*Env[syn.DeBruijn])(nil).Extend(value)
			continue
		}
		env = env.Extend(value)
	}

	return env
}

func buildBenchmarkEd25519VerifyCacheKeys(
	b *testing.B,
	count int,
) []ed25519VerifyCacheKey {
	b.Helper()

	var seed [ed25519.SeedSize]byte
	for i := range seed {
		seed[i] = byte(i + 1)
	}

	privateKey := ed25519.NewKeyFromSeed(seed[:])
	publicKey := privateKey.Public().(ed25519.PublicKey)
	keys := make([]ed25519VerifyCacheKey, count)

	for i := range keys {
		message := []byte(fmt.Sprintf("cache message %04d", i))
		signature := ed25519.Sign(privateKey, message)
		keys[i] = newEd25519VerifyCacheKey(publicKey, message, signature)
	}

	return keys
}

func benchmarkIntValue(v int64) *Constant {
	return &Constant{
		Constant: &syn.Integer{
			Inner: big.NewInt(v),
		},
	}
}

func mustBenchmarkTerm(
	b *testing.B,
	program *syn.Program[syn.Name],
) syn.Term[syn.DeBruijn] {
	b.Helper()

	dbProgram, err := syn.NameToDeBruijn(program)
	if err != nil {
		b.Fatalf("NameToDeBruijn failed: %v", err)
	}

	return dbProgram.Term
}

func buildLambdaChainProgram(depth int) *syn.Program[syn.Name] {
	names := make([]string, depth)
	for i := range depth {
		names[i] = fmt.Sprintf("x%d", i)
	}

	body := syn.NewRawVar(names[0])
	for i := 1; i < depth; i++ {
		body = addTerms(body, syn.NewRawVar(names[i]))
	}

	term := body
	for i := depth - 1; i >= 0; i-- {
		term = syn.NewLambda(syn.NewRawName(names[i]), term)
	}

	for i := 0; i < depth; i++ {
		term = syn.NewApply(term, syn.NewSimpleInteger(i+1))
	}

	return syn.NewProgram(lang.LanguageVersionV3, term)
}

func buildBuiltinHeavyProgram(count int) *syn.Program[syn.Name] {
	term := syn.NewSimpleInteger(1)
	for i := 2; i <= count; i++ {
		term = addTerms(term, syn.NewSimpleInteger(i))
	}
	return syn.NewProgram(lang.LanguageVersionV3, term)
}

func addTerms(left, right syn.Term[syn.Name]) syn.Term[syn.Name] {
	return syn.NewApply(
		syn.NewApply(syn.NewBuiltin(builtin.AddInteger), left),
		right,
	)
}

func buildDischargeValue(depth int) Value[syn.DeBruijn] {
	env := buildBenchmarkEnv(depth)

	body := syn.Term[syn.DeBruijn](
		&syn.Var[syn.DeBruijn]{Name: syn.DeBruijn(2)},
	)
	for i := 3; i <= depth+1; i++ {
		body = &syn.Apply[syn.DeBruijn]{
			Function: &syn.Apply[syn.DeBruijn]{
				Function: &syn.Builtin{DefaultFunction: builtin.AddInteger},
				Argument: body,
			},
			Argument: &syn.Var[syn.DeBruijn]{Name: syn.DeBruijn(i)},
		}
	}

	bodyDelay := syn.Term[syn.DeBruijn](
		&syn.Var[syn.DeBruijn]{Name: syn.DeBruijn(1)},
	)
	for i := 2; i <= depth; i++ {
		bodyDelay = &syn.Apply[syn.DeBruijn]{
			Function: &syn.Apply[syn.DeBruijn]{
				Function: &syn.Builtin{DefaultFunction: builtin.AddInteger},
				Argument: bodyDelay,
			},
			Argument: &syn.Var[syn.DeBruijn]{Name: syn.DeBruijn(i)},
		}
	}

	var args *BuiltinArgs[syn.DeBruijn]
	args = args.Extend(benchmarkIntValue(11))
	args = args.Extend(benchmarkIntValue(29))

	return &Constr[syn.DeBruijn]{
		Tag: 0,
		Fields: []Value[syn.DeBruijn]{
			&Lambda[syn.DeBruijn]{
				AST: &syn.Lambda[syn.DeBruijn]{
					ParameterName: syn.DeBruijn(0),
					Body:          body,
				},
				Env: env,
			},
			&Delay[syn.DeBruijn]{
				AST: &syn.Delay[syn.DeBruijn]{
					Term: bodyDelay,
				},
				Env: env,
			},
			&Builtin[syn.DeBruijn]{
				Func:     builtin.AddInteger,
				ArgCount: 2,
				Args:     args,
			},
			&Constr[syn.DeBruijn]{
				Tag: 1,
				Fields: []Value[syn.DeBruijn]{
					benchmarkIntValue(7),
					benchmarkIntValue(13),
				},
			},
		},
	}
}

// BenchmarkDropListDataBacked measures dropList over a data-backed list
// value (as produced by unListData), the case optimized by the
// dataListValue/dataMapValue fast paths.
func BenchmarkDropListDataBacked(b *testing.B) {
	for _, size := range []int{16, 128, 1024} {
		items := make([]data.PlutusData, size)
		for i := range items {
			items[i] = data.NewInteger(big.NewInt(int64(i)))
		}

		machine := NewMachine[syn.DeBruijn](
			lang.LanguageVersionV3,
			0,
			NewDefaultEvalContext(
				lang.LanguageVersionV3,
				ProtoVersion{Major: 11},
			),
		)
		builtinValue := &Builtin[syn.DeBruijn]{Func: builtin.DropList}
		builtinValue = builtinValue.ApplyArg(
			benchmarkIntValue(int64(size / 2)),
		)
		builtinValue = builtinValue.ApplyArg(
			&dataListValue[syn.DeBruijn]{items: items},
		)

		b.Run(fmt.Sprintf("size=%d", size), func(b *testing.B) {
			b.ReportAllocs()

			for b.Loop() {
				machine.ExBudget = ExBudget{
					Cpu: 1 << 62,
					Mem: 1 << 62,
				}
				result, err := machine.evalBuiltinApp(builtinValue)
				if err != nil {
					b.Fatalf("evalBuiltinApp failed: %v", err)
				}
				benchmarkValueSink = result
			}
		})
	}
}

func BenchmarkMultiplyIntegerLarge(b *testing.B) {
	randomInt := func(r *mrand.Rand, bitCount int) *big.Int {
		x := new(big.Int).Rand(r, new(big.Int).Lsh(big.NewInt(1), uint(bitCount)))
		return x.SetBit(x, bitCount-1, 1)
	}
	r := mrand.New(mrand.NewSource(1))
	for _, shape := range []struct {
		name        string
		left, right int
	}{
		{"Balanced1Mbit", 1 << 20, 1 << 20},
		{"Square3Mbit", 2943725, 0},
		{"Unbalanced", 367966, 2943725},
	} {
		left := randomInt(r, shape.left)
		right := left
		if shape.right != 0 {
			right = randomInt(r, shape.right)
		}
		b.Run(shape.name, func(b *testing.B) {
			machine := NewMachine[syn.DeBruijn](
				lang.LanguageVersionV3,
				0,
				testEvalContext(),
			)
			builtinValue := &Builtin[syn.DeBruijn]{Func: builtin.MultiplyInteger}
			builtinValue = builtinValue.ApplyArg(
				&Constant{Constant: &syn.Integer{Inner: left}},
			)
			builtinValue = builtinValue.ApplyArg(
				&Constant{Constant: &syn.Integer{Inner: right}},
			)
			for b.Loop() {
				machine.ExBudget = ExBudget{Cpu: 1 << 62, Mem: 1 << 62}
				result, err := machine.evalBuiltinApp(builtinValue)
				if err != nil {
					b.Fatalf("evalBuiltinApp failed: %v", err)
				}
				benchmarkValueSink = result
			}
		})
	}
}
