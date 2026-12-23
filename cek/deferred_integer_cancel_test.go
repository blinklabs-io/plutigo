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
	"errors"
	"math"
	mrand "math/rand"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// TestDischargeObservesCancellationAfterForcingProduct cancels the context
// after discharge has polled it for the last time before computing the
// deferred product, so only a check after the computation can observe it.
func TestDischargeObservesCancellationAfterForcingProduct(t *testing.T) {
	t.Parallel()
	r := mrand.New(mrand.NewSource(11))
	d := deferredOf(t, plainInteger(r, 9000), plainInteger(r, 9100))
	ctx := &cancelAfterChecksContext{limit: 2, done: make(chan struct{})}

	_, err := dischargeValueContext[syn.DeBruijn](ctx, true, Value[syn.DeBruijn](d))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("discharge error = %v, want context.Canceled", err)
	}
	if d.result.Load() == nil {
		t.Fatal("product was not computed before the cancellation was observed")
	}
}

func deferredProductProgram(t *testing.T) syn.Term[syn.DeBruijn] {
	t.Helper()
	r := mrand.New(mrand.NewSource(12))
	return &syn.Apply[syn.DeBruijn]{
		Function: &syn.Apply[syn.DeBruijn]{
			Function: &syn.Builtin{DefaultFunction: builtin.MultiplyInteger},
			Argument: &syn.Constant{Con: &syn.Integer{Inner: plainInteger(r, 9000)}},
		},
		Argument: &syn.Constant{Con: &syn.Integer{Inner: plainInteger(r, 9100)}},
	}
}

// TestRunContextObservesCancellationWhileDischargingProduct cancels the
// context at the first poll after the run's last step poll. The result is a
// deferred product, so discharge is what computes it and must observe that.
func TestRunContextObservesCancellationWhileDischargingProduct(t *testing.T) {
	t.Parallel()
	newMachine := func() *Machine[syn.DeBruijn] {
		m := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 200, testEvalContext())
		m.ExBudget = ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
		return m
	}
	// Without discharge, every poll belongs to the evaluation itself.
	probe := newMachine()
	probe.skipDischarge = true
	probeCtx := &cancelAfterChecksContext{limit: math.MaxInt, done: make(chan struct{})}
	if _, err := probe.RunContext(probeCtx, deferredProductProgram(t)); err != nil {
		t.Fatal(err)
	}
	evalPolls := probeCtx.checks

	ctx := &cancelAfterChecksContext{limit: evalPolls + 1, done: make(chan struct{})}
	_, err := newMachine().RunContext(ctx, deferredProductProgram(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunContext() error = %v, want context.Canceled", err)
	}
}
