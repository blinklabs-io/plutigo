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
	"fmt"
	"log"
	"math"
	"math/big"
	"math/bits"
	"reflect"
	"sync"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// Debug mode for additional runtime checks
const debug = false

// DebugBudget enables verbose budget logging for debugging cost calculation issues
const DebugBudget = false

var sharedBuiltinTable = newBuiltins[syn.DeBruijn]()

var (
	// Builtin application and forcing never mutate their input; they return a
	// machine-owned value or another prototype. These values are safe to share.
	sharedBuiltinNoArgValuesV10 = newBuiltinNoArgValues[syn.DeBruijn](
		lang.LanguageVersionV1,
	)
	sharedBuiltinNoArgValuesV20 = newBuiltinNoArgValues[syn.DeBruijn](
		lang.LanguageVersionV2,
	)
	sharedBuiltinNoArgValuesV30 = newBuiltinNoArgValues[syn.DeBruijn](
		lang.LanguageVersionV3,
	)
	sharedBuiltinNoArgValuesV40 = newBuiltinNoArgValues[syn.DeBruijn](
		lang.LanguageVersionV4,
	)
)

// Machine is only instantiated with syn.DeBruijn in this codebase:
// NewMachine panics for any other T. The shared builtin tables below are built
// for syn.DeBruijn and handed to Machine[T] through a checked type assertion,
// which holds for that one instantiation.
func sharedTableFor[V any](table any) V {
	typed, ok := table.(V)
	if !ok {
		panic(fmt.Sprintf("cek: builtin tables are built for syn.DeBruijn, not %T", *new(V)))
	}
	return typed
}

func getSharedBuiltins[T syn.Eval]() *Builtins[T] {
	return sharedTableFor[*Builtins[T]](&sharedBuiltinTable)
}

func getSharedBuiltinNoArgValues[T syn.Eval](
	version lang.LanguageVersion,
) *[builtin.TotalBuiltinCount][3]*Builtin[T] {
	var values *[builtin.TotalBuiltinCount][3]*Builtin[syn.DeBruijn]
	switch version {
	case lang.LanguageVersionV1:
		values = sharedBuiltinNoArgValuesV10
	case lang.LanguageVersionV2:
		values = sharedBuiltinNoArgValuesV20
	case lang.LanguageVersionV3:
		values = sharedBuiltinNoArgValuesV30
	case lang.LanguageVersionV4:
		values = sharedBuiltinNoArgValuesV40
	default:
		return newBuiltinNoArgValues[T](version)
	}
	return sharedTableFor[*[builtin.TotalBuiltinCount][3]*Builtin[T]](values)
}

func getFilteredBuiltins[T syn.Eval](
	version lang.LanguageVersion,
	protoMajor uint,
) *Builtins[T] {
	if protoMajor == 0 {
		switch version {
		case lang.LanguageVersionV1:
			return sharedTableFor[*Builtins[T]](filteredBuiltinsV10)
		case lang.LanguageVersionV2:
			return sharedTableFor[*Builtins[T]](filteredBuiltinsV20)
		case lang.LanguageVersionV3:
			return sharedTableFor[*Builtins[T]](filteredBuiltinsV30)
		case lang.LanguageVersionV4:
			return sharedTableFor[*Builtins[T]](filteredBuiltinsV40)
		}
	}
	return nil
}

type Machine[T syn.Eval] struct {
	costs              CostModel
	stepCosts          [9]ExBudget
	builtins           *Builtins[T]
	builtinNoArgValues *[builtin.TotalBuiltinCount][3]*Builtin[T]
	costCaches         *builtinCostCaches
	blake2bCache       *blake2bCache
	// available is shared by every machine with the same language and
	// protocol major; it must never be written through.
	available  *[builtin.TotalBuiltinCount]bool
	slippage   uint32
	version    lang.LanguageVersion
	semantics  SemanticsVariant
	protoMajor uint
	// programVersion is the UPLC version of the program being run. The zero
	// value means none was supplied and imposes no program-version
	// restriction.
	programVersion lang.LanguageVersion
	ExBudget       ExBudget
	Logs           []string
	// activeContext is non-nil only while RunContext is evaluating. Builtin
	// helpers that perform substantial work inside one CEK transition use it
	// to preserve cooperative cancellation.
	activeContext context.Context

	// largeSeen records that the run has created a large integer. Until it
	// has, no environment can hold one, so binding and closing over values
	// skips the checks that keep such environments off the arenas.
	largeSeen bool

	argHolder argHolder[T]
	// Scratch for evalBuiltinAppReady and evalBuiltinAppWithArg.
	readyBuiltin     Builtin[T]
	readyBuiltinArgs BuiltinArgs[T]
	frameStack       []stackFrame[T]
	frameStackUsed   int
	metrics          *Metrics
	unbudgetedSteps  [9]uint32
	unbudgetedTotal  uint32
	// stepBatchFits reports that slippage steps of the costliest kind cost
	// at most math.MaxInt64, so a batch of pending steps can be totalled
	// without overflow (see spendUnbudgetedSteps).
	stepBatchFits bool

	freeCompute            []*Compute[T]
	freeReturn             []*Return[T]
	freeDone               []*Done[T]
	freeFrameAwaitArg      []*FrameAwaitArg[T]
	freeFrameAwaitFunTerm  []*FrameAwaitFunTerm[T]
	freeFrameAwaitFunValue []*FrameAwaitFunValue[T]
	freeFrameForce         []*FrameForce[T]
	freeFrameConstr        []*FrameConstr[T]
	freeFrameCases         []*FrameCases[T]
	dynamicIntConstants    map[int64]*Constant
	constrChunks           [][]Constr[T]
	constrChunkPos         int
	delayChunks            [][]Delay[T]
	delayChunkPos          int
	lambdaChunks           [][]Lambda[T]
	lambdaChunkPos         int
	constantChunks         [][]Constant
	constantChunkPos       int
	dataChunks             [][]syn.Data
	dataChunkPos           int
	integerChunks          [][]syn.Integer
	integerChunkPos        int
	byteStringChunks       [][]syn.ByteString
	byteStringChunkPos     int
	protoListChunks        [][]syn.ProtoList
	protoListChunkPos      int
	protoPairChunks        [][]syn.ProtoPair
	protoPairChunkPos      int
	dataValueChunks        [][]dataValue[T]
	dataValueChunkPos      int
	dataListValueChunks    [][]dataListValue[T]
	dataListValueChunkPos  int
	dataMapValueChunks     [][]dataMapValue[T]
	dataMapValueChunkPos   int
	lastUnConstrData       *data.Constr
	lastUnConstrValue      *pairValue[T]
	pairValueChunks        [][]pairValue[T]
	pairValueChunkPos      int
	listShare              listShare
	valueElemChunks        [][]Value[T]
	valueElemChunkPos      int
	// valueElemSlotsUsed counts requested slots only; valueElemChunkPos also
	// advances over skipped chunk tails, which would inflate retention.
	valueElemSlotsUsed int
	builtinChunks      [][]Builtin[T]
	builtinChunkPos    int
	builtinArgChunks   [][]BuiltinArgs[T]
	builtinArgChunkPos int
	envChunks          [][]Env[T]
	envActiveChunk     []Env[T]
	envActiveChunkIdx  int
	envActiveOff       int
	envChunkPos        int
	envPooled          *pooledEnvChunks[T]
	hasRun             bool

	valueArenaRetentions [valueArenaCount]valueArenaRetention
	valueArenaResetStart int
	// consBuilt records that this run has built a list with mkCons. Only
	// such a list can back a list, map, constr or list constant with shared
	// storage, so until then the lookups for that storage are skipped. A
	// skipped lookup still sees the same elements, through the container's
	// accessors, so the flag affects speed, not results.
	consBuilt bool
	// skipDischarge is set by RunScriptContext: the final value is only
	// classified (resultIsUnit), never discharged into a term.
	skipDischarge bool
	resultIsUnit  bool

	lastRunEnvHighWatermark int
}

const (
	envChunkSize        = 2048
	envFirstChunkSize   = 128
	envChunkGrowthSteps = 4 // envFirstChunkSize << envChunkGrowthSteps == envChunkSize
	envRetainChunkCap   = 64
	valueColdChunkSize  = 512
	valueElemChunkSize  = 1024
	// Retention is bounded in slots rather than chunks because value element
	// chunks may be larger than valueElemChunkSize.
	valueMinRetainSlots = 8 * valueColdChunkSize
	valueMaxRetainSlots = 4096 * valueColdChunkSize
	// The cap covers retained value payloads and their chunk-list backing.
	valueArenaRetainBytes = 32 << 20
	int64ConstantCacheCap = 4096
	// Integers whose digit storage has at least this many words are allocated on the heap
	// instead of in a per-run arena, so the garbage collector can reclaim
	// them while the run continues.
	largeIntegerWords = 128
)

const (
	valueArenaConstr = iota
	valueArenaDelay
	valueArenaLambda
	valueArenaConstant
	valueArenaData
	valueArenaInteger
	valueArenaByteString
	valueArenaProtoList
	valueArenaProtoPair
	valueArenaDataValue
	valueArenaDataListValue
	valueArenaDataMapValue
	valueArenaPairValue
	valueArenaElem
	valueArenaBuiltin
	valueArenaBuiltinArg
	valueArenaCount
)

type valueArenaRetention struct {
	slots       int
	smallerRuns int
}

func (m *Machine[T]) getCompute() *Compute[T] {
	n := len(m.freeCompute)
	if n == 0 {
		return &Compute[T]{}
	}
	c := m.freeCompute[n-1]
	m.freeCompute = m.freeCompute[:n-1]
	return c
}

func (m *Machine[T]) putCompute(c *Compute[T]) {
	c.Ctx = nil
	c.Env = nil
	c.Term = nil
	m.freeCompute = append(m.freeCompute, c)
}

func (m *Machine[T]) getReturn() *Return[T] {
	n := len(m.freeReturn)
	if n == 0 {
		return &Return[T]{}
	}
	r := m.freeReturn[n-1]
	m.freeReturn = m.freeReturn[:n-1]
	return r
}

func (m *Machine[T]) putReturn(r *Return[T]) {
	r.Ctx = nil
	r.Value = nil
	m.freeReturn = append(m.freeReturn, r)
}

func (m *Machine[T]) getDone() *Done[T] {
	n := len(m.freeDone)
	if n == 0 {
		return &Done[T]{}
	}
	d := m.freeDone[n-1]
	m.freeDone = m.freeDone[:n-1]
	return d
}

func (m *Machine[T]) putDone(d *Done[T]) {
	d.term = nil
	m.freeDone = append(m.freeDone, d)
}

func (m *Machine[T]) getFrameAwaitArg() *FrameAwaitArg[T] {
	n := len(m.freeFrameAwaitArg)
	if n == 0 {
		return &FrameAwaitArg[T]{}
	}
	f := m.freeFrameAwaitArg[n-1]
	m.freeFrameAwaitArg = m.freeFrameAwaitArg[:n-1]
	return f
}

func (m *Machine[T]) putFrameAwaitArg(f *FrameAwaitArg[T]) {
	f.Value = nil
	f.Ctx = nil
	m.freeFrameAwaitArg = append(m.freeFrameAwaitArg, f)
}

func (m *Machine[T]) getFrameAwaitFunTerm() *FrameAwaitFunTerm[T] {
	n := len(m.freeFrameAwaitFunTerm)
	if n == 0 {
		return &FrameAwaitFunTerm[T]{}
	}
	f := m.freeFrameAwaitFunTerm[n-1]
	m.freeFrameAwaitFunTerm = m.freeFrameAwaitFunTerm[:n-1]
	return f
}

func (m *Machine[T]) putFrameAwaitFunTerm(f *FrameAwaitFunTerm[T]) {
	f.Env = nil
	f.Term = nil
	f.Ctx = nil
	m.freeFrameAwaitFunTerm = append(m.freeFrameAwaitFunTerm, f)
}

func (m *Machine[T]) getFrameAwaitFunValue() *FrameAwaitFunValue[T] {
	n := len(m.freeFrameAwaitFunValue)
	if n == 0 {
		return &FrameAwaitFunValue[T]{}
	}
	f := m.freeFrameAwaitFunValue[n-1]
	m.freeFrameAwaitFunValue = m.freeFrameAwaitFunValue[:n-1]
	return f
}

func (m *Machine[T]) putFrameAwaitFunValue(f *FrameAwaitFunValue[T]) {
	f.Value = nil
	f.Ctx = nil
	m.freeFrameAwaitFunValue = append(m.freeFrameAwaitFunValue, f)
}

func (m *Machine[T]) getFrameForce() *FrameForce[T] {
	n := len(m.freeFrameForce)
	if n == 0 {
		return &FrameForce[T]{}
	}
	f := m.freeFrameForce[n-1]
	m.freeFrameForce = m.freeFrameForce[:n-1]
	return f
}

func (m *Machine[T]) putFrameForce(f *FrameForce[T]) {
	f.Ctx = nil
	m.freeFrameForce = append(m.freeFrameForce, f)
}

func (m *Machine[T]) getFrameConstr() *FrameConstr[T] {
	n := len(m.freeFrameConstr)
	if n == 0 {
		return &FrameConstr[T]{}
	}
	f := m.freeFrameConstr[n-1]
	m.freeFrameConstr = m.freeFrameConstr[:n-1]
	return f
}

func (m *Machine[T]) putFrameConstr(f *FrameConstr[T]) {
	f.Env = nil
	f.Tag = 0
	f.Fields = nil
	f.ResolvedFields = nil
	f.Ctx = nil
	m.freeFrameConstr = append(m.freeFrameConstr, f)
}

func (m *Machine[T]) getFrameCases() *FrameCases[T] {
	n := len(m.freeFrameCases)
	if n == 0 {
		return &FrameCases[T]{}
	}
	f := m.freeFrameCases[n-1]
	m.freeFrameCases = m.freeFrameCases[:n-1]
	return f
}

// allocArenaSlot allocates one slot of S from a chunked arena.
// chunkSize must be a positive power of two, as valueColdChunkSize is. We use its shift and mask
// to compute the chunk index and in-chunk offset without division or modulo.
func allocArenaSlot[S any](chunks *[][]S, pos *int, chunkSize int) *S {
	if chunkSize <= 0 {
		chunkSize = valueColdChunkSize
	}
	posVal := *pos
	chunkMask := chunkSize - 1
	chunkShift := bits.TrailingZeros(uint(chunkSize))
	chunkIdx := posVal >> chunkShift
	if chunkIdx == len(*chunks) {
		*chunks = append(*chunks, make([]S, chunkSize))
	}
	slot := &(*chunks)[chunkIdx][posVal&chunkMask]
	*pos = posVal + 1
	return slot
}

func allocArenaSlice[S any](chunks *[][]S, pos *int, n int, chunkSize int) []S {
	if n == 0 {
		return make([]S, 0)
	}

	remaining := *pos
	for i := range *chunks {
		chunk := (*chunks)[i]
		if chunk == nil {
			continue
		}
		if remaining < len(chunk) {
			if remaining+n <= len(chunk) {
				start := remaining
				*pos += n
				// Cap the slice at exactly n (3-index slice) so a future
				// over-append reallocates instead of writing into arena
				// cells handed out to other live values.
				return chunk[start : start+n : start+n]
			}
			// Skip past the unused tail of this chunk so subsequent
			// allocations don't overlap with the new chunk.
			*pos += len(chunk) - remaining
			remaining = 0
			continue
		}
		remaining -= len(chunk)
	}

	if n > chunkSize {
		chunkSize = n
	}
	chunk := make([]S, chunkSize)
	*chunks = append(*chunks, chunk)
	*pos += n
	return chunk[:n:n]
}

func clearArenaChunks[S any](chunks [][]S, usedTotal int) {
	if len(chunks) == 0 {
		return
	}

	remaining := usedTotal
	for i := range chunks {
		chunk := chunks[i]
		if chunk == nil {
			continue
		}
		if remaining <= 0 {
			break
		}
		used := len(chunk)
		if remaining < used {
			used = remaining
		}
		clear(chunk[:used])
		remaining -= used
	}
}

func resetArenaChunks[S any](
	chunks *[][]S,
	pos *int,
	retainCap int,
) {
	retainedUsed := *pos
	if len(*chunks) > retainCap {
		maxRetained := 0
		for i := range retainCap {
			maxRetained += len((*chunks)[i])
		}
		if retainedUsed > maxRetained {
			retainedUsed = maxRetained
		}
	}
	clearArenaChunks(*chunks, retainedUsed)
	if cap(*chunks) > retainCap {
		retained := make([][]S, min(len(*chunks), retainCap))
		copy(retained, *chunks)
		*chunks = retained
	} else if len(*chunks) > retainCap {
		*chunks = (*chunks)[:retainCap]
	}
	*pos = 0
}

// lazyPrepareArenaChunks releases the previous run's references from a
// per-arena chunk list. It keeps the slice header while the retained capacity
// fits and compacts it when the retention limit drops. It is called from
// Machine.Run's defer so that a long-lived or pooled Machine does not pin the
// previous evaluation's Value, Env, or syn.Term graph between runs.
//
// Chunks beyond retainCap are nil-cleared so the GC can reclaim them. The
// used prefix of the retained chunks is cleared in place so the retained
// slots no longer hold live pointers into the previous run's graph.
func lazyPrepareArenaChunks[S any](
	chunks *[][]S,
	pos *int,
	retainCap int,
) {
	retainedUsed := *pos
	if len(*chunks) > retainCap {
		for i := retainCap; i < len(*chunks); i++ {
			(*chunks)[i] = nil
		}
		maxRetained := 0
		for i := range retainCap {
			maxRetained += len((*chunks)[i])
		}
		if retainedUsed > maxRetained {
			retainedUsed = maxRetained
		}
	}
	clearArenaChunks(*chunks, retainedUsed)
	if cap(*chunks) > retainCap {
		retained := make([][]S, min(len(*chunks), retainCap))
		copy(retained, *chunks)
		*chunks = retained
	} else if len(*chunks) > retainCap {
		*chunks = (*chunks)[:retainCap]
	}
	*pos = 0
}

// valueArenaShrinkRuns is how many consecutive runs must fit fewer retained
// value arena slots before a machine releases the extra ones.
const valueArenaShrinkRuns = 16

func (r *valueArenaRetention) update(needed int) {
	needed = min(max(needed, valueMinRetainSlots), valueMaxRetainSlots)
	current := max(r.slots, valueMinRetainSlots)
	if needed >= current {
		r.slots = needed
		r.smallerRuns = 0
		return
	}
	r.smallerRuns++
	if r.smallerRuns < valueArenaShrinkRuns {
		return
	}
	r.slots = needed
	r.smallerRuns = 0
}

func (r *valueArenaRetention) retainedSlots() int {
	return max(r.slots, valueMinRetainSlots)
}

func valueArenaRetainSlotsFor(used int, chunkSize int) int {
	if used <= valueMinRetainSlots {
		return valueMinRetainSlots
	}
	if used >= valueMaxRetainSlots {
		return valueMaxRetainSlots
	}
	retained := used - used%chunkSize
	if retained < used {
		retained += chunkSize
	}
	return min(retained, valueMaxRetainSlots)
}

func valueArenaRetainedChunks[S any](
	chunks [][]S,
	retainSlots int,
	retainBytes int,
) (int, int) {
	slotBytes := int(reflect.TypeFor[S]().Size())
	chunkHeaderBytes := int(reflect.TypeFor[[]S]().Size())
	retainedChunks := 0
	retainedSlots := 0
	retainedBytes := 0
	for i := range chunks {
		chunkSlots := len(chunks[i])
		if chunkSlots > retainSlots-retainedSlots {
			break
		}
		remainingBytes := retainBytes - retainedBytes - chunkHeaderBytes
		if remainingBytes < 0 ||
			(slotBytes > 0 && chunkSlots > remainingBytes/slotBytes) {
			break
		}
		retainedSlots += chunkSlots
		retainedBytes += chunkHeaderBytes + chunkSlots*slotBytes
		retainedChunks++
	}
	return retainedChunks, retainedBytes
}

func updateValueArenaRetention(
	retention *valueArenaRetention,
	used int,
	chunkSize int,
) {
	retention.update(valueArenaRetainSlotsFor(used, chunkSize))
}

func resetRetainedValueArena[S any](
	chunks *[][]S,
	pos *int,
	retention *valueArenaRetention,
	retainBytes *int,
	lazy bool,
) {
	retainChunks, retainedBytes := valueArenaRetainedChunks(
		*chunks,
		retention.retainedSlots(),
		*retainBytes,
	)
	*retainBytes -= retainedBytes
	if lazy {
		lazyPrepareArenaChunks(chunks, pos, retainChunks)
		return
	}
	resetArenaChunks(chunks, pos, retainChunks)
}

func (m *Machine[T]) allocDelay(term *syn.Delay[T], env *Env[T]) *Delay[T] {
	if m.largeSeen && env != nil && env.holdsLarge {
		return &Delay[T]{AST: term, Env: env}
	}
	delay := allocArenaSlot(
		&m.delayChunks,
		&m.delayChunkPos,
		valueColdChunkSize,
	)
	delay.AST = term
	delay.Env = env
	return delay
}

func (m *Machine[T]) allocConstr(tag uint64, fields []Value[T]) *Constr[T] {
	constr := allocArenaSlot(
		&m.constrChunks,
		&m.constrChunkPos,
		valueColdChunkSize,
	)
	constr.Tag = tag
	constr.Fields = fields
	return constr
}

func (m *Machine[T]) allocLambda(term *syn.Lambda[T], env *Env[T]) *Lambda[T] {
	if m.largeSeen && env != nil && env.holdsLarge {
		return &Lambda[T]{AST: term, Env: env}
	}
	lambda := allocArenaSlot(
		&m.lambdaChunks,
		&m.lambdaChunkPos,
		valueColdChunkSize,
	)
	lambda.AST = term
	lambda.Env = env
	return lambda
}

func (m *Machine[T]) allocConstant(con syn.IConstant) *Constant {
	// An arena slot stays reachable until the run ends, so a large integer
	// must not be referenced from one.
	if i, ok := con.(*syn.Integer); ok && isLargeInteger(i.Inner) {
		m.largeSeen = true
		return &Constant{Constant: con}
	}
	constant := allocArenaSlot(
		&m.constantChunks,
		&m.constantChunkPos,
		valueColdChunkSize,
	)
	constant.Constant = con
	return constant
}

func (m *Machine[T]) allocDataConstant(inner data.PlutusData) *syn.Data {
	dataConstant := allocArenaSlot(
		&m.dataChunks,
		&m.dataChunkPos,
		valueColdChunkSize,
	)
	dataConstant.Inner = inner
	return dataConstant
}

// isLargeInteger reports whether the integer's digit storage is large. It
// measures capacity rather than length because an arithmetic result can be
// short while still owning the storage of its operands.
func isLargeInteger(inner *big.Int) bool {
	return inner != nil && cap(inner.Bits()) >= largeIntegerWords
}

// isLargeIntegerValue reports whether the value is a large integer or a
// partial builtin application holding one.
func isLargeIntegerValue[T syn.Eval](v Value[T]) bool {
	if b, ok := v.(*Builtin[T]); ok {
		return b != nil && b.holdsLarge
	}
	c, ok := v.(*Constant)
	if !ok {
		_, deferred := v.(*deferredInteger)
		return deferred
	}
	if c == nil {
		return false
	}
	i, ok := c.Constant.(*syn.Integer)
	return ok && isLargeInteger(i.Inner)
}

// builtinArgsHoldLargeInteger reports whether a partial application holds a
// large integer. Its nodes and the builtin value pointing at them are then
// allocated outside the arenas, which would otherwise keep the integer
// reachable until the run ends. A nested partial builtin answers from its
// holdsLarge flag, so the walk is bounded by the builtin's arity rather than
// by the depth of nesting.
func builtinArgsHoldLargeInteger[T syn.Eval](args *BuiltinArgs[T]) bool {
	for ; args != nil; args = args.next {
		if isLargeIntegerValue[T](args.data) {
			return true
		}
	}
	return false
}

// builtinArgsCaptureLargeEnv reports whether extra, or a partial application's
// arguments, hold a lambda or delayed term whose environment holds a large
// integer. Such a closure is allocated outside the arenas, and a builtin or
// argument node in an arena would keep it, and the integer, reachable until
// the run ends. The check is out of line so the caller, which runs for every
// builtin argument, stays small.
//
//go:noinline
func builtinArgsCaptureLargeEnv[T syn.Eval](
	args *BuiltinArgs[T],
	extra Value[T],
) bool {
	if closureCapturesLarge[T](extra) {
		return true
	}
	for ; args != nil; args = args.next {
		if closureCapturesLarge[T](args.data) {
			return true
		}
	}
	return false
}

// heapIntegerConstant wraps inner in a heap-allocated constant, marking the
// run when inner is a large integer as allocIntegerConstant does.
func (m *Machine[T]) heapIntegerConstant(inner *big.Int) *Constant {
	if isLargeInteger(inner) {
		m.largeSeen = true
	}
	return &Constant{&syn.Integer{Inner: inner}}
}

func (m *Machine[T]) allocIntegerConstant(inner *big.Int) *syn.Integer {
	if isLargeInteger(inner) {
		m.largeSeen = true
		large := &syn.Integer{}
		large.SetInner(inner)
		return large
	}
	integerConstant := allocArenaSlot(
		&m.integerChunks,
		&m.integerChunkPos,
		valueColdChunkSize,
	)
	integerConstant.SetInner(inner)
	return integerConstant
}

func (m *Machine[T]) allocByteStringConstant(inner []byte) *syn.ByteString {
	byteStringConstant := allocArenaSlot(
		&m.byteStringChunks,
		&m.byteStringChunkPos,
		valueColdChunkSize,
	)
	byteStringConstant.Inner = inner
	return byteStringConstant
}

func (m *Machine[T]) allocProtoListConstant(
	typ syn.Typ,
	list []syn.IConstant,
) *syn.ProtoList {
	listConstant := allocArenaSlot(
		&m.protoListChunks,
		&m.protoListChunkPos,
		valueColdChunkSize,
	)
	*listConstant = *syn.WrapProtoList(typ, list)
	return listConstant
}

func (m *Machine[T]) allocProtoPairConstant(
	firstType syn.Typ,
	secondType syn.Typ,
	first syn.IConstant,
	second syn.IConstant,
) *syn.ProtoPair {
	pairConstant := allocArenaSlot(
		&m.protoPairChunks,
		&m.protoPairChunkPos,
		valueColdChunkSize,
	)
	pairConstant.FstType = firstType
	pairConstant.SndType = secondType
	pairConstant.First = first
	pairConstant.Second = second
	return pairConstant
}

func (m *Machine[T]) allocDataListValue(
	items []data.PlutusData,
) *dataListValue[T] {
	listValue := allocArenaSlot(
		&m.dataListValueChunks,
		&m.dataListValueChunkPos,
		valueColdChunkSize,
	)
	listValue.items = items
	return listValue
}

func (m *Machine[T]) allocDataValue(item data.PlutusData) *dataValue[T] {
	dataVal := allocArenaSlot(
		&m.dataValueChunks,
		&m.dataValueChunkPos,
		valueColdChunkSize,
	)
	dataVal.item = item
	return dataVal
}

func (m *Machine[T]) allocDataMapValue(
	items [][2]data.PlutusData,
) *dataMapValue[T] {
	listValue := allocArenaSlot(
		&m.dataMapValueChunks,
		&m.dataMapValueChunkPos,
		valueColdChunkSize,
	)
	listValue.items = items
	return listValue
}

func (m *Machine[T]) unConstrDataValue(constr *data.Constr) *pairValue[T] {
	if m.lastUnConstrData == constr && m.lastUnConstrValue != nil {
		return m.lastUnConstrValue
	}
	tag := constr.Tag
	if tag == nil {
		tag = new(big.Int)
	}
	value := m.allocPairValue(
		m.allocConstant(m.allocIntegerConstant(tag)),
		m.dataFieldsValue(constr),
	)
	m.lastUnConstrData = constr
	m.lastUnConstrValue = value
	return value
}

func (m *Machine[T]) allocDataPairValue(
	first data.PlutusData,
	second data.PlutusData,
) *pairValue[T] {
	return m.allocPairValue(
		m.allocDataValue(first),
		m.allocDataValue(second),
	)
}

func (m *Machine[T]) allocPairValue(
	first Value[T],
	second Value[T],
) *pairValue[T] {
	pair := allocArenaSlot(
		&m.pairValueChunks,
		&m.pairValueChunkPos,
		valueColdChunkSize,
	)
	pair.first = first
	pair.second = second
	return pair
}

func (m *Machine[T]) allocValueElems(n int) []Value[T] {
	m.valueElemSlotsUsed += n
	return allocArenaSlice(
		&m.valueElemChunks,
		&m.valueElemChunkPos,
		n,
		valueElemChunkSize,
	)
}

func (m *Machine[T]) extendBuiltinArgs(
	next *BuiltinArgs[T],
	data Value[T],
) *BuiltinArgs[T] {
	var args *BuiltinArgs[T]
	if isLargeIntegerValue[T](data) || builtinArgsHoldLargeInteger(next) ||
		m.largeSeen && builtinArgsCaptureLargeEnv(next, data) {
		args = &BuiltinArgs[T]{}
	} else {
		args = allocArenaSlot(
			&m.builtinArgChunks,
			&m.builtinArgChunkPos,
			valueColdChunkSize,
		)
	}
	args.data = data
	args.next = next
	return args
}

func (m *Machine[T]) allocBuiltin(
	fn builtin.DefaultFunction,
	forces uint,
	argCount uint,
	args *BuiltinArgs[T],
) *Builtin[T] {
	if argCount == 0 && args == nil && forces < 3 {
		return m.builtinNoArgValues[fn][forces]
	}
	var builtinValue *Builtin[T]
	holdsLarge := builtinArgsHoldLargeInteger(args) ||
		m.largeSeen && builtinArgsCaptureLargeEnv(args, nil)
	if holdsLarge {
		builtinValue = &Builtin[T]{}
	} else {
		builtinValue = allocArenaSlot(
			&m.builtinChunks,
			&m.builtinChunkPos,
			valueColdChunkSize,
		)
	}
	builtinValue.Func = fn
	builtinValue.forceCount = uint8(fn.ForceCount())
	builtinValue.Forces = forces
	builtinValue.ArgCount = argCount
	builtinValue.Args = args
	builtinValue.holdsLarge = holdsLarge
	builtinValue.arity = m.builtinArity(fn)
	return builtinValue
}

func newBuiltinNoArgValues[T syn.Eval](
	version lang.LanguageVersion,
) *[builtin.TotalBuiltinCount][3]*Builtin[T] {
	values := new([builtin.TotalBuiltinCount][3]*Builtin[T])
	for fn := builtin.DefaultFunction(0); fn < builtin.TotalBuiltinCount; fn++ {
		for forces := uint(0); forces < 3; forces++ {
			values[fn][forces] = &Builtin[T]{
				Func:       fn,
				forceCount: uint8(fn.ForceCount()),
				Forces:     forces,
				arity:      fn.Arity(),
			}
		}
	}
	return values
}

func (m *Machine[T]) putFrameCases(f *FrameCases[T]) {
	f.Env = nil
	f.Branches = nil
	f.Ctx = nil
	m.freeFrameCases = append(m.freeFrameCases, f)
}

// DefaultSlippage is the slippage the Cardano ledger runs the reference CEK
// machine with (UntypedPlutusCore defaultSlippage): machine steps are counted
// and charged in batches of this many steps.
const DefaultSlippage uint32 = 200

// NewMachine creates a CEK machine for a De Bruijn-indexed program.
// Protocol-version-dependent semantics and builtin availability come from
// evalContext.ProtoMajor, not from slippage.
//
// The second argument is slippage, the reference machine's step-batching
// threshold: machine steps are counted per step kind and charged together
// once slippage of them are pending, while builtin calls are charged as they
// happen. Slippage never changes whether a script succeeds or the budget a
// successful script consumes; it only decides where an out-of-budget failure
// is detected, and so the error reported and the remaining budget after it.
// Any value n >= 2 reproduces the reference machine run with slippage n, so
// [DefaultSlippage] reproduces the ledger exactly, failures included. 0 and 1
// select DefaultSlippage. The slippage does not affect evaluation speed, and
// a failed run is never evaluated twice.
//
// NewMachine panics if evalContext is nil or carries a negative machine cost.
// Build the context with [NewEvalContext], or with [NewDefaultEvalContext]
// where the default cost model is intended.
func NewMachine[T syn.Eval](
	version lang.LanguageVersion,
	slippage uint32,
	evalContext *EvalContext,
) *Machine[T] {
	var zero T
	if _, ok := any(zero).(syn.DeBruijn); !ok {
		panic(
			fmt.Sprintf(
				"cek.NewMachine requires T == syn.DeBruijn, got %T",
				any(zero),
			),
		)
	}
	if evalContext == nil {
		panic("cek.NewMachine requires a non-nil EvalContext")
	}
	if err := evalContext.CostModel.machineCosts.validate(); err != nil {
		panic(fmt.Sprintf("cek.NewMachine: invalid cost model: %v", err))
	}
	stepCosts := [9]ExBudget{
		evalContext.CostModel.machineCosts.get(ExConstant),
		evalContext.CostModel.machineCosts.get(ExVar),
		evalContext.CostModel.machineCosts.get(ExLambda),
		evalContext.CostModel.machineCosts.get(ExApply),
		evalContext.CostModel.machineCosts.get(ExDelay),
		evalContext.CostModel.machineCosts.get(ExForce),
		evalContext.CostModel.machineCosts.get(ExBuiltin),
		evalContext.CostModel.machineCosts.get(ExConstr),
		evalContext.CostModel.machineCosts.get(ExCase),
	}
	if slippage <= 1 {
		slippage = DefaultSlippage
	}
	builtins := chooseBuiltins[T](version, evalContext.ProtoMajor)
	available := chooseAvailableBuiltins(version, evalContext.ProtoMajor)
	if evalContext.CIP0206Prototype {
		builtins, available = withCIP0206Prototype(version, builtins, available)
	}
	return &Machine[T]{
		costs:              evalContext.CostModel,
		stepCosts:          stepCosts,
		builtins:           builtins,
		builtinNoArgValues: getSharedBuiltinNoArgValues[T](version),
		costCaches:         evalContext.CostModel.builtinCostCaches(),
		available:          available,
		slippage:           slippage,
		stepBatchFits:      stepBatchFits(stepCosts, slippage),
		version:            version,
		semantics:          evalContext.SemanticsVariant,
		protoMajor:         evalContext.ProtoMajor,
		ExBudget:           DefaultExBudget,
		Logs:               make([]string, 0),

		argHolder:       newArgHolder[T](),
		frameStack:      make([]stackFrame[T], 0, frameStackInitialCap),
		frameStackUsed:  0,
		unbudgetedSteps: [9]uint32{0, 0, 0, 0, 0, 0, 0, 0, 0},
		unbudgetedTotal: 0,

		constrChunks:          make([][]Constr[T], 0, 8),
		constrChunkPos:        0,
		delayChunks:           make([][]Delay[T], 0, 8),
		delayChunkPos:         0,
		lambdaChunks:          make([][]Lambda[T], 0, 8),
		lambdaChunkPos:        0,
		constantChunks:        make([][]Constant, 0, 8),
		constantChunkPos:      0,
		dataChunks:            make([][]syn.Data, 0, 8),
		dataChunkPos:          0,
		integerChunks:         make([][]syn.Integer, 0, 4),
		integerChunkPos:       0,
		byteStringChunks:      make([][]syn.ByteString, 0, 4),
		byteStringChunkPos:    0,
		protoListChunks:       make([][]syn.ProtoList, 0, 8),
		protoListChunkPos:     0,
		protoPairChunks:       make([][]syn.ProtoPair, 0, 8),
		protoPairChunkPos:     0,
		dataValueChunks:       make([][]dataValue[T], 0, 8),
		dataValueChunkPos:     0,
		dataListValueChunks:   make([][]dataListValue[T], 0, 8),
		dataListValueChunkPos: 0,
		dataMapValueChunks:    make([][]dataMapValue[T], 0, 8),
		dataMapValueChunkPos:  0,
		pairValueChunks:       make([][]pairValue[T], 0, 8),
		pairValueChunkPos:     0,
		valueElemChunks:       make([][]Value[T], 0, 8),
		valueElemChunkPos:     0,
		builtinChunks:         make([][]Builtin[T], 0, 8),
		builtinChunkPos:       0,
		builtinArgChunks:      make([][]BuiltinArgs[T], 0, 8),
		builtinArgChunkPos:    0,
		envChunks:             make([][]Env[T], 0, 8),
		envChunkPos:           0,
		hasRun:                false,
	}
}

// withCIP0206Prototype returns copies of a machine's builtin tables that also
// admit the CIP-0206 builtins; the tables passed in are shared and stay as they
// are. A nil available means every non-nil builtin is available.
func withCIP0206Prototype[T syn.Eval](
	version lang.LanguageVersion,
	builtins *Builtins[T],
	available *[builtin.TotalBuiltinCount]bool,
) (*Builtins[T], *[builtin.TotalBuiltinCount]bool) {
	plutusVersion := builtin.LanguageVersionToPlutusVersion(version)
	all := getSharedBuiltins[T]()
	opened := *builtins
	var openedAvailable *[builtin.TotalBuiltinCount]bool
	if available != nil {
		cp := *available
		openedAvailable = &cp
	}
	for fn := builtin.DefaultFunction(0); fn < builtin.TotalBuiltinCount; fn++ {
		if !fn.IsCIP0206PrototypeBuiltin(plutusVersion) {
			continue
		}
		opened[fn] = all[fn]
		if openedAvailable != nil {
			openedAvailable[fn] = true
		}
	}
	return &opened, openedAvailable
}

func chooseBuiltins[T syn.Eval](
	version lang.LanguageVersion,
	protoMajor uint,
) *Builtins[T] {
	if filtered := getFilteredBuiltins[T](version, protoMajor); filtered != nil {
		return filtered
	}
	return getSharedBuiltins[T]()
}

func chooseAvailableBuiltins(
	version lang.LanguageVersion,
	protoMajor uint,
) *[builtin.TotalBuiltinCount]bool {
	if getFilteredBuiltins[syn.DeBruijn](version, protoMajor) != nil {
		return nil
	}
	return newAvailableBuiltins(version, protoMajor)
}

// extendEnvOnHeap binds data below parent outside the arena. The node is
// marked so that every binding and closure below it stays off the arena too.
func extendEnvOnHeap[T syn.Eval](parent *Env[T], data Value[T]) *Env[T] {
	env := &Env[T]{data: data, holdsLarge: true}
	initEnvLink(env, parent)
	return env
}

// extendEnv binds data below parent. A binding that holds a large integer, and
// every binding below it, goes on the heap: an arena node stays reachable until
// the run ends and would keep the integer reachable through its chain.
func (m *Machine[T]) extendEnv(parent *Env[T], data Value[T]) *Env[T] {
	if m.largeSeen && envHoldsLarge(parent, data) {
		return extendEnvOnHeap(parent, data)
	}
	off := m.envActiveOff
	chunk := m.envActiveChunk
	if off == len(chunk) {
		chunk = m.nextEnvChunk()
		off = 0
	}
	env := &chunk[off]
	m.envActiveOff = off + 1
	m.envChunkPos++
	env.data = data
	initEnvLink(env, parent)
	return env
}

// nextEnvChunk makes the next env chunk active, reusing one retained from an
// earlier run when present. Chunk sizes double from envFirstChunkSize up to
// envChunkSize so that a fresh Machine, which most callers build per script,
// does not allocate a full-size chunk for an evaluation that binds a few
// hundred variables.
func (m *Machine[T]) nextEnvChunk() []Env[T] {
	idx := m.envActiveChunkIdx
	if idx == 0 && len(m.envChunks) == 0 {
		m.takePooledEnvChunks()
	}
	m.envActiveChunkIdx = idx + 1
	if idx < len(m.envChunks) && m.envChunks[idx] != nil {
		m.envActiveChunk = m.envChunks[idx]
		m.envActiveOff = 0
		return m.envActiveChunk
	}
	size := envChunkSize
	if idx < envChunkGrowthSteps {
		size = envFirstChunkSize << idx
	}
	chunk := make([]Env[T], size)
	if idx < len(m.envChunks) {
		m.envChunks[idx] = chunk
	} else {
		m.envChunks = append(m.envChunks, chunk)
	}
	m.envActiveChunk = chunk
	m.envActiveOff = 0
	return chunk
}

func (m *Machine[T]) clearEnvActive() {
	m.envActiveChunk = nil
	m.envActiveChunkIdx = 0
	m.envActiveOff = 0
}

func (m *Machine[T]) resetEnvArena() {
	resetArenaChunks(&m.envChunks, &m.envChunkPos, envRetainChunkCap)
	m.clearEnvActive()
}

// lazyPrepareEnvArena trims chunks beyond envRetainChunkCap and clears the
// used prefix of the retained env chunks so Run does not leave pointers into
// the previous run's Env/Value graph pinned inside the Machine.
func (m *Machine[T]) lazyPrepareEnvArena() {
	lazyPrepareArenaChunks(&m.envChunks, &m.envChunkPos, envRetainChunkCap)
	m.clearEnvActive()
}

// envChunkPool holds env chunks released by single-use Machines. Callers
// typically build one Machine per script, so without it every evaluation
// allocates and the GC scans and frees a fresh set of chunks. Only Run's
// teardown releases chunks, after the result has been discharged: discharged
// terms and errors never reference Env nodes, and the value arenas that do
// (closures) are dropped in the same teardown, so no live pointer reaches a
// pooled chunk.
var envChunkPool sync.Pool

// envPoolChunkCap bounds what one released arena returns to the pool so a
// single deep evaluation does not pin a large arena there.
const envPoolChunkCap = 8

type pooledEnvChunks[T syn.Eval] struct {
	chunks [][]Env[T]
}

func (m *Machine[T]) takePooledEnvChunks() {
	pooled, ok := envChunkPool.Get().(*pooledEnvChunks[T])
	if !ok || pooled == nil {
		return
	}
	m.envChunks = append(m.envChunks[:0], pooled.chunks...)
	clear(pooled.chunks)
	m.envPooled = pooled
}

// releaseEnvArena clears the used prefix of the env chunks and hands the
// first envPoolChunkCap of them to envChunkPool.
func (m *Machine[T]) releaseEnvArena() {
	n := min(len(m.envChunks), envPoolChunkCap)
	if n == 0 {
		return
	}
	clearArenaChunks(m.envChunks[:n], m.envChunkPos)
	pooled := m.envPooled
	if pooled == nil {
		pooled = &pooledEnvChunks[T]{}
	}
	m.envPooled = nil
	pooled.chunks = append(pooled.chunks[:0], m.envChunks[:n]...)
	envChunkPool.Put(pooled)
}

func (m *Machine[T]) dropEnvArena() {
	m.releaseEnvArena()
	m.envChunks = nil
	m.envChunkPos = 0
	m.clearEnvActive()
}

func (m *Machine[T]) resetValueArenas() {
	m.largeSeen = false
	m.resetUnConstrDataCache()
	m.resetRetainedValueArenas(false)
}

func (m *Machine[T]) lazyPrepareValueArenas() {
	m.largeSeen = false
	m.resetUnConstrDataCache()
	m.resetRetainedValueArenas(true)
}

func (m *Machine[T]) updateValueArenaRetentions() {
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaConstr],
		m.constrChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaDelay],
		m.delayChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaLambda],
		m.lambdaChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaConstant],
		m.constantChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaData],
		m.dataChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaInteger],
		m.integerChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaByteString],
		m.byteStringChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaProtoList],
		m.protoListChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaProtoPair],
		m.protoPairChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaDataValue],
		m.dataValueChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaDataListValue],
		m.dataListValueChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaDataMapValue],
		m.dataMapValueChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaPairValue],
		m.pairValueChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaElem],
		m.valueElemSlotsUsed,
		valueElemChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaBuiltin],
		m.builtinChunkPos,
		valueColdChunkSize,
	)
	updateValueArenaRetention(
		&m.valueArenaRetentions[valueArenaBuiltinArg],
		m.builtinArgChunkPos,
		valueColdChunkSize,
	)
}

// resetRetainedValueArenas spends the shared retention budget in an order that
// rotates every reset. A fixed order lets earlier arenas keep sticky chunks and
// starve the arenas the previous run used most.
func (m *Machine[T]) resetRetainedValueArenas(lazy bool) {
	retainBytes := valueArenaRetainBytes
	start := m.valueArenaResetStart
	for i := range valueArenaCount {
		m.resetRetainedValueArenaAt(
			(start+i)%valueArenaCount,
			&retainBytes,
			lazy,
		)
	}
	m.valueArenaResetStart = (start + 1) % valueArenaCount
	m.valueElemSlotsUsed = 0
}

func (m *Machine[T]) resetRetainedValueArenaAt(
	arena int,
	retainBytes *int,
	lazy bool,
) {
	switch arena {
	case valueArenaConstr:
		resetRetainedValueArena(
			&m.constrChunks,
			&m.constrChunkPos,
			&m.valueArenaRetentions[valueArenaConstr],
			retainBytes,
			lazy,
		)
	case valueArenaDelay:
		resetRetainedValueArena(
			&m.delayChunks,
			&m.delayChunkPos,
			&m.valueArenaRetentions[valueArenaDelay],
			retainBytes,
			lazy,
		)
	case valueArenaLambda:
		resetRetainedValueArena(
			&m.lambdaChunks,
			&m.lambdaChunkPos,
			&m.valueArenaRetentions[valueArenaLambda],
			retainBytes,
			lazy,
		)
	case valueArenaConstant:
		resetRetainedValueArena(
			&m.constantChunks,
			&m.constantChunkPos,
			&m.valueArenaRetentions[valueArenaConstant],
			retainBytes,
			lazy,
		)
	case valueArenaData:
		resetRetainedValueArena(
			&m.dataChunks,
			&m.dataChunkPos,
			&m.valueArenaRetentions[valueArenaData],
			retainBytes,
			lazy,
		)
	case valueArenaInteger:
		resetRetainedValueArena(
			&m.integerChunks,
			&m.integerChunkPos,
			&m.valueArenaRetentions[valueArenaInteger],
			retainBytes,
			lazy,
		)
	case valueArenaByteString:
		resetRetainedValueArena(
			&m.byteStringChunks,
			&m.byteStringChunkPos,
			&m.valueArenaRetentions[valueArenaByteString],
			retainBytes,
			lazy,
		)
	case valueArenaProtoList:
		resetRetainedValueArena(
			&m.protoListChunks,
			&m.protoListChunkPos,
			&m.valueArenaRetentions[valueArenaProtoList],
			retainBytes,
			lazy,
		)
	case valueArenaProtoPair:
		resetRetainedValueArena(
			&m.protoPairChunks,
			&m.protoPairChunkPos,
			&m.valueArenaRetentions[valueArenaProtoPair],
			retainBytes,
			lazy,
		)
	case valueArenaDataValue:
		resetRetainedValueArena(
			&m.dataValueChunks,
			&m.dataValueChunkPos,
			&m.valueArenaRetentions[valueArenaDataValue],
			retainBytes,
			lazy,
		)
	case valueArenaDataListValue:
		resetRetainedValueArena(
			&m.dataListValueChunks,
			&m.dataListValueChunkPos,
			&m.valueArenaRetentions[valueArenaDataListValue],
			retainBytes,
			lazy,
		)
	case valueArenaDataMapValue:
		resetRetainedValueArena(
			&m.dataMapValueChunks,
			&m.dataMapValueChunkPos,
			&m.valueArenaRetentions[valueArenaDataMapValue],
			retainBytes,
			lazy,
		)
	case valueArenaPairValue:
		resetRetainedValueArena(
			&m.pairValueChunks,
			&m.pairValueChunkPos,
			&m.valueArenaRetentions[valueArenaPairValue],
			retainBytes,
			lazy,
		)
	case valueArenaElem:
		resetRetainedValueArena(
			&m.valueElemChunks,
			&m.valueElemChunkPos,
			&m.valueArenaRetentions[valueArenaElem],
			retainBytes,
			lazy,
		)
	case valueArenaBuiltin:
		resetRetainedValueArena(
			&m.builtinChunks,
			&m.builtinChunkPos,
			&m.valueArenaRetentions[valueArenaBuiltin],
			retainBytes,
			lazy,
		)
	case valueArenaBuiltinArg:
		resetRetainedValueArena(
			&m.builtinArgChunks,
			&m.builtinArgChunkPos,
			&m.valueArenaRetentions[valueArenaBuiltinArg],
			retainBytes,
			lazy,
		)
	}
}

func (m *Machine[T]) dropValueArenas() {
	m.largeSeen = false
	m.resetUnConstrDataCache()
	m.constrChunks = nil
	m.constrChunkPos = 0
	m.delayChunks = nil
	m.delayChunkPos = 0
	m.lambdaChunks = nil
	m.lambdaChunkPos = 0
	m.constantChunks = nil
	m.constantChunkPos = 0
	m.dataChunks = nil
	m.dataChunkPos = 0
	m.integerChunks = nil
	m.integerChunkPos = 0
	m.byteStringChunks = nil
	m.byteStringChunkPos = 0
	m.protoListChunks = nil
	m.protoListChunkPos = 0
	m.protoPairChunks = nil
	m.protoPairChunkPos = 0
	m.dataValueChunks = nil
	m.dataValueChunkPos = 0
	m.dataListValueChunks = nil
	m.dataListValueChunkPos = 0
	m.dataMapValueChunks = nil
	m.dataMapValueChunkPos = 0
	m.pairValueChunks = nil
	m.pairValueChunkPos = 0
	m.valueElemChunks = nil
	m.valueElemChunkPos = 0
	m.valueElemSlotsUsed = 0
	m.builtinChunks = nil
	m.builtinChunkPos = 0
	m.builtinArgChunks = nil
	m.builtinArgChunkPos = 0
}

func (m *Machine[T]) resetUnConstrDataCache() {
	m.lastUnConstrData = nil
	m.lastUnConstrValue = nil
}

func (m *Machine[T]) finishReturn(ret *Return[T]) (syn.Term[T], error) {
	term, err := m.finishValue(ret.Value)
	m.putReturn(ret)
	return term, err
}

func (m *Machine[T]) finishValue(value Value[T]) (syn.Term[T], error) {
	return m.finishValueContext(context.Background(), false, value)
}

func (m *Machine[T]) finishValueContext(
	ctx context.Context,
	checkCancellation bool,
	value Value[T],
) (syn.Term[T], error) {
	if m.unbudgetedTotal > 0 {
		if err := m.spendUnbudgetedSteps(); err != nil {
			return nil, err
		}
	}
	if m.skipDischarge {
		m.resultIsUnit = isUnitValue[T](value)
		return nil, nil
	}
	return dischargeValueContext[T](ctx, checkCancellation, value)
}

// isUnitValue reports whether value is the unit constant.
func isUnitValue[T syn.Eval](value Value[T]) bool {
	c, ok := value.(*Constant)
	if !ok || c == nil {
		return false
	}
	switch c.Constant.(type) {
	case *syn.Unit, syn.Unit:
		return true
	default:
		return false
	}
}

// SetExBudget sets the budget of the machine's next run. It is equivalent to
// assigning m.ExBudget: every run starts from the value of m.ExBudget and
// leaves the remaining budget there, so a machine that runs again must have
// its budget set first.
func (m *Machine[T]) SetExBudget(budget ExBudget) {
	m.ExBudget = budget
}

// Run executes a Plutus term using the CEK (Control, Environment, Kontinuation) abstract machine.
// This implementation now uses an explicit machine-owned frame stack on the hot
// path while preserving the existing setup, teardown, budget, and discharge
// behavior.
//
// Arena teardown runs in the deferred block so a long-lived or pooled
// Machine does not retain references into the previous evaluation's
// Value/Env/syn.Term graph after Run returns. The entry path only resets the
// frame stack, which also defends against tests or other callers that tamper
// with it between runs.
//
// # Budget
//
// Run charges m.ExBudget, which holds the remaining budget: the budget
// consumed is the initial budget minus m.ExBudget, both after a success and
// after a failure. Charges follow the reference machine with the machine's
// slippage (see [NewMachine]): the startup cost; machine steps, counted and
// charged in batches of slippage steps (one charge of count*cost per step
// kind, in StepKind order) and once more when evaluation ends; and each
// builtin call when it is saturated, before the builtin runs, without
// charging the steps still pending. A builtin whose argument the reference
// sizes lazily (Data, and lists in batches of 100 elements) is charged the
// way the reference streams that cost when the call overdraws the budget:
// its intercept, then one charge per element of the size stream.
//
// Every charge is deducted before it is checked, like the reference's
// restricting budget mode, and evaluation fails with a [BudgetError]
// (ErrCodeBudgetExhausted) at the first charge that leaves the CPU or memory
// budget negative. After that failure m.ExBudget is the remaining budget the
// ledger reports ("the budget when the machine terminated"; negative values
// are the overspend), and the error's Requested is the charge that overdrew
// the budget and its Available the remaining budget before that charge, so
// m.ExBudget == Available - Requested. These are the ledger's numbers for any
// slippage that selects DefaultSlippage (0, 1 and 200).
//
// Run cannot be canceled. Under a cost model whose step costs are zero, a
// non-terminating term never exhausts the budget, so evaluate untrusted terms
// with [Machine.RunContext] and a context that bounds the run.
func (m *Machine[T]) Run(term syn.Term[T]) (syn.Term[T], error) {
	return m.runContext(context.Background(), false, term, nil, false)
}

// maxFlatRunSkipValidationBytes bounds the byte-based shortcut. The decoded
// structure bound independently checks work from materialized pairs.
const maxFlatRunSkipValidationBytes = maxDischargeWork / 64

// flatRunSkipsValidation reports whether RunFlat may evaluate a program the
// FLAT decoder returned from flatLen bytes without walking its structure
// first. The decoder builds a well-formed, acyclic, scope-checked term
// within the depth limit, so the walk can only fail on its node cap or
// depth limit. Small inputs also need their decoded structure within the
// work cap: nested pairs can expand many nodes from few bits. A larger
// program qualifies when its structure bound (see
// syn.DeBruijnDecoder.StructureBound) is within
// maxDischargeDepth: the walk then visits at most that many nodes, below
// maxDischargeWork, and no path is longer than the nodes on it. Any other
// program is walked.
func flatRunSkipsValidation(flatLen int, structureBound int64) bool {
	return structureBound <= maxDischargeDepth ||
		(flatLen <= maxFlatRunSkipValidationBytes &&
			structureBound <= maxDischargeWork)
}

// RunFlat decodes and evaluates a FLAT-encoded De Bruijn program. The supplied
// decoder's arenas are reused, and neither it nor the machine may be used
// concurrently. The returned term may reference decoder-owned data and is
// valid only until the decoder's next call.
//
// RunFlat checks De Bruijn scope during decoding and skips the full AST walk
// only when its bounds prove the structure fits. Like Run, it does not perform
// ledger-language, builtin-availability, or execution-time program-version
// validation. Ledger callers must complete those checks before evaluation.
func RunFlat(
	machine *Machine[syn.DeBruijn],
	decoder *syn.DeBruijnDecoder,
	flat []byte,
) (syn.Term[syn.DeBruijn], error) {
	if machine == nil {
		return nil, errors.New("machine is required")
	}
	if decoder == nil {
		return nil, errors.New("decoder is required")
	}
	program, err := decoder.DecodeBorrowedWithScopeCheck(
		flat,
		fullScopeCheckFor(machine.protoMajor),
	)
	if err != nil {
		var scopeErr *syn.DeBruijnScopeError
		if errors.As(err, &scopeErr) {
			return nil, &TypeError{
				Code:    ErrCodeOpenTerm,
				Message: scopeErr.Error(),
			}
		}
		return nil, err
	}
	return machine.runContext(
		context.Background(),
		false,
		program.Term,
		nil,
		flatRunSkipsValidation(len(flat), decoder.StructureBound()),
	)
}

// RunContext executes a Plutus term using the CEK machine.
func (m *Machine[T]) RunContext(
	ctx context.Context,
	term syn.Term[T],
) (syn.Term[T], error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return m.runContext(ctx, true, term, nil, false)
}

// RunContextWithTrustedDataArguments applies ledger-supplied data arguments to
// a UPLC program. It validates the program and generated application nodes but
// does not walk the argument data trees, which must be validated at their
// source and must be acyclic. Use RunContext for caller-built terms or
// untrusted data.
func (m *Machine[T]) RunContextWithTrustedDataArguments(
	ctx context.Context,
	term syn.Term[T],
	arguments ...data.PlutusData,
) (syn.Term[T], error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return m.runWithTrustedDataArguments(ctx, term, false, arguments)
}

// runWithTrustedDataArguments applies the trusted data arguments to term and
// evaluates it. With skipTermValidation the caller vouches that term already
// passed validateTermStructure in the machine's scope mode; the generated
// application nodes and data constants are well formed by construction, so
// nothing is walked.
func (m *Machine[T]) runWithTrustedDataArguments(
	ctx context.Context,
	term syn.Term[T],
	skipTermValidation bool,
	arguments []data.PlutusData,
) (syn.Term[T], error) {
	if len(arguments) > (maxDischargeWork-1)/3 {
		return nil, malformedASTError(
			"too many trusted data arguments: %d",
			len(arguments),
		)
	}
	var trustedData map[*syn.Data]struct{}
	if !skipTermValidation {
		trustedData = make(map[*syn.Data]struct{}, len(arguments))
	}
	for i, argument := range arguments {
		if isNilPlutusData(argument) {
			return nil, malformedASTError("trusted data argument %d is nil", i)
		}
		constant := &syn.Data{Inner: argument}
		if trustedData != nil {
			trustedData[constant] = struct{}{}
		}
		term = &syn.Apply[T]{
			Function: term,
			Argument: &syn.Constant{Con: constant},
		}
	}
	return m.runContext(ctx, true, term, trustedData, skipTermValidation)
}

// RunScriptContext evaluates a ledger script as the reference ledger does
// (plutus-ledger-api PlutusLedgerApi.Common.Eval): it applies the trusted
// data arguments like RunContextWithTrustedDataArguments, evaluates, and
// reports whether the final value is the unit constant, without discharging
// that value into a term.
//
// The reference never materializes a script's result: its CEK machine
// discharges the final value lazily, and the ledger only matches the result
// against the unit constant (which Plutus V3 and later must return, failing
// with InvalidReturnValue otherwise) and ignores the result of a Plutus V1
// or V2 script altogether. A result can be far larger once discharged than
// the budget that built it (a closure capturing a shared value graph
// discharges to a tree exponentially larger than the graph), so Run and its
// variants bound discharge and fail when the bound is exceeded. Ledger
// validation must not depend on that bound, so it must use this method:
// err is nil exactly when evaluation succeeded within budget, whatever the
// result, and resultIsUnit then tells whether a V3+ script returned unit.
// The budget is read from ExBudget as for the other Run methods (see Run):
// after an out-of-budget failure it is the remaining budget the ledger
// reports.
func (m *Machine[T]) RunScriptContext(
	ctx context.Context,
	term syn.Term[T],
	arguments ...data.PlutusData,
) (resultIsUnit bool, err error) {
	m.skipDischarge = true
	m.resultIsUnit = false
	defer func() {
		m.skipDischarge = false
		m.resultIsUnit = false
	}()
	if _, err := m.RunContextWithTrustedDataArguments(ctx, term, arguments...); err != nil {
		return false, err
	}
	return m.resultIsUnit, nil
}

func isNilPlutusData(value data.PlutusData) bool {
	switch value := value.(type) {
	case nil:
		return true
	case *data.Constr:
		return value == nil
	case *data.Map:
		return value == nil
	case *data.Value:
		return value == nil
	case *data.Integer:
		return value == nil
	case *data.ByteString:
		return value == nil
	case *data.List:
		return value == nil
	default:
		return false
	}
}

func (m *Machine[T]) runContext(
	ctx context.Context,
	checkCancellation bool,
	term syn.Term[T],
	trustedData map[*syn.Data]struct{},
	skipTermValidation bool,
) (result syn.Term[T], err error) {
	// Embedding hosts must never crash on an evaluator bug: convert any
	// panic into a typed InternalError. Declared first so it runs last,
	// after the state-reset defers below have executed.
	defer func() {
		if r := recover(); r != nil {
			result = nil
			err = internalError(fmt.Sprintf("panic during evaluation: %v", r))
		}
	}()
	if checkCancellation {
		m.activeContext = ctx
	} else {
		m.activeContext = nil
	}
	defer func() { m.activeContext = nil }()
	defer func() { m.blake2bCache.reset() }()
	if !skipTermValidation {
		if err := validateTermStructure[T](
			ctx,
			checkCancellation,
			term,
			trustedData,
			fullScopeCheckFor(m.protoMajor),
		); err != nil {
			return nil, err
		}
	}
	firstRun := !m.hasRun
	if m.hasRun {
		m.resetFrameStack()
	}
	m.Logs = m.Logs[:0]
	m.consBuilt = false
	if m.metrics != nil {
		*m.metrics = Metrics{}
	}
	clear(m.unbudgetedSteps[:])
	m.unbudgetedTotal = 0
	defer func() {
		if m.metrics != nil {
			m.metrics.MaxStackDepth = m.frameStackUsed
		}
		m.updateValueArenaRetentions()
		m.lastRunEnvHighWatermark = m.envChunkPos
		m.hasRun = true
		m.listShare.reset()
		m.resetFrameStack()
		if firstRun {
			m.dropValueArenas()
			m.dropEnvArena()
			return
		}
		m.lazyPrepareValueArenas()
		m.lazyPrepareEnvArena()
	}()

	// Spend initial startup budget for machine initialization
	startupBudget := m.costs.machineCosts.startup
	if err := m.spendBudget(startupBudget); err != nil {
		return nil, err
	}
	// The De Bruijn loop charges steps exactly as runStack does; it only
	// skips the metrics counters, so a metered machine runs runStack.
	dbMachine, isDeBruijn := any(m).(*Machine[syn.DeBruijn])
	if dbTerm, ok := any(term).(syn.Term[syn.DeBruijn]); ok && isDeBruijn &&
		m.metrics == nil {
		steps := newStepCounter(m.slippage)
		dbResult, err := runStackDeBruijn(
			ctx,
			checkCancellation,
			dbMachine,
			dbTerm,
			&steps,
		)
		m.unbudgetedSteps = steps.counts
		m.unbudgetedTotal = steps.slippage - steps.remaining
		if err != nil {
			return nil, normalizeEvalError(err)
		}
		if dbResult == nil && m.skipDischarge {
			// RunScriptContext: the result was classified, not discharged.
			return nil, nil
		}
		result, ok := any(dbResult).(syn.Term[T])
		if !ok {
			return nil, &InternalError{
				Code: ErrCodeInternalError,
				Message: fmt.Sprintf(
					"DeBruijn evaluator produced incompatible term type %T",
					dbResult,
				),
			}
		}
		return result, nil
	}
	result, err = m.runStack(ctx, checkCancellation, term)
	return result, normalizeEvalError(err)
}

// compute handles the Compute state of the CEK machine.
// It takes the current evaluation context, environment, and term,
// and returns the next machine state after processing the term.
//
// The method implements the core evaluation rules for each Plutus term type:
// - Variables: look up in environment
// - Constants: wrap in Constant value
// - Lambdas: create closure with current environment
// - Applications: evaluate function first, then argument
// - Delays: create suspended computation
// - Forces: trigger evaluation of delayed terms
// - Builtins: create builtin function applications
// - Constructors: evaluate fields sequentially
// - Case expressions: evaluate scrutinee then match branches
func (m *Machine[T]) compute(
	context MachineContext[T],
	env *Env[T],
	term syn.Term[T],
) (MachineState[T], error) {
	var state MachineState[T]
	var err error

	switch t := term.(type) {
	case *syn.Var[T]:
		// Variable lookup: spend budget and retrieve value from environment
		if err := m.stepAndMaybeSpend(ExVar); err != nil {
			return nil, err
		}

		value, ok := lookupEnv(env, t.Name.LookupIndex())
		if !ok {
			return nil, &TypeError{Code: ErrCodeOpenTerm, Message: "open term evaluated"}
		}

		state, err = m.returnValueState(context, value)
		if err != nil {
			return nil, err
		}
	case *syn.Delay[T]:
		// Delay creates a suspended computation that can be forced later
		if err := m.stepAndMaybeSpend(ExDelay); err != nil {
			return nil, err
		}

		value := m.allocDelay(t, env)

		state, err = m.returnValueState(context, value)
		if err != nil {
			return nil, err
		}
	case *syn.Lambda[T]:
		// Lambda creates a closure capturing the current environment
		if err := m.stepAndMaybeSpend(ExLambda); err != nil {
			return nil, err
		}

		value := m.allocLambda(t, env)

		state, err = m.returnValueState(context, value)
		if err != nil {
			return nil, err
		}
	case *syn.Apply[T]:
		// Application: evaluate function term first, then argument
		// Uses FrameAwaitFunTerm to remember argument for later evaluation
		if err := m.stepAndMaybeSpend(ExApply); err != nil {
			return nil, err
		}

		funValue, ok, err := m.computeImmediateValue(env, t.Function)
		if err != nil {
			return nil, err
		}
		if ok {
			if funValue == nil {
				return nil, internalError("compute returned nil function value")
			}
			argValue, argImmediate, err := m.computeImmediateValue(env, t.Argument)
			if err != nil {
				return nil, err
			}
			if argImmediate {
				if argValue == nil {
					return nil, internalError("compute returned nil argument value")
				}
				return m.applyEvaluate(context, funValue, argValue)
			}

			frame := m.getFrameAwaitArg()
			frame.Ctx = context
			frame.Value = funValue

			comp := m.getCompute()
			comp.Ctx = frame
			comp.Env = env
			comp.Term = t.Argument
			state = comp
			break
		}

		frame := m.getFrameAwaitFunTerm()
		frame.Env = env
		frame.Term = t.Argument // Remember argument to evaluate later
		frame.Ctx = context

		comp := m.getCompute()
		comp.Ctx = frame
		comp.Env = env
		comp.Term = t.Function
		state = comp
	case *syn.Constant:
		// Constants are already evaluated values
		if err := m.stepAndMaybeSpend(ExConstant); err != nil {
			return nil, err
		}

		state, err = m.returnValueState(context, machineConstantValue(m, t.Con))
		if err != nil {
			return nil, err
		}
	case *syn.Force[T]:
		// Force triggers evaluation of a delayed computation
		// Uses FrameForce to handle the result
		if err := m.stepAndMaybeSpend(ExForce); err != nil {
			return nil, err
		}

		forcedValue, ok, err := m.computeImmediateValue(env, t.Term)
		if err != nil {
			return nil, err
		}
		if ok {
			if forcedValue == nil {
				return nil, internalError("compute returned nil force value")
			}
			return m.forceEvaluate(context, forcedValue)
		}

		frame := m.getFrameForce()
		frame.Ctx = context

		comp := m.getCompute()
		comp.Ctx = frame
		comp.Env = env
		comp.Term = t.Term
		state = comp
	case *syn.Error:
		// Explicit error term - evaluation fails
		return nil, &ScriptError{Code: ErrCodeExplicitError, Message: "error explicitly called"}

	case *syn.Builtin:
		// Builtin functions are treated as values
		if err := m.stepAndMaybeSpend(ExBuiltin); err != nil {
			return nil, err
		}

		state, err = m.returnValueState(context, m.builtinNoArgValues[t.DefaultFunction][0])
		if err != nil {
			return nil, err
		}
	case *syn.Constr[T]:
		// Constructor: evaluate all fields sequentially
		// If no fields, create constructor value immediately
		// Otherwise, use FrameConstr to evaluate fields one by one
		if err := m.stepAndMaybeSpend(ExConstr); err != nil {
			return nil, err
		}

		fields := t.Fields

		if len(fields) == 0 {
			// No fields to evaluate
			state, err = m.returnValueState(context, m.allocConstr(t.Tag, nil))
			if err != nil {
				return nil, err
			}
		} else {
			// Evaluate fields sequentially using FrameConstr
			firstField := fields[0]

			rest := fields[1:]

			frame := m.getFrameConstr()
			frame.Ctx = context
			frame.Tag = t.Tag
			frame.Fields = rest // Remaining fields to evaluate
			frame.ResolvedFields = m.allocValueElems(len(t.Fields))[:0]
			frame.Env = env

			comp := m.getCompute()
			comp.Ctx = frame
			comp.Env = env
			comp.Term = firstField
			state = comp
		}
	case *syn.Case[T]:
		// Case expression: evaluate scrutinee, then match against branches
		// Uses FrameCases to handle branching logic
		if err := m.stepAndMaybeSpend(ExCase); err != nil {
			return nil, err
		}

		scrutinee, ok, err := m.computeImmediateValue(env, t.Constr)
		if err != nil {
			return nil, err
		}
		if ok {
			if scrutinee == nil {
				return nil, internalError("compute returned nil case scrutinee")
			}
			return m.caseEvaluate(env, t.Branches, context, scrutinee)
		}

		frame := m.getFrameCases()
		frame.Env = env
		frame.Ctx = context
		frame.Branches = t.Branches

		comp := m.getCompute()
		comp.Ctx = frame
		comp.Env = env
		comp.Term = t.Constr
		state = comp
	default:
		panic(fmt.Sprintf("unknown term: %T: %v", term, term))
	}

	if state == nil {
		return nil, &InternalError{
			Code:    ErrCodeInternalError,
			Message: "compute: state is nil",
		}
	}

	return state, nil
}

func (m *Machine[T]) returnValueState(
	context MachineContext[T],
	value Value[T],
) (MachineState[T], error) {
	if _, ok := context.(*NoFrame); ok {
		ret := m.getReturn()
		ret.Ctx = context
		ret.Value = value
		return ret, nil
	}
	return m.returnCompute(context, value)
}

func (m *Machine[T]) computeImmediateValue(
	env *Env[T],
	term syn.Term[T],
) (Value[T], bool, error) {
	switch t := term.(type) {
	case *syn.Var[T]:
		if err := m.stepAndMaybeSpend(ExVar); err != nil {
			return nil, true, err
		}
		value, ok := lookupEnv(env, t.Name.LookupIndex())
		if !ok {
			return nil, true, &TypeError{Code: ErrCodeOpenTerm, Message: "open term evaluated"}
		}
		if value == nil {
			return nil, true, internalError("environment lookup returned nil value")
		}
		return value, true, nil
	case *syn.Delay[T]:
		if err := m.stepAndMaybeSpend(ExDelay); err != nil {
			return nil, true, err
		}
		return m.allocDelay(t, env), true, nil
	case *syn.Lambda[T]:
		if err := m.stepAndMaybeSpend(ExLambda); err != nil {
			return nil, true, err
		}
		return m.allocLambda(t, env), true, nil
	case *syn.Constant:
		if err := m.stepAndMaybeSpend(ExConstant); err != nil {
			return nil, true, err
		}
		return machineConstantValue(m, t.Con), true, nil
	case *syn.Error:
		return nil, true, &ScriptError{Code: ErrCodeExplicitError, Message: "error explicitly called"}
	case *syn.Builtin:
		if err := m.stepAndMaybeSpend(ExBuiltin); err != nil {
			return nil, true, err
		}
		return m.builtinNoArgValues[t.DefaultFunction][0], true, nil
	case *syn.Constr[T]:
		if len(t.Fields) != 0 {
			return nil, false, nil
		}
		if err := m.stepAndMaybeSpend(ExConstr); err != nil {
			return nil, true, err
		}
		return m.allocConstr(t.Tag, nil), true, nil
	default:
		return nil, false, nil
	}
}

// checkCaseOnBuiltin rejects casing on a built-in value before van Rossem.
// Only constructor values can be scrutinized until then. A byte string is
// left to the caser, which rejects it at every protocol version with its own
// error. A zero protocol major means no protocol version was selected and
// imposes no restriction.
func (m *Machine[T]) checkCaseOnBuiltin(value Value[T]) error {
	if m.protoMajor == 0 || m.protoMajor >= vanRossemProtoMajorVersion {
		return nil
	}
	switch v := value.(type) {
	case *Constant:
		if _, isByteString := v.Constant.(*syn.ByteString); isByteString {
			return nil
		}
	case *dataValue[T], *dataListValue[T], *dataMapValue[T], *pairValue[T],
		*consConstList[T], *consDataList[T], *consDataMap[T]:
	default:
		return nil
	}
	return &ScriptError{
		Code:    ErrCodeCaseOnBuiltinUnavailable,
		Message: "case on built-in values is unavailable before protocol version 11",
	}
}

// SetProgramVersion records the UPLC version of the program the machine is
// about to run. Casing on Data requires version 1.2.0 or later, as well as the
// Dijkstra protocol version. A caller that evaluates through
// [RunPreparedScriptContext] or [EvaluateText] need not call it. A caller that
// runs a bare term must, or the version gate is not applied. The zero version
// removes the restriction.
func (m *Machine[T]) SetProgramVersion(version lang.LanguageVersion) {
	m.programVersion = version
}

func programVersionAtLeast(version, other lang.LanguageVersion) bool {
	for i := range version {
		if version[i] != other[i] {
			return version[i] > other[i]
		}
	}
	return true
}

// caseOnData selects the branch for casing on Data. Only a Constr is
// scrutinized: its tag picks the branch, which receives the fields as a single
// list of Data. Casing on Data needs both the Dijkstra protocol version and
// UPLC program version 1.2.0; below either, the ledger selects the caser that
// excludes Data. A zero protocol major or program version means none was
// selected and imposes no restriction.
func (m *Machine[T]) caseOnData(
	item data.PlutusData,
	branches int,
) (int, *data.Constr, error) {
	if m.protoMajor != 0 && m.protoMajor < dijkstraProtoMajorVersion {
		return 0, nil, &ScriptError{
			Code:    ErrCodeCaseOnBuiltinUnavailable,
			Message: "case on data is unavailable before protocol version 12",
		}
	}
	if m.programVersion != (lang.LanguageVersion{}) &&
		!programVersionAtLeast(m.programVersion, uplcVersion120) {
		return 0, nil, &ScriptError{
			Code:    ErrCodeCaseOnBuiltinUnavailable,
			Message: "Casing on data is not supported",
		}
	}
	constr, ok := item.(*data.Constr)
	if !ok {
		return 0, nil, &TypeError{
			Code:    ErrCodeNonConstrScrutinized,
			Message: "NonConstrScrutinized",
		}
	}
	if constr.Tag.Sign() < 0 || !constr.Tag.IsInt64() ||
		constr.Tag.Int64() >= int64(branches) {
		return 0, nil, &ScriptError{
			Code:    ErrCodeMissingCaseBranch,
			Message: "MissingCaseBranch",
		}
	}
	return int(constr.Tag.Int64()), constr, nil
}

func (m *Machine[T]) caseEvaluate(
	env *Env[T],
	branches []syn.Term[T],
	context MachineContext[T],
	value Value[T],
) (MachineState[T], error) {
	if value == nil {
		return nil, internalError("case evaluated nil value")
	}

	if err := m.checkCaseOnBuiltin(value); err != nil {
		return nil, err
	}

	switch v := value.(type) {
	case *Constr[T]:
		if v.Tag > math.MaxInt {
			return nil, &ScriptError{Code: ErrCodeMaxIntExceeded, Message: "MaxIntExceeded"}
		}
		if indexExists(branches, int(v.Tag)) {
			comp := m.getCompute()
			comp.Ctx = m.transferArgStack(v.Fields, context)
			comp.Env = env
			comp.Term = branches[v.Tag]
			return comp, nil
		}
		return nil, &ScriptError{Code: ErrCodeMissingCaseBranch, Message: "MissingCaseBranch"}
	case *Constant:
		var tag int
		var args []Value[T]
		branchRule := 0

		switch cval := v.Constant.(type) {
		case *syn.Bool:
			branchRule = 2
			if cval.Inner {
				tag = 1
			} else {
				tag = 0
			}
		case *syn.Unit:
			branchRule = 1
			tag = 0
		case *syn.Integer:
			if cval.Inner.Sign() < 0 {
				return nil, &ScriptError{Code: ErrCodeCaseOnNegativeInt, Message: "case on negative integer"}
			}
			if !cval.Inner.IsInt64() {
				return nil, &ScriptError{Code: ErrCodeCaseIntOutOfRange, Message: "case on integer out of range"}
			}
			ival := cval.Inner.Int64()
			if ival > int64(math.MaxInt) {
				return nil, &ScriptError{Code: ErrCodeCaseIntOutOfRange, Message: "case on integer out of range"}
			}
			tag = int(ival)
		case *syn.ByteString:
			return nil, &ScriptError{Code: ErrCodeCaseOnByteString, Message: "case on bytestring constant not allowed"}
		case *syn.ProtoList:
			branchRule = 2
			if len(cval.List()) == 0 {
				tag = 1
			} else {
				tag = 0
				args = m.allocValueElems(2)
				args[0] = m.elementValue(cval.List()[0])
				tail := m.allocProtoListConstant(cval.LTyp, cval.List()[1:])
				args[1] = m.allocConstant(tail)
			}
		case *syn.ProtoPair:
			branchRule = 1
			tag = 0
			args = m.allocValueElems(2)
			args[0] = m.elementValue(cval.First)
			args[1] = m.elementValue(cval.Second)
		case *syn.Data:
			return m.caseEvaluateData(env, branches, context, cval.Inner)
		default:
			return nil, &TypeError{Code: ErrCodeNonConstrScrutinized, Message: "NonConstrScrutinized"}
		}

		switch branchRule {
		case 1:
			if len(branches) != 1 {
				return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
			}
		case 2:
			if len(branches) < 1 || len(branches) > 2 {
				return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
			}
		}

		if indexExists(branches, tag) {
			comp := m.getCompute()
			if args != nil {
				comp.Ctx = m.transferArgStack(args, context)
			} else {
				comp.Ctx = context
			}
			comp.Env = env
			comp.Term = branches[tag]
			return comp, nil
		}
		return nil, &ScriptError{Code: ErrCodeMissingCaseBranch, Message: "MissingCaseBranch"}
	case *dataValue[T]:
		return m.caseEvaluateData(env, branches, context, v.item)
	case *dataListValue[T]:
		if len(v.items) == 0 {
			if len(branches) != 2 && len(branches) != 1 {
				return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
			}
			if !indexExists(branches, 1) {
				return nil, &ScriptError{Code: ErrCodeMissingCaseBranch, Message: "MissingCaseBranch"}
			}
			comp := m.getCompute()
			comp.Ctx = context
			comp.Env = env
			comp.Term = branches[1]
			return comp, nil
		}

		if len(branches) < 1 || len(branches) > 2 {
			return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
		}

		args := m.allocValueElems(2)
		args[0] = m.allocDataValue(v.items[0])
		args[1] = m.allocDataListValue(v.items[1:])
		comp := m.getCompute()
		comp.Ctx = m.transferArgStack(args, context)
		comp.Env = env
		comp.Term = branches[0]
		return comp, nil
	case *dataMapValue[T]:
		if len(v.items) == 0 {
			if len(branches) != 2 && len(branches) != 1 {
				return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
			}
			if !indexExists(branches, 1) {
				return nil, &ScriptError{Code: ErrCodeMissingCaseBranch, Message: "MissingCaseBranch"}
			}
			comp := m.getCompute()
			comp.Ctx = context
			comp.Env = env
			comp.Term = branches[1]
			return comp, nil
		}

		if len(branches) < 1 || len(branches) > 2 {
			return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
		}

		args := m.allocValueElems(2)
		args[0] = m.allocDataPairValue(v.items[0][0], v.items[0][1])
		args[1] = m.allocDataMapValue(v.items[1:])
		comp := m.getCompute()
		comp.Ctx = m.transferArgStack(args, context)
		comp.Env = env
		comp.Term = branches[0]
		return comp, nil
	case lazyListValue[T]:
		// Always non-empty: the cons branch of the contiguous list cases.
		if len(branches) < 1 || len(branches) > 2 {
			return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
		}
		args := m.allocValueElems(2)
		args[0] = v.lazyCaseHead(m)
		args[1] = v.lazyTail(m)
		comp := m.getCompute()
		comp.Ctx = m.transferArgStack(args, context)
		comp.Env = env
		comp.Term = branches[0]
		return comp, nil
	case *pairValue[T]:
		if len(branches) != 1 {
			return nil, &ScriptError{Code: ErrCodeInvalidBranchCount, Message: "InvalidCaseBranchCount"}
		}
		args := m.allocValueElems(2)
		args[0] = v.first
		args[1] = v.second
		comp := m.getCompute()
		comp.Ctx = m.transferArgStack(args, context)
		comp.Env = env
		comp.Term = branches[0]
		return comp, nil
	default:
		return nil, &TypeError{Code: ErrCodeNonConstrScrutinized, Message: "NonConstrScrutinized"}
	}
}

func (m *Machine[T]) caseEvaluateData(
	env *Env[T],
	branches []syn.Term[T],
	context MachineContext[T],
	item data.PlutusData,
) (MachineState[T], error) {
	tag, constr, err := m.caseOnData(item, len(branches))
	if err != nil {
		return nil, err
	}
	args := m.allocValueElems(1)
	args[0] = m.dataFieldsValue(constr)
	comp := m.getCompute()
	comp.Ctx = m.transferArgStack(args, context)
	comp.Env = env
	comp.Term = branches[tag]
	return comp, nil
}

// returnCompute handles the Return state of the CEK machine.
// It takes the current evaluation context and a computed value,
// and determines the next state based on the continuation frame.
//
// This method implements the "return" rules of the CEK machine:
// - FrameAwaitArg: apply function to argument (after both are evaluated)
// - FrameAwaitFunTerm: evaluate argument term for function application
// - FrameAwaitFunValue: apply function value to argument value
// - FrameForce: handle forcing of delayed computations
// - FrameConstr: accumulate evaluated constructor fields
// - FrameCases: pattern match on constructor values
// - NoFrame: evaluation complete, discharge value to final term
func (m *Machine[T]) returnCompute(
	context MachineContext[T],
	value Value[T],
) (MachineState[T], error) {
	var state MachineState[T]
	var err error

	switch c := context.(type) {
	case *FrameAwaitArg[T]:
		// Function term evaluated, now apply to argument value
		state, err = m.applyEvaluate(c.Ctx, c.Value, value)
		m.putFrameAwaitArg(c)
		if err != nil {
			return nil, err
		}
	case *FrameAwaitFunTerm[T]:
		// Function evaluated to a value, now evaluate argument term
		argValue, ok, err := m.computeImmediateValue(c.Env, c.Term)
		if err != nil {
			m.putFrameAwaitFunTerm(c)
			return nil, err
		}
		if ok {
			if argValue == nil {
				m.putFrameAwaitFunTerm(c)
				return nil, internalError("compute returned nil argument value")
			}
			state, err = m.applyEvaluate(c.Ctx, value, argValue)
			m.putFrameAwaitFunTerm(c)
			if err != nil {
				return nil, err
			}
			break
		}
		comp := m.getCompute()
		frame := m.getFrameAwaitArg()
		frame.Ctx = c.Ctx
		frame.Value = value // Function value
		comp.Ctx = frame
		comp.Env = c.Env
		comp.Term = c.Term
		m.putFrameAwaitFunTerm(c)
		state = comp
	case *FrameAwaitFunValue[T]:
		// Argument evaluated to a value, now apply to function value
		state, err = m.applyEvaluate(c.Ctx, value, c.Value)
		m.putFrameAwaitFunValue(c)
		if err != nil {
			return nil, err
		}
	case *FrameForce[T]:
		// Handle forcing of delayed computations or builtin applications
		state, err = m.forceEvaluate(c.Ctx, value)
		m.putFrameForce(c)
		if err != nil {
			return nil, err
		}
	case *FrameConstr[T]:
		// Accumulate evaluated constructor fields
		resolvedFields := append(c.ResolvedFields, value)

		fields := c.Fields

		if len(fields) == 0 {
			// All fields evaluated, create constructor value
			ret := m.getReturn()
			ret.Ctx = c.Ctx
			ret.Value = m.allocConstr(c.Tag, resolvedFields)
			m.putFrameConstr(c)
			state = ret
		} else {
			// More fields to evaluate
			firstField := fields[0]
			rest := fields[1:]
			comp := m.getCompute()
			frame := m.getFrameConstr()
			frame.Ctx = c.Ctx
			frame.Tag = c.Tag
			frame.Fields = rest
			frame.ResolvedFields = resolvedFields
			frame.Env = c.Env
			comp.Ctx = frame
			comp.Env = c.Env
			comp.Term = firstField
			m.putFrameConstr(c)
			state = comp
		}
	case *FrameCases[T]:
		// Pattern match on constructor or constant values
		state, err = m.caseEvaluate(c.Env, c.Branches, c.Ctx, value)
		m.putFrameCases(c)
		if err != nil {
			return nil, err
		}
	case *NoFrame:
		return nil, &InternalError{
			Code:    ErrCodeInternalError,
			Message: "returnCompute reached NoFrame; Run should finalize directly",
		}
	default:
		panic(fmt.Sprintf("unknown context %v", context))
	}

	if state == nil {
		return nil, &InternalError{
			Code:    ErrCodeInternalError,
			Message: "returnCompute: state is nil",
		}
	}

	return state, nil
}

// forceEvaluate handles forcing of delayed computations and builtin applications.
// Force is used to trigger evaluation of suspended computations created by Delay.
//
// For Delay values: resumes evaluation in the captured environment
// For Builtin values: applies forces to builtin functions (for polymorphism)
func (m *Machine[T]) forceEvaluate(
	context MachineContext[T],
	value Value[T],
) (MachineState[T], error) {
	if value == nil {
		return nil, internalError("force evaluated nil value")
	}

	var state MachineState[T]
	var err error

	switch v := value.(type) {
	case *Delay[T]:
		// Force a delayed computation: evaluate body in captured environment
		comp := m.getCompute()
		comp.Ctx = context
		comp.Env = v.Env
		comp.Term = v.AST.Term
		state = comp
	case *Builtin[T]:
		// Force a builtin function application
		if v.NeedsForce() {
			var resolved Value[T]
			nextForces := v.Forces + 1
			if v.Func.ForceCount() == nextForces && m.builtinArity(v.Func) == v.ArgCount {
				// Builtin has all arguments, evaluate it
				var err error

				resolved, err = m.evalBuiltinAppReady(
					v.Func,
					nextForces,
					v.ArgCount,
					v.Args,
				)
				if err != nil {
					return nil, err
				}
			} else {
				// Still needs more arguments/forces
				resolved = m.allocBuiltin(v.Func, nextForces, v.ArgCount, v.Args)
			}

			state, err = m.returnValueState(context, resolved)
			if err != nil {
				return nil, err
			}
		} else {
			return nil, &TypeError{Code: ErrCodeBuiltinForceExpected, Message: "BuiltinTermArgumentExpected"}
		}
	default:
		return nil, &TypeError{Code: ErrCodeNonPolymorphic, Message: "NonPolymorphicInstantiation"}
	}

	return state, nil
}

// applyEvaluate handles function application in the CEK machine.
// It takes a function value and an argument value, and applies the function.
//
// For Lambda values: extends the captured environment with the argument
// For Builtin values: applies the argument to the builtin function
func (m *Machine[T]) applyEvaluate(
	context MachineContext[T],
	function Value[T],
	arg Value[T],
) (MachineState[T], error) {
	if function == nil {
		return nil, internalError("apply evaluated nil function")
	}
	if arg == nil {
		return nil, internalError("apply evaluated nil argument")
	}

	var state MachineState[T]
	var err error

	switch f := function.(type) {
	case *Lambda[T]:
		// Apply lambda: extend environment and evaluate body
		env := m.extendEnv(f.Env, arg)

		comp := m.getCompute()
		comp.Ctx = context
		comp.Env = env
		comp.Term = f.AST.Body
		state = comp
	case *Builtin[T]:
		// Apply builtin function
		if !f.NeedsForce() && f.ArgCount < m.builtinArity(f.Func) {
			var resolved Value[T]
			nextArgCount := f.ArgCount + 1
			if m.builtinArity(f.Func) == nextArgCount && f.Func.ForceCount() == f.Forces {
				// Builtin has all arguments, evaluate it
				var err error

				resolved, err = m.evalBuiltinAppWithArg(
					f.Func,
					f.Forces,
					nextArgCount,
					f.Args,
					arg,
				)
				if err != nil {
					return nil, err
				}
			} else {
				// Still needs more arguments
				resolved = m.allocBuiltin(
					f.Func,
					f.Forces,
					nextArgCount,
					m.extendBuiltinArgs(f.Args, arg),
				)
			}

			state, err = m.returnValueState(context, resolved)
			if err != nil {
				return nil, err
			}
		} else {
			return nil, &TypeError{Code: ErrCodeUnexpectedBuiltinArg, Message: "UnexpectedBuiltinTermArgument"}
		}
	default:
		return nil, &TypeError{Code: ErrCodeNonFunctionalApp, Message: "NonFunctionalApplication"}
	}

	return state, nil
}

func (m *Machine[T]) transferArgStack(
	fields []Value[T],
	ctx MachineContext[T],
) MachineContext[T] {
	c := ctx

	for arg := len(fields) - 1; arg >= 0; arg-- {
		frame := m.getFrameAwaitFunValue()
		frame.Ctx = c
		frame.Value = fields[arg]
		c = frame
	}

	return c
}

// dischargeValue converts a runtime Value back to a syntax Term.
// This is the inverse operation of evaluation - it takes computed values
// and reconstructs the equivalent Plutus terms that would produce them.
//
// The process handles different value types:
// - Constants: directly wrap in Constant term
// - Builtins: reconstruct force/apply chains for partial applications
// - Delays: create Delay term with environment-discharged body
// - Lambdas: create Lambda term with environment-discharged body
// - Constructors: recursively discharge all fields
//
// This function is crucial for producing the final result when evaluation
// reaches the Done state, ensuring the output is a valid Plutus term.
// maxDischargeDepth bounds the recursion depth of result discharge. Discharge
// runs after the budgeted evaluation loop and walks the (attacker-influenced)
// result value/term graph recursively, so without this bound a program that
// evaluates within budget but produces a deeply nested residual could overflow
// the Go stack (a fatal, unrecoverable crash). No realistic script returns a
// term anywhere near this deep.
const maxDischargeDepth = 100_000

// maxDischargeWork caps the result nodes and child slots processed during
// discharge, independently of evaluation budget.
const maxDischargeWork = 1_000_000

// maxDischargeScalarBytes bounds scalar storage copied into an independently
// owned result. It is deliberately separate from the structural node limit:
// repeated references to one caller-owned scalar are distinct result copies.
const maxDischargeScalarBytes int64 = 64 << 20

type dischargeWorkBudget struct {
	remaining   int
	scalarBytes int64
}

func (b *dischargeWorkBudget) consume(work int) error {
	if b == nil {
		return nil
	}
	if work < 0 || work > b.remaining {
		return dischargeWorkLimitError()
	}
	b.remaining -= work
	return nil
}

func (b *dischargeWorkBudget) consumeScalarBytes(size int64) error {
	if b == nil {
		return nil
	}
	if size < 0 || size > maxDischargeScalarBytes-b.scalarBytes {
		return dischargeWorkLimitError()
	}
	b.scalarBytes += size
	return nil
}

func dischargeWorkLimitError() *BudgetError {
	return &BudgetError{
		Code:    ErrCodeResultTooLarge,
		Message: "result term too large to discharge",
	}
}

func dischargeDepthLimitError() *BudgetError {
	return &BudgetError{
		Code:    ErrCodeResultTooLarge,
		Message: "result term nesting too deep to discharge",
	}
}

func dischargeValue[T syn.Eval](value Value[T]) (syn.Term[T], error) {
	return dischargeValueContext[T](context.Background(), false, value)
}

func dischargeValueContext[T syn.Eval](
	ctx context.Context,
	checkCancellation bool,
	value Value[T],
) (syn.Term[T], error) {
	budget := dischargeWorkBudget{remaining: maxDischargeWork}
	return dischargeValueDepth[T](ctx, checkCancellation, value, &budget, 0)
}

func dischargeValueDepth[T syn.Eval](
	ctx context.Context,
	checkCancellation bool,
	value Value[T],
	budget *dischargeWorkBudget,
	depth int,
) (syn.Term[T], error) {
	if checkCancellation {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if depth > maxDischargeDepth {
		return nil, dischargeDepthLimitError()
	}
	value = forceDeferred[T](flattenLazyList[T](value))
	// Pair constants are charged by their recursive materializer below.
	if _, isPair := value.(*pairValue[T]); !isPair {
		if err := budget.consume(1); err != nil {
			return nil, err
		}
	}

	switch v := value.(type) {
	case *Constant:
		return constantTermContext[T](ctx, checkCancellation, v.Constant, budget, 1, false)
	case *dataValue[T]:
		return constantTermContext[T](
			ctx,
			checkCancellation,
			&syn.Data{Inner: v.item},
			budget,
			1,
			false,
		)
	case *dataListValue[T]:
		if err := budget.consume(len(v.items)); err != nil {
			return nil, err
		}
		return constantTermContext[T](
			ctx,
			checkCancellation,
			materializeDataListConstant(v.items),
			budget,
			1+len(v.items),
			true,
		)
	case *dataMapValue[T]:
		if err := budget.consume(len(v.items)); err != nil {
			return nil, err
		}
		return constantTermContext[T](
			ctx,
			checkCancellation,
			materializeDataMapConstant(v.items),
			budget,
			1+len(v.items),
			true,
		)
	case *pairValue[T]:
		remainingBeforeMaterialize := budget.remaining
		constant, ok, err := materializeConstantValueShared[T](
			v,
			depth,
			maxDischargeDepth,
			budget,
			nil,
		)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &InternalError{
				Code:    ErrCodeInternalError,
				Message: fmt.Sprintf("cannot discharge non-constant pair value: %T", v),
			}
		}
		return constantTermContext[T](
			ctx,
			checkCancellation,
			constant,
			budget,
			remainingBeforeMaterialize-budget.remaining,
			true,
		)
	case *Builtin[T]:
		// Reconstruct the term that represents this builtin application
		var forcedTerm syn.Term[T]

		forcedTerm = &syn.Builtin{
			DefaultFunction: v.Func,
		}

		// Add forces for polymorphic instantiation
		for range uint(v.Forces) {
			if err := budget.consume(1); err != nil {
				return nil, err
			}
			forcedTerm = &syn.Force[T]{
				Term: forcedTerm,
			}
		}

		// Add applications for each argument
		for arg := range v.Args.Iter() {
			if err := budget.consume(1); err != nil {
				return nil, err
			}
			discharged, err := dischargeValueDepth[T](
				ctx,
				checkCancellation,
				arg,
				budget,
				depth+1,
			)
			if err != nil {
				return nil, err
			}
			forcedTerm = &syn.Apply[T]{
				Function: forcedTerm,
				Argument: discharged,
			}
		}

		return forcedTerm, nil
	case *Delay[T]:
		// Discharge delayed computation with environment
		body, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			0,
			v.Env,
			v.AST.Term,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Delay[T]{Term: body}, nil

	case *Lambda[T]:
		// Discharge lambda with environment (lamCnt=1 to account for parameter)
		body, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			1,
			v.Env,
			v.AST.Body,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Lambda[T]{
			ParameterName: v.AST.ParameterName,
			Body:          body,
		}, nil

	case *Constr[T]:
		// Recursively discharge all constructor fields
		if err := budget.consume(len(v.Fields)); err != nil {
			return nil, err
		}
		fields := make([]syn.Term[T], len(v.Fields))

		for i, f := range v.Fields {
			discharged, err := dischargeValueDepth[T](
				ctx,
				checkCancellation,
				f,
				budget,
				depth+1,
			)
			if err != nil {
				return nil, err
			}
			fields[i] = discharged
		}

		return &syn.Constr[T]{
			Tag:    v.Tag,
			Fields: fields,
		}, nil
	}

	return nil, &InternalError{
		Code: ErrCodeInternalError,
		Message: fmt.Sprintf(
			"unsupported value kind in dischargeValue: %T",
			value,
		),
	}
}

// withEnv discharges a term while substituting values from an environment.
// This implements lexical scoping by replacing free variables with their
// bound values from the evaluation environment.
//
// Parameters:
// - lamCnt: number of lambda binders we've traversed (for de Bruijn indexing)
// - env: environment containing variable bindings
// - term: the term to discharge
//
// The function handles variable lookup with proper de Bruijn index adjustment,
// recursively processing complex terms while maintaining environment bindings.
func withEnv[T syn.Eval](
	ctx context.Context,
	checkCancellation bool,
	budget *dischargeWorkBudget,
	lamCnt int,
	env *Env[T],
	term syn.Term[T],
	depth int,
) (syn.Term[T], error) {
	if checkCancellation {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if depth > maxDischargeDepth {
		return nil, dischargeDepthLimitError()
	}
	if err := budget.consume(1); err != nil {
		return nil, err
	}

	switch t := term.(type) {
	case *syn.Var[T]:
		// Variable resolution with de Bruijn index adjustment
		if lamCnt >= t.Name.LookupIndex() {
			// Variable is bound by a lambda we haven't discharged yet
			return t, nil
		}
		value, ok := lookupEnv(env, t.Name.LookupIndex()-lamCnt)
		if ok {
			// Variable found in environment, discharge its value
			return dischargeValueDepth[T](
				ctx,
				checkCancellation,
				value,
				budget,
				depth+1,
			)
		}
		// Free variable (shouldn't happen in well-formed terms)
		return t, nil

	case *syn.Lambda[T]:
		// Lambda: increase lambda count for body processing
		body, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			lamCnt+1,
			env,
			t.Body,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Lambda[T]{
			ParameterName: t.ParameterName,
			Body:          body,
		}, nil

	case *syn.Apply[T]:
		// Application: process both function and argument
		fn, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			lamCnt,
			env,
			t.Function,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		arg, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			lamCnt,
			env,
			t.Argument,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Apply[T]{
			Function: fn,
			Argument: arg,
		}, nil

	case *syn.Delay[T]:
		// Delay: process delayed term
		inner, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			lamCnt,
			env,
			t.Term,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Delay[T]{Term: inner}, nil

	case *syn.Force[T]:
		// Force: process term to be forced
		inner, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			lamCnt,
			env,
			t.Term,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Force[T]{Term: inner}, nil

	case *syn.Constr[T]:
		// Constructor: recursively process all fields
		if err := budget.consume(len(t.Fields)); err != nil {
			return nil, err
		}
		fields := make([]syn.Term[T], len(t.Fields))
		for i, f := range t.Fields {
			d, err := withEnv(
				ctx,
				checkCancellation,
				budget,
				lamCnt,
				env,
				f,
				depth+1,
			)
			if err != nil {
				return nil, err
			}
			fields[i] = d
		}
		return &syn.Constr[T]{
			Tag:    t.Tag,
			Fields: fields,
		}, nil

	case *syn.Case[T]:
		// Case expression: process scrutinee and all branches
		if err := budget.consume(len(t.Branches)); err != nil {
			return nil, err
		}
		branches := make([]syn.Term[T], len(t.Branches))
		for i, b := range t.Branches {
			d, err := withEnv(
				ctx,
				checkCancellation,
				budget,
				lamCnt,
				env,
				b,
				depth+1,
			)
			if err != nil {
				return nil, err
			}
			branches[i] = d
		}
		constr, err := withEnv(
			ctx,
			checkCancellation,
			budget,
			lamCnt,
			env,
			t.Constr,
			depth+1,
		)
		if err != nil {
			return nil, err
		}
		return &syn.Case[T]{
			Constr:   constr,
			Branches: branches,
		}, nil

	default:
		// Constants, builtins, errors: no environment processing needed
		return t, nil
	}
}

// stepBatchFits reports whether slippage steps of the costliest kind cost at
// most math.MaxInt64 in both CPU and memory.
func stepBatchFits(stepCosts [9]ExBudget, slippage uint32) bool {
	limit := math.MaxInt64 / int64(slippage)
	for _, c := range stepCosts {
		if c.Cpu < 0 || c.Mem < 0 || c.Cpu > limit || c.Mem > limit {
			return false
		}
	}
	return true
}

// stepAndMaybeSpend counts one machine step and, once slippage steps are
// pending, charges them (the reference's stepAndMaybeSpend). Only the batched
// loop (runStack) uses it.
func (m *Machine[T]) stepAndMaybeSpend(step StepKind) error {
	if m.metrics != nil {
		m.metrics.Steps[step]++
	}

	m.unbudgetedSteps[step] += 1
	m.unbudgetedTotal += 1

	if m.unbudgetedTotal >= m.slippage {
		if err := m.spendUnbudgetedSteps(); err != nil {
			return err
		}
	}

	return nil
}

// countStep is stepAndMaybeSpend for the De Bruijn loops, which never run
// with metrics: it counts one machine step and reports whether fewer than
// slippage steps are pending. When it returns false the caller must charge
// the pending steps with spendUnbudgetedSteps.
func (m *Machine[T]) countStep(step StepKind) bool {
	m.unbudgetedSteps[step]++
	m.unbudgetedTotal++
	return m.unbudgetedTotal < m.slippage
}

// spendUnbudgetedSteps charges the pending steps the way the reference's
// spendAccumulatedBudget does: one charge of count*cost per step kind, in
// StepKind order, failing at the first charge that overdraws the budget.
func (m *Machine[T]) spendUnbudgetedSteps() error {
	if m.stepBatchFits && !DebugBudget {
		// Step costs are not negative, so when the whole batch fits the budget
		// every charge in the ordered loop below fits too, and the loop
		// would only subtract the same total. stepBatchFits guarantees the
		// total cannot overflow, so it is summed without saturation.
		var total ExBudget
		for i, n := range m.unbudgetedSteps {
			total.Cpu += int64(n) * m.stepCosts[i].Cpu
			total.Mem += int64(n) * m.stepCosts[i].Mem
		}
		if total.Cpu <= m.ExBudget.Cpu && total.Mem <= m.ExBudget.Mem {
			m.ExBudget.Cpu -= total.Cpu
			m.ExBudget.Mem -= total.Mem
			m.unbudgetedSteps = [len(m.unbudgetedSteps)]uint32{}
			m.unbudgetedTotal = 0
			return nil
		}
	}
	for i := range uint8(len(m.unbudgetedSteps)) {
		unspentStepBudget := m.stepCosts[StepKind(i)]

		unspentStepBudget.occurrences(m.unbudgetedSteps[i])

		if err := m.spendBudget(unspentStepBudget); err != nil {
			return err
		}

		m.unbudgetedSteps[i] = 0
	}

	m.unbudgetedTotal = 0

	return nil
}

func (m *Machine[T]) spendBudget(exBudget ExBudget) error {
	if DebugBudget {
		log.Printf(
			"[PLUTIGO-BUDGET] Spending mem=%d cpu=%d, before: mem=%d cpu=%d",
			exBudget.Mem,
			exBudget.Cpu,
			m.ExBudget.Mem,
			m.ExBudget.Cpu,
		)
	}

	if exBudget.Mem < 0 || exBudget.Cpu < 0 {
		return m.budgetError(exBudget, "invalid negative budget cost")
	}

	if exBudget.Mem > m.ExBudget.Mem || exBudget.Cpu > m.ExBudget.Cpu {
		return m.overdrawBudget(exBudget)
	}

	m.ExBudget.Mem -= exBudget.Mem
	m.ExBudget.Cpu -= exBudget.Cpu

	return nil
}

// overdrawBudget fails a charge that leaves the CPU or memory budget
// negative. Like the reference's restricting budget mode it deducts the
// charge before failing (in saturating arithmetic, like the reference's
// SatInt): the remaining budget after an out-of-budget failure includes the
// charge that overdrew it, which is what the ledger reports. It is kept out
// of line so that spendBudget's success path stays small.
//
//go:noinline
func (m *Machine[T]) overdrawBudget(exBudget ExBudget) error {
	before := m.ExBudget
	m.ExBudget.Mem = satSub(before.Mem, exBudget.Mem)
	m.ExBudget.Cpu = satSub(before.Cpu, exBudget.Cpu)
	return &BudgetError{
		Code:      ErrCodeBudgetExhausted,
		Requested: exBudget,
		Available: before,
		Message:   "out of budget",
	}
}

func (m *Machine[T]) budgetCostOverflowError(exBudget ExBudget) error {
	return m.budgetError(exBudget, "budget cost overflow")
}

func (m *Machine[T]) budgetError(exBudget ExBudget, message string) error {
	return &BudgetError{
		Code:      ErrCodeBudgetExhausted,
		Requested: exBudget,
		Available: m.ExBudget,
		Message:   message,
	}
}
