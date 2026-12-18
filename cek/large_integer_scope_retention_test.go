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

// finalHeapContext counts the machine's polls and, from poll number
// collectAt on, collects the heap and records its size. The machine polls
// for every builtin it runs, so collecting on each poll would make the run
// quadratic; a counting run first gives the number of polls, and the last
// one is made with an empty stack, seeing only what the result and the run's
// arenas still reference.
type finalHeapContext struct {
	polls     int
	collectAt int
	heapAlloc uint64
}

func (c *finalHeapContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *finalHeapContext) Done() <-chan struct{}       { return make(chan struct{}) }
func (c *finalHeapContext) Value(any) any               { return nil }
func (c *finalHeapContext) Err() error {
	c.polls++
	if c.collectAt == 0 || c.polls < c.collectAt {
		return nil
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	c.heapAlloc = ms.HeapAlloc
	return nil
}

var _ context.Context = (*finalHeapContext)(nil)

// A large integer bound by a lambda stays reachable through the environment
// node holding it, and through every delayed term or lambda that captured
// that environment. All of them live in per-run arenas, which are not
// collected before the run ends, so each must stay off the arena once the
// environment holds a large integer.
//
// Not t.Parallel: the test sets the process-wide GC percent and reads
// process-wide heap statistics.
func TestLargeIntegerBoundInScopeIsCollectableAfterScope(t *testing.T) {
	// 3^(2^15) is 51937 bits, 6492 bytes: large, yet small enough that its
	// product stays below the transform, whose process-wide buffer cache would
	// otherwise enter the measurement.
	const (
		squarings    = 15
		integerBytes = 6492
		scopes       = 64
	)
	var bigSource strings.Builder
	for range squarings {
		bigSource.WriteString("[ (lam y [ [ (builtin multiplyInteger) y ] y ]) ")
	}
	bigSource.WriteString("(con integer 3)")
	for range squarings {
		bigSource.WriteString(" ]")
	}

	// sequential runs the scopes one after another, so that only the arenas
	// can still hold the integers of finished ones. Each yields 1.
	sequentialScopes := func(scope string) string {
		term := "(con integer 1)"
		for range scopes {
			term = "[ (lam u " + term + ") " + scope + " ]"
		}
		return term
	}
	sequential := func(body string) string {
		return sequentialScopes("[ (lam x " + body + ") " + bigSource.String() + " ]")
	}
	// escaping binds the closure over the integer's scope in an environment
	// of its own, which is on the arena unless the closure itself is checked.
	escaping := func(string) string {
		return sequentialScopes("[ (lam f (con integer 1)) " +
			"[ (lam x (lam z x)) " + bigSource.String() + " ] ]")
	}
	// deep nests each scope in the argument of the previous one, so the stack
	// grows with every scope, its frames holding the environments with the
	// integers, and is then unwound: the slots above the final top must not
	// keep them.
	deep := func(string) string {
		term := "(con integer 1)"
		for range scopes {
			term = "[ (lam u (con integer 1)) [ (lam x " + term + ") " +
				bigSource.String() + " ] ]"
		}
		return term
	}
	cases := []struct {
		name  string
		build func(string) string
		body  string
	}{
		// The integer is bound and dropped without a closure over it.
		{"bound", sequential, "(con integer 1)"},
		// A delayed term captures the environment and is then forced away.
		{"delay", sequential, "(force (delay (con integer 1)))"},
		// A lambda captures the environment and is then applied away.
		{"lambda", sequential, "[ (lam f (con integer 1)) (lam z x) ]"},
		// The closure is created in a scope below the one binding the integer.
		{"nested", sequential, "[ (lam y (force (delay (con integer 1)))) (con integer 2) ]"},
		// Delayed terms are arguments of a partial builtin application.
		{"builtin argument", sequential, "(force [ [ [ (force (builtin ifThenElse)) (con bool True) ] " +
			"(delay (con integer 1)) ] (delay (con integer 2)) ])"},
		{"escaping closure", escaping, ""},
		{"unwound stack", deep, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			term := tc.build(tc.body)
			program, err := syn.Parse("(program 1.1.0 " + term + ")")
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
			m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 1, evalCtx)
			m.ExBudget = ExBudget{Mem: 1 << 60, Cpu: 1 << 60}

			// A first run counts the polls and grows the machine's arenas,
			// which it keeps; the measured run then adds only what it holds
			// beyond them.
			counter := &finalHeapContext{}
			if _, err := m.RunContext(counter, deBruijn.Term); err != nil {
				t.Fatalf("warm-up RunContext: %v", err)
			}
			m.ExBudget = ExBudget{Mem: 1 << 60, Cpu: 1 << 60}

			old := rtdebug.SetGCPercent(5)
			defer rtdebug.SetGCPercent(old)
			runtime.GC()
			var base runtime.MemStats
			runtime.ReadMemStats(&base)

			sampler := &finalHeapContext{collectAt: counter.polls}
			if _, err := m.RunContext(sampler, deBruijn.Term); err != nil {
				t.Fatalf("RunContext: %v", err)
			}
			var grown uint64
			if sampler.heapAlloc > base.HeapAlloc {
				grown = sampler.heapAlloc - base.HeapAlloc
			}
			// The dead integers total scopes * integerBytes. The run's other
			// retained state is a few tens of kilobytes whatever the integer.
			if limit := uint64(scopes * integerBytes / 4); grown > limit {
				t.Fatalf(
					"live heap after the scopes grew by %d bytes, want at most "+
						"%d: %d dead integers of about %d bytes are still reachable",
					grown, limit, scopes, integerBytes,
				)
			}
		})
	}
}

// Only bindings at and below a large integer leave the arenas; every other
// binding and closure stays on them, so a script that never holds a large
// integer allocates exactly as before.
func TestEnvBindingsLeaveArenaOnlyBelowLargeInteger(t *testing.T) {
	t.Parallel()

	evalCtx := NewDefaultEvalContext(
		lang.LanguageVersionV3,
		ProtoVersion{Major: 12},
	)
	m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 1, evalCtx)
	small := m.allocConstant(&syn.Integer{Inner: big.NewInt(7)})
	lam := &syn.Lambda[syn.DeBruijn]{}
	delay := &syn.Delay[syn.DeBruijn]{}

	// expectArena checks whether bind took a node from the arena it counts.
	expectArena := func(name string, pos *int, onArena bool, bind func()) {
		t.Helper()
		before := *pos
		bind()
		if got := *pos != before; got != onArena {
			t.Errorf("%s: on arena = %v, want %v", name, got, onArena)
		}
	}

	var outer, ancestor, below *Env[syn.DeBruijn]
	expectArena("binding before any large integer", &m.envChunkPos, true, func() {
		outer = m.extendEnv(nil, small)
	})
	expectArena("closure before any large integer", &m.lambdaChunkPos, true, func() {
		m.allocLambda(lam, outer)
	})

	large := m.allocConstant(&syn.Integer{
		Inner: new(big.Int).Lsh(big.NewInt(1), largeIntegerWords*64+1),
	})
	expectArena("binding of a large integer", &m.envChunkPos, false, func() {
		ancestor = m.extendEnv(outer, large)
	})
	expectArena("binding below a large integer", &m.envChunkPos, false, func() {
		below = m.extendEnv(ancestor, small)
	})
	expectArena("lambda below a large integer", &m.lambdaChunkPos, false, func() {
		m.allocLambda(lam, below)
	})
	expectArena("delay below a large integer", &m.delayChunkPos, false, func() {
		m.allocDelay(delay, below)
	})
	expectArena("binding beside a large integer", &m.envChunkPos, true, func() {
		m.extendEnv(outer, small)
	})
	expectArena("lambda beside a large integer", &m.lambdaChunkPos, true, func() {
		m.allocLambda(lam, outer)
	})
	expectArena("delay beside a large integer", &m.delayChunkPos, true, func() {
		m.allocDelay(delay, outer)
	})
}

// Every builtin that can return a large integer marks the run as holding one;
// a builtin that did not would leave its result bound on the arenas.
func TestBuiltinsReturningLargeIntegerMarkTheRun(t *testing.T) {
	t.Parallel()

	largeBytes := make([]byte, largeIntegerWords*8+8)
	for i := range largeBytes {
		largeBytes[i] = 0xa5
	}
	large := new(big.Int).SetBytes(largeBytes)
	// The largest modulus expModInteger accepts; the base is a unit modulo it.
	modulus := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 8191), big.NewInt(1))
	base := new(big.Int).Sub(modulus, big.NewInt(2))
	integer := func(v *big.Int) Value[syn.DeBruijn] {
		return &Constant{&syn.Integer{Inner: v}}
	}
	cases := []struct {
		name string
		fn   builtin.DefaultFunction
		args []Value[syn.DeBruijn]
	}{
		{"multiplyInteger", builtin.MultiplyInteger, []Value[syn.DeBruijn]{
			integer(large), integer(large),
		}},
		{"byteStringToInteger", builtin.ByteStringToInteger, []Value[syn.DeBruijn]{
			&Constant{&syn.Bool{Inner: true}},
			&Constant{&syn.ByteString{Inner: largeBytes}},
		}},
		{"expModInteger", builtin.ExpModInteger, []Value[syn.DeBruijn]{
			integer(base), integer(big.NewInt(3)), integer(modulus),
		}},
		{"expModInteger negative exponent", builtin.ExpModInteger, []Value[syn.DeBruijn]{
			integer(base), integer(big.NewInt(-3)), integer(modulus),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := NewMachine[syn.DeBruijn](
				lang.LanguageVersionV3,
				0,
				NewDefaultEvalContext(lang.LanguageVersionV3, ProtoVersion{Major: 12}),
			)
			m.ExBudget = ExBudget{Mem: 1 << 60, Cpu: 1 << 60}
			b := newTestBuiltin(tc.fn)
			for _, arg := range tc.args {
				b = b.ApplyArg(arg)
			}
			val := evalBuiltin(t, m, b)
			if !isLargeIntegerValue[syn.DeBruijn](val) {
				t.Fatalf("%s returned %T, not a large integer", tc.name, val)
			}
			if !m.largeSeen {
				t.Errorf("%s returned a large integer without marking the run", tc.name)
			}
		})
	}
}

// A run that created a large integer leaves the machine unmarked, whether or
// not it was the machine's first, so the next run starts without the checks.
func TestLargeIntegerMarkEndsWithTheRun(t *testing.T) {
	t.Parallel()

	program, err := syn.Parse("(program 1.1.0 [ (lam x (con integer 1)) " +
		"[ [ (builtin multiplyInteger) (con integer " +
		new(big.Int).Lsh(big.NewInt(1), largeIntegerWords*64+1).String() +
		") ] (con integer 3) ] ])")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	deBruijn, err := syn.NameToDeBruijn(program)
	if err != nil {
		t.Fatalf("NameToDeBruijn: %v", err)
	}
	m := NewMachine[syn.DeBruijn](
		lang.LanguageVersionV3,
		0,
		NewDefaultEvalContext(lang.LanguageVersionV3, ProtoVersion{Major: 12}),
	)
	for run := 1; run <= 2; run++ {
		m.ExBudget = ExBudget{Mem: 1 << 60, Cpu: 1 << 60}
		if _, err := m.Run(deBruijn.Term); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if m.largeSeen {
			t.Errorf("run %d left the machine marked as holding a large integer", run)
		}
	}
}
