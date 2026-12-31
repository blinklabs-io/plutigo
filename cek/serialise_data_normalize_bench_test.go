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
	"math/big"
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/data"
	"github.com/blinklabs-io/plutigo/syn"
)

var serialiseDataNormalizeBenchmarkResult Value[syn.DeBruijn]

func BenchmarkSerialiseDataNormalize(b *testing.B) {
	one := data.NewInteger(big.NewInt(1))
	noncanonical, err := data.Decode([]byte{0x81, 0x01})
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data data.PlutusData
	}{
		{"integer", one},
		{"list_one", data.NewList(one)},
		{"list_many", data.NewList(one, one, one, one, one, one, one, one)},
		{"nested", data.NewList(data.NewList(data.NewList(one)))},
		{"map", data.NewMap([][2]data.PlutusData{{one, one}})},
		{"noncanonical", noncanonical},
	} {
		b.Run(tc.name, func(b *testing.B) {
			m := newTestMachine()
			call := newTestBuiltin(builtin.SerialiseData).
				ApplyArg(&Constant{Constant: &syn.Data{Inner: tc.data}})
			b.ReportAllocs()
			for b.Loop() {
				m.ExBudget = DefaultExBudget
				value, err := serialiseData(m, call)
				if err != nil {
					b.Fatal(err)
				}
				serialiseDataNormalizeBenchmarkResult = value
			}
		})
	}
}
