package cek

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/cloudflare/circl/sign/slhdsa"
)

// The default costs in cost_model_builtins.go are derived from these two
// benchmarks: verification of each parameter set against plutigo's uncached
// Ed25519 path, at the same message lengths.

var pqBenchMessageLengths = []int{0, 32, 1024, 16384}

func pqBenchObject(algID uint16, kind byte, body []byte) []byte {
	obj := binary.BigEndian.AppendUint16([]byte{pqVersion}, algID)
	return append(append(obj, kind), body...)
}

func benchmarkPQScheme(
	b *testing.B,
	name string,
	schemes map[uint16]pqScheme,
	algID uint16,
	publicKey []byte,
	sign func([]byte) ([]byte, error),
) {
	pk := pqBenchObject(algID, pqKindPublicKey, publicKey)
	for _, n := range pqBenchMessageLengths {
		message := make([]byte, n)
		signature, err := sign(message)
		if err != nil {
			b.Fatal(err)
		}
		sig := pqBenchObject(algID, pqKindSignature, signature)
		b.Run(fmt.Sprintf("%s/msg=%d", name, n), func(b *testing.B) {
			for b.Loop() {
				ok, err := verifyPQObjects(schemes, pk, message, sig)
				if err != nil || !ok {
					b.Fatal(ok, err)
				}
			}
		})
	}
}

func BenchmarkPQVerify(b *testing.B) {
	for _, set := range []struct {
		name   string
		algID  uint16
		params mldsa.Parameters
	}{
		{"ML-DSA-44", pqAlgMlDsa44, mldsa.MLDSA44()},
		{"ML-DSA-65", pqAlgMlDsa65, mldsa.MLDSA65()},
		{"ML-DSA-87", pqAlgMlDsa87, mldsa.MLDSA87()},
	} {
		key, err := mldsa.GenerateKey(set.params)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkPQScheme(
			b, set.name, mlDsaSchemes, set.algID, key.PublicKey().Bytes(),
			func(message []byte) ([]byte, error) {
				return key.SignDeterministic(message, &mldsa.Options{})
			},
		)
	}
	public, private, err := slhdsa.GenerateKey(rand.Reader, slhdsa.SHA2_128s)
	if err != nil {
		b.Fatal(err)
	}
	encoded, err := public.MarshalBinary()
	if err != nil {
		b.Fatal(err)
	}
	benchmarkPQScheme(
		b, "SLH-DSA-SHA2-128s", slhDsaSchemes, pqAlgSlhDsaSha2128s, encoded,
		func(message []byte) ([]byte, error) {
			return slhdsa.SignDeterministic(&private, slhdsa.NewMessage(message), nil)
		},
	)
}

func BenchmarkPQEd25519Baseline(b *testing.B) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range pqBenchMessageLengths {
		message := make([]byte, n)
		signature := ed25519.Sign(private, message)
		b.Run(fmt.Sprintf("msg=%d", n), func(b *testing.B) {
			for b.Loop() {
				if !ed25519VerifyStrict(public, message, signature) {
					b.Fatal("verification failed")
				}
			}
		})
	}
}
