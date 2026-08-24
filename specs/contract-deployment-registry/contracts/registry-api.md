# Contract: the registry package's exported surface

Phase 1 output. These are the signatures the generator and the harness call. They
come before implementation, per the constitution's second principle.

## Loading

```go
// Load returns the registry the binary carries, with any supplied files layered
// over it. A supplied file naming a chain the binary carries replaces that
// chain's entry, and Load records which source won (CDR-018, CDR-019, CDR-020).
func Load(paths ...string) (*Registry, error)

// Sources reports which file supplied each chain, for the run to log.
func (r *Registry) Sources() map[string]string
```

`Load()` with no paths returns the embedded registry alone. That is the long-lived
chain case, and it touches no disk and no network.

## Lookup

```go
// Chain returns the entry matching both the chain id and the genesis hash
// (CDR-015). It reports false when no entry matches either.
func (r *Registry) Chain(chainID int64, genesisHash string) (Chain, bool)

// HasChainID reports whether any chain carries this id, whatever its genesis
// hash. It separates two cases a Chain miss collapses: the registry describes
// this chain and the run named the wrong genesis hash, or the registry does not
// describe it at all. The first is a misconfiguration; the second is an ordinary
// deploy.
func (r *Registry) HasChainID(chainID int64) bool

// Contract returns one named contract. It reports false when the chain carries
// no entry for that name, which is the deploy case (CDR-003).
func (c Chain) Contract(name string) (Contract, bool)
```

Two returns rather than an error. A missing chain and a missing contract are both
ordinary, and both lead to a deployment rather than a failure.

## Verification

```go
// CodeReader is the one chain call this package makes. *ethclient.Client and
// bind.ContractBackend both satisfy it, and a test supplies a fake.
type CodeReader interface {
    CodeAt(ctx context.Context, account common.Address, block *big.Int) ([]byte, error)
}

// Verify checks that the code at the recorded address hashes to the recorded
// hash (CDR-006, CDR-007). It returns a *MismatchError naming the chain, the
// contract, the address, and both hashes (CDR-008). It never deploys (CDR-009).
func Verify(ctx context.Context, code CodeReader, chain Chain, name string) error

// MismatchError is the failure CDR-008 describes. It is a distinct type so a
// caller can tell a stale registry from a dial failure.
type MismatchError struct {
    ChainName    string
    ChainID      int64
    ContractName string
    Address      common.Address
    Want         common.Hash // recorded at deployment
    Got          common.Hash // observed now; the zero hash means no code
}

func (e *MismatchError) Error() string

// VerifyHasCode checks that an address holds any contract code. It is the check
// for an address the registry does not describe, where there is no recorded hash
// to compare against — a profile's explicit contractAddress (CDR-004).
//
// Without it a typo produces a full run of green metrics: the calls succeed at
// the EVM layer, do nothing, and sei-load reads inclusion rather than execution.
func VerifyHasCode(ctx context.Context, code CodeReader, addr common.Address) error
```

`Got` holds the zero hash for the absent-code case. A caller therefore needs one
error type, not two, and the message tells the two apart.

## Recording

```go
// Record reads the code at a freshly deployed address and returns the entry to
// write (CDR-010). It does not write anything.
func Record(ctx context.Context, code CodeReader, name string,
    addr common.Address) (Contract, error)

// WriteChain writes a chain file for an operator to review and commit. It fails
// if path names a file inside the embedded chains directory (CDR-011).
func WriteChain(path string, chain Chain) error
```

`WriteChain` refusing to write into `registry/chains/` is what makes CDR-011
enforceable rather than a convention. Pointing a run at the committed registry
still does not let it edit that registry.

## What the generator calls

`Resolve` answers one question: does this contract already exist on this chain?

```go
// Resolve returns the address for a named contract, and reports whether the
// caller needs to deploy. It verifies first (CDR-006, CDR-007).
func Resolve(ctx context.Context, code CodeReader, r *Registry,
    chainID int64, genesisHash, name string) (common.Address, bool, error)
```

It returns `(addr, false, nil)` to bind, `(zero, true, nil)` to deploy, and an
error when a recorded address failed verification. A profile forcing a deployment
(CDR-016) does not call it.

## What the config contributes

Two fields on `config.Scenario` steer resolution without reaching the registry:

- `contractAddress` binds an address deployed outside this repo. It skips the
  registry and calls `VerifyHasCode` (CDR-004).
- `forceDeploy` deploys even where an entry exists (CDR-016).

A third names the key rather than steering the lookup:

- `contractKey` overrides the key the registry records this contract under. It
  defaults to the scenario's name, lowercased. Give each run its own key where two
  runs on one chain need separate contracts.

`config.LoadConfig` carries `genesisHash`, `chainFiles` and `chainRecordPath`, and
`ValidateRecording` rejects a run that would record without a genesis hash — the
run would otherwise deploy every contract and then fail the write.

`Resolve` is the registry's whole contribution. Binding is the caller's, and the
caller does it once for every contract the profile needs, before load generation
starts.

## The seam load generation sees

A scenario receives a bound contract and never an address (CDR-021). The
hand-off already exists on `ContractDeployer[T]`:

```go
GetBindFunc() ContractBindFunc[T]   // the caller uses this to bind
SetContract(contract *T)            // the caller hands the instance over
```

The preparation step lives outside `registry` and outside the scenario. It:

1. groups the profile's scenarios by the key that names their contract, and
   rejects a group whose members disagree on how to choose that address,
2. calls `Resolve` for each group (CDR-022), deploying nothing yet,
3. deploys every contract the registry did not name,
4. binds each result with one client (CDR-023), which is not the client that
   sends load, and calls `SetContract` on each scenario,
5. records what it deployed, where the run asked for that.

Steps 2 and 3 are separate on purpose. A stale entry on the last scenario would
otherwise leave a contract from the first one deployed, paid for, and recorded
nowhere. AS-3.3 states the rule.

`AttachScenario` goes away. It takes an address, dials its own client, binds, and
panics on failure. This step now owns those three concerns, and turns that
panic into an error.

A scenario is then a struct holding its bound contracts and its config. It shapes
transactions and knows nothing about where they came from.

The binding client is not on the load path. `CreateTransactionOpts` sets
`auth.NoSend`, so a bound contract hands the transaction back rather than sending
it, and the sender's own per-endpoint clients do the sending. One client for
binding and code reads is therefore not a throughput concern.

## The boundary

```go
// registry imports, in full:
//   context, encoding/json, embed, fmt, math/big, os, path/filepath
//   github.com/ethereum/go-ethereum/common
//   github.com/ethereum/go-ethereum/crypto
//   github.com/sei-protocol/sei-load/generator/bindings
```

CDR-017 asserts this with `go list -deps`. `generator/bindings` is the one
sei-load import, and it is itself a leaf.

Note what is absent: no `config`, no `types`, no `generator`, no `sender`, no
`stats`, and no `ethclient`. `Resolve` takes a `CodeReader`, so the caller owns
the client.
