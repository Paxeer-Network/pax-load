# Implementation Plan: Contract deployment and the contract registry

**Branch**: `contract-deployment-registry` | **Date**: 2026-08-22 | **Spec**: `specs/contract-deployment-registry/spec.md`

**Input**: Feature specification from `specs/contract-deployment-registry/spec.md`

## Summary

A run gets a contract's address from a registry compiled into the binary, or from
a chain file the deployment supplies. It deploys only when neither holds one. It
verifies the code at a recorded address before it sends load, and fails rather
than redeploying on a mismatch.

The registry lives in its own package. It imports no sei-load package other than
the contract bindings. That boundary is the plan's spine. The nightly harness
that creates a chain and deploys contracts cares nothing for offered rate,
scenarios, or metrics.

## Technical Context

**Language/Version**: Go 1.25.1, per `go.mod` and the CI matrix.

**Primary Dependencies**: `go-ethereum`, for `abi`, `bind`, `ethclient` and
`common.Address`. `generator/bindings`, for bytecode and bind functions. No new
module.

**Storage**: JSON files in the repo, compiled in with `embed`. One file per
chain. A deployment supplies an extra file by path.

**Testing**: `go test`, `testify/require`, and the repo's mock chain. A package
boundary test using `go list -deps`.

**Target Platform**: Linux container, run as a Kubernetes Deployment or Job, and
run locally.

**Project Type**: Single Go module, command plus packages.

**Performance Goals**: Startup only. Verification costs one `eth_getCode` per
contract, not per account or transaction.

**Constraints**: The registry package imports no sei-load package other than the
bindings. No Kubernetes API. No S3 fetch. No network call for chain identity.

**Scale/Scope**: Six contracts exist. Four long-lived chains, plus one ephemeral
chain per nightly run. A scenario holds one contract today.

## Constitution Check

*GATE: passed before Phase 0. Re-checked after Phase 1.*

| Principle | Assessment |
|---|---|
| I. Verify before claiming done | Every requirement has a named test in the spec's Verification section. The boundary in CDR-017 is machine-checkable with `go list -deps`. Each new assertion gets a deliberate break before it counts. |
| II. Interfaces first, two-way doors | Phase 1 delivers the exact types and signatures before any task. **One one-way door: the registry file format.** Once a committed file exists, changing its shape is a migration. It needs sign-off at Phase 1, not at implementation. |
| III. Idiomatic Go, package pattern wins | The registry is a leaf package, which `config` and `generator/bindings` already are. It reuses `ContractBindFunc[T]`, the repo's existing shape, rather than inventing a loader. |
| IV. Smallest slice | The spec's Deferred section names four cuts with un-defer conditions. Phase 1 adds one more: this plan does not change `ContractDeployer[T]`. |
| V. Simplified Technical English | `vale specs/` gates it, and reports no errors and no warnings. |

**No violations to justify.** Complexity Tracking stays empty.

### The gate that needed a decision

`ContractDeployer[T]` is generic over one contract type, so a scenario holds one
address. CDR-005 keys the registry by contract role, which implies more than one.

This plan does **not** change that interface. The registry stores a role-keyed
map because changing the file format later is the one-way door, and the interface
is not. A scenario with one contract reads the single role. When TokenOps needs
three, it changes `ContractDeployer[T]` and finds the registry already shaped for
it.

Recorded here so a reader sees the choice rather than inferring it from the code.

## Project Structure

### Documentation (this feature)

```text
specs/contract-deployment-registry/
├── spec.md              # 20 requirements, CDR-001 to CDR-020
├── plan.md              # This file
├── research.md          # Phase 0: the four unknowns and how they resolved
├── data-model.md        # Phase 1: the file format and the Go types
├── contracts/           # Phase 1: the package's exported surface
├── quickstart.md        # Phase 1: adding a chain, and running against one
└── tasks.md             # Phase 2, from /speckit-tasks
```

### Source code

```text
registry/                     # new leaf package, CDR-017
├── registry.go               # Registry, Lookup, the embedded files
├── chains/                   # one JSON file per known chain, embedded
│   ├── arctic-1.json
│   ├── atlantic-2.json
│   └── pacific-1.json
├── deploy.go                 # deploying a contract and reporting the entry
├── verify.go                 # the code check, CDR-006 to CDR-008
├── registry_test.go
└── boundary_test.go          # CDR-017, via go list -deps

config/config.go              # Scenario gains the force-deploy flag, CDR-016
generator/generator.go        # deployAll consults the registry before deploying
main.go                       # a flag for the supplied chain file, CDR-019
```

**Structure Decision**: a new leaf package `registry/`, beside `config/` rather
than under `generator/`. Placing it under `generator/` would put it inside the
tree it is forbidden to depend on, and would hide the boundary. The
chain files sit inside the package so `embed` reaches them.

## Phase 0: research

Four unknowns. `research.md` records each, with what settled it.

1. What a chain file holds, and how a run identifies its chain. Settled by the
   clarification session: chain id and genesis hash, with the S3 URI as
   provenance.
2. How to get a runtime code hash that a later run reproduces. `Bin` is
   creation bytecode, so the registry records what `eth_getCode` returned at
   deployment.
3. Whether `embed` reaches a subdirectory of the package. It does, with
   `//go:embed chains/*.json`.
4. What the harness fills a chain file from. `SeiNetwork.Status.GenesisHash` and
   `GenesisS3URI`, both already published by the controller.

None remains open. No `NEEDS CLARIFICATION` markers survive into Phase 1.

## Phase 1: design

`data-model.md` fixes the file format and the Go types. `contracts/` fixes the
package's exported surface, which is what the generator and the harness both
call. `quickstart.md` states how an operator adds a chain, and how a deployment
supplies one.

The order matters. The file format is the one-way door, so it gets written and
signed off before any code depends on it.

## Post-design Constitution re-check

Run at the end of Phase 1. One gate does not clear on its own.

| Principle | Post-design |
|---|---|
| I. Verify before claiming done | Holds. `contracts/registry-api.md` gives `MismatchError` a named type, so a test asserts the failure rather than matching a string. |
| II. Interfaces first, two-way doors | **Signatures delivered. The one-way door is now concrete and needs sign-off.** The chain file format in `data-model.md` becomes a migration the moment a committed file exists. Tasks MUST NOT start before an operator approves it. |
| III. Idiomatic Go, package pattern wins | Holds. `Chain`/`Contract` return two values because a miss is ordinary, matching the repo's map-lookup shape. `CodeReader` is one method, so `*ethclient.Client` satisfies it without an adapter. |
| IV. Smallest slice | Holds, and tightened. Phase 1 keeps deployment in `ContractScenarioBase` rather than moving `ContractDeployer[T]` and four implementors. The registry looks up, verifies, and records. |
| V. Simplified Technical English | Holds. `vale` reports no prose findings across all Phase 1 artifacts. |

**Gate result: proceed to tasks once an operator approves the file format.**
Nothing else blocks. No Complexity Tracking entries.

## Complexity Tracking

No Constitution Check violations. This section stays empty.
