package syn

import "testing"

func TestPQBuiltinsRoundTrip(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"verifyMlDsaSignature",
		"verifySlhDsaSignature",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			program, err := Parse("(program 1.1.0 (builtin " + name + "))")
			if err != nil {
				t.Fatal(err)
			}
			dbProgram, err := NameToDeBruijn(program)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := Encode[DeBruijn](dbProgram)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := Decode[DeBruijn](encoded)
			if err != nil {
				t.Fatal(err)
			}
			term, ok := decoded.Term.(*Builtin)
			if !ok || term.DefaultFunction.String() != name {
				t.Fatalf("decoded %#v, want builtin %s", decoded.Term, name)
			}
			reparsed, err := Parse(Pretty[DeBruijn](decoded))
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := reparsed.Term.(*Builtin); !ok ||
				got.DefaultFunction != term.DefaultFunction {
				t.Fatalf("reparsed %#v, want builtin %s", reparsed.Term, name)
			}
			// No ledger language admits the program at phase 1.
			for proto := uint(9); proto <= 13; proto++ {
				for _, language := range [][3]uint32{
					{1, 0, 0}, {1, 1, 0}, {1, 2, 0}, {1, 3, 0},
				} {
					_, err := ParseWithContext(
						"(program 1.0.0 (builtin "+name+"))",
						ProgramContext{LedgerLanguage: language, ProtocolMajor: proto},
					)
					if err == nil {
						t.Fatalf("language %v protocol %d accepted %s", language, proto, name)
					}
				}
			}
		})
	}
}

// The prototype opt-in admits the two builtins in V3 and V4 only, in both the
// text and FLAT decoders, and admits no other unreleased builtin.
func TestPQBuiltinsProgramContextOptIn(t *testing.T) {
	t.Parallel()
	for name, term := range map[string]string{
		"verifyMlDsaSignature":  "(builtin verifyMlDsaSignature)",
		"verifySlhDsaSignature": "(builtin verifySlhDsaSignature)",
		"dropList":              "(force (builtin dropList))",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			text := "(program 1.0.0 " + term + ")"
			program, err := Parse(text)
			if err != nil {
				t.Fatal(err)
			}
			dbProgram, err := NameToDeBruijn(program)
			if err != nil {
				t.Fatal(err)
			}
			flat, err := Encode[DeBruijn](dbProgram)
			if err != nil {
				t.Fatal(err)
			}
			for _, language := range []struct {
				version [3]uint32
				proto   uint
			}{
				{[3]uint32{1, 0, 0}, 9},
				{[3]uint32{1, 1, 0}, 9},
				{[3]uint32{1, 2, 0}, 9},
				{[3]uint32{1, 3, 0}, 12},
			} {
				// dropList is released to every language at protocol 11.
				if name == "dropList" && language.proto >= 11 {
					continue
				}
				programContext := ProgramContext{
					LedgerLanguage:   language.version,
					ProtocolMajor:    language.proto,
					CIP0206Prototype: true,
				}
				want := name != "dropList" && language.version[1] >= 2
				_, textErr := ParseWithContext(text, programContext)
				_, flatErr := DecodeDeBruijnWithContext(flat, programContext)
				if (textErr == nil) != want || (flatErr == nil) != want {
					t.Fatalf(
						"language %v: text error %v, FLAT error %v, want accepted=%t",
						language.version, textErr, flatErr, want,
					)
				}
			}
		})
	}
}
