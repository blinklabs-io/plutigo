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

func BenchmarkUnValueData(b *testing.B) {
	policies := make([][2]data.PlutusData, 32)
	for i := range policies {
		tokens := make([][2]data.PlutusData, 32)
		for j := range tokens {
			tokens[j] = unValueDataToken([]byte{byte(j)}, big.NewInt(int64(j+1)))
		}
		policies[i] = unValueDataPolicy([]byte{byte(i)}, tokens...)
	}
	input := data.WrapMap(policies)
	machine := newTestMachineV4()
	b.ReportAllocs()
	for b.Loop() {
		machine.ExBudget = DefaultExBudget
		fn := newTestBuiltin(builtin.UnValueData).ApplyArg(
			&Constant{&syn.Data{Inner: input}},
		)
		value, err := machine.evalBuiltinApp(fn)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkValueSink = value
	}
}
