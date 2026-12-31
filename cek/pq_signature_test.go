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
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"

	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

const (
	mlDsaBuiltin  = "verifyMlDsaSignature"
	slhDsaBuiltin = "verifySlhDsaSignature"
)

// testdata/cip0206-test-vectors.json is an unmodified copy of
// https://raw.githubusercontent.com/cardano-foundation/CIPs/09adeffd14c0d57c9fd6ce0944e9f24be421e634/CIP-0206/test-vectors.json
// (git blob 18cf70c48a11ab7b055e864118ea132bdf10325b).
type pqVectors struct {
	Message  string `json:"message"`
	Encoding []struct {
		Description string `json:"description"`
		Scheme      string `json:"scheme"`
		AlgID       int    `json:"algId"`
		Kind        int    `json:"kind"`
		BodyLength  int    `json:"bodyLength"`
		Object      string `json:"object"`
	} `json:"encoding"`
	Verification []struct {
		Description string `json:"description"`
		Builtin     string `json:"builtin"`
		PublicKey   string `json:"publicKey"`
		Message     string `json:"message"`
		Signature   string `json:"signature"`
		Expected    any    `json:"expected"`
	} `json:"verification"`
	Rejection []struct {
		Description string `json:"description"`
		Object      string `json:"object"`
		Expected    string `json:"expected"`
	} `json:"rejection"`
}

func loadPQVectors(tb testing.TB) pqVectors {
	tb.Helper()
	raw, err := os.ReadFile("testdata/cip0206-test-vectors.json")
	if err != nil {
		tb.Fatal(err)
	}
	var v pqVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		tb.Fatal(err)
	}
	if len(v.Encoding) != 8 || len(v.Verification) != 16 ||
		len(v.Rejection) != 8 {
		tb.Fatalf(
			"vector counts = %d/%d/%d, want 8/16/8",
			len(v.Encoding), len(v.Verification), len(v.Rejection),
		)
	}
	return v
}

// pqScheme returns the genuine public key and signature of one scheme.
func (v pqVectors) pqScheme(tb testing.TB, algID int) (pk, sig []byte) {
	tb.Helper()
	for _, e := range v.Encoding {
		if e.AlgID != algID {
			continue
		}
		if e.Kind == 1 {
			pk = mustHex(tb, e.Object)
		} else {
			sig = mustHex(tb, e.Object)
		}
	}
	if pk == nil || sig == nil {
		tb.Fatalf("no encoding vectors for algId %d", algID)
	}
	return pk, sig
}

func mustHex(tb testing.TB, s string) []byte {
	tb.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

// runPQ applies the named builtin to three bytestring constants in a UPLC
// program. No ledger language exposes unreleased builtins, so the machine's
// availability gate is opened here.
func runPQ(
	tb testing.TB,
	evalContext *EvalContext,
	name string,
	pk, msg, sig []byte,
) (bool, ExBudget, error) {
	tb.Helper()
	text := fmt.Sprintf(
		"(program 1.1.0 [[[(builtin %s) (con bytestring #%x)] (con bytestring #%x)] (con bytestring #%x)])",
		name, pk, msg, sig,
	)
	program, err := syn.Parse(text)
	if err != nil {
		tb.Fatalf("Parse %s program: %v", name, err)
	}
	dbProgram, err := syn.NameToDeBruijn(program)
	if err != nil {
		tb.Fatal(err)
	}
	machine := NewMachine[syn.DeBruijn](lang.LanguageVersionV3, 0, evalContext)
	machine.builtins = getSharedBuiltins[syn.DeBruijn]()
	machine.available = nil
	before := machine.ExBudget
	result, err := machine.Run(dbProgram.Term)
	spent := before.Sub(&machine.ExBudget)
	if err != nil {
		return false, spent, err
	}
	con, ok := result.(*syn.Constant)
	if !ok {
		tb.Fatalf("result = %T, want constant", result)
	}
	b, ok := con.Con.(*syn.Bool)
	if !ok {
		tb.Fatalf("result = %T, want bool", con.Con)
	}
	return b.Inner, spent, nil
}

func pqDefaultContext() *EvalContext {
	return NewDefaultEvalContext(lang.LanguageVersionV3, ProtoVersion{Major: 11})
}

// requirePQFailure requires the builtin itself to have rejected an argument;
// a recovered panic or a budget failure does not count.
func requirePQFailure(tb testing.TB, name string, err error) {
	tb.Helper()
	var builtinErr *BuiltinError
	if !errors.As(err, &builtinErr) {
		tb.Fatalf("error = %v (%T), want *BuiltinError", err, err)
	}
	if builtinErr.Builtin != name || builtinErr.Code != ErrCodeInvalidArgument {
		tb.Fatalf("error = %v, want invalid argument from %s", err, name)
	}
}

func TestCIP0206EncodingVectors(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	msg := mustHex(t, v.Message)
	for _, e := range v.Encoding {
		t.Run(fmt.Sprintf("%s/kind%d", e.Scheme, e.Kind), func(t *testing.T) {
			t.Parallel()
			obj := mustHex(t, e.Object)
			want := []byte{1, byte(e.AlgID >> 8), byte(e.AlgID), byte(e.Kind)}
			if !bytes.Equal(obj[:4], want) || len(obj) != 4+e.BodyLength {
				t.Fatalf("vector layout: header %x, length %d", obj[:4], len(obj))
			}
			name := mlDsaBuiltin
			if e.AlgID == 4 {
				name = slhDsaBuiltin
			}
			pk, sig := v.pqScheme(t, e.AlgID)
			got, _, err := runPQ(t, pqDefaultContext(), name, pk, msg, sig)
			if err != nil || !got {
				t.Fatalf("%s = %v, %v; want true", name, got, err)
			}
		})
	}
}

func TestCIP0206VerificationVectors(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	for i, tc := range v.Verification {
		t.Run(fmt.Sprintf("%02d %s", i, tc.Description), func(t *testing.T) {
			t.Parallel()
			got, _, err := runPQ(
				t, pqDefaultContext(), tc.Builtin,
				mustHex(t, tc.PublicKey),
				mustHex(t, tc.Message),
				mustHex(t, tc.Signature),
			)
			switch want := tc.Expected.(type) {
			case bool:
				if err != nil || got != want {
					t.Fatalf("got %v, %v; want %v", got, err, want)
				}
			case string:
				if want != "failure" {
					t.Fatalf("unknown expectation %q", want)
				}
				requirePQFailure(t, tc.Builtin, err)
			default:
				t.Fatalf("unknown expectation %T", tc.Expected)
			}
		})
	}
}

// Every rejection object is refused by both builtins in both object positions.
func TestCIP0206RejectionVectors(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	msg := mustHex(t, v.Message)
	families := []struct {
		name  string
		algID int
	}{{mlDsaBuiltin, 1}, {slhDsaBuiltin, 4}}
	for _, tc := range v.Rejection {
		for _, family := range families {
			t.Run(family.name+"/"+tc.Description, func(t *testing.T) {
				t.Parallel()
				if tc.Expected != "failure" {
					t.Fatalf("unknown expectation %q", tc.Expected)
				}
				obj := mustHex(t, tc.Object)
				pk, sig := v.pqScheme(t, family.algID)
				_, _, err := runPQ(t, pqDefaultContext(), family.name, obj, msg, sig)
				requirePQFailure(t, family.name, err)
				_, _, err = runPQ(t, pqDefaultContext(), family.name, pk, msg, obj)
				requirePQFailure(t, family.name, err)
			})
		}
	}
}

// Malformations the CIP text names that no vector covers in both positions.
func TestPQMalformedObjects(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	msg := mustHex(t, v.Message)
	for algID := 1; algID <= 4; algID++ {
		name := mlDsaBuiltin
		if algID == 4 {
			name = slhDsaBuiltin
		}
		pk, sig := v.pqScheme(t, algID)
		with := func(obj []byte, i int, b byte) []byte {
			out := bytes.Clone(obj)
			out[i] = b
			return out
		}
		cases := map[string][2][]byte{
			"key kind is signature":    {with(pk, 3, 2), sig},
			"signature kind is key":    {pk, with(sig, 3, 1)},
			"signature version":        {pk, with(sig, 0, 0)},
			"signature one byte short": {pk, sig[:len(sig)-1]},
			"signature one byte long":  {pk, append(bytes.Clone(sig), 0)},
			"signature header only":    {pk, sig[:4]},
			"algId high byte":          {with(pk, 1, 1), with(sig, 1, 1)},
		}
		// The body still has the key's length and would verify if the two
		// identifiers were not compared.
		cases["signature relabelled"] = [2][]byte{pk, with(sig, 2, byte(algID%4+1))}
		for label, args := range cases {
			t.Run(fmt.Sprintf("algId%d/%s", algID, label), func(t *testing.T) {
				t.Parallel()
				_, _, err := runPQ(t, pqDefaultContext(), name, args[0], msg, args[1])
				requirePQFailure(t, name, err)
			})
		}
	}
}

// Bodies of the right length holding garbage must evaluate to false, never
// reach the machine's panic recovery.
func TestPQGarbageBodies(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	msg := mustHex(t, v.Message)
	rng := rand.NewChaCha8([32]byte{1})
	fills := map[string]func([]byte){
		"zero": func(b []byte) { clear(b) },
		"ones": func(b []byte) {
			for i := range b {
				b[i] = 0xff
			}
		},
		"random": func(b []byte) { _, _ = rng.Read(b) },
	}
	for algID := 1; algID <= 4; algID++ {
		name := mlDsaBuiltin
		if algID == 4 {
			name = slhDsaBuiltin
		}
		pk, sig := v.pqScheme(t, algID)
		for label, fill := range fills {
			badPK, badSig := bytes.Clone(pk), bytes.Clone(sig)
			fill(badPK[4:])
			fill(badSig[4:])
			t.Run(fmt.Sprintf("algId%d/%s", algID, label), func(t *testing.T) {
				t.Parallel()
				for _, args := range [][2][]byte{
					{badPK, sig}, {pk, badSig}, {badPK, badSig},
				} {
					got, _, err := runPQ(t, pqDefaultContext(), name, args[0], msg, args[1])
					if err != nil || got {
						t.Fatalf("got %v, %v; want false", got, err)
					}
				}
			})
		}
	}
}

// The builtins are costed linearly in the message length, in words, with
// constant memory, and the parameters load under their ledger-style names.
func TestPQCostModel(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	for name, algID := range map[string]int{mlDsaBuiltin: 1, slhDsaBuiltin: 4} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pk, sig := v.pqScheme(t, algID)
			run := func(cpuIntercept, cpuSlope, mem int64, msgLen int) ExBudget {
				cm, err := costModelFromMap(
					lang.LanguageVersionV3,
					SemanticsVariantC,
					map[string]int64{
						name + "-cpu-arguments-intercept": cpuIntercept,
						name + "-cpu-arguments-slope":     cpuSlope,
						name + "-memory-arguments":        mem,
					},
				)
				if err != nil {
					t.Fatal(err)
				}
				evalContext := pqDefaultContext()
				evalContext.CostModel = cm
				_, spent, err := runPQ(t, evalContext, name, pk, make([]byte, msgLen), sig)
				if err != nil {
					t.Fatal(err)
				}
				return spent
			}
			base := run(0, 0, 0, 8)
			// 801 bytes occupy 101 eight-byte words.
			got := run(1_000_000, 7, 33, 801)
			if got.Cpu-base.Cpu != 1_000_000+7*101 || got.Mem-base.Mem != 33 {
				t.Fatalf(
					"builtin cost = {cpu %d, mem %d}, want {1000707, 33}",
					got.Cpu-base.Cpu, got.Mem-base.Mem,
				)
			}
		})
	}
}

// An on-chain parameter array carries no entry for an unreleased builtin, so
// loading one must succeed and keep the compiled-in defaults.
func TestPQCostModelListKeepsDefaults(t *testing.T) {
	t.Parallel()
	v := loadPQVectors(t)
	msg := mustHex(t, v.Message)
	for _, version := range []lang.LanguageVersion{
		lang.LanguageVersionV1,
		lang.LanguageVersionV2,
		lang.LanguageVersionV3,
		lang.LanguageVersionV4,
	} {
		cm, err := costModelFromList(
			version,
			NewDefaultEvalContext(version, ProtoVersion{Major: 11}).SemanticsVariant,
			make([]int64, len(lang.GetParamNamesForVersion(version))-1),
		)
		if err != nil {
			t.Fatal(err)
		}
		for name, algID := range map[string]int{mlDsaBuiltin: 1, slhDsaBuiltin: 4} {
			pk, sig := v.pqScheme(t, algID)
			_, want, err := runPQ(t, pqDefaultContext(), name, pk, msg, sig)
			if err != nil {
				t.Fatal(err)
			}
			evalContext := pqDefaultContext()
			evalContext.CostModel.builtinCosts = cm.builtinCosts
			evalContext.CostModel.caches = nil
			_, got, err := runPQ(t, evalContext, name, pk, msg, sig)
			if err != nil {
				t.Fatal(err)
			}
			// Machine costs are the default ones in both runs.
			if got != want {
				t.Fatalf("V%v %s cost = %+v, want %+v", version, name, got, want)
			}
		}
	}
}

func TestRecoverPQVerify(t *testing.T) {
	t.Parallel()
	ok, err := recoverPQVerify(func() (bool, error) {
		var b []byte
		return b[0] == 0, nil
	})
	if ok || err == nil {
		t.Fatalf("recoverPQVerify = %v, %v; want false and an error", ok, err)
	}
}
