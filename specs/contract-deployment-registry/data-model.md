# Data model: the chain file and the registry types

Phase 1 output. The file format is the one-way door in this feature: once a
committed file exists, changing its shape is a migration. It comes first, and it
needs sign-off before code depends on it.

## The chain file

One file per chain. Files the binary knows live in `registry/chains/` and compile
in. A deployment supplies an extra file by path.

```json
{
  "chainId": 713715,
  "chainName": "arctic-1",
  "genesisHash": "3f1a…64 hex chars…9c",
  "genesisS3URI": "s3://prod-sei-k8s-genesis-artifacts/arctic-1/genesis.json",
  "contracts": [
    {
      "name": "storagerw",
      "address": "0x1234567890123456789012345678901234567890",
      "codeHash": "0xabcd…"
    }
  ]
}
```

### Field by field

| Field | Type | Required | Why it is here |
| -- | -- | -- | -- |
| `chainId` | number | yes | The EVM chain id. Half the identity, and what a transaction signs against. |
| `chainName` | string | yes | For a human and for an error message. Never matched on. |
| `genesisHash` | string | yes | The other half of the identity. Bare hex, no algorithm prefix, matching `SeiNetwork.Status.GenesisHash`. |
| `genesisS3URI` | string | no | Provenance. Where the genesis came from. Never matched on. |
| `contracts` | array | yes | The contracts on this chain, each named. An empty array means the chain carries none yet. |
| `contracts[].name` | string | yes | The contract's name, which a scenario asks for. |
| `contracts[].address` | string | yes | The deployed address. |
| `contracts[].codeHash` | string | yes | Keccak-256 of the runtime code, observed at deployment. |

### Three decisions inside the format

**`chainName` and `genesisS3URI` are never matched on.** CDR-015 matches on
`chainId` and `genesisHash`. Both other fields exist for a human reading a
failure. Recording that here stops a later reader from treating either as a key.

**`codeHash` is Keccak-256, not SHA-256.** The EVM already defines an account's
code hash as Keccak-256 of its runtime code. A reader can therefore check this
value against chain state, not only against `eth_getCode`. `genesisHash` stays
SHA-256: the controller defines it, and this file does not redefine it. Two
hashes in one file use two algorithms, which is worth stating rather than
discovering.

**`contracts` is a list, not a map keyed by scenario.** CDR-005. A scenario is a
list of contracts, and most files hold a list of one today. The shape does not
change when TokenOps needs three.

## Go types

In package `registry`.

```go
// Contract is one named contract on one chain. A scenario is a list of these,
// and a list of one is ordinary.
type Contract struct {
    Name     string         `json:"name"`
    Address  common.Address `json:"address"`
    CodeHash common.Hash    `json:"codeHash"`
}

// Chain is one chain and the contracts deployed on it.
type Chain struct {
    ChainID      int64      `json:"chainId"`
    ChainName    string     `json:"chainName"`
    GenesisHash  string     `json:"genesisHash"`
    GenesisS3URI string     `json:"genesisS3URI,omitempty"`
    Contracts    []Contract `json:"contracts"`
}

// Registry holds every chain the binary carries, plus any the deployment
// supplied.
type Registry struct {
    chains map[chainKey]Chain
}

// chainKey is what CDR-015 matches on, and nothing else.
type chainKey struct {
    chainID     int64
    genesisHash string
}
```

`common.Address` and `common.Hash` already marshal to and from hex strings, so
the JSON shape above needs no custom marshaller.

## What the types deliberately do not hold

**No ABI, and no bytecode.** Those live in `generator/bindings`, which the
registry imports. Duplicating them in a chain file would let the file and the
binding disagree, and CDR-007 exists to detect exactly that disagreement.

**No deployer key, and no endpoint.** A chain file describes a chain, not how to
reach it. The run already has endpoints from its profile.

**No timestamps, and no provenance beyond the S3 URI.** Git holds when an entry
landed and who committed it.

## Where deployment stays

The registry looks up, verifies, and records. It does not deploy.

`ContractScenarioBase.Deploy` already deploys, and moving it would mean moving
`ContractDeployer[T]` and its four implementors into the registry package. That
is a refactor this feature does not need: CDR-003 deploys when no entry exists,
and the scenario already knows how.

The flow: a preparation step asks the registry for each contract the profile needs.
It deploys where the registry has nothing. It binds every result with one client,
and hands each scenario its bound contracts. The scenario never sees an address
(CDR-021).

Un-defer when an operator needs to deploy without starting a run. The spec's
Deferred section already names that as the deploy subcommand.
