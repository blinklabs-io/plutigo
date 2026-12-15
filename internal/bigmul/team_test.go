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
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func requireCovered(t *testing.T, name string, n int, run func(fn func(lo, hi int))) {
	t.Helper()
	counts := make([]atomic.Int32, n)
	run(func(lo, hi int) {
		for i := lo; i < hi; i++ {
			counts[i].Add(1)
		}
	})
	for i := range counts {
		if counts[i].Load() != 1 {
			t.Fatalf("%s n=%d: index %d ran %d times", name, n, i, counts[i].Load())
		}
	}
}

func TestParallelForCoversEveryIndexOnce(t *testing.T) {
	t.Parallel()
	for _, workers := range []int{1, 2, 3, 8} {
		for _, n := range []int{0, 1, 2, 7, 64, 1000} {
			requireCovered(t, "parallelFor", n, func(fn func(lo, hi int)) {
				parallelFor(workers, n, fn)
			})
		}
	}
}

func TestTeamRunCoversEveryIndexOnce(t *testing.T) {
	t.Parallel()
	for _, workers := range []int{1, 2, 3, 8} {
		tm := startTeam(workers)
		for round := range 50 {
			for _, n := range []int{0, 1, 2, 7, 64, 1000} {
				requireCovered(t, "team", n+round%3, func(fn func(lo, hi int)) {
					tm.run(n+round%3, fn)
				})
			}
		}
		tm.stop()
	}
}

// waitParked waits until every helper of the team has parked.
func waitParked(t *testing.T, tm *team) {
	t.Helper()
	if tm == nil {
		t.Fatal("a team of one worker has no helpers to park")
	}
	deadline := time.Now().Add(10 * time.Second)
	for tm.parked.Load() != int32(tm.helpers) {
		if time.Now().After(deadline) {
			t.Fatalf("helpers did not park: %d of %d", tm.parked.Load(), tm.helpers)
		}
		time.Sleep(time.Millisecond)
	}
}

// Helpers that park after one yield: a helper spinning its full count can
// take seconds to park while other tests hold the only processor.
func startParkingTeam(workers int) *team { return startTeamSpinning(workers, 1) }

// A phase run while the helpers are parked must wake them. The first range
// holds the caller until another goroutine has claimed a range, so a phase
// that never woke a helper would not finish.
func TestTeamRunWakesParkedHelpers(t *testing.T) {
	t.Parallel()
	tm := startParkingTeam(3)
	defer tm.stop()
	for round := range 3 {
		waitParked(t, tm)
		var arrived atomic.Int32
		var stuck atomic.Bool
		tm.run(8, func(lo, hi int) {
			arrived.Add(1)
			deadline := time.Now().Add(10 * time.Second)
			for arrived.Load() < 2 {
				if time.Now().After(deadline) {
					stuck.Store(true)
					return
				}
				runtime.Gosched()
			}
		})
		if stuck.Load() {
			t.Fatalf("round %d: no helper took a range of the phase", round)
		}
	}
}

// Not t.Parallel: it counts the goroutines of the whole process.
func TestTeamStopEndsHelpers(t *testing.T) {
	before := runtime.NumGoroutine()
	for range 20 {
		tm := startTeam(4)
		tm.run(16, func(lo, hi int) {})
		tm.stop()
	}
	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines remain after stop, started with %d", runtime.NumGoroutine(), before)
		}
		time.Sleep(time.Millisecond)
	}
}

// Helpers parked between phases must end on stop too, not only helpers that
// are still spinning when it is called.
// Not t.Parallel: it counts the goroutines of the whole process.
func TestTeamStopEndsParkedHelpers(t *testing.T) {
	before := runtime.NumGoroutine()
	for range 3 {
		tm := startParkingTeam(4)
		tm.run(16, func(lo, hi int) {})
		waitParked(t, tm)
		tm.stop()
	}
	deadline := time.Now().Add(10 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines remain after stop, started with %d", runtime.NumGoroutine(), before)
		}
		time.Sleep(time.Millisecond)
	}
}

// helpersRunning counts the goroutines of the process inside a team helper.
func helpersRunning() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Count(string(buf[:n]), "bigmul.(*team).help(")
		}
		buf = make([]byte, 2*len(buf))
	}
}

// A helper holds the last phase it ran, and with it the product's work
// arrays, until it exits; stop must not return before every helper has.
// Not t.Parallel: it counts the helpers of the whole process.
func TestTeamStopWaitsForHelpers(t *testing.T) {
	for _, parking := range []bool{false, true} {
		start := startTeam
		if parking {
			start = startParkingTeam
		}
		for range 20 {
			tm := start(4)
			tm.run(16, func(lo, hi int) {})
			if parking {
				waitParked(t, tm)
			}
			tm.stop()
			if n := helpersRunning(); n != 0 {
				t.Fatalf("parking %v: %d helpers still running after stop returned", parking, n)
			}
		}
	}
}

// goroutineID returns the number the runtime prints for the calling goroutine.
func goroutineID() string {
	b := make([]byte, 64)
	return strings.Fields(string(b[:runtime.Stack(b, false)]))[1]
}

// waitFor yields until cond holds. After ten seconds it fails the test and
// returns, so a phase whose ranges never meet as planned cannot pass. It uses
// Errorf because it runs on helper goroutines, where Fatalf may not be called.
func waitFor(t testing.TB, what string, cond func() bool) {
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Errorf("timed out waiting until %s", what)
			return
		}
		runtime.Gosched()
	}
}

// requirePanicReachesCaller runs a phase in which the caller's range panics
// while a helper is still inside its own range, which panics later. Both
// panics must reach the caller, which the evaluator recovers from, rather than
// end the process from a goroutine nothing recovers; and the caller must raise
// only after every range has left fn, so its deferred cleanup cannot release
// memory a helper is still writing.
func requirePanicReachesCaller(t *testing.T, name string, run func(fn func(lo, hi int))) {
	t.Helper()
	caller := goroutineID()
	var entered, left atomic.Int32
	var callerEntered, callerPanicked atomic.Bool
	var got any
	func() {
		defer func() { got = recover() }()
		run(func(lo, hi int) {
			defer left.Add(1)
			entered.Add(1)
			if goroutineID() == caller {
				callerEntered.Store(true)
				waitFor(t, "another range has started", func() bool { return entered.Load() >= 2 })
				callerPanicked.Store(true)
				panic("range failed")
			}
			waitFor(t, "the caller's range has started", callerEntered.Load)
			waitFor(t, "the caller's range has panicked", callerPanicked.Load)
			time.Sleep(20 * time.Millisecond)
			panic("range failed")
		})
	}()
	if got != "range failed" {
		t.Fatalf("%s: caller recovered %v, want the range's panic", name, got)
	}
	if entered.Load() != left.Load() {
		t.Fatalf("%s: panic reached the caller with %d of %d ranges still running", name, entered.Load()-left.Load(), entered.Load())
	}
}

func TestTeamRunRaisesPanicOnCaller(t *testing.T) {
	t.Parallel()
	tm := startTeam(4)
	defer tm.stop()
	for range 3 {
		requirePanicReachesCaller(t, "team", func(fn func(lo, hi int)) { tm.run(16, fn) })
	}
	// The team must still run phases after one panicked.
	requireCovered(t, "team after panic", 64, func(fn func(lo, hi int)) { tm.run(64, fn) })
}

func TestParallelForRaisesPanicOnCaller(t *testing.T) {
	t.Parallel()
	for range 3 {
		requirePanicReachesCaller(t, "parallelFor", func(fn func(lo, hi int)) { parallelFor(4, 16, fn) })
	}
}

func TestMulChunkedRaisesPanicOnCaller(t *testing.T) {
	t.Parallel()
	if min(maxParallelism(), maxWorkers) < 2 {
		t.Skip("mulChunked splits only with two or more workers")
	}
	x := new(big.Int).Lsh(big.NewInt(1), 64*4096-1)
	x.Sub(x, big.NewInt(1))
	y := new(big.Int).Lsh(big.NewInt(1), 64*8192-1)
	y.Sub(y, big.NewInt(1))
	xw, yw := x.Bits(), y.Bits()
	// The result is sized from yw, which is a sixteenth of y, so every piece's
	// product overflows it and addAt panics inside a worker.
	yw = yw[:len(yw)/16]
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		mulChunked(new(big.Int), x, y, xw, yw)
	}()
	// The deadline only bounds a failure; a passing run never waits for it.
	select {
	case got := <-done:
		if got == nil {
			t.Fatal("mulChunked returned although a worker's addAt overflowed")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("mulChunked never returned: a panicking worker left the mutex locked")
	}
}
