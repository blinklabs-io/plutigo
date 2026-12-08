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
	"strings"
	"testing"

	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

var recurringStepCostParams = []string{
	"cekApplyCost",
	"cekBuiltinCost",
	"cekConstCost",
	"cekDelayCost",
	"cekForceCost",
	"cekLamCost",
	"cekVarCost",
	"cekConstrCost",
	"cekCaseCost",
}

func paramIndex(t *testing.T, names []string, name string) int {
	t.Helper()
	for i, n := range names {
		if n == name {
			return i
		}
	}
	t.Fatalf("no cost model parameter %q", name)
	return -1
}

func TestNewEvalContextRejectsNegativeRecurringStepCosts(t *testing.T) {
	t.Parallel()

	version := lang.LanguageVersionV3
	names := lang.GetParamNamesForVersion(version)
	if _, err := NewEvalContext(
		version,
		ProtoVersion{Major: 11},
		synthCostModelParams(names),
	); err != nil {
		t.Fatalf("valid model rejected: %v", err)
	}

	for _, step := range recurringStepCostParams {
		for _, suffix := range []string{"exBudgetCPU", "exBudgetMemory"} {
			for _, value := range []int64{-1} {
				param := step + "-" + suffix
				t.Run(param, func(t *testing.T) {
					t.Parallel()
					idx := paramIndex(t, names, param)
					params := synthCostModelParams(names)
					params[idx] = value
					_, err := NewEvalContext(
						version,
						ProtoVersion{Major: 11},
						params,
					)
					if err == nil {
						t.Fatalf("%s=%d accepted, want error", param, value)
					}
					if !strings.Contains(err.Error(), param) {
						t.Fatalf("error %q does not name %s", err, param)
					}
				})
			}
		}
	}
}

func TestNewEvalContextRejectsNegativeStartupCost(t *testing.T) {
	t.Parallel()

	version := lang.LanguageVersionV3
	names := lang.GetParamNamesForVersion(version)
	for _, suffix := range []string{"exBudgetCPU", "exBudgetMemory"} {
		params := synthCostModelParams(names)
		params[paramIndex(t, names, "cekStartupCost-"+suffix)] = -1
		if _, err := NewEvalContext(
			version,
			ProtoVersion{Major: 11},
			params,
		); err == nil {
			t.Fatalf("negative cekStartupCost-%s accepted", suffix)
		}
	}
}

func TestNewMachineRejectsUnvalidatedCostModel(t *testing.T) {
	t.Parallel()

	defer func() {
		if recover() == nil {
			t.Fatal("NewMachine accepted a negative machine cost")
		}
	}()
	NewMachine[syn.DeBruijn](
		lang.LanguageVersionV3,
		0,
		&EvalContext{
			CostModel: CostModel{
				machineCosts: MachineCosts{variable: ExBudget{Cpu: -1}},
			},
			SemanticsVariant: SemanticsVariantC,
			ProtoMajor:       11,
		},
	)
}

// The reference machine applies machine step costs without checking them, so
// zero step charges are a valid model: only the startup cost is spent.
func TestZeroMachineStepCostsEvaluate(t *testing.T) {
	t.Parallel()

	version := lang.LanguageVersionV3
	names := lang.GetParamNamesForVersion(version)
	params := synthCostModelParams(names)
	for _, step := range recurringStepCostParams {
		for _, suffix := range []string{"exBudgetCPU", "exBudgetMemory"} {
			params[paramIndex(t, names, step+"-"+suffix)] = 0
		}
	}
	evalCtx, err := NewEvalContext(version, ProtoVersion{Major: 11}, params)
	if err != nil {
		t.Fatalf("zero step costs rejected: %v", err)
	}
	startup := ExBudget{
		Cpu: params[paramIndex(t, names, "cekStartupCost-exBudgetCPU")],
		Mem: params[paramIndex(t, names, "cekStartupCost-exBudgetMemory")],
	}
	const src = `(program 1.1.0 [ (lam x x) (con integer 1) ])`
	_, consumed, err := EvaluateText(
		t.Context(),
		src,
		version,
		evalCtx,
		ExBudget{Cpu: 10_000_000, Mem: 10_000_000},
	)
	if err != nil {
		t.Fatalf("EvaluateText: %v", err)
	}
	if consumed != startup {
		t.Fatalf("consumed %+v, want startup cost only %+v", consumed, startup)
	}
}

// With zero step costs a divergent term never exhausts its budget, so the
// caller's context is the only bound and the run must still observe it.
func TestZeroMachineStepCostsDivergentRunStopsOnCancellation(t *testing.T) {
	t.Parallel()

	version := lang.LanguageVersionV3
	names := lang.GetParamNamesForVersion(version)
	params := synthCostModelParams(names)
	for _, step := range recurringStepCostParams {
		for _, suffix := range []string{"exBudgetCPU", "exBudgetMemory"} {
			params[paramIndex(t, names, step+"-"+suffix)] = 0
		}
	}
	evalCtx, err := NewEvalContext(version, ProtoVersion{Major: 11}, params)
	if err != nil {
		t.Fatalf("zero step costs rejected: %v", err)
	}
	machine := NewMachine[syn.DeBruijn](version, 0, evalCtx)
	machine.ExBudget = ExBudget{Cpu: 10_000_000, Mem: 10_000_000}
	ctx := &cancelAfterChecksContext{limit: 64, done: make(chan struct{})}

	_, err = machine.RunContext(ctx, divergentTerm())
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunContext() error = %v, want context.Canceled", err)
	}
}

func TestNewMachineRejectsNilEvalContext(t *testing.T) {
	t.Parallel()

	defer func() {
		if recover() == nil {
			t.Fatal("NewMachine accepted a nil evaluation context")
		}
	}()
	NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, nil)
}

func TestBuiltinCostFormulasSaturate(t *testing.T) {
	t.Parallel()

	const big = math.MaxInt64
	huge := ExMem(1 << 40)
	tests := []struct {
		name string
		got  int64
	}{
		{"linear", LinearCost{slope: big, intercept: big}.Cost(huge)},
		{"linear_in_x_and_y", LinearInXAndY{TwoVariableLinearSize{
			slope1: big, slope2: big, intercept: big,
		}}.CostTwo(huge, huge)},
		{"added_sizes", AddedSizesModel{AddedSizes{
			slope: big, intercept: big,
		}}.CostTwo(huge, huge)},
		{"multiplied_sizes", MultipliedSizesModel{MultipliedSizes{
			slope: 1, intercept: 0,
		}}.CostTwo(ExMem(math.MaxInt64), ExMem(math.MaxInt64))},
		{"quadratic_in_x", QuadraticInXModel{QuadraticFunction{
			coeff0: 0, coeff1: 0, coeff2: 1,
		}}.Cost(ExMem(math.MaxInt64))},
		{"quadratic_in_y", QuadraticInYModel{QuadraticFunction{
			coeff0: 0, coeff1: 0, coeff2: big,
		}}.CostTwo(0, huge)},
		{"with_interaction", WithInteractionInXAndY{
			c00: 0, c01: 0, c10: 0, c11: big,
		}.CostTwo(huge, huge)},
		{"three_added_sizes", ThreeAddedSizesModel{AddedSizes{
			slope: big, intercept: big,
		}}.CostThree(huge, huge, huge)},
		{"three_quadratic_in_z", ThreeQuadraticInZ{QuadraticFunction{
			coeff0: 0, coeff1: 0, coeff2: big,
		}}.CostThree(0, 0, huge)},
		{"three_linear_in_y_and_z", ThreeLinearInYandZ{TwoVariableLinearSize{
			slope1: big, slope2: big, intercept: big,
		}}.CostThree(0, huge, huge)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.got != math.MaxInt64 {
				t.Fatalf("cost = %d, want saturation at MaxInt64", tt.got)
			}
		})
	}
}

// TestBatchedStepCostsDoNotWrap charges four delay and four force steps with
// a per-step cost whose four-fold product wraps int64 to a small value. The
// machine must report budget exhaustion rather than charge the wrapped cost.
func TestBatchedStepCostsDoNotWrap(t *testing.T) {
	t.Parallel()

	version := lang.LanguageVersionV3
	names := lang.GetParamNamesForVersion(version)
	params := synthCostModelParams(names)
	for _, step := range recurringStepCostParams {
		params[paramIndex(t, names, step+"-exBudgetCPU")] = 1<<62 + 1
	}
	evalCtx, err := NewEvalContext(version, ProtoVersion{Major: 11}, params)
	if err != nil {
		t.Fatalf("NewEvalContext: %v", err)
	}
	program, err := syn.Parse(`(program 1.1.0
		(force (force (force (force
		  (delay (delay (delay (delay (con integer 1))))))))))`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	db, err := syn.NameToDeBruijn(program)
	if err != nil {
		t.Fatalf("NameToDeBruijn: %v", err)
	}
	machine := NewMachine[syn.DeBruijn](version, 100, evalCtx)
	machine.ExBudget = ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
	if _, err := machine.Run(db.Term); !IsBudgetError(err) {
		t.Fatalf("Run error = %v, want a budget error", err)
	}
}

func TestSaturatingArithmeticBounds(t *testing.T) {
	t.Parallel()

	const (
		maxI = int64(math.MaxInt64)
		minI = int64(math.MinInt64)
	)
	adds := []struct{ x, y, want int64 }{
		{1, 2, 3},
		{maxI, 1, maxI},
		{maxI, maxI, maxI},
		{minI, -1, minI},
		{minI, maxI, -1},
		{maxI, minI, -1},
		{5, -7, -2},
	}
	for _, tt := range adds {
		if got := satAdd(tt.x, tt.y); got != tt.want {
			t.Errorf("satAdd(%d, %d) = %d, want %d", tt.x, tt.y, got, tt.want)
		}
	}
	muls := []struct{ x, y, want int64 }{
		{0, maxI, 0},
		{3, 4, 12},
		{-3, 4, -12},
		{maxI, 2, maxI},
		{maxI, -2, minI},
		{minI, -1, maxI},
		{-1, minI, maxI},
		{minI, 1, minI},
		{1 << 32, 1 << 32, maxI},
		{-(1 << 32), 1 << 32, minI},
	}
	for _, tt := range muls {
		if got := satMul(tt.x, tt.y); got != tt.want {
			t.Errorf("satMul(%d, %d) = %d, want %d", tt.x, tt.y, got, tt.want)
		}
	}
}

// TestNegativeBuiltinCostNeverIncreasesBudget loads a cost model whose
// addInteger cost comes out negative. The machine must refuse the charge
// rather than credit the budget.
func TestNegativeBuiltinCostNeverIncreasesBudget(t *testing.T) {
	t.Parallel()

	version := lang.LanguageVersionV3
	names := lang.GetParamNamesForVersion(version)
	params := synthCostModelParams(names)
	params[paramIndex(t, names, "addInteger-cpu-arguments-intercept")] = -1 << 40
	evalCtx, err := NewEvalContext(version, ProtoVersion{Major: 11}, params)
	if err != nil {
		t.Fatalf("NewEvalContext: %v", err)
	}
	program, err := syn.Parse(`(program 1.1.0
		[ [ (builtin addInteger) (con integer 1) ] (con integer 1) ])`)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	db, err := syn.NameToDeBruijn(program)
	if err != nil {
		t.Fatalf("NameToDeBruijn: %v", err)
	}

	machine := NewMachine[syn.DeBruijn](version, 0, evalCtx)
	initial := ExBudget{Cpu: 1_000_000_000, Mem: 1_000_000_000}
	machine.ExBudget = initial
	_, err = machine.Run(db.Term)
	if !IsBudgetError(err) {
		t.Fatalf("Run error = %v, want a budget error", err)
	}
	if machine.ExBudget.Cpu > initial.Cpu ||
		machine.ExBudget.Mem > initial.Mem {
		t.Fatalf("budget grew from %+v to %+v", initial, machine.ExBudget)
	}
}
