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
	"fmt"
	"log"

	"github.com/blinklabs-io/plutigo/lang"
)

// EvalContext contains the cost model and semantics variant for a script evaluation.
//
// A *EvalContext is immutable after construction and safe to share and reuse
// concurrently across any number of goroutines and evaluations: NewMachine
// only reads from it (cek/machine.go), and nothing on the evaluation path --
// [Machine.Run], [Machine.RunContext], or anything they call -- ever writes
// through it. The only code that mutates a CostModel's MachineCosts or
// BuiltinCosts is their unexported update methods, and those run solely
// during construction, from costModelFromList/costModelFromMap
// (cek/cost_model.go); no reachable step of evaluation calls them.
//
// This makes it safe, and recommended, to build one EvalContext per distinct
// (LanguageVersion, ProtoVersion.Major, cost model parameter list) and cache
// it for reuse across every redeemer evaluation that shares that key, rather
// than calling [NewEvalContext] again per evaluation. ProtoVersion.Minor is
// not part of the key: [GetSemantics] switches only on Major, and EvalContext
// does not retain a ProtoVersion at all (only ProtoMajor). See
// TestEvalContextReuseIsRaceFree for a -race-covered proof of concurrent
// reuse, and TestCostModelConstructionIsolation for the concurrent
// *construction* isolation this guarantee builds on.
type EvalContext struct {
	CostModel        CostModel
	SemanticsVariant SemanticsVariant
	Language         lang.LanguageVersion
	ProtoMajor       uint
	// CIP0206Prototype is a prototype opt-in for CIP-0206: machines built from
	// this context run verifyMlDsaSignature and verifySlhDsaSignature in
	// PlutusV3 and PlutusV4 at any protocol version, costed with uncalibrated
	// defaults. It changes which scripts are valid, so it is off unless set,
	// and belongs only on an experimental network whose every node sets it. Set
	// it before the context is first used. A decoder needs the matching
	// syn.ProgramContext.CIP0206Prototype.
	CIP0206Prototype bool
}

// NewDefaultEvalContext builds an EvalContext using the default cost model
// for the semantics variant that the language and protocol version select,
// while still honoring the supplied protocol version for builtin availability
// gating.
func NewDefaultEvalContext(
	version LanguageVersion,
	protoVersion ProtoVersion,
) *EvalContext {
	semantics := GetSemantics(version, protoVersion)
	var costModel CostModel
	if semantics == SemanticsVariantA {
		var err error
		costModel, err = defaultVariantACostModel(version)
		if err != nil {
			panic(fmt.Sprintf("build default variant A cost model: %v", err))
		}
	} else {
		builtinCosts, err := buildBuiltinCosts(version, semantics)
		if err != nil {
			panic(fmt.Sprintf("build default builtin costs: %v", err))
		}
		costModel = DefaultCostModel.Clone()
		costModel.builtinCosts = builtinCosts
		costModel = costModel.withCostCaches()
	}
	return &EvalContext{
		CostModel:        costModel,
		SemanticsVariant: semantics,
		Language:         version,
		ProtoMajor:       protoVersion.Major,
	}
}

// NewEvalContext returns a new EvalContext based on the provided language version, protocol version, and
// cost models from protocol parameters.
//
// The returned *EvalContext is immutable after construction (see the type's
// doc comment) and reusable across evaluations and goroutines. Callers that
// evaluate many redeemers under the same (version, protoVersion.Major,
// costModelParams) should call NewEvalContext once and cache the result keyed
// on that tuple, rather than rebuilding it per evaluation.
func NewEvalContext(
	version LanguageVersion,
	protoVersion ProtoVersion,
	costModelParams []int64,
) (*EvalContext, error) {
	semantics := GetSemantics(version, protoVersion)

	// Diagnostic logging for debugging budget calculation issues
	if DebugBudget {
		semanticsName := "Unknown"
		switch semantics {
		case SemanticsVariantA:
			semanticsName = "VariantA (pre-Chang)"
		case SemanticsVariantB:
			semanticsName = "VariantB (post-Chang V1/V2)"
		case SemanticsVariantC:
			semanticsName = "VariantC (pre-van Rossem V3+)"
		case SemanticsVariantD:
			semanticsName = "VariantD (van Rossem V1/V2)"
		case SemanticsVariantE:
			semanticsName = "VariantE (van Rossem V3+)"
		}
		log.Printf(
			"[PLUTIGO-DEBUG] NewEvalContext: langVersion=%v, protoVersion=%d.%d, semantics=%s, costModelParams=%d",
			version,
			protoVersion.Major,
			protoVersion.Minor,
			semanticsName,
			len(costModelParams),
		)
	}

	ret := &EvalContext{
		SemanticsVariant: semantics,
		Language:         version,
	}
	ret.ProtoMajor = protoVersion.Major
	costModel, err := costModelFromList(
		version,
		ret.SemanticsVariant,
		costModelParams,
	)
	if err != nil {
		return nil, fmt.Errorf("build cost model: %w", err)
	}
	ret.CostModel = costModel

	// Log the actual machine costs for debugging
	if DebugBudget {
		mc := costModel.machineCosts
		log.Printf(
			"[PLUTIGO-DEBUG] MachineCosts after loading: startup=(cpu=%d, mem=%d), var=(cpu=%d, mem=%d), const=(cpu=%d, mem=%d), lambda=(cpu=%d, mem=%d), delay=(cpu=%d, mem=%d), force=(cpu=%d, mem=%d), apply=(cpu=%d, mem=%d), builtin=(cpu=%d, mem=%d)",
			mc.startup.Cpu,
			mc.startup.Mem,
			mc.variable.Cpu,
			mc.variable.Mem,
			mc.constant.Cpu,
			mc.constant.Mem,
			mc.lambda.Cpu,
			mc.lambda.Mem,
			mc.delay.Cpu,
			mc.delay.Mem,
			mc.force.Cpu,
			mc.force.Mem,
			mc.apply.Cpu,
			mc.apply.Mem,
			mc.builtin.Cpu,
			mc.builtin.Mem,
		)
	}

	return ret, nil
}
