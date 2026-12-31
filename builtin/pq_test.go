package builtin

import "testing"

// The CIP-0206 builtins are defined but exposed by no ledger language at any
// protocol version.
func TestPQBuiltinsAreUnreleased(t *testing.T) {
	t.Parallel()
	for name, tag := range map[string]byte{
		"verifyMlDsaSignature":  106,
		"verifySlhDsaSignature": 107,
	} {
		fn, err := FromByte(tag)
		if err != nil {
			t.Fatalf("FromByte(%d): %v", tag, err)
		}
		if Builtins[name] != fn || fn.String() != name {
			t.Fatalf("tag %d is %s, want %s", tag, fn, name)
		}
		if fn.Arity() != 3 || fn.ForceCount() != 0 {
			t.Fatalf("%s arity %d forces %d", name, fn.Arity(), fn.ForceCount())
		}
		for version := PlutusV1; version <= PlutusV4; version++ {
			if fn.IsAvailableIn(version) {
				t.Errorf("%s available in V%d", name, version)
			}
			// 0 is the language-only gate; 64 is past every known protocol.
			for proto := uint(0); proto <= 64; proto++ {
				if fn.IsAvailableInWithProto(version, proto) {
					t.Errorf("%s available in V%d at protocol %d", name, version, proto)
				}
			}
		}
		if !fn.IsAvailableInWithProto(PlutusVUnreleased, 0) {
			t.Errorf("%s not available at PlutusVUnreleased", name)
		}
	}
}
