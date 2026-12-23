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

package tests

import (
	"context"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/blinklabs-io/plutigo/cek"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// bigMulProgram is a mainnet PlutusV2 script that raises a 45-bit integer to
// the power 65535 with multiplyInteger, on operands of up to millions of bits.
const bigMulProgram = "testdata/bigmul_pow65535_v2.flat"

// bigMulBudget is what the program is charged. Faster multiplication must not
// change it.
var bigMulBudget = cek.ExBudget{Cpu: 9953802388, Mem: 990092}

func prepareBigMul(tb testing.TB) (*cek.PreparedProgram, *cek.Machine[syn.DeBruijn]) {
	tb.Helper()
	content, err := os.ReadFile(bigMulProgram)
	if err != nil {
		tb.Fatalf("read program: %v", err)
	}
	prepared, err := cek.PrepareProgram(content, syn.ProgramContext{
		LedgerLanguage: lang.LanguageVersionV2,
		ProtocolMajor:  8,
	})
	if err != nil {
		tb.Fatalf("prepare error: %v", err)
	}
	machine := cek.NewMachine[syn.DeBruijn](
		lang.LanguageVersionV2,
		200,
		cek.NewDefaultEvalContext(
			lang.LanguageVersionV2,
			cek.ProtoVersion{Major: 8},
		),
	)
	return prepared, machine
}

func TestBigMulProgramBudget(t *testing.T) {
	t.Parallel()
	prepared, machine := prepareBigMul(t)
	initial := cek.ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
	machine.ExBudget = initial
	if _, err := cek.RunPreparedScriptContext(context.Background(), machine, prepared); err != nil {
		t.Fatalf("eval error: %v", err)
	}
	if got := initial.Sub(&machine.ExBudget); got != bigMulBudget {
		t.Fatalf("budget = %v, want %v", got, bigMulBudget)
	}
}

// BenchmarkBigMulProgram evaluates the program as a node does, on a machine
// reused across runs. Each iteration times 50 evaluations on the wall clock
// and reports the mean of the fastest 30 as wall_us; the reported figure is the
// smallest over the iterations. Run it as
//
//	go test ./tests -run '^$' -bench BigMulProgram -benchtime 5x
func BenchmarkBigMulProgram(b *testing.B) {
	const samples, best = 50, 30
	prepared, machine := prepareBigMul(b)
	ctx := context.Background()
	lowest := math.Inf(1)
	for b.Loop() {
		took := make([]time.Duration, 0, samples)
		for range samples {
			machine.ExBudget = cek.ExBudget{Cpu: math.MaxInt64, Mem: math.MaxInt64}
			start := time.Now()
			if _, err := cek.RunPreparedScriptContext(ctx, machine, prepared); err != nil {
				b.Fatalf("eval error: %v", err)
			}
			took = append(took, time.Since(start))
		}
		slices.Sort(took)
		var total time.Duration
		for _, d := range took[:best] {
			total += d
		}
		lowest = min(lowest, float64(total.Nanoseconds())/1000/best)
	}
	b.ReportMetric(lowest, "wall_us")
}
