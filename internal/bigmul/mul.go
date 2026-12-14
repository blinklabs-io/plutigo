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

// Package bigmul multiplies big integers faster than math/big once the
// operands are large enough for a transform-based product to win.
//
// math/big multiplies with Karatsuba only, which is slow for the multi-megabit
// operands a repeated-squaring script can build. Above a size limit, Mul
// splits both operands into word-aligned pieces and convolves them with a
// Schoenhage-Strassen transform in the ring of integers modulo 2^M+1, where
// the roots of unity are powers of two and the transform needs only shifts,
// additions and subtractions of M-bit numbers. The pieces are sized so that no
// coefficient of the convolution reaches the modulus, which makes the result
// exact and independent of how the work is scheduled. An operand much longer
// than the other is cut into chunks that share the smaller operand's
// transform. Unbalanced pairs for which the transform does not pay are cut the
// same way and multiplied with math/big on several goroutines.
package bigmul

import (
	"math/big"
	"math/bits"
	"runtime"
	"sync"
	"sync/atomic"
)

// maxWorkers bounds the goroutines one product fans out to.
const maxWorkers = 8

func maxParallelism() int {
	return runtime.GOMAXPROCS(0)
}

// parallelFor runs fn over [0, n) split into contiguous ranges that up to
// workers goroutines claim as they become free. The split does not affect
// results: every range writes disjoint elements. It returns once every range
// has been run; a goroutine that the scheduler starts late finds nothing left
// to claim and exits without being waited for.
func parallelFor(workers, n int, fn func(lo, hi int)) {
	if workers <= 1 || n <= 1 {
		fn(0, n)
		return
	}
	workers = min(workers, n)
	j := &teamJob{ranges: min(n, 4*workers), n: n, fn: fn}
	for w := 1; w < workers; w++ {
		go j.claim()
	}
	j.finish()
}

// team is a set of helper goroutines that one product keeps for all of its
// parallel phases. Starting a goroutine for every phase costs about a
// hundred microseconds before the scheduler has it running on another core,
// which is a large share of a phase of a few hundred; helpers that spin
// between phases take up the next one within microseconds. They park after
// spinning for a while, so an idle product holds no CPU.
type team struct {
	helpers int
	spins   int
	job     atomic.Pointer[teamJob]
	stopped atomic.Bool
	parked  atomic.Int32
	wake    chan struct{}
	exited  sync.WaitGroup
}

// teamJob is one phase: ranges of [0, n) that goroutines claim until none is
// left.
//
// A panic in fn is caught where it happens and raised again by finish on the
// goroutine that started the phase. Nothing recovers a panic on a helper
// goroutine, so letting it unwind there would end the process, where the
// evaluator turns a panic on its own goroutine into an error.
type teamJob struct {
	ranges, n  int
	fn         func(lo, hi int)
	next, done atomic.Int64
	panicked   atomic.Pointer[jobPanic]
}

type jobPanic struct{ value any }

// teamSpins is how many scheduler yields an idle helper makes before it parks.
const teamSpins = 4000

// startTeam starts workers-1 helpers; it returns nil for one worker, and a nil
// team runs everything on the calling goroutine.
func startTeam(workers int) *team {
	return startTeamSpinning(workers, teamSpins)
}

// startTeamSpinning is startTeam with helpers that park after spins yields.
func startTeamSpinning(workers, spins int) *team {
	if workers <= 1 {
		return nil
	}
	t := &team{helpers: workers - 1, spins: spins, wake: make(chan struct{}, workers)}
	for range t.helpers {
		t.exited.Go(t.help)
	}
	return t
}

func (j *teamJob) claim() {
	for {
		r := int(j.next.Add(1)) - 1
		if r >= j.ranges {
			return
		}
		j.runRange(r)
	}
}

// runRange runs range r unless an earlier range panicked. The range counts as
// done only after a panic in it is recorded, so finish sees the record.
func (j *teamJob) runRange(r int) {
	defer j.done.Add(1)
	defer j.recordPanic()
	if j.panicked.Load() != nil {
		return
	}
	j.fn(r*j.n/j.ranges, (r+1)*j.n/j.ranges)
}

func (j *teamJob) recordPanic() {
	if v := recover(); v != nil {
		j.panicked.CompareAndSwap(nil, &jobPanic{value: v})
	}
}

// finish claims ranges on the calling goroutine, waits until every range has
// run, and raises the first panic of any range. Waiting first means no
// goroutine still writes to memory the caller's deferred cleanup releases.
func (j *teamJob) finish() {
	j.claim()
	for j.done.Load() < int64(j.ranges) {
		runtime.Gosched()
	}
	if p := j.panicked.Load(); p != nil {
		panic(p.value)
	}
}

func (t *team) help() {
	var last *teamJob
	for {
		if j := t.job.Load(); j != nil && j != last {
			last = j
			j.claim()
			continue
		}
		if t.stopped.Load() {
			return
		}
		for range t.spins {
			runtime.Gosched()
			if t.job.Load() != last || t.stopped.Load() {
				break
			}
		}
		if t.job.Load() != last || t.stopped.Load() {
			continue
		}
		t.parked.Add(1)
		// Either this load sees the job a concurrent run stores, or that
		// run sees the helper parked and wakes it.
		if t.job.Load() == last && !t.stopped.Load() {
			<-t.wake
		}
		t.parked.Add(-1)
	}
}

func (t *team) wakeParked() {
	for range t.parked.Load() {
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
}

// run calls fn on ranges that cover [0, n) and returns when all have run. The
// ranges are disjoint, so fn may write what it owns.
func (t *team) run(n int, fn func(lo, hi int)) {
	if t == nil || n <= 1 {
		fn(0, n)
		return
	}
	j := &teamJob{ranges: min(n, 4*(t.helpers+1)), n: n, fn: fn}
	t.job.Store(j)
	t.wakeParked()
	j.finish()
}

// stop ends the helpers and returns once they have exited. A helper keeps
// the last phase it ran, whose closure holds the product's work arrays, so a
// helper outliving its product would keep those arrays reachable. Waiting
// cannot block for long: stop is called between phases, where no helper
// runs fn, and every parked helper is woken.
func (t *team) stop() {
	if t == nil {
		return
	}
	t.stopped.Store(true)
	for range t.helpers {
		select {
		case t.wake <- struct{}{}:
		default:
		}
	}
	t.exited.Wait()
}

// Mul sets z to x*y and returns z, exactly as z.Mul(x, y) does. z may alias
// x or y.
func Mul(z, x, y *big.Int) *big.Int {
	if bits.UintSize != 64 {
		return z.Mul(x, y)
	}
	xw, yw := x.Bits(), y.Bits()
	small, large := min(len(xw), len(yw)), max(len(xw), len(yw))
	// Nearly every multiplication a script makes returns here. Neither the
	// transform nor a split pays below minChunkedWork, and reaching
	// mulChunked costs a heap allocation for its goroutine closures.
	if small*large < minChunkedWork {
		return z.Mul(x, y)
	}
	workers := min(maxParallelism(), maxWorkers)
	square := x == y || (len(xw) == len(yw) && x.CmpAbs(y) == 0)
	plan, estimate := ssaPlanFor(large, small, square, workers)
	if estimate >= bigEstimate(large, small, workers) {
		return mulChunked(z, x, y, xw, yw)
	}
	neg := x.Sign() != y.Sign()
	if len(xw) < len(yw) {
		xw, yw = yw, xw
	}
	z.SetBits(ssaProduct(xw, yw, plan, workers, square))
	if neg {
		z.Neg(z)
	}
	return z
}

// minChunkedWork is the product of word counts from which math/big's
// quadratic-leaning multiplication of an unbalanced pair is split across
// goroutines; below it a split costs more than it saves.
const minChunkedWork = 1 << 18

// mulChunked sets z to x*y with math/big, cutting the longer operand into
// pieces that are multiplied concurrently. Each piece is an exact product and
// the pieces are summed at fixed offsets, so the result does not depend on how
// many goroutines ran.
func mulChunked(z, x, y *big.Int, xw, yw []big.Word) *big.Int {
	if len(xw) < len(yw) {
		x, y, xw, yw = y, x, yw, xw
	}
	// Test the sizes before maxParallelism: runtime.GOMAXPROCS takes a
	// process-wide lock.
	if len(xw) < 2*len(yw) || len(xw)*len(yw) < minChunkedWork {
		return z.Mul(x, y)
	}
	workers := min(maxParallelism(), maxWorkers)
	pieces := min(4*workers, len(xw)/len(yw))
	if workers < 2 || pieces < 2 {
		return z.Mul(x, y)
	}
	neg := x.Sign() != y.Sign()
	size := (len(xw) + pieces - 1) / pieces
	res := make([]big.Word, len(xw)+len(yw)+1)
	var mu sync.Mutex
	parallelFor(workers, pieces, func(lo, hi int) {
		buf := buffers.get(size + len(yw) + 1)
		defer buffers.put(buf)
		for i := lo; i < hi; i++ {
			from, to := i*size, min((i+1)*size, len(xw))
			var piece, product big.Int
			piece.SetBits(xw[from:to:to])
			product.SetBits(bigWords(buf)[:0])
			product.Mul(&piece, y)
			addLocked(&mu, res, product.Bits(), from)
		}
	})
	z.SetBits(res)
	if neg {
		z.Neg(z)
	}
	return z
}

// addLocked is addAt under mu. The deferred unlock matters: addAt panics when
// src does not fit, and a mutex left locked would block every other piece,
// so the phase could never finish and re-raise the panic on the caller.
func addLocked(mu *sync.Mutex, dst, src []big.Word, off int) {
	mu.Lock()
	defer mu.Unlock()
	addAt(dst, src, off)
}

// addAt adds src into dst starting at word offset off. dst must have room for
// the carry.
func addAt(dst, src []big.Word, off int) {
	var carry uint
	for i, v := range src {
		sum, c1 := bits.Add64(uint64(dst[off+i]), uint64(v), uint64(carry))
		dst[off+i] = big.Word(sum)
		carry = uint(c1)
	}
	for k := off + len(src); carry != 0; k++ {
		sum, c := bits.Add64(uint64(dst[k]), 0, uint64(carry))
		dst[k] = big.Word(sum)
		carry = uint(c)
	}
}
