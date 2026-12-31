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

package syn

import (
	"errors"
	"fmt"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/lang"
)

// ProgramContext identifies the ledger language and protocol version against
// which a UPLC program is to be decoded and validated.
//
// The program header is a Plutus Core language version. It is not a ledger
// language identifier: the ledger language is selected by the caller.
type ProgramContext struct {
	LedgerLanguage lang.LanguageVersion
	ProtocolMajor  uint
	// CIP0206Prototype is a prototype opt-in for CIP-0206: it admits
	// verifyMlDsaSignature and verifySlhDsaSignature in PlutusV3 and PlutusV4
	// programs at any protocol version. No Cardano ledger defines these
	// builtins; enable it only on an experimental network whose every node
	// does, and set cek.EvalContext.CIP0206Prototype to the same value.
	CIP0206Prototype bool
}

var (
	uplcVersion100 = lang.LanguageVersion{1, 0, 0}
	uplcVersion110 = lang.LanguageVersion{1, 1, 0}
	uplcVersion120 = lang.LanguageVersion{1, 2, 0}
	errValueData   = errors.New("Value is not a PlutusData constructor")
	errCyclicPair  = errors.New("constant contains a cyclic pair")
)

// maxScriptConstrFields is maxConstrFields in plutus-ledger-api's
// PlutusLedgerApi.Common.Versions: scriptCBORDecoder rejects a constr with
// more fields at every protocol version.
const maxScriptConstrFields = 1024

// maxScriptConstantTypeTags bounds the number of 4-bit type tags a constant's
// type encodes to. It is maxHeaderSize in plutus-ledger-api's
// PlutusLedgerApi.Common.Versions, which scriptCBORDecoder applies to
// defaultUniSize at every protocol version.
const maxScriptConstantTypeTags = 32

func constantTypeSizeError(size int) error {
	return fmt.Errorf(
		"constant type of size %d exceeds the maximum type header size of %d",
		size,
		maxScriptConstantTypeTags,
	)
}

// constantTypeSize counts the type tags a constant type encodes to, mirroring
// defaultUniSize in PlutusCore.Default.Universe: a type application costs one
// tag plus its operands, and every other type costs one. A list or array is
// one application over its proto type, a pair is two. The traversal is
// iterative because the decoder admits types nested far deeper than the Go
// stack tolerates.
func constantTypeSize(typ Typ) int {
	size := 0
	var stack [8]Typ
	pending := append(stack[:0], typ)
	for len(pending) > 0 {
		last := len(pending) - 1
		current := pending[last]
		pending = pending[:last]
		switch t := current.(type) {
		case *TList:
			size += 2
			pending = append(pending, t.Typ)
		case *TArray:
			size += 2
			pending = append(pending, t.Typ)
		case *TPair:
			size += 3
			pending = append(pending, t.First, t.Second)
		default:
			size++
		}
	}
	return size
}

// constantSize is constantTypeSize(con.Typ()) without building the outer
// composite type, which Typ() allocates afresh for every list, array and pair
// constant.
func constantSize(con IConstant) int {
	switch c := con.(type) {
	case *ProtoList:
		return 2 + constantTypeSize(c.LTyp)
	case *ProtoArray:
		return 2 + constantTypeSize(c.ATyp)
	case *ProtoPair:
		return 3 + constantTypeSize(c.FstType) + constantTypeSize(c.SndType)
	default:
		return constantTypeSize(con.Typ())
	}
}

// contextChecks are the per-node checks [ValidateProgram] applies for a
// ledger context to constants and builtins. The De Bruijn decoder applies the
// same checks while decoding a program for a context, so that decoding and
// validating it takes one pass.
type contextChecks struct {
	plutusVersion builtin.PlutusVersion
	protocolMajor uint
	cip0206       bool
	// valueDataItems counts constant list and array items across the program,
	// as the decoder does.
	valueDataItems int
}

func newContextChecks(context ProgramContext) (contextChecks, error) {
	plutusVersion, err := plutusVersionForLedgerLanguage(context.LedgerLanguage)
	if err != nil {
		return contextChecks{}, err
	}
	return contextChecks{
		plutusVersion: plutusVersion,
		protocolMajor: context.ProtocolMajor,
		cip0206:       context.CIP0206Prototype,
	}, nil
}

// constant checks a constant term's value against the context.
func (c *contextChecks) constant(con IConstant) error {
	if isCompositeConstant(con) {
		if err := validateNoValueData(con, &c.valueDataItems); err != nil {
			return err
		}
	}
	if con != nil {
		if size := constantSize(con); size > maxScriptConstantTypeTags {
			return constantTypeSizeError(size)
		}
	}
	return nil
}

// builtin checks that fn is a valid builtin available in the context.
func (c *contextChecks) builtin(fn builtin.DefaultFunction) error {
	if fn > builtin.MaxDefaultFunction {
		return fmt.Errorf("builtin tag %d is invalid", fn)
	}
	optedIn := c.cip0206 && fn.IsCIP0206PrototypeBuiltin(c.plutusVersion)
	if !optedIn && !fn.IsAvailableInWithProto(c.plutusVersion, c.protocolMajor) {
		return fmt.Errorf(
			"builtin %s is not available in Plutus V%d at protocol version %d",
			fn.String(),
			c.plutusVersion,
			c.protocolMajor,
		)
	}
	return nil
}

// ValidateProgram is a phase-1, decode-time well-formedness check: language
// introduction, builtin availability, and structural bounds such as
// constructor arity. It applies uniformly to witness scripts and to a
// transaction's own newly-created reference-script outputs, since real
// cardano-ledger applies the same decode-time gate to both. It does not check
// whether the program's UPLC term version is legal to *execute* for its
// ledger language at the current protocol version -- that is a phase-2,
// execution-time check; see [ValidateTermVersionForExecution]. Validation
// walks every term, including branches which evaluation might not reach.
func ValidateProgram[T any](program *Program[T], context ProgramContext) error {
	if program == nil {
		return errors.New("program is required")
	}
	if err := validateLedgerLanguageAvailability(context); err != nil {
		return err
	}

	checks, err := newContextChecks(context)
	if err != nil {
		return err
	}

	// The worklist starts on the stack; it holds pending siblings along one
	// path, so ledger scripts rarely outgrow it.
	var stack [128]Term[T]
	terms := append(stack[:0], program.Term)
	for len(terms) > 0 {
		last := len(terms) - 1
		term := terms[last]
		terms = terms[:last]
		if isNilTerm[T](term) {
			return errors.New("program contains a nil term")
		}

		switch t := term.(type) {
		case *Var[T], *Error:
			// No version-dependent validation is needed for these terms.
		case *Constant:
			if err := checks.constant(t.Con); err != nil {
				return err
			}
		case *Delay[T]:
			terms = append(terms, t.Term)
		case *Force[T]:
			terms = append(terms, t.Term)
		case *Lambda[T]:
			terms = append(terms, t.Body)
		case *Apply[T]:
			terms = append(terms, t.Function, t.Argument)
		case *Builtin:
			if err := checks.builtin(t.DefaultFunction); err != nil {
				return err
			}
		case *Constr[T]:
			if !supportsConstructors(program.Version) {
				return fmt.Errorf("constr is not available in UPLC version %s", formatVersion(program.Version))
			}
			if len(t.Fields) > maxScriptConstrFields {
				return fmt.Errorf(
					"constr with %d fields exceeds the maximum of %d",
					len(t.Fields),
					maxScriptConstrFields,
				)
			}
			terms = append(terms, t.Fields...)
		case *Case[T]:
			if !supportsConstructors(program.Version) {
				return fmt.Errorf("case is not available in UPLC version %s", formatVersion(program.Version))
			}
			terms = append(terms, t.Constr)
			terms = append(terms, t.Branches...)
		default:
			return fmt.Errorf("unsupported term type %T", term)
		}
	}
	return nil
}

func validateNoValueData(con IConstant, items *int) error {
	found, err := constantHasValueData(con, items)
	if err != nil {
		return err
	}
	if found {
		return errValueData
	}
	return nil
}

// valueDataFrame is one level of the constantHasValueData walk: the
// remaining elements of a single constant, a constant list or array, a
// PlutusData list or constructor, or a PlutusData map.
type valueDataFrame struct {
	constant  IConstant
	constants []IConstant
	items     []data.PlutusData
	pairs     [][2]data.PlutusData
	leavePair *ProtoPair
}

// activePairPath keeps ordinary validation allocation-free and spills deep
// caller-built pair graphs into a set for constant-time cycle checks.
type activePairPath struct {
	inline   [16]*ProtoPair
	count    int
	overflow map[*ProtoPair]struct{}
}

func (p *activePairPath) enter(pair *ProtoPair) bool {
	if p.overflow != nil {
		if _, ok := p.overflow[pair]; ok {
			return false
		}
		p.overflow[pair] = struct{}{}
		return true
	}
	for _, active := range p.inline[:p.count] {
		if active == pair {
			return false
		}
	}
	if p.count < len(p.inline) {
		p.inline[p.count] = pair
		p.count++
		return true
	}
	p.overflow = make(map[*ProtoPair]struct{}, p.count+1)
	for _, active := range p.inline {
		p.overflow[active] = struct{}{}
	}
	p.overflow[pair] = struct{}{}
	return true
}

func (p *activePairPath) leave(pair *ProtoPair) {
	if p.overflow != nil {
		delete(p.overflow, pair)
		return
	}
	p.count--
	p.inline[p.count] = nil
}

// isCompositeConstant reports whether con is data or a container that can
// hold other constants, in pointer or value form.
func isCompositeConstant(con IConstant) bool {
	switch con.(type) {
	case *Data, Data, *ProtoList, ProtoList, *ProtoArray, ProtoArray,
		*ProtoPair, ProtoPair:
		return true
	default:
		return false
	}
}

// constantHasValueData reports whether any PlutusData within con, at any
// depth, is a Value. It walks the constant's actual contents rather than its
// declared type, and accepts constants and data in pointer or value form, so
// a caller-constructed constant cannot hide a Value behind a type that
// claims to hold no data.
//
// Work is charged as the decoders charge it, so every program they accept
// still validates: each constant list or array item is counted in *items
// against maxProgramNodes across the program (pair fields and units are not
// counted, as they occupy no FLAT bits of their own). PlutusData is not
// limited, as the reference does not limit it: a data constant larger than
// maxProgramNodes nodes need only be a tree (data.CheckTree), which every
// decoded one is. Collections are stepped through in place,
// so the frame stack grows with nesting depth rather than width, and it
// starts on the stack like ValidateProgram's term worklist.
//
// The FLAT decoders share one value instance among all occurrences of a
// zero-width pair type (see [decoder.zeroWidth]), so a list of N such items
// is N references to one tree. To keep this walk linear in the decoded
// input rather than N times the tree size, a pair whose declared component
// types are both unit or pair is walked only the first time its pointer is
// seen. Skipping a repeat is always sound: constants are immutable, and the
// first walk either found a Value, ending the search, or found none.
func constantHasValueData(con IConstant, items *int) (bool, error) {
	var frameStack [16]valueDataFrame
	frames := append(frameStack[:0], valueDataFrame{constant: con})
	dataNodes := 0
	var dataRoot data.PlutusData
	var seenPairs map[*ProtoPair]struct{}
	var activePairs activePairPath
	for len(frames) > 0 {
		frame := &frames[len(frames)-1]
		if frame.leavePair != nil {
			activePairs.leave(frame.leavePair)
			frames = frames[:len(frames)-1]
			continue
		}
		var (
			constant IConstant
			item     data.PlutusData
		)
		switch {
		case frame.constant != nil:
			constant = frame.constant
			frame.constant = nil
		case len(frame.constants) > 0:
			constant = frame.constants[0]
			frame.constants = frame.constants[1:]
		case len(frame.items) > 0:
			item = frame.items[0]
			frame.items = frame.items[1:]
		case len(frame.pairs) > 0:
			pair := &frame.pairs[0]
			frame.pairs = frame.pairs[1:]
			frames = append(frames, valueDataFrame{items: pair[:]})
			continue
		default:
			frames = frames[:len(frames)-1]
			continue
		}

		if constant != nil {
			var collection []IConstant
			switch k := constant.(type) {
			case *Data:
				if k != nil {
					item, dataRoot, dataNodes = k.Inner, k.Inner, 0
				}
			case Data:
				item, dataRoot, dataNodes = k.Inner, k.Inner, 0
			case *ProtoList:
				if k != nil {
					collection = k.List()
				}
			case ProtoList:
				collection = k.List()
			case *ProtoArray:
				if k != nil {
					collection = k.Array
				}
			case ProtoArray:
				collection = k.Array
			case *ProtoPair:
				if k == nil {
					continue
				}
				if !activePairs.enter(k) {
					return false, errCyclicPair
				}
				if maybeZeroWidthPair(k) && !firstVisit(&seenPairs, k) {
					activePairs.leave(k)
					continue
				}
				frames = append(
					frames,
					valueDataFrame{leavePair: k},
					valueDataFrame{constant: k.Second},
					valueDataFrame{constant: k.First},
				)
			case ProtoPair:
				frames = append(
					frames,
					valueDataFrame{constant: k.Second},
					valueDataFrame{constant: k.First},
				)
			}
			if len(collection) > 0 {
				*items += len(collection)
				if *items > maxProgramNodes {
					return false, errors.New("program has too many nodes")
				}
				frames = append(frames, valueDataFrame{constants: collection})
			}
		}
		if item == nil {
			continue
		}

		// A data constant has no node limit (the reference has none, and
		// a decoded one has at most one node per input byte), but a value
		// built by hand could share or cycle children and make this walk
		// unbounded; past maxProgramNodes it must prove to be a tree.
		dataNodes++
		if dataNodes == maxProgramNodes+1 {
			if err := data.CheckTree(dataRoot); err != nil {
				return false, fmt.Errorf("program data constant: %w", err)
			}
		}
		switch d := item.(type) {
		case *data.Value, data.Value:
			return true, nil
		case *data.Constr:
			if d != nil {
				frames = append(frames, valueDataFrame{items: d.Fields()})
			}
		case data.Constr:
			frames = append(frames, valueDataFrame{items: d.Fields()})
		case *data.List:
			if d != nil {
				frames = append(frames, valueDataFrame{items: d.Items()})
			}
		case data.List:
			frames = append(frames, valueDataFrame{items: d.Items()})
		case *data.Map:
			if d != nil {
				frames = append(frames, valueDataFrame{pairs: d.Pairs()})
			}
		case data.Map:
			frames = append(frames, valueDataFrame{pairs: d.Pairs()})
		}
	}
	return false, nil
}

// maybeZeroWidthPair reports whether both declared component types of p are
// unit or pair, the shape of every pair the decoders share between
// occurrences. It is a constant-time filter that keeps the seen-pair set of
// constantHasValueData empty for ordinary constants.
func maybeZeroWidthPair(p *ProtoPair) bool {
	return isUnitOrPairType(p.FstType) && isUnitOrPairType(p.SndType)
}

// firstVisit adds p to *seen, allocating the set on first use, and reports
// whether p was not already in it.
func firstVisit(seen *map[*ProtoPair]struct{}, p *ProtoPair) bool {
	if _, ok := (*seen)[p]; ok {
		return false
	}
	if *seen == nil {
		*seen = make(map[*ProtoPair]struct{})
	}
	(*seen)[p] = struct{}{}
	return true
}

func isUnitOrPairType(t Typ) bool {
	switch t.(type) {
	case *TUnit, *TPair:
		return true
	default:
		return false
	}
}

// DecodeWithContext decodes and validates a FLAT-encoded UPLC program before
// returning it. Ledger-language availability is checked immediately after the
// program header is read; terms are then checked exhaustively before the
// program is returned. The program's own UPLC term version is not checked
// here; see [ValidateTermVersionForExecution].
func DecodeWithContext[T Binder](
	bytes []byte,
	context ProgramContext,
) (*Program[T], error) {
	program, err := decodeWithContext[T](bytes, context)
	if err != nil {
		return nil, err
	}
	if _, ok := any(program).(*Program[DeBruijn]); ok {
		// The De Bruijn decoder applies ValidateProgram's checks while
		// decoding for a context.
		return program, nil
	}
	if err := ValidateProgram(program, context); err != nil {
		return nil, err
	}
	return program, nil
}

// ParseWithContext parses and validates a textual UPLC program against the
// selected ledger language and protocol version.
func ParseWithContext(
	input string,
	context ProgramContext,
) (*Program[Name], error) {
	p := NewParser(input)
	p.maxConstrFields = maxScriptConstrFields
	p.strictValues = true
	program, err := p.ParseProgram()
	if err != nil {
		return nil, err
	}
	if err := ValidateProgram(program, context); err != nil {
		return nil, err
	}
	return program, nil
}

// DecodeDeBruijnWithContext is the De Bruijn-specialized form of
// [DecodeWithContext].
func DecodeDeBruijnWithContext(
	bytes []byte,
	context ProgramContext,
) (*Program[DeBruijn], error) {
	return DecodeWithContext[DeBruijn](bytes, context)
}

// DecodeInfo describes a program decoded by [DecodeDeBruijnWithContextInfo]:
// what a walk of its term would find, gathered while decoding.
type DecodeInfo struct {
	// Terms is the number of term nodes in the program.
	Terms int
	// MaxDepth is the deepest term nesting, the root term being at depth 0.
	MaxDepth int
	// Constants holds every constant term of the program.
	Constants []*Constant
	// ScopeError, when not nil, is a De Bruijn variable that is not bound
	// by an enclosing lambda, checked in the scope mode the decode used.
	ScopeError *DeBruijnScopeError
	// RetainedBytes is the storage the program keeps alive: the decode
	// arenas holding its nodes and constants, and what the decoder allocated
	// for it outside them. Allocator rounding is not included.
	RetainedBytes int64
}

// DecodeDeBruijnWithContextInfo decodes and validates a program like
// [DecodeDeBruijnWithContext], also checking its De Bruijn variable scopes in
// the Full mode when fullScopeCheck is set and otherwise in the mode that
// leaves constr and case subterms unchecked. An out-of-scope variable does not
// fail the decode; it is reported in the returned [DecodeInfo].
//
// The returned term is read-only: its builtin and error nodes, and its
// variable nodes with a De Bruijn index below 1024, are shared by every
// occurrence, in this program and in others decoded this way, so modifying
// one would change them all. A variable with a larger index gets its own node
// at each occurrence.
func DecodeDeBruijnWithContextInfo(
	bytes []byte,
	context ProgramContext,
	fullScopeCheck bool,
) (*Program[DeBruijn], *DecodeInfo, error) {
	d := newDecoder(bytes)
	d.strictValues = true
	d.checkScope = true
	d.fullScopeCheck = fullScopeCheck
	d.shareLeaves = true
	arena := newTermArena[DeBruijn]()
	consts := &constantArena{}
	program, err := decodeDeBruijnProgram(d, arena, consts, &context)
	if err != nil {
		return nil, nil, err
	}
	return program, &DecodeInfo{
		RetainedBytes: arena.capacityBytes() + consts.capacityBytes() +
			d.heapBytes,
		Terms:      arena.terms() + d.sharedLeaves,
		MaxDepth:   d.maxDepth,
		Constants:  arena.constantTerms(),
		ScopeError: d.scopeError,
	}, nil
}

// DecodeDeBruijnForExecution decodes a FLAT-encoded UPLC program that is
// about to be run through the CEK machine: [DecodeDeBruijnWithContext]
// followed by [ValidateTermVersionForExecution]. Both steps are required
// before evaluation, and only the first is correct for a program that is
// merely being checked for well-formedness, so the two phases stay
// separately callable; this entry point is the one a caller that intends to
// execute should reach for.
//
// The gate cannot be applied inside the machine itself. cek.Machine.Run
// takes a term rather than a program, and ledger callers apply the script's
// arguments to that term before running it, so the program's UPLC version is
// no longer in hand. cek.NewMachine's version argument is the Plutus ledger
// language, not the program's UPLC term version, even though both are a
// [lang.LanguageVersion].
func DecodeDeBruijnForExecution(
	bytes []byte,
	context ProgramContext,
) (*Program[DeBruijn], error) {
	program, err := DecodeWithContext[DeBruijn](bytes, context)
	if err != nil {
		return nil, err
	}
	if err := ValidateTermVersionForExecution(program.Version, context); err != nil {
		return nil, err
	}
	return program, nil
}

func plutusVersionForLedgerLanguage(
	version lang.LanguageVersion,
) (builtin.PlutusVersion, error) {
	switch version {
	case lang.LanguageVersionV1:
		return builtin.PlutusV1, nil
	case lang.LanguageVersionV2:
		return builtin.PlutusV2, nil
	case lang.LanguageVersionV3:
		return builtin.PlutusV3, nil
	case lang.LanguageVersionV4:
		return builtin.PlutusV4, nil
	default:
		return 0, fmt.Errorf(
			"unsupported Plutus ledger language version %s",
			formatVersion(version),
		)
	}
}

// validateLedgerLanguageAvailability is a phase-1, decode-time well-formedness
// check: the selected Plutus ledger language must exist at the given protocol
// version. It applies uniformly to witness scripts and to a transaction's own
// newly-created reference-script outputs (real cardano-ledger's
// deserialiseScript/scriptCBORDecoder gate, applied by
// validateScriptsWellFormedTxOuts to both). It deliberately takes no UPLC term
// version: upstream plutus-ledger-api never gates the program version at
// decode/well-formedness time, only at execution time (real cardano-ledger's
// mkTermToEvaluate, reached only via
// evaluateScriptRestricting/evaluateScriptCounting), which a transaction's own
// stored-but-unexecuted reference-script output can never be. See
// [ValidateTermVersionForExecution] for that check.
func validateLedgerLanguageAvailability(context ProgramContext) error {
	plutusVersion, err := plutusVersionForLedgerLanguage(context.LedgerLanguage)
	if err != nil {
		return err
	}
	if context.ProtocolMajor == 0 {
		return errors.New("protocol major version must be positive")
	}

	introduced := map[builtin.PlutusVersion]uint{
		builtin.PlutusV1: 5,
		builtin.PlutusV2: 7,
		builtin.PlutusV3: 9,
		builtin.PlutusV4: 12,
	}
	if context.ProtocolMajor < introduced[plutusVersion] {
		return fmt.Errorf(
			"plutus ledger language V%d is not available at protocol version %d",
			plutusVersion,
			context.ProtocolMajor,
		)
	}
	return nil
}

// ValidateTermVersionForExecution checks whether a program's UPLC term
// version is legal to *execute* under the given ledger language and protocol
// version. Unlike [ValidateProgram], a decode-time structural check applied
// uniformly to witness scripts and to stored-but-unexecuted reference-script
// outputs, this check applies only immediately before a script is actually
// run through the CEK machine: a transaction cannot execute a reference
// script it is simultaneously creating, so this must never gate decoding or
// storage, only evaluation.
//
// It combines two gates that upstream plutus-ledger-api applies only at
// execution time (mkTermToEvaluate's plcVersionsAvailableIn): the UPLC
// program version must be one of {1.0.0, 1.1.0, 1.2.0} -- which decode-time
// well-formedness deliberately does not check -- and, the "van Rossem" gate,
// UPLC 1.1.0 sums-of-products are only legal for Plutus V1/V2 at protocol
// major version 11 and above. UPLC 1.2.0 is legal from the Dijkstra protocol
// major version (12) for every ledger language.
func ValidateTermVersionForExecution(
	version lang.LanguageVersion,
	context ProgramContext,
) error {
	if version != uplcVersion100 && version != uplcVersion110 &&
		version != uplcVersion120 {
		return fmt.Errorf(
			"unsupported UPLC program version %s; supported versions are 1.0.0, 1.1.0 and 1.2.0",
			formatVersion(version),
		)
	}
	if version == uplcVersion120 &&
		context.ProtocolMajor < builtin.DijkstraProtoVersion {
		return fmt.Errorf(
			"UPLC version 1.2.0 is not available at protocol version %d",
			context.ProtocolMajor,
		)
	}

	plutusVersion, err := plutusVersionForLedgerLanguage(context.LedgerLanguage)
	if err != nil {
		return err
	}
	if version == uplcVersion110 &&
		(plutusVersion == builtin.PlutusV1 || plutusVersion == builtin.PlutusV2) &&
		context.ProtocolMajor < builtin.VanRossemProtoVersion {
		return fmt.Errorf(
			"UPLC version 1.1.0 is not available for Plutus V%d at protocol version %d",
			plutusVersion,
			context.ProtocolMajor,
		)
	}
	return nil
}

// supportsConstructors reports whether a UPLC program version is at least
// 1.1.0, the version constr/case syntax was introduced in. This must be a
// lexicographic (major, then minor, then patch) comparison, not equality:
// decode-time validation no longer whitelists specific term versions, so
// versions above 1.1.0 are reachable here too. lang.LanguageVersion is a
// plain [3]uint32 array, and Go does not support ordering comparisons on
// array types directly.
func supportsConstructors(version lang.LanguageVersion) bool {
	return versionAtLeast(version, uplcVersion110)
}

// versionAtLeast reports whether version is lexicographically greater than
// or equal to other, comparing major, then minor, then patch in order.
func versionAtLeast(version, other lang.LanguageVersion) bool {
	for i := range version {
		if version[i] != other[i] {
			return version[i] > other[i]
		}
	}
	return true
}

func formatVersion(version lang.LanguageVersion) string {
	return fmt.Sprintf("%d.%d.%d", version[0], version[1], version[2])
}

func isNilTerm[T any](term Term[T]) bool {
	switch t := term.(type) {
	case *Var[T]:
		return t == nil
	case *Delay[T]:
		return t == nil
	case *Force[T]:
		return t == nil
	case *Lambda[T]:
		return t == nil
	case *Apply[T]:
		return t == nil
	case *Builtin:
		return t == nil
	case *Constr[T]:
		return t == nil
	case *Case[T]:
		return t == nil
	case *Error:
		return t == nil
	case *Constant:
		return t == nil
	default:
		return term == nil
	}
}
