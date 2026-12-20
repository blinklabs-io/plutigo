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
	"math/big"
	"strings"
	"testing"

	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/lang"
)

func valueProgram(valueText string) string {
	return `(program 1.3.0 (con value ` + valueText + `))`
}

func TestParsePlutusValueCanonicalForm(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("01", 33)
	qtyLimit := new(big.Int).Lsh(big.NewInt(1), 127)
	maxQty := new(big.Int).Sub(qtyLimit, big.NewInt(1)).String()
	minQty := new(big.Int).Neg(qtyLimit).String()
	pastMax := qtyLimit.String()
	pastMin := new(
		big.Int,
	).Sub(new(big.Int).Neg(qtyLimit), big.NewInt(1)).
		String()

	valid := map[string]string{
		"max quantity": `[(#aa, [(#bb, ` + maxQty + `)])]`,
		"min quantity": `[(#aa, [(#bb, ` + minQty + `)])]`,
		"ascending":    `[(#aa, [(#01, 1), (#02, -1)]), (#bb, [(#01, 1)])]`,
	}
	for name, text := range valid {
		t.Run("accepts "+name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse(valueProgram(text)); err != nil {
				t.Fatalf("Parse: %v", err)
			}
		})
	}

	invalid := map[string]string{
		"policy key too long":   `[(#` + long + `, [(#bb, 1)])]`,
		"token key too long":    `[(#aa, [(#` + long + `, 1)])]`,
		"policies out of order": `[(#bb, [(#01, 1)]), (#aa, [(#01, 1)])]`,
		"duplicate policy":      `[(#aa, [(#01, 1)]), (#aa, [(#02, 1)])]`,
		"tokens out of order":   `[(#aa, [(#02, 1), (#01, 1)])]`,
		"duplicate token":       `[(#aa, [(#01, 1), (#01, 2)])]`,
		"empty token map":       `[(#aa, [])]`,
		"zero quantity":         `[(#aa, [(#bb, 0)])]`,
		"quantity above range":  `[(#aa, [(#bb, ` + pastMax + `)])]`,
		"quantity below range":  `[(#aa, [(#bb, ` + pastMin + `)])]`,
	}
	for name, text := range invalid {
		t.Run("rejects "+name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse(valueProgram(text)); err == nil {
				t.Fatal("Parse accepted a non-canonical Value")
			}
		})
	}
}

func TestParseValueConstantRejectsNonCanonicalEntries(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"duplicate tokens":        `[(#aa, [(#bb, 123), (#bb, 456)])]`,
		"duplicate policies":      `[(#aa, [(#02, 3)]), (#aa, [(#01, 4)])]`,
		"unordered policy keys":   `[(#bb, [(#01, 1)]), (#aa, [(#01, 1)])]`,
		"unordered token keys":    `[(#aa, [(#02, 2), (#01, 1)])]`,
		"empty token map":         `[(#aa, [])]`,
		"zero quantity":           `[(#aa, [(#bb, 0)])]`,
		"zero duplicate quantity": `[(#aa, [(#bb, 3)]), (#aa, [(#bb, -3)])]`,
	}
	for name, valueText := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := Parse(valueProgram(valueText)); err == nil {
				t.Fatal("Parse accepted a non-canonical Value")
			}
		})
	}
}

func TestParseNestedValueConstantRejectsNonCanonicalEntries(t *testing.T) {
	input := `(program 1.3.0 (con (list value) [[(#aa, [(#bb, 1), (#bb, 2)])]]))`
	if _, err := Parse(input); err == nil {
		t.Fatal("Parse accepted a non-canonical nested Value")
	}
}

func TestNewValueRejectsOutOfRangeMergedQuantity(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 127)
	max := new(big.Int).Sub(new(big.Int).Set(limit), big.NewInt(1))
	min := new(big.Int).Neg(limit)
	tests := map[string][]IConstant{
		"overflow": {
			valueEntryForTest(
				[]byte{0xaa},
				valueTokenForTest([]byte{0xbb}, max),
			),
			valueEntryForTest(
				[]byte{0xaa},
				valueTokenForTest([]byte{0xbb}, big.NewInt(1)),
			),
		},
		"underflow": {
			valueEntryForTest(
				[]byte{0xaa},
				valueTokenForTest([]byte{0xbb}, min),
			),
			valueEntryForTest(
				[]byte{0xaa},
				valueTokenForTest([]byte{0xbb}, big.NewInt(-1)),
			),
		},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := NewValue(entries)
			if err == nil ||
				!strings.Contains(
					err.Error(),
					"quantity out of signed 128-bit range",
				) {
				t.Fatalf(
					"NewValue error = %v, want merged quantity range error",
					err,
				)
			}
		})
	}
}

func TestNewValueNormalizesEntries(t *testing.T) {
	entries := []IConstant{
		valueEntryForTest([]byte{0xbb},
			valueTokenForTest([]byte{0x02}, big.NewInt(4)),
			valueTokenForTest([]byte{0x02}, big.NewInt(-2)),
		),
		valueEntryForTest([]byte{0xaa},
			valueTokenForTest([]byte{0x01}, big.NewInt(5)),
			valueTokenForTest([]byte{0x01}, big.NewInt(-5)),
			valueTokenForTest([]byte{0x02}, big.NewInt(3)),
		),
	}
	value, err := NewValue(entries)
	if err != nil {
		t.Fatalf("NewValue: %v", err)
	}
	if got, want := valuePrettyForTest(value), valueTextPrettyForTest(t,
		`[(#aa, [(#02, 3)]), (#bb, [(#02, 2)])]`); got != want {
		t.Fatalf("NewValue normalized to %q, want %q", got, want)
	}
}

func TestNewValueFromDataOwnsCanonicalEntries(t *testing.T) {
	policyID := &data.ByteString{Inner: []byte{0xaa}}
	tokenID := &data.ByteString{Inner: []byte{0x01}}
	quantity := &data.Integer{Inner: big.NewInt(-7)}
	valueMap := data.WrapMap([][2]data.PlutusData{{
		policyID,
		data.WrapMap([][2]data.PlutusData{{tokenID, quantity}}),
	}})

	value, err := NewValueFromData(valueMap)
	if err != nil {
		t.Fatalf("NewValueFromData: %v", err)
	}
	if total, policies, maxInner, ok := value.Sizes(); !ok || total != 1 || policies != 1 || maxInner != 1 {
		t.Fatalf("Sizes = (%d, %d, %d, %t)", total, policies, maxInner, ok)
	}
	if value.cachedNegatives != 1 {
		t.Fatalf("negative count = %d, want 1", value.cachedNegatives)
	}

	policyID.Inner[0] = 0xbb
	tokenID.Inner[0] = 0x02
	quantity.Inner.SetInt64(9)
	got, found := value.LookupCoin([]byte{0xaa}, []byte{0x01})
	if !found || got.Cmp(big.NewInt(-7)) != 0 {
		t.Fatalf("LookupCoin after input mutation = (%v, %t), want (-7, true)", got, found)
	}
	if got, want := valuePrettyForTest(value), valueTextPrettyForTest(t,
		`[(#aa, [(#01, -7)])]`); got != want {
		t.Fatalf("Value after input mutation = %q, want %q", got, want)
	}
}

func TestDecodeValueConstantNormalizes(t *testing.T) {
	entries := []IConstant{
		valueEntryForTest([]byte{0xbb},
			valueTokenForTest([]byte{0x02}, big.NewInt(4)),
			valueTokenForTest([]byte{0x02}, big.NewInt(-2)),
		),
		valueEntryForTest([]byte{0xaa},
			valueTokenForTest([]byte{0x01}, big.NewInt(5)),
			valueTokenForTest([]byte{0x01}, big.NewInt(-5)),
			valueTokenForTest([]byte{0x02}, big.NewInt(3)),
		),
	}
	encoded := newEncoder()
	if err := EncodeList(encoded, entries, encodeConstantValue); err != nil {
		t.Fatalf("encode raw Value entries: %v", err)
	}
	encoded.filler()

	var arena *constantArena
	for name, decode := range map[string]func(*decoder) (IConstant, error){
		"owned": func(d *decoder) (IConstant, error) {
			return decodeConstantValue(d, &TValue{})
		},
		"arena": func(d *decoder) (IConstant, error) {
			arena = &constantArena{}
			return decodeConstantValueWithArena(d, &TValue{}, arena)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDecoder(encoded.buffer)
			d.strictValues = false
			value, err := decode(d)
			if err != nil {
				t.Fatalf("decode Value constant: %v", err)
			}
			got, ok := value.(*Value)
			if !ok {
				t.Fatalf("decoded constant has type %T, want *Value", value)
			}
			if gotPretty, wantPretty := valuePrettyForTest(got), valueTextPrettyForTest(t,
				`[(#aa, [(#02, 3)]), (#bb, [(#02, 2)])]`); gotPretty != wantPretty {
				t.Fatalf(
					"decoded Value normalized to %q, want %q",
					gotPretty,
					wantPretty,
				)
			}
			if name == "arena" && arena.protoPairs.used() != 11 {
				t.Fatalf(
					"arena allocated %d pairs, want 11 including normalized entries",
					arena.protoPairs.used(),
				)
			}
		})
	}
}

func TestNormalizeValueEntriesWithArenaClearsReusedZeroQuantity(t *testing.T) {
	arena := &constantArena{}
	seed := []IConstant{valueEntryForTest([]byte{0xaa},
		valueTokenForTest([]byte{0xbb}, big.NewInt(2)),
		valueTokenForTest([]byte{0xbb}, big.NewInt(3)),
	)}
	if _, err := normalizeValueEntriesWithArena(seed, arena); err != nil {
		t.Fatalf("normalize seed Value: %v", err)
	}
	arena.reset()

	zero := []IConstant{valueEntryForTest([]byte{0xaa},
		valueTokenForTest([]byte{0xbb}, big.NewInt(0)),
	)}
	normalized, err := normalizeValueEntriesWithArena(zero, arena)
	if err != nil {
		t.Fatalf("normalize zero Value after arena reuse: %v", err)
	}
	if len(normalized) != 0 {
		t.Fatalf(
			"zero Value normalized to %s, want empty Value",
			valuePrettyForTest(newOwnedValue(normalized)),
		)
	}
}

func valueEntryForTest(policyID []byte, tokens ...IConstant) IConstant {
	return &ProtoPair{
		FstType: valueEntryType.First,
		SndType: valueEntryType.Second,
		First:   &ByteString{Inner: policyID},
		Second: WrapProtoList(valueEntryType.Second.(*TList).Typ,
			tokens),
	}
}

func valueTokenForTest(tokenID []byte, quantity *big.Int) IConstant {
	tokenType := valueEntryType.Second.(*TList).Typ.(*TPair)
	return &ProtoPair{
		FstType: tokenType.First,
		SndType: tokenType.Second,
		First:   &ByteString{Inner: tokenID},
		Second:  newInteger(quantity),
	}
}

func valuePrettyForTest(value *Value) string {
	return Pretty(&Program[DeBruijn]{
		Version: lang.LanguageVersionV4,
		Term:    &Constant{Con: value},
	})
}

func valueTextPrettyForTest(t testing.TB, valueText string) string {
	t.Helper()
	program, err := Parse(valueProgram(valueText))
	if err != nil {
		t.Fatalf("parse expected value: %v", err)
	}
	return Pretty(program)
}

func TestEncodeRejectsMalformedDataValue(t *testing.T) {
	t.Parallel()
	tokens := data.WrapMap([][2]data.PlutusData{{
		data.NewByteString([]byte{1}),
		data.NewInteger(new(big.Int)),
	}})
	inner := data.WrapMap([][2]data.PlutusData{{
		data.NewByteString([]byte{1}),
		tokens,
	}})
	_, err := Encode(&Program[DeBruijn]{
		Version: lang.LanguageVersionV4,
		Term: &Constant{Con: &Data{
			Inner: &data.Value{Inner: inner},
		}},
	})
	if !errors.Is(err, errValueData) {
		t.Fatalf("Encode error = %v, want %v", err, errValueData)
	}
}

func TestParseValueRejectsInvalidPrefix(t *testing.T) {
	long := strings.Repeat("01", 33)
	limit := new(big.Int).Lsh(big.NewInt(1), 127).String()
	invalid := map[string]struct{ text, errorText string }{
		"policy key": {
			`[(#` + long + `, [(#bb, 1)]), malformed]`,
			"key exceeds",
		},
		"token key": {
			`[(#aa, [(#` + long + `, 1), malformed])]`,
			"key exceeds",
		},
		"quantity": {
			`[(#aa, [(#bb, ` + limit + `), malformed])]`,
			"quantity out of signed 128-bit range",
		},
		"zero quantity": {`[(#aa, [(#bb, 0), malformed])]`, "zero quantity"},
		"duplicate policy": {
			`[(#aa, [(#bb, 1)]), (#aa, malformed)]`,
			"policy keys must be strictly ascending",
		},
		"duplicate token": {
			`[(#aa, [(#bb, 1), (#bb, malformed)])]`,
			"token keys must be strictly ascending",
		},
		"empty tokens": {`[(#aa, []), malformed]`, "empty token map"},
	}
	for _, name := range []string{"policy key", "token key", "quantity"} {
		tc := invalid[name]
		t.Run(name, func(t *testing.T) {
			_, err := Parse(valueProgram(tc.text))
			if err == nil || !strings.Contains(err.Error(), tc.errorText) {
				t.Fatalf(
					"Parse error = %v, want prefix validation error %q before malformed suffix",
					err,
					tc.errorText,
				)
			}
		})
	}
}

func TestValueValidationAllocationBound(t *testing.T) {
	entries := make([]IConstant, 1024)
	for i := range entries {
		entries[i] = &ProtoPair{
			First: &ByteString{Inner: []byte{byte(i >> 8), byte(i)}},
			Second: WrapProtoList(nil, []IConstant{&ProtoPair{
				First: &ByteString{
					Inner: []byte{1},
				}, Second: newInteger(big.NewInt(1)),
			}}),
		}
	}
	allocs := testing.AllocsPerRun(10, func() {
		if err := validateValueEntries(entries); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 1 {
		t.Fatalf(
			"validating 1024 policies allocated %.0f objects, want at most 1",
			allocs,
		)
	}
}
