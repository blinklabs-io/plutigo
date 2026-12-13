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
	"context"
	"math/big"
	"runtime"
	rtdebug "runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// heapSamplingContext forces a collection and records the live heap each time
// the machine polls it. The machine is stopped inside the poll, so the sample
// sees exactly the values it still references. The final poll, made while
// the result is discharged, sees everything the run's arenas still hold.
type heapSamplingContext struct {
	done chan struct{}
	peak uint64
}

func (c *heapSamplingContext) Deadline() (time.Time, bool) {
	return time.Time{}, false
}
func (c *heapSamplingContext) Done() <-chan struct{} { return c.done }
func (c *heapSamplingContext) Value(any) any         { return nil }
func (c *heapSamplingContext) Err() error {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	c.peak = max(c.peak, ms.HeapAlloc)
	return nil
}

// Not t.Parallel: the test sets the process-wide GC percent and reads
// process-wide heap statistics.
func TestLargeIntegerIntermediatesAreCollectableDuringRun(t *testing.T) {
	const (
		squarings = 19
		steps     = 60
	)

	// Alternating add and subtract makes every other result zero, which keeps
	// the storage of its operands although it is short.
	//
	// The seed is squared to 3^(2^19), about 100 KB. Each add and subtract
	// then yields an integer of about that size, so the live set is a few
	// integers while the results allocated over the run total steps times
	// that.
	var src strings.Builder
	src.WriteString("(program 1.1.0 [ (lam c ")
	for i := 0; i < steps; i++ {
		op := "addInteger"
		if i%2 == 1 {
			op = "subtractInteger"
		}
		src.WriteString("[ [ (builtin " + op + ") ")
	}
	src.WriteString("c")
	for i := 0; i < steps; i++ {
		src.WriteString(" ] c ]")
	}
	src.WriteString(") ")
	for i := 0; i < squarings; i++ {
		src.WriteString("[ (lam x [ [ (builtin multiplyInteger) x ] x ]) ")
	}
	src.WriteString("(con integer 3)")
	for i := 0; i < squarings; i++ {
		src.WriteString(" ]")
	}
	src.WriteString(" ])")

	program, err := syn.Parse(src.String())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	deBruijn, err := syn.NameToDeBruijn(program)
	if err != nil {
		t.Fatalf("NameToDeBruijn: %v", err)
	}
	evalCtx := NewDefaultEvalContext(
		lang.LanguageVersionV3,
		ProtoVersion{Major: 12},
	)
	machine := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 1, evalCtx)
	machine.ExBudget = ExBudget{Mem: 1 << 60, Cpu: 1 << 60}

	old := rtdebug.SetGCPercent(5)
	t.Cleanup(func() { rtdebug.SetGCPercent(old) })
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)

	sampler := &heapSamplingContext{done: make(chan struct{})}
	if _, err := machine.RunContext(sampler, deBruijn.Term); err != nil {
		t.Fatalf("RunContext: %v", err)
	}

	const resultBytes = 103872 // 3^(2^19) is 830976 bits
	cumulative := uint64(resultBytes) * steps
	var grown uint64
	if sampler.peak > base.HeapAlloc {
		grown = sampler.peak - base.HeapAlloc
	}
	if limit := cumulative / 4; grown > limit {
		t.Fatalf(
			"peak live heap grew by %d bytes, want at most %d "+
				"(results allocated over the run: %d)",
			grown, limit, cumulative,
		)
	}
}

var _ context.Context = (*heapSamplingContext)(nil)

// A partial application that is held as another builtin's argument keeps its
// own integers reachable, so the outer nodes must stay off the arenas exactly
// when the inner builtin holds a large integer.
func TestNestedPartialBuiltinHoldingLargeIntegerStaysOffArena(t *testing.T) {
	t.Parallel()

	newMachine := func() *Machine[syn.DeBruijn] {
		evalCtx := NewDefaultEvalContext(
			lang.LanguageVersionV3,
			ProtoVersion{Major: 12},
		)
		return NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 1, evalCtx)
	}
	partialAdd := func(
		m *Machine[syn.DeBruijn],
		n *big.Int,
	) *Builtin[syn.DeBruijn] {
		arg := m.allocConstant(m.allocIntegerConstant(n))
		return m.allocBuiltin(
			builtin.AddInteger, 0, 1,
			m.extendBuiltinArgs(nil, arg),
		)
	}

	large := new(big.Int).Lsh(big.NewInt(1), largeIntegerWords*64+1)
	small := big.NewInt(1)

	cases := []struct {
		name      string
		n         *big.Int
		wantArena bool
	}{
		{"large", large, false},
		{"small", small, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine()
			inner := partialAdd(m, tc.n)

			argPos, builtinPos := m.builtinArgChunkPos, m.builtinChunkPos
			outerArgs := m.extendBuiltinArgs(nil, inner)
			outer := m.allocBuiltin(builtin.ChooseList, 2, 1, outerArgs)
			if outer == nil {
				t.Fatal("allocBuiltin returned nil")
			}
			argArena := m.builtinArgChunkPos != argPos
			builtinArena := m.builtinChunkPos != builtinPos
			if argArena != tc.wantArena {
				t.Errorf(
					"outer argument node in arena = %v, want %v",
					argArena, tc.wantArena,
				)
			}
			if builtinArena != tc.wantArena {
				t.Errorf(
					"outer builtin in arena = %v, want %v",
					builtinArena, tc.wantArena,
				)
			}
		})
	}
}

// Partial builtins nested n deep must cost O(1) each to build: the
// large-integer check on a new argument may not walk the arguments of the
// partial applications nested inside it, since the cost model charges nothing
// for that walk. Quadratic building takes about 16x as long for 4x the depth,
// linear about 4x.
//
// Not t.Parallel: the assertion compares wall-clock times, and sibling
// parallel tests would add contention to one sample and not the other.
func TestNestedPartialBuiltinsBuildInLinearTime(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("measures wall-clock time")
	}
	// ifThenElse True <previous partial> is a partial application with two
	// of its three arguments, holding the previous one as an argument.
	nested := func(n int) syn.Term[syn.DeBruijn] {
		var term syn.Term[syn.DeBruijn] = &syn.Constant{Con: &syn.Unit{}}
		for range n {
			term = &syn.Apply[syn.DeBruijn]{
				Function: &syn.Apply[syn.DeBruijn]{
					Function: &syn.Force[syn.DeBruijn]{
						Term: &syn.Builtin{
							DefaultFunction: builtin.IfThenElse,
						},
					},
					Argument: &syn.Constant{Con: &syn.Bool{Inner: true}},
				},
				Argument: term,
			}
		}
		return term
	}
	measure := func(n int) time.Duration {
		term := nested(n)
		best := time.Duration(1<<63 - 1)
		for range 3 {
			evalCtx := NewDefaultEvalContext(
				lang.LanguageVersionV3,
				ProtoVersion{Major: 12},
			)
			m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 1, evalCtx)
			start := time.Now()
			if _, err := m.Run(term); err != nil {
				t.Fatalf("run with %d nested partial builtins: %v", n, err)
			}
			best = min(best, time.Since(start))
		}
		return best
	}

	const small, large = 4000, 16000
	tSmall, tLarge := measure(small), measure(large)
	if tSmall <= 0 {
		t.Skipf("clock too coarse: %d nested took %v", small, tSmall)
	}
	ratio := float64(tLarge) / float64(tSmall)
	t.Logf("%d nested: %v, %d nested: %v, ratio %.1f", small, tSmall, large, tLarge, ratio)
	if ratio > 8 {
		t.Errorf(
			"%dx the nesting took %.1fx as long (%v vs %v), want linear growth",
			large/small, ratio, tLarge, tSmall,
		)
	}
}
