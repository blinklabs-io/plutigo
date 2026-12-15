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

// A nested partial builtin must answer the large-integer check from its
// holdsLarge flag, never by walking its own arguments: the cost model charges
// nothing for such a walk, so it would make building n nested partials
// quadratic. A nested builtin whose flag and arguments disagree shows which one
// the check reads.
func TestNestedPartialBuiltinLargeCheckReadsFlagNotArguments(t *testing.T) {
	t.Parallel()

	large := &Constant{Constant: &syn.Integer{
		Inner: new(big.Int).Lsh(big.NewInt(1), largeIntegerWords*64+1),
	}}
	unit := &Constant{Constant: &syn.Unit{}}
	partial := func(
		flag bool,
		arg Value[syn.DeBruijn],
	) *Builtin[syn.DeBruijn] {
		return &Builtin[syn.DeBruijn]{
			Func:       builtin.IfThenElse,
			ArgCount:   1,
			Args:       &BuiltinArgs[syn.DeBruijn]{data: arg},
			holdsLarge: flag,
		}
	}
	holds := func(inner *Builtin[syn.DeBruijn]) bool {
		return builtinArgsHoldLargeInteger(
			&BuiltinArgs[syn.DeBruijn]{data: inner},
		)
	}

	if !holds(partial(true, unit)) {
		t.Error("nested partial flagged holdsLarge was not reported as large")
	}
	if holds(partial(false, large)) {
		t.Error("nested partial not flagged holdsLarge had its arguments walked")
	}
}

// Building partial builtins nested deep must consult each nested builtin's
// holdsLarge flag through the machine's own constructors, not any argument
// below it. The innermost partial here has a flag that disagrees with its
// argument; every level built on it must follow the flag, which the arena
// counters show exactly. The node holding True goes on the arena at every
// level; the builtin and the node holding the nested partial go there only
// when the flag is clear. A constructor that walked nested arguments would
// see the large integer at every level.
func TestNestedPartialBuiltinsFollowInnermostFlagAtDepth(t *testing.T) {
	t.Parallel()

	const depth = 64
	large := &Constant{Constant: &syn.Integer{
		Inner: new(big.Int).Lsh(big.NewInt(1), largeIntegerWords*64+1),
	}}
	unit := &Constant{Constant: &syn.Unit{}}
	cases := []struct {
		name      string
		flag      bool
		arg       Value[syn.DeBruijn]
		builtins  int // per level on the arena
		argNodes  int // per level on the arena
		wantLarge bool
	}{
		{"flag clear, large argument", false, large, 1, 2, false},
		{"flag set, small argument", true, unit, 0, 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			evalCtx := NewDefaultEvalContext(
				lang.LanguageVersionV3,
				ProtoVersion{Major: 12},
			)
			m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 1, evalCtx)
			cond := m.allocConstant(&syn.Bool{Inner: true})
			var prev Value[syn.DeBruijn] = &Builtin[syn.DeBruijn]{
				Func:       builtin.IfThenElse,
				Forces:     1,
				ArgCount:   1,
				Args:       &BuiltinArgs[syn.DeBruijn]{data: tc.arg},
				holdsLarge: tc.flag,
			}
			argPos, builtinPos := m.builtinArgChunkPos, m.builtinChunkPos
			for level := range depth {
				// ifThenElse True <previous partial> is a partial application
				// with two of its three arguments.
				args := m.extendBuiltinArgs(
					m.extendBuiltinArgs(nil, cond),
					prev,
				)
				b := m.allocBuiltin(builtin.IfThenElse, 1, 2, args)
				if b.holdsLarge != tc.wantLarge {
					t.Fatalf(
						"level %d: holdsLarge = %v, want %v",
						level, b.holdsLarge, tc.wantLarge,
					)
				}
				prev = b
			}
			if got, want := m.builtinChunkPos-builtinPos, tc.builtins*depth; got != want {
				t.Errorf("%d builtins went on the arena, want %d", got, want)
			}
			if got, want := m.builtinArgChunkPos-argPos, tc.argNodes*depth; got != want {
				t.Errorf("%d argument nodes went on the arena, want %d", got, want)
			}
		})
	}
}
