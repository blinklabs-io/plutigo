package cek

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

// mainnetPV11V3CostModel is the 350-parameter PlutusV3 array mainnet carried at
// protocol version 11, as recorded with the node ground truth fixtures. plutigo
// names more parameters than that; the trailing ones read as missing.
func mainnetPV11V3CostModel(tb testing.TB) []int64 {
	tb.Helper()
	f, err := os.Open("testdata/node_ground_truth_pv11.json.gz")
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		tb.Fatal(err)
	}
	var fixture struct {
		CostModels map[string][]int64 `json:"costModels"`
	}
	if err := json.NewDecoder(gz).Decode(&fixture); err != nil {
		tb.Fatal(err)
	}
	params := fixture.CostModels["PlutusV3"]
	if len(params) != 350 {
		tb.Fatalf("V3 parameters = %d, want 350", len(params))
	}
	return params
}

// v4CostModelFrom fills a full-length PlutusV4 array with the V3 value of each
// shared parameter name.
func v4CostModelFrom(v3 []int64) []int64 {
	byName := make(map[string]int64, len(v3))
	for i, value := range v3 {
		byName[lang.CostModelParamNamesV3[i]] = value
	}
	ret := make([]int64, len(lang.CostModelParamNamesV4))
	for i, name := range lang.CostModelParamNamesV4 {
		value, ok := byName[name]
		if !ok {
			value = 1000
		}
		ret[i] = value
	}
	return ret
}

func pqOptInPrograms(tb testing.TB) map[string]string {
	tb.Helper()
	v := loadPQVectors(tb)
	ret := make(map[string]string)
	for name, algID := range map[string]int{mlDsaBuiltin: 1, slhDsaBuiltin: 4} {
		pk, sig := v.pqScheme(tb, algID)
		ret[name] = fmt.Sprintf(
			"(program 1.1.0 [[[(builtin %s) (con bytestring #%x)] (con bytestring #%s)] (con bytestring #%x)])",
			name, pk, v.Message, sig,
		)
	}
	return ret
}

// With the opt-in on, V3 and V4 verify a CIP-0206 vector through phase-1
// validation and the machine, under a ledger-length cost model that has no
// entry for the new builtins.
func TestCIP0206OptInEvaluates(t *testing.T) {
	t.Parallel()
	v3 := mainnetPV11V3CostModel(t)
	// Startup 100/100, then three applications, one builtin node and three
	// constants at 16000/100 each.
	const machineCPU, machineMem = 112100, 800
	// The 47-byte vector message is 6 words.
	builtinCPU := map[string]int64{
		mlDsaBuiltin:  153000000 + 6*15000,
		slhDsaBuiltin: 96000000 + 6*5000,
	}
	for _, tc := range []struct {
		language lang.LanguageVersion
		proto    uint
		params   []int64
	}{
		{lang.LanguageVersionV3, 11, v3},
		{lang.LanguageVersionV3, 9, v3},
		{lang.LanguageVersionV4, 12, v4CostModelFrom(v3)},
	} {
		for name, program := range pqOptInPrograms(t) {
			t.Run(fmt.Sprintf("%v/PV%d/%s", tc.language, tc.proto, name), func(t *testing.T) {
				t.Parallel()
				evalContext, err := NewEvalContext(
					tc.language, ProtoVersion{Major: tc.proto}, tc.params,
				)
				if err != nil {
					t.Fatal(err)
				}
				evalContext.CIP0206Prototype = true
				result, spent, err := EvaluateText(
					context.Background(), program, tc.language,
					evalContext, DefaultExBudget,
				)
				if err != nil {
					t.Fatal(err)
				}
				if got := syn.PrettyTerm[syn.DeBruijn](result); got != "(con bool True)" {
					t.Fatalf("result = %s, want (con bool True)", got)
				}
				want := ExBudget{Cpu: machineCPU + builtinCPU[name], Mem: machineMem + 10}
				if spent != want {
					t.Fatalf("spent = %+v, want %+v", spent, want)
				}
				// The FLAT path a ledger takes admits the same program.
				parsed, err := syn.Parse(program)
				if err != nil {
					t.Fatal(err)
				}
				dbProgram, err := syn.NameToDeBruijn(parsed)
				if err != nil {
					t.Fatal(err)
				}
				flat, err := syn.Encode[syn.DeBruijn](dbProgram)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := PrepareProgram(flat, syn.ProgramContext{
					LedgerLanguage:   tc.language,
					ProtocolMajor:    tc.proto,
					CIP0206Prototype: evalContext.CIP0206Prototype,
				}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// Off, or for V1 and V2, both phase-1 validation and the machine refuse the
// builtins.
func TestCIP0206OptInRefused(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		language lang.LanguageVersion
		proto    uint
		optIn    bool
		label    string
	}{
		{lang.LanguageVersionV3, 11, false, "V3"},
		{lang.LanguageVersionV4, 12, false, "V4"},
		{lang.LanguageVersionV1, 11, true, "V1"},
		{lang.LanguageVersionV2, 11, true, "V2"},
	} {
		for name, text := range pqOptInPrograms(t) {
			t.Run(fmt.Sprintf("%s/on=%t/%s", tc.label, tc.optIn, name), func(t *testing.T) {
				t.Parallel()
				evalContext := NewDefaultEvalContext(tc.language, ProtoVersion{Major: tc.proto})
				evalContext.CIP0206Prototype = tc.optIn
				_, err := syn.ParseWithContext(text, syn.ProgramContext{
					LedgerLanguage:   tc.language,
					ProtocolMajor:    tc.proto,
					CIP0206Prototype: tc.optIn,
				})
				if err == nil || !strings.Contains(err.Error(), name+" is not available") {
					t.Fatalf("phase-1 error = %v, want %s is not available", err, name)
				}
				program, err := syn.Parse(text)
				if err != nil {
					t.Fatal(err)
				}
				dbProgram, err := syn.NameToDeBruijn(program)
				if err != nil {
					t.Fatal(err)
				}
				_, err = NewMachine[syn.DeBruijn](tc.language, 0, evalContext).Run(dbProgram.Term)
				var builtinErr *BuiltinError
				if !errors.As(err, &builtinErr) ||
					builtinErr.Code != ErrCodeBuiltinFailure ||
					!strings.Contains(builtinErr.Message, "is not available in Plutus "+tc.label) {
					t.Fatalf("machine error = %v, want %s unavailable", err, name)
				}
			})
		}
	}
}

// The opt-in changes exactly the two CIP-0206 entries of a V3 or V4 machine and
// nothing for V1 or V2.
func TestCIP0206OptInOpensOnlyTwoBuiltins(t *testing.T) {
	t.Parallel()
	usable := func(m *Machine[syn.DeBruijn], fn builtin.DefaultFunction) bool {
		return (*m.builtins)[fn] != nil && (m.available == nil || m.available[fn])
	}
	for _, language := range []lang.LanguageVersion{
		lang.LanguageVersionV1, lang.LanguageVersionV2,
		lang.LanguageVersionV3, lang.LanguageVersionV4,
	} {
		for _, proto := range []uint{0, 9, 11, 12} {
			evalContext := func(on bool) *EvalContext {
				ret := NewDefaultEvalContext(language, ProtoVersion{Major: proto})
				ret.CIP0206Prototype = on
				return ret
			}
			// Built in this order so that the opt-in writing through a shared
			// table would show in the machine without it.
			on := NewMachine[syn.DeBruijn](language, 0, evalContext(true))
			off := NewMachine[syn.DeBruijn](language, 0, evalContext(false))
			opens := language == lang.LanguageVersionV3 ||
				language == lang.LanguageVersionV4
			for fn := builtin.DefaultFunction(0); fn < builtin.TotalBuiltinCount; fn++ {
				pq := fn == builtin.VerifyMlDsaSignature ||
					fn == builtin.VerifySlhDsaSignature
				want := usable(off, fn) || (pq && opens)
				if usable(on, fn) != want || (pq && usable(off, fn)) {
					t.Fatalf(
						"V%v protocol %d %s: on=%t off=%t",
						language, proto, fn, usable(on, fn), usable(off, fn),
					)
				}
			}
		}
	}
}
