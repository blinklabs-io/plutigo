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

// Post-quantum signature verification builtins of CIP-0206. Keys and
// signatures are versioned objects: version 0x01, a big-endian uint16 scheme
// identifier, a kind byte and the FIPS 204 or FIPS 205 encoding. A malformed
// object fails evaluation; a well formed one that does not verify is False.

package cek

import (
	"crypto/mldsa"
	"encoding/binary"
	"fmt"

	"github.com/blinklabs-io/plutigo/syn"
	"github.com/cloudflare/circl/sign/slhdsa"
)

const (
	pqVersion       byte = 0x01
	pqKindPublicKey byte = 0x01
	pqKindSignature byte = 0x02
	pqHeaderSize         = 4

	pqAlgMlDsa44        uint16 = 0x0001
	pqAlgMlDsa65        uint16 = 0x0002
	pqAlgMlDsa87        uint16 = 0x0003
	pqAlgSlhDsaSha2128s uint16 = 0x0004
)

type pqScheme struct {
	publicKeySize int
	signatureSize int
	// verify is only called with bodies of exactly the sizes above.
	verify func(publicKey, message, signature []byte) (bool, error)
}

var mlDsaSchemes = map[uint16]pqScheme{
	pqAlgMlDsa44: mlDsaScheme(mldsa.MLDSA44()),
	pqAlgMlDsa65: mlDsaScheme(mldsa.MLDSA65()),
	pqAlgMlDsa87: mlDsaScheme(mldsa.MLDSA87()),
}

var slhDsaSchemes = map[uint16]pqScheme{
	pqAlgSlhDsaSha2128s: {
		publicKeySize: 32,
		signatureSize: 7856,
		verify:        verifySlhDsaSha2128s,
	},
}

func mlDsaScheme(params mldsa.Parameters) pqScheme {
	return pqScheme{
		publicKeySize: params.PublicKeySize(),
		signatureSize: params.SignatureSize(),
		verify: func(publicKey, message, signature []byte) (bool, error) {
			key, err := mldsa.NewPublicKey(params, publicKey)
			if err != nil {
				return false, err
			}
			// nil options select pure ML-DSA with an empty context.
			return mldsa.Verify(key, message, signature, nil) == nil, nil
		},
	}
}

func verifySlhDsaSha2128s(publicKey, message, signature []byte) (bool, error) {
	key := slhdsa.PublicKey{ID: slhdsa.SHA2_128s}
	if err := key.UnmarshalBinary(publicKey); err != nil {
		return false, err
	}
	return slhdsa.Verify(&key, slhdsa.NewMessage(message), signature, nil), nil
}

// decodePQObject checks the header of a versioned object and returns its
// scheme identifier and body.
func decodePQObject(obj []byte, kind byte) (uint16, []byte, error) {
	if len(obj) < pqHeaderSize {
		return 0, nil, fmt.Errorf("object of %d bytes is shorter than its header", len(obj))
	}
	if obj[0] != pqVersion {
		return 0, nil, fmt.Errorf("unsupported encoding version 0x%02x", obj[0])
	}
	if obj[3] != kind {
		return 0, nil, fmt.Errorf("object kind 0x%02x, expected 0x%02x", obj[3], kind)
	}
	return binary.BigEndian.Uint16(obj[1:3]), obj[pqHeaderSize:], nil
}

// verifyPQObjects validates both objects against the family's schemes before
// any cryptography runs.
func verifyPQObjects(
	schemes map[uint16]pqScheme,
	publicKey, message, signature []byte,
) (bool, error) {
	keyAlg, keyBody, err := decodePQObject(publicKey, pqKindPublicKey)
	if err != nil {
		return false, fmt.Errorf("public key: %w", err)
	}
	sigAlg, sigBody, err := decodePQObject(signature, pqKindSignature)
	if err != nil {
		return false, fmt.Errorf("signature: %w", err)
	}
	if keyAlg != sigAlg {
		return false, fmt.Errorf(
			"public key algorithm 0x%04x does not match signature algorithm 0x%04x",
			keyAlg, sigAlg,
		)
	}
	scheme, ok := schemes[keyAlg]
	if !ok {
		return false, fmt.Errorf("unsupported algorithm 0x%04x", keyAlg)
	}
	if len(keyBody) != scheme.publicKeySize {
		return false, fmt.Errorf(
			"public key body of %d bytes, expected %d",
			len(keyBody), scheme.publicKeySize,
		)
	}
	if len(sigBody) != scheme.signatureSize {
		return false, fmt.Errorf(
			"signature body of %d bytes, expected %d",
			len(sigBody), scheme.signatureSize,
		)
	}
	return recoverPQVerify(func() (bool, error) {
		return scheme.verify(keyBody, message, sigBody)
	})
}

// recoverPQVerify turns a panic in a signature library, which decodes
// attacker-chosen bytes, into a failure of the builtin.
func recoverPQVerify(verify func() (bool, error)) (ok bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			ok, err = false, fmt.Errorf("signature verification panicked: %v", r)
		}
	}()
	return verify()
}

func verifyPQSignature[T syn.Eval](
	m *Machine[T],
	b *Builtin[T],
	schemes map[uint16]pqScheme,
) (Value[T], error) {
	b.Args.Extract(&m.argHolder, b.ArgCount)

	publicKey, err := unwrapByteString[T](m.argHolder[0])
	if err != nil {
		return nil, err
	}

	message, err := unwrapByteString[T](m.argHolder[1])
	if err != nil {
		return nil, err
	}

	signature, err := unwrapByteString[T](m.argHolder[2])
	if err != nil {
		return nil, err
	}

	err = m.CostThreeExMem(
		&b.Func,
		byteArrayExMemValue(publicKey),
		byteArrayExMemValue(message),
		byteArrayExMemValue(signature),
	)
	if err != nil {
		return nil, err
	}

	res, err := verifyPQObjects(schemes, publicKey, message, signature)
	if err != nil {
		return nil, &BuiltinError{
			Code:    ErrCodeInvalidArgument,
			Builtin: b.Func.String(),
			Message: err.Error(),
		}
	}

	return &Constant{&syn.Bool{Inner: res}}, nil
}

func verifyMlDsaSignature[T syn.Eval](
	m *Machine[T],
	b *Builtin[T],
) (Value[T], error) {
	return verifyPQSignature(m, b, mlDsaSchemes)
}

func verifySlhDsaSignature[T syn.Eval](
	m *Machine[T],
	b *Builtin[T],
) (Value[T], error) {
	return verifyPQSignature(m, b, slhDsaSchemes)
}
