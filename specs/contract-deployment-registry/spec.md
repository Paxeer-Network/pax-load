# Contract deployment and the contract registry

Status: DRAFT
Owner: platform
Linear: PLT-1060, implemented by PLT-1055 to PLT-1059

## Anchors

EARS · RFC 2119 · Spec Kit · idempotence · fail-closed · one-way door ·
content addressing · CREATE2

## Why this needs a specification

A contract scenario deploys its contract at the start of every run. That is
correct on a fresh chain and wrong everywhere else.

Long-lived chains make that wrong: arctic-1, atlantic-2, pacific-1, and any
standing benchmark environment. Each run leaves another copy of the contract
behind.
Every restart of the prod canary moves its contract to a new address. A metric
series spanning two restarts describes two different contracts. Nothing in the
run says the address changed.

sei-load already has the mechanism to avoid this. `TxGenerator.Attach` binds a
scenario to an address that already holds the contract, and every contract
scenario implements it. Only `mockDeployAll` calls it, which is the unit-test
path. `generatorBuilder.deployAll` always deploys, and `config.Scenario` carries
no address field. The capability exists, and no profile can reach it.

The gap is small. The hazards it opens are not, and they are the reason this is a
specification rather than a config field.

## Clarifications

### Session 2026-08-22

- Q: Where does the registry live, and in what format? → A: A JSON file in the
  sei-load repo, beside the bindings that encode against it.
- Q: What identifies a chain in a registry entry? → A: The EVM chain id and the
  genesis hash. The genesis S3 URI rides alongside as provenance, not as a key.
- Q: Can a profile force a fresh deployment when the registry has an entry? →
  A: Yes, through an explicit per-scenario opt-out.
- Q: How does a new entry reach the repo? → A: The run writes a file of its own.
  An operator reviews it and commits it. Refined on 2026-08-23, below.

### Session 2026-08-23

Three review comments on the published spec.

- Q: Is the type a role or a contract? → A: A contract. A scenario is a list of
  contracts, and a list of one is ordinary. `Role` and `Deployment` fold into one
  `Contract`, and a chain entry holds a list rather than a map.
- Q: One shared client, or one per scenario? → A: One, for resolution and
  binding. It is not on the load path: `auth.NoSend` keeps the transaction in
  hand, and the sender's own per-endpoint clients send.
- Q: What does a run write, and do concurrent runs share contracts? → A: It writes
  a chain file locally, which an operator commits to make the binary carry the
  chain. Concurrent runs on an ephemeral chain each deploy their own contracts,
  because sharing one contract would put contention in neither profile.

## The workflow this serves

This is one step of a chain, and the chain explains why the pieces divide the way
they do.

A Go harness creates a `SeiNetwork` through the controller's API. The controller
runs the genesis ceremony and reports the chain id and the genesis hash on the
resource's status. The harness then deploys sei-load against that chain, as a
Helm release of load-generating pods. It runs nightly.

Two deployment modes fall out, and they need different things.

**A chain the deployment already knows.** pacific-1, atlantic-2, arctic-1, and any
standing benchmark environment. Their contracts exist. Whoever prepares the
deployment knows which chain it targets before it starts, so the chain's identity
and its contract addresses travel with the binary. The run discovers nothing.

**A chain the harness just created.** No contracts exist. The harness holds the
chain's identity from the resource it created, and hands it to the run. The run
deploys, and reports what it deployed.

Neither mode needs sei-load to query a Kubernetes API, and neither needs it to
discover a chain it was not told about.

## Separation

The registry and the deployment machinery MUST stay separable from load
generation. They serve the harness above, which has no interest in offered rate,
scenarios, or metrics. Keeping the seam clean now costs a package boundary.
Recovering it later costs a refactor of whatever grew across it.

CDR-017 states the boundary in a form a test can check.

## Scope

This specification covers how a run obtains the address of the contract a
scenario drives: by deploying it, or by reading a recorded deployment. It covers
what the run MUST verify before it trusts a recorded address.

Out of scope: what the contracts do, how a scenario builds its calls, and how the
run funds the deployer. `funder.Deployer` already resolves the deploying account.

## Current behaviour

- `generatorBuilder.deployAll` calls `Scenario.Deploy` for every instance. No
  branch reads an address from anywhere.
- `generatorBuilder.mockDeployAll` calls `Scenario.Attach` with a generated
  address. `config.LoadConfig.MockDeploy` selects it, and only tests set it.
- `config.Scenario` has no address field.
- `ContractDeployer[T]` is generic over one contract type. A scenario holds one
  address, so a scenario needing more than one contract does not fit today.
- A binding's `MetaData.Bin` holds **creation** bytecode. `eth_getCode` returns
  **runtime** bytecode. The two differ, so a guard cannot compare them directly.
- `StorageRWv1` exposes a `VERSION` method. No other contract in the repo does,
  so an on-chain identity call is not a general mechanism.
- `config.LoadConfig` carries `ChainID`, the EVM chain id, and `SeiChainID`, a
  textual label.

## User stories

Each story states how to test it on its own, then the scenarios that say what
holds afterwards.

**Story 1. An operator runs a workload on pacific-1 and deploys nothing.**

The contracts are already there. The run reads their addresses from the registry
and starts driving load.

**Independent Test**: run a profile naming a chain the registry covers, against a
mock chain holding the recorded code. The run sends no deployment transaction.

*Acceptance scenarios*

**AS-1.1** — the run binds a recorded address.
- GIVEN the registry holds an entry for the run's chain and contract
- AND the code at that address matches the recorded hash
- WHEN the run starts
- THEN it binds that address, and sends no deployment

**AS-1.2** — the run resolves only what its profile drives.
- GIVEN a profile driving one scenario
- AND a registry entry holding more than one contract
- WHEN the run starts
- THEN it reads the code of that scenario's contract only

**AS-1.3** — a scenario holds no address.
- GIVEN the run has started
- WHEN a scenario builds a transaction
- THEN it holds a bound contract, and no field of it holds an address

**Story 2. An operator brings up a new chain and records what the run deployed.**

No registry entry exists. The run deploys, and it emits an entry an operator can
commit.

**Independent Test**: run against a chain absent from the registry. The run
deploys, and it writes an entry naming the chain, the contract, the address, and
the code hash it observed.

*Acceptance scenarios*

**AS-2.1** — an unknown chain deploys.
- GIVEN no registry entry for the run's chain
- WHEN the run starts
- THEN it deploys each contract its profile needs, and binds what it deployed

**AS-2.2** — the run records what it deployed.
- GIVEN the run deployed a contract
- WHEN it finishes startup
- THEN it writes a chain file holding the chain id, the genesis hash, the
  contract name, the address, and the code hash it read back

**AS-2.3** — the compiled-in registry stays read-only.
- GIVEN a path inside the compiled-in chains directory
- WHEN the run tries to write there
- THEN it fails, and writes nothing

**AS-2.4** — a supplied file wins.
- GIVEN a supplied chain file naming a chain the binary also carries
- WHEN the run loads the registry
- THEN the supplied file wins, and the run logs which source it used

**Story 3. A stale entry fails the run instead of corrupting it.**

A devnet keeps its chain id across a re-genesis. The recorded address now holds
nothing, or holds different code.

**Independent Test**: point a run at a chain whose recorded address holds no code.
The run fails at startup and names the chain, the contract, and the address.

*Acceptance scenarios*

**AS-3.1** — an empty address fails the run.
- GIVEN a registry entry whose address holds no code
- WHEN the run starts
- THEN it fails, naming the chain, the contract, the address, and both hashes

**AS-3.2** — wrong code fails the run, distinguishably.
- GIVEN a registry entry whose address holds different code
- WHEN the run starts
- THEN it fails the same way, and the message tells this case from absent code

**AS-3.3** — a mismatch repairs nothing.
- GIVEN either mismatch
- WHEN the run fails
- THEN it has deployed nothing, and sent no transaction

## Requirements

Every requirement carries an ID. A test names the ID it covers.

### Selecting an address

**CDR-001.** WHERE a profile names a scenario that needs a contract, the run MUST
get that contract's address from one source only. That source is the registry, or
a deployment the run performs.

**CDR-002.** IF the registry holds an entry for the run's chain and that
contract, THEN the run MUST use the recorded address. It MUST NOT deploy.

**CDR-003.** IF the registry holds no entry for the run's chain and that
contract, THEN the run MUST deploy the contract.

**CDR-004.** A profile MUST be able to override the registry with an explicit
address, for a contract deployed outside this repo.

**CDR-016.** A profile MUST be able to force a deployment for a scenario, even
where the registry holds an entry. The profile MUST name that choice explicitly.

Rationale for CDR-016: a run measuring contention from an empty keyspace needs
virgin storage. Registry-first is the default, so a reader can see from the
profile why a run redeploys.

**CDR-005.** A chain entry MUST hold a list of contracts, each named. A scenario
is a list of contracts, and a list of one is ordinary.

Rationale for CDR-005: the token and DeFi workloads need three and seven
contracts. A registry shaped around one address per scenario would need a second
breaking change to hold them.

### Trusting a recorded address

**CDR-006.** WHEN a run reads an address from the registry, the run MUST verify
that the address holds contract code before it sends any load.

**CDR-007.** The registry MUST record a hash of the runtime code observed at
deployment. WHEN a run reads an address, it MUST compare the code at that address
against the recorded hash.

**CDR-008.** IF the code at a recorded address is absent, or its hash differs
from the recorded hash, THEN the run MUST fail at startup. It MUST name the
chain, the contract name, the address, and both hashes.

**CDR-014.** A registry entry MUST identify its chain by the EVM chain id and the
genesis hash together. An entry MUST also record the genesis S3 URI.

### Where the values come from

**CDR-017.** The registry package MUST NOT import any sei-load package other than
the contract bindings. A test MUST assert this.

Rationale for CDR-017: the harness that creates a chain and deploys contracts has
no interest in offered rate, scenarios, or metrics. `config` and
`generator/bindings` already import no other sei-load package, so a leaf is the
established shape here. `generator/utils` is not a leaf, so the registry builds
its own deployment options instead of borrowing that one.

**CDR-018.** The binary MUST carry the registry for every chain it already knows,
compiled in. A run against one of those chains MUST NOT read the registry from
disk. It MUST NOT reach a network to find it.

**CDR-019.** WHERE a deployment targets a chain the binary does not carry, the
deployment MUST supply that chain's file. The run MUST read the chain id, the
genesis hash, and any known contract addresses from that file.

**CDR-020.** IF a supplied file names a chain the binary also carries, THEN the
supplied file MUST win. The run MUST log which source it used.

### What load generation receives

**CDR-021.** Load generation MUST receive bound contracts. A scenario MUST NOT
receive a contract address, and MUST NOT bind a contract itself.

**CDR-022.** A run MUST resolve only the contracts its profile needs. It MUST NOT
verify or deploy a contract no scenario in the profile drives.

**CDR-023.** One client MUST serve the whole resolution. A scenario MUST NOT open
its own connection to bind.

Rationale for CDR-021 to CDR-023: an address is a fact about deployment, and a
scenario's job is to shape a transaction. Today `AttachScenario` takes an
address, dials its own client, binds, and panics if either fails. Every scenario
therefore carries three concerns that belong to one earlier step.

Moving them makes the boundary in CDR-017 real rather than nominal. A scenario
that never sees an address cannot depend on the registry, so extracting the
registry stays a move rather than a refactor.

The hand-off already exists. `ContractDeployer[T]` declares `GetBindFunc` and
`SetContract`, so the resolution binds and hands the instance over. What goes
away is `AttachScenario`, which is the part that dials and panics.

Rationale for CDR-018 to CDR-020: whoever prepares a deployment knows the chain
before it starts. A long-lived chain travels with the binary. A chain the harness
created travels with the deployment. Neither mode discovers a chain, so neither
can point at one nobody chose.

**CDR-015.** WHEN a run reads an entry, the run MUST match on the chain id and
the genesis hash. It MUST NOT match on the genesis S3 URI.

Rationale for CDR-014 and CDR-015: `SeiNetwork.Status` already carries both
values, and the controller already pairs them this way. A node booting from the
S3 fallback verifies its download against `GenesisHash`. The hash is the
identity, and the URI is where the artifact lives. A re-genesis changes the
hash. Whether it changes the URI depends on how the controller names the object,
which this specification does not control.

Rationale for CDR-006 to CDR-008: an EVM chain id does not identify a chain
instance. A devnet keeps its id across a re-genesis, so a recorded address
survives the state that made it meaningful. A registry entry is a cache, and this
is the check that stops a stale cache entry from becoming a silent wrong run.

The failure is otherwise invisible. Calls to an address holding no code succeed
at the EVM layer and do nothing. Calls to an address holding different code
encode against the wrong ABI. sei-load reads inclusion rather than execution
status, so neither shows up as a failure. See
`specs/transaction-outcome-tracking/spec.md`.

**CDR-009.** The run MUST NOT repair a mismatch by deploying. It MUST fail.

Rationale for CDR-009: deploying on mismatch turns a stale entry into a silent
second deployment, which is the behaviour this specification exists to remove. An
operator decides whether the entry is wrong or the chain is.

### Recording a deployment

**CDR-010.** WHEN a run deploys a contract, the run MUST emit a registry entry.
The entry MUST hold the chain, the contract name, the address, and the runtime
code hash.

**CDR-011.** A run MUST NOT modify the compiled-in registry. It MUST write what
it deployed to a chain file of its own. An operator commits that file to make the
binary carry the chain.

Rationale for CDR-011: the registry is the record other runs trust. A load test
that edits its own source of truth can record an address from a chain that no
longer exists. No human sees it happen.

### Cost and behaviour

**CDR-012.** WHILE a run starts, the requests it makes to verify recorded
addresses MUST grow with the contract count. They MUST NOT grow with the account
or transaction count.

**CDR-013.** WHERE more than one run starts against one ephemeral chain, each run
MUST deploy its own contracts. A run MUST NOT wait for another run's deployment, and
MUST NOT drive a contract another run deployed.

Rationale for CDR-013: isolation is the intent, not a tolerated outcome. Two runs
driving one StorageRW contract contend on the same slots. That contention is in
neither profile, so both runs measure a workload nobody configured. Separate
contracts keep each run's contention exactly what its profile asked for.

Sharing one contract set across runs needs a preflight step that deploys once and
injects the addresses. That is orchestration this specification does not add. See
Deferred.

## Success Criteria

The specification closes when all of the following hold. A ticket cites these by
ID, so they carry one.

- **SC-001** A profile naming a chain the registry covers starts and sends no
  deployment transaction. *Verifier*: `go test ./registry/... ./generator/...`
- **SC-002** A profile naming an uncovered chain deploys, and writes a
  reviewable chain file. *Verifier*: `go test ./generator/...`
- **SC-003** A recorded address holding no code, or unexpected code, fails the
  run at startup with both hashes named. *Verifier*: `go test ./registry/...`
- **SC-004** A scenario driving more than one contract records one entry per
  contract. *Verifier*: `go test ./registry/...`
- **SC-005** A profile that forces a deployment redeploys, even where an entry
  exists. *Verifier*: `go test ./generator/...`
- **SC-006** No scenario holds a contract address, and no scenario opens a
  connection to bind. *Verifier*: `go test ./generator/...` and `grep` for the
  removed method.
- **SC-007** The registry package imports no sei-load package other than the
  contract bindings. *Verifier*: `go test ./registry/ -run TestImportBoundary`
- **SC-008** Every requirement ID above has at least one test that names it.
  *Verifier*: review against the traceability table in `tasks.md`.
- **SC-009** Every committed chain file parses, and holds each field the format
  names. *Verifier*: the CI gate from T028.
- **SC-010** `make verify` passes.

## Design

How we propose to meet the requirements above, and what we considered instead.
The requirements are the contract. This is one way to satisfy them, and a later
reader can replace it without reopening them.
sees the mental model before the rules that constrain it.

### Three parts, and which one is extractable

**`registry`** answers one question: does this contract already exist on this chain,
and is the code there the code we recorded? It imports no sei-load package other
than the contract bindings, so it lifts out whole.

**A preparation step** joins the registry to the scenarios. It reads the profile,
resolves each contract, deploys what is missing, binds the results, and hands
each scenario its contracts. It depends on both sides, so it is the one part that
cannot be extractable, and it stays small for that reason.

**The scenarios** shape transactions against a bound contract. After this feature
they hold no address and open no connection.

### The registry's surface

```go
// Contract is one named contract on one chain. A scenario is a list of these,
// and a list of one is ordinary.
type Contract struct {
    Name     string
    Address  common.Address
    CodeHash common.Hash
}

// Chain is one chain and the contracts deployed on it.
type Chain struct {
    ChainID      int64
    ChainName    string
    GenesisHash  string
    GenesisS3URI string
    Contracts    []Contract
}

// CodeReader is the one chain call this package makes. An *ethclient.Client
// satisfies it, and a test supplies a fake.
type CodeReader interface {
    CodeAt(ctx context.Context, account common.Address, block *big.Int) ([]byte, error)
}

// Load returns the compiled-in registry, with supplied files layered over it.
func Load(paths ...string) (*Registry, error)
func (r *Registry) Chain(chainID int64, genesisHash string) (Chain, bool)
func (r *Registry) Sources() map[string]string
func (c Chain) Contract(name string) (Contract, bool)

// Resolve reports the address for a named contract, or that the caller needs to
// deploy. It verifies before it returns an address.
func Resolve(ctx context.Context, code CodeReader, r *Registry,
    chainID int64, genesisHash, name string) (addr common.Address, deploy bool, err error)

// Record reads the code at a freshly deployed address and returns the entry.
func Record(ctx context.Context, code CodeReader, name string,
    addr common.Address) (Contract, error)

// WriteEntry writes a chain file for review. It refuses a path inside the
// compiled-in chains directory.
func WriteEntry(path string, chain Chain) error

// MismatchError is the failure a stale entry produces. Got is the zero hash when
// the address holds no code.
type MismatchError struct {
    ChainName    string
    ChainID      int64
    ContractName string
    Address      common.Address
    Want, Got    common.Hash
}
```

### What changes on the scenario side

`ContractDeployer[T]` keeps the two methods the hand-off already uses:

```go
GetBindFunc() ContractBindFunc[T]   // the preparation step binds with this
SetContract(contract *T)            // and hands the instance over with this
```

`AttachScenario(config, address) common.Address` **goes away.** It takes an
address, dials its own client, binds, and panics if either fails. The
preparation step takes over all three, and returns an error where it panicked.

### The sequence, at startup

Load generation does not begin until every step here has run.

1. `main` reads the profile into a `LoadConfig`.
2. `main` calls `registry.Load(chainFiles...)`. With no files it returns the
   compiled-in registry alone, touching no disk and no network.
3. `main` dials **one** client. That client serves every step below, and no
   scenario dials its own.

   It is not on the load path. `CreateTransactionOpts` sets `auth.NoSend`, so a
   bound contract hands the transaction back rather than sending it, and the
   sender's own per-endpoint clients do the sending. This client binds and reads
   code. Nothing else.
4. The preparation step collects the contracts the profile's scenarios need. A
   contract no scenario drives is never resolved, verified, or deployed.
5. For each contract it calls `registry.Resolve`.
   - An entry exists and its code matches: `Resolve` returns the address.
   - No entry exists: `Resolve` reports that the caller needs to deploy.
   - An entry exists and its code does not match: `Resolve` returns a
     `*MismatchError`, and the run stops.
6. For each contract that needs one, the step deploys, then calls
   `registry.Record` to read back the code hash.
7. The step binds every address, using `GetBindFunc` and that one client, and
   calls `SetContract` on the scenario.
8. If step 6 recorded anything, the step writes a chain file beside the run
   report. An operator commits it to make the binary carry that chain.
9. The generator starts. Every scenario holds a bound contract.

### Where a failure stops the run

| Failure | Step | What the run does |
| -- | -- | -- |
| A supplied chain file does not parse | 2 | Fails, naming the file. |
| The chain is in no registry, and no file supplies it | 4 | Fails, naming the chain id. |
| A recorded address holds no code, or different code | 5 | Fails with a `*MismatchError`. It does not deploy. |
| A deployment does not mine | 6 | Fails, naming the contract. |
| Binding fails | 7 | Fails, naming the contract. It does not panic. |
| The output path is inside the compiled-in registry | 8 | Fails, refusing to write. |

Every one of these stops the run before it sends a transaction. That is
deliberate: a run that starts and then discovers its contracts are wrong has
already published numbers nobody can trust.

### What we considered instead

Each row is a choice the design makes, the alternative, and what decided it.

**Binding in the preparation step, not in the scenario.** The scenario could keep
binding, as it does today, and simply receive an address from the registry. That
is a smaller diff. It leaves every scenario dialling its own client and panicking
on failure, and it leaves an address in a type whose job is shaping transactions.
The larger change is what makes CDR-017's boundary real: a scenario that never
holds an address cannot depend on the registry.

**One shared client, not one per scenario.** Today each `AttachScenario` dials.
Per-scenario clients are simpler to reason about in isolation and cost a
connection each, and they hide a dial failure inside a panic. One client makes
the failure an error at a known step.

**`Resolve` returns two values, not an error for a miss.** A `NotFound` error
would let one branch handle every outcome. A missing entry is ordinary: it is the
whole of the deploy path. An error would make the common case read as the
exceptional one, and every caller would type-switch to recover it.

**`CodeReader` is one method, not `*ethclient.Client`.** Taking the concrete type
is less code. It would put `ethclient` in the registry's import list, and it
would force a test to stand up a client or an HTTP fake. One method keeps the
import list short enough to read, and a test supplies a struct.

**Verify at startup, not lazily on first use.** Lazy verification costs nothing
for a contract no scenario reaches. It also means the run has already started, and
already published numbers, when it discovers its contracts are wrong. Startup is
the last point where failing is free.

**The registry records the code hash it observed, rather than deriving one.** A
binding's `Bin` is creation bytecode and `eth_getCode` returns runtime bytecode,
so there is nothing to derive from. Extracting the runtime portion from creation
bytecode is possible and fragile. The metadata Solidity appends also varies with
compiler settings, so two honest builds can disagree.

**`ContractDeployer[T]` stays generic over one contract.** CDR-005 stores a list
per chain, which allows more than one. Changing the interface now would touch
four implementors for a case no scenario has yet. The registry's file format is
the one-way door and the interface is not. The format therefore carries the list,
and the interface changes when TokenOps needs it.

**A JSON file, not Go source.** Generated Go would fail to compile on a bad
entry, which is a better failure than a startup error. It also means an operator
cannot add a chain without writing Go, and CDR-011's reviewable sidecar becomes
code generation.

## Decisions this specification does not make

The clarification session resolved D-1 to D-4. See `## Clarifications`, and
CDR-004, CDR-011, CDR-014, CDR-015 and CDR-016, which carry those answers.

One decision stays open, because the answer sits in a repository this
specification does not cover.

**D-5, how a run learns its chain's genesis hash.** Resolved: the deployment
tells the run. A chain the binary knows carries its hash compiled in. A chain the harness created
carries it in the file the deployment supplies, which the harness fills from the
resource's status. sei-load reads no Kubernetes API, and queries no endpoint for
identity.

CDR-015 therefore compares a value someone supplied, not one the run observed. A
deployment shipping the wrong chain file passes the identity check and fails the
code check at CDR-006 to CDR-008. That is what catches it, and it is why every run
runs the code check.

## Deferred

Named so a reader sees the line, and so nobody builds them by accident.

- **A subcommand that deploys.** The run deploys when it finds no entry, and
  writes a file. Separating deployment from load generation is the better shape
  and it is not needed to serve the nightly harness. Un-defer when an operator
  needs to deploy without starting a run.
- **Reading `SeiNetwork` directly.** The harness holds the resource and fills the
  chain file from it. Un-defer if a run ever starts without a harness that knows
  its chain.
- **Verifying the genesis against its S3 URI.** The registry records the URI. It
  does not fetch it, which would put S3 credentials in a load generator. The
  genesis hash already identifies the chain. Un-defer if a chain file's hash and
  its URI are ever suspected of disagreeing.
- **A registry covering contracts this repo does not deploy.** CDR-004 lets a
  profile name an address. Nothing else about foreign contracts is in scope.
- **A preflight step that deploys once for many runs.** CDR-013 gives each run
  its own contracts, which is what keeps each run's contention its own. Sharing
  one set needs a step that deploys before any run starts, and injects the
  addresses. Un-defer when a workload needs many runs driving one contract on
  purpose, rather than by accident.

## Verification

A requirement with no test that names its ID is not done.

- CDR-001 to CDR-005: drive a mock chain and assert which addresses the run binds
  and whether it sent a deployment.
- CDR-006 to CDR-009: return absent code, then wrong code, from the mock. Assert
  the startup error names the chain, the contract, the address, and both hashes.
- CDR-010 and CDR-011: assert the emitted entry's fields, and assert the run left
  the committed registry unchanged.
- CDR-014 to CDR-016: assert an entry matches on chain id and genesis hash, and
  that a forcing profile deploys where an entry exists.
- CDR-021 to CDR-023: assert no scenario field holds an address, and that a run
  with one scenario resolves one contract.
- CDR-012: count startup requests against a mock, across two contract counts.
- CDR-013: start two builders against one mock chain with distinct deployer keys
  and assert each drives its own contract. Two builders sharing a key do not, and
  the implementation documents that rather than asserting it.
