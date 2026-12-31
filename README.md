# plutigo

An implementation of [Plutus](https://github.com/IntersectMBO/plutus) in pure Go.

This package aims to only support Untyped Plutus Core because that is all that is needed
for a full node. The other stuff like Typed Plutus Core and Plutus IR is for Plinth.

## Features

- Complete Plutus Support: Implements Untyped Plutus Core (UPLC) evaluation
- Multi-Version Support: Compatible with Plutus V1, V2, V3, and initial Plutus V4 support
- Cost Model Integration: Automatic cost model selection by Plutus version, including the published Plutus V4 parameters
- High Performance: Optimized CEK machine implementation in pure Go
- Cryptographic Operations: Full BLS12-381 support using gnark-crypto
- Comprehensive Testing: 49.9% test coverage with fuzz testing and property-based testing

## Supported CIPs

plutigo implements the following Cardano Improvement Proposals (CIPs) related to Plutus Core:

- [CIP-0042](https://cips.cardano.org/cips/cip42/): `serialiseData` builtin for CBOR serialization of Plutus Data
- [CIP-0049](https://cips.cardano.org/cips/cip49/): ECDSA and Schnorr signature verification builtins
- [CIP-0058](https://cips.cardano.org/cips/cip58/): Bitwise primitives for integers
- [CIP-0085](https://cips.cardano.org/cips/cip85/): Sums-of-products (constructor and case expressions)
- [CIP-0091](https://cips.cardano.org/cips/cip91/): Optimized builtin evaluation (no forced evaluation for saturated calls)
- [CIP-0101](https://cips.cardano.org/cips/cip101/): `keccak_256` hash function
- [CIP-0109](https://cips.cardano.org/cips/cip109/): `expModInteger` for modular exponentiation
- [CIP-0121](https://cips.cardano.org/cips/cip121/): Integer to ByteString conversions
- [CIP-0122](https://cips.cardano.org/cips/cip122/): Logical operations on ByteString
- [CIP-0123](https://cips.cardano.org/cips/cip123/): Bitwise operations on ByteString
- [CIP-0127](https://cips.cardano.org/cips/cip127/): `ripemd_160` hash function
- [CIP-0132](https://cips.cardano.org/cips/cip132/): `dropList` builtin
- [CIP-0133](https://cips.cardano.org/cips/cip133/): BLS12-381 multi-scalar multiplication
- [CIP-0138](https://cips.cardano.org/cips/cip138/): Array type and operations (`lengthOfArray`, `listToArray`, `indexArray`)
- [CIP-0153](https://cips.cardano.org/cips/cip153/): Mary-era Value builtins (`insertCoin`, `lookupCoin`, `scaleValue`, `unionValue`, `valueContains`)
- [CIP-0156](https://cips.cardano.org/cips/cip156/): `multiIndexArray` builtin for batch array indexing
- [CIP-0206](https://github.com/cardano-foundation/CIPs/tree/master/CIP-0206): ML-DSA and SLH-DSA signature verification builtins (prototype opt-in, off by default; unreleased, uncalibrated costs; see [DEVELOPMENT.md](DEVELOPMENT.md#cip-0206-prototype-builtins))
- [CIP-0381](https://cips.cardano.org/cips/cip381/): BLS12-381 pairing operations

### Testing and Conformance
All implemented CIPs include comprehensive conformance tests ensuring correct behavior and cost modeling.

Mainnet parity corpora can be executed with `plutigo-replay`; see the
[replay corpus guide](replay/README.md) for the normalized transaction format
and reporting workflow.

## Performance

plutigo is optimized for high-performance Plutus script evaluation:

### Cryptographic Operations (Go 1.26, ARM64)
- SHA256: 100 ns/op
- Blake2b-256: 325 ns/op
- Keccak-256: 814 ns/op
- Ed25519 Verify: 204 μs/op
- ECDSA Verify: 365 μs/op
- BLS12-381 G1 Add: 3.4 μs/op
- BLS12-381 Pairing: 3.4 ms/op

### Plutus Script Evaluation (Go 1.26, ARM64)
Evaluates complex smart contracts in milliseconds with accurate cost modeling.
Go 1.26 delivers ~10% faster full-script execution vs Go 1.25 across all Plutus test scripts.

## Architecture

### Core Components

- CEK Machine (`cek/`): Optimized evaluation engine with object pooling and memory-efficient state management
- Syntax Layer (`syn/`): Parser, pretty-printer, and AST transformations with De Bruijn conversion
- Builtin Functions (`builtin/`): Complete Plutus builtin function implementations
- Data Layer (`data/`): CBOR encoding/decoding for Plutus data types

### Design Decisions

- Pure Go: No CGO dependencies for better portability and security
- Memory Safety: Comprehensive nil-pointer analysis and bounds checking
- Version Compatibility: Automatic cost model and builtin selection by Plutus version
- Testing First: Property-based testing and fuzzing ensure correctness

Blake2b-256 builtin inputs from 4 KiB to 1 MiB inclusive can reuse exact-byte
hash results within one CEK evaluation; other sizes bypass the cache. The
cache retains at most 64 inputs and 1 MiB of copied input bytes, releases
those bytes on every evaluation exit, and charges the full builtin execution
cost on hits. Returned hashes have independent storage.

### Script Contexts

The `lang` package serializes Plutus V4 addresses, transaction outputs,
purposes, `TxInfoV4`, nested `TopTxInfoV4`, and `ScriptContextV4` values. It
follows the V4 constructor tags and field order, including the account-address
and nested-transaction structures. V4 calls the Observe purpose from CIP-0112
`Guarding`; both the `Guarding*V4` and `Observing*V4` names are available.

The builder takes already-derived Plutus data values. Ledger integrations such
as gouroboros remain responsible for deriving context values from a transaction
and ledger state. `TxInfoV4` has a validity range and no `isValid` field.

## Usage

### Install

```sh
go get github.com/blinklabs-io/plutigo
```

### Example

```go
package main

import (
	"context"
	"fmt"

	"github.com/blinklabs-io/plutigo/cek"
	"github.com/blinklabs-io/plutigo/lang"
	"github.com/blinklabs-io/plutigo/syn"
)

func main() {
	input := `
	(program 1.1.0
	  [
	    [
	      (builtin addInteger)
	      (con integer 1)
	    ]
	    (con integer 1)
	  ]
	)
	`

	// The ledger language and protocol version come from the caller, not from
	// the program header. EvaluateText validates the program for them before it
	// evaluates anything.
	evalCtx := cek.NewDefaultEvalContext(
		lang.LanguageVersionV3,
		cek.ProtoVersion{Major: 11},
	)
	term, consumed, err := cek.EvaluateText(
		context.Background(),
		input,
		lang.LanguageVersionV3,
		evalCtx,
		cek.DefaultExBudget,
	)
	if err != nil {
		panic(err)
	}

	fmt.Println(syn.PrettyTerm[syn.DeBruijn](term)) // Output: (con integer 2)
	fmt.Println(consumed.Cpu, consumed.Mem)
}
```

Pass the caller's `context.Context` when it has a cancellation scope.
Cancellation is cooperative and synchronous: the call returns only after CEK
evaluation and result discharge have stopped, and it does not start an
evaluator goroutine. A builtin already executing must return before the
machine can observe cancellation.

For FLAT-encoded scripts, decode with `syn.DecodeDeBruijnForExecution` and run
the term on a `cek.NewMachine`, which requires an explicit `EvalContext`. See
the [consumer guide](docs/consumer-guide.md) for protocol versions, budgets,
errors, metrics and PlutusData JSON, with runnable examples.

## Plutus Version Support

plutigo supports all major Plutus protocol versions:

- Plutus V1 (1.0.0): Alonzo era - Basic builtin functions
- Plutus V2 (1.1.0): Vasil era - Additional crypto builtins
- Plutus V3 (1.2.0+): Chang+ era - Latest features and optimizations
- Plutus V4 (1.3.0+): Initial evaluator support with the published V4 cost model parameters

The library selects cost models and builtin behavior from the Plutus ledger
language supplied by the caller and the evaluation context. On-chain callers
must use the ledger language rather than infer it from the UPLC program header.

## Development

### Prerequisites

- Go 1.27.5+
- make

### Setup

```sh
git clone https://github.com/blinklabs-io/plutigo.git
cd plutigo
go mod tidy
```

### Testing

```sh
# Run all tests
make test

# Run benchmarks
make bench

# Run use-case benchmarks with profile-guided optimization
make bench-pgo

# Run fuzz tests
make fuzz
```

`make bench-pgo` uses `tests/mainnet.pgo`, a CPU profile recorded from the
1360-validator recent mainnet replay corpus in `replay/`. Recording it on
mainnet validators rather than the use-case programs keeps the benchmark from
measuring a profile trained on itself. The profile guides compiler
optimizations only; the target architecture and CPU features still come from
the normal Go build settings.

The profile only helps while it matches the code, so re-record it with
`make pgo-profile` after changes to the evaluator or decoder hot paths. A build
without the profile is unaffected.

### Code Quality

The project maintains high code quality standards:

- Linting: Passes golangci-lint with zero issues
- Nil Safety: Passes nilaway static analysis
- Test Coverage: 49.9% coverage across all packages
- Fuzz Testing: Continuous fuzzing for parsing and evaluation

## Contributing

We welcome contributions! Please see our [Development Guide](DEVELOPMENT.md) for setup, workflow, and contribution guidelines.

For organization-wide policies, see the [Blink Labs Contributing Guide](https://github.com/blinklabs-io/.github/blob/main/CONTRIBUTING.md).
