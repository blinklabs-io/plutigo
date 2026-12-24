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
	"testing"

	"github.com/blinklabs-io/plutigo/builtin"
	"github.com/blinklabs-io/plutigo/syn"
)

var benchmarkHashResult byte

func BenchmarkHashResultBuiltin(b *testing.B) {
	for _, tc := range []struct {
		name string
		fn   builtin.DefaultFunction
		eval func(*Machine[syn.DeBruijn], *Builtin[syn.DeBruijn]) (Value[syn.DeBruijn], error)
	}{
		{"sha2_256", builtin.Sha2_256, sha2256[syn.DeBruijn]},
		{"sha3_256", builtin.Sha3_256, sha3256[syn.DeBruijn]},
		{"blake2b_256", builtin.Blake2b_256, blake2B256[syn.DeBruijn]},
	} {
		for _, input := range []struct {
			name string
			size int
		}{{"32", 32}, {"4096", 4096}} {
			b.Run(tc.name+"/size="+input.name, func(b *testing.B) {
				m := newTestMachine()
				inputBytes := bytes.Repeat([]byte{0x42}, input.size)
				call := (&Builtin[syn.DeBruijn]{Func: tc.fn}).ApplyArg(
					&Constant{Constant: &syn.ByteString{Inner: inputBytes}},
				)
				b.ReportAllocs()
				for b.Loop() {
					m.ExBudget = DefaultExBudget
					result, err := tc.eval(m, call)
					if err != nil {
						b.Fatal(err)
					}
					benchmarkHashResult = result.(*Constant).Constant.(*syn.ByteString).Inner[0]
					m.resetValueArenas()
				}
			})
		}
	}
}
