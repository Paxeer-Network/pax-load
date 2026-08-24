# Tasks: Contract deployment and the contract registry

**Input**: `spec.md` (23 requirements), `plan.md`, `data-model.md`,
`contracts/registry-api.md`, `quickstart.md`

**Format**: `[ID] [P?] [Story] Description`

- **[P]**: runs in parallel with its siblings. Different files, no shared edit.
- **[Story]**: US1, US2, US3, or blank for setup and foundation.
- Each task names the requirement IDs it closes. A requirement with no test that
  names its ID is not done, so the mapping is the completion check.

Revised 2026-08-23 after review. `Role` and `Deployment` became one `Contract`.
A task now deletes `AttachScenario` rather than calling it. The preparation step
gained the tasks it never had.

## A note on delivery order before you read the phases

US1 is the primary story: run against a chain the binary knows and deploy
nothing. Its code is testable against a mock from the start.

It is not *useful* until US2 has run. No contracts exist on arctic-1, atlantic-2
or pacific-1 today, so the compiled-in chain files for those chains cannot hold
addresses yet. Somebody runs US2 against each long-lived chain, reviews the
written file, and commits it. Only then does US1 do anything in production.

Build US1 first, because US2 and US3 both need its types and its verification.
Expect US2 to be the first phase that changes what an operator sees.

## Phase 1: Setup <!-- linear: PLT-1054 -->

- [ ] T001 Create `registry/` with `doc.go` stating the package's one job and its
      import boundary, and an empty `registry/chains/` holding a `.gitkeep`.
- [ ] T002 [P] Add `registry/boundary_test.go` asserting `go list -deps
      ./registry` names no sei-load package except `generator/bindings`.
      **Closes CDR-017.** Write it now so it guards every later task.

T002 passes trivially against an empty package. That is the point: it fails the
moment a later task reaches for `config` or `types`.

## Phase 2: Foundational <!-- linear: PLT-1055 -->

Blocking prerequisites. No user story starts before these land.

- [ ] T003 Add `Contract`, `Chain` and `Registry` to `registry/registry.go`, per
      `data-model.md`. `Chain.Contracts` is a `[]Contract`, each carrying its
      name, address and code hash. `common.Address` and `common.Hash` marshal
      themselves, so add no custom marshaller. **Closes CDR-005.**
- [ ] T004 Add `chainKey{chainID, genesisHash}` and `Registry.Chain`, matching on
      both fields and on nothing else. **Closes CDR-014, CDR-015.**
- [ ] T005 [P] Add `//go:embed chains/*.json` and `Load(paths ...string)`,
      layering supplied files over compiled-in ones. **Closes CDR-018, CDR-019,
      CDR-020.**
- [ ] T006 [P] Add `Registry.Sources()` so a run logs which file supplied each
      chain. **Closes CDR-020.**
- [ ] T007 Add `registry/testdata/` with a two-chain fixture, one holding a
      contract and one empty. Every later test reads it rather than building a
      `Chain` inline.

## Phase 3: User Story 1 - Run against a chain the binary knows (Priority: P1) <!-- linear: PLT-1056 -->

**Goal**: the run finds the entry, verifies the code, hands each scenario its
bound contract, and sends no deployment transaction.

**Independent test**: run a profile naming a chain in the fixture, against a mock
chain holding the recorded code. Assert the run sent no deployment, and that no
scenario holds an address.

- [ ] T008 [P] [US1] Add `CodeReader`, and a fake in `registry/registry_test.go`
      returning code, no code, or an error.
- [ ] T009 [US1] Add `Chain.Contract(name)`, returning two values because a miss
      is ordinary.
- [ ] T010 [US1] Add `Verify(ctx, code, chain, name)`, hashing `eth_getCode`
      output with Keccak-256 and comparing it to the recorded hash.
      **Closes CDR-006, CDR-007.**
- [ ] T011 [US1] Add `Resolve(...)` returning an address to bind, or a signal to
      deploy, and verifying before it returns an address.
      **Closes CDR-001, CDR-002, CDR-003.**
- [ ] T012 [US1] Add the preparation step in `generator/`. It reads the profile,
      collects the contracts its scenarios need, and dials one client for the
      whole step. **Closes CDR-022, CDR-023.** A contract no scenario drives is
      never resolved.
- [ ] T013 [US1] Bind each resolved address with `GetBindFunc` and that one
      client, then call `SetContract`. **Delete `AttachScenario`** from
      `ScenarioDeployer` and its implementors, and return an error where it
      panicked. **Closes CDR-021.**
- [ ] T014 [US1] Assert a registry hit issues no deployment, and that no scenario
      field holds an address. **Closes CDR-002, CDR-021.** Break the fixture
      address to confirm the assertion fails before trusting it.

T013 is the largest task in the feature. It removes a method from an interface
with four implementors, so it lands on its own rather than beside T012.

## Phase 4: User Story 2 - Bring up a new chain and record what it deployed (Priority: P2) <!-- linear: PLT-1057 -->

**Goal**: no entry exists, so the run deploys and writes a chain file an operator
reviews.

**Independent test**: run against a chain absent from the fixture. Assert the run
deployed, and wrote a file naming the chain, the contract, the address, and the
code hash it observed.

- [ ] T015 [P] [US2] Add `Record(ctx, code, name, addr)`, reading the deployed
      code and returning the `Contract`. **Closes CDR-010.**
- [ ] T016 [US2] Add `WriteChain(path, chain)`. It refuses any path inside the
      compiled-in `chains/` directory. **Closes CDR-011.** Assert the refusal,
      not only the success.
- [ ] T017 [US2] Add a `--chain-file` flag to `main.go`, repeatable, passed into
      `Load`. **Closes CDR-019.**
- [ ] T018 [US2] Have the preparation step call `Record` after a scenario
      deploys, and write the chain file beside the run report.
- [ ] T019 [US2] Assert a supplied file beats a compiled-in chain of the same
      identity. Assert the run logs which one it used. **Closes CDR-020.**

## Phase 5: User Story 3 - A stale entry fails the run (Priority: P3) <!-- linear: PLT-1058 -->

**Goal**: a recorded address holding nothing, or holding different code, stops
the run at startup instead of corrupting it.

**Independent test**: point a run at a fixture address the mock serves no code
for. Assert startup fails and the message names the chain, the contract, the
address, and both hashes.

- [ ] T020 [P] [US3] Add `MismatchError` with `ChainName`, `ChainID`,
      `ContractName`, `Address`, `Want` and `Got`, where a zero `Got` means
      absent code. **Closes CDR-008.**
- [ ] T021 [US3] Assert `Verify` returns `*MismatchError` for absent code and for
      wrong code, and that the message distinguishes them. **Closes CDR-008.**
- [ ] T022 [US3] Assert no path deploys after a mismatch. **Closes CDR-009.**
      This is the requirement most likely to erode, because redeploying looks
      like a fix.
- [ ] T023 [US3] Assert the run fails before it sends any load, not after.
      **Closes CDR-006.**

## Phase 6: Polish and cross-cutting <!-- linear: PLT-1059 -->

- [ ] T024 [P] Add the force-deploy flag to `config.Scenario`, and honour it in
      the preparation step by skipping `Resolve`. **Closes CDR-016.**
- [ ] T025 [P] Add an explicit-address field to `config.Scenario` for a contract
      deployed outside this repo. **Closes CDR-004.**
- [ ] T026 [P] Assert startup issues one `CodeAt` per contract, and that the
      count does not move with account count. **Closes CDR-012.**
- [ ] T027 [P] Assert two runs against one ephemeral chain each deploy their own
      contracts, and that neither drives the other's. **Closes CDR-013.**
- [ ] T028 Add a CI check that every committed chain file parses, and holds each
      field the format names. **Closes success criterion 8.**
- [ ] T029 Walk `quickstart.md` end to end against a local chain and correct what
      does not match.

## Dependencies

```text
Setup (T001, T002)
        │
Foundational (T003 → T004 → T005/T006 → T007)
        │
        ├── US1 (T008 → T009 → T010 → T011 → T012 → T013 → T014)
        │        │
        │        ├── US2 (T015 → T016 → T017 → T018 → T019)
        │        └── US3 (T020 → T021 → T022 → T023)
        │
        └── Polish (T024 … T029)
```

US2 and US3 both need US1's types and its `Verify`. They do not need each other,
so they run in parallel once US1 lands.

## Parallel execution

Within Foundational: T005 and T006 touch different functions in the same file, so
sequence them if one author holds both.

Within US1: T008 is independent of T009 and T010. T012 and T013 are not parallel
with each other, because T013 consumes what T012 builds.

Within US3: T020 lands first, then T021, T022 and T023 all consume it and touch
different assertions.

Within Polish: every task carries `[P]` except T028 and T029.

## Implementation strategy

**MVP is US1 plus US2.** US1 alone reads a registry nothing has written. US2
alone deploys every run, which is today's behaviour. Together they close the
loop: deploy once, record, and reuse.

**US3 ships with the others despite being third.** Without it a stale entry
produces calls that land, do nothing, and report as included, because sei-load
reads inclusion rather than execution status. US1 and US2 shipping without US3
would make that failure reachable in production.

**Polish is genuinely deferrable, with one exception.** T024 to T027 close
requirements nothing depends on yet. T028 is worth pulling forward if a chain
file reaches `main` before the phase does.

## Traceability

| Requirement | Task |
| -- | -- |
| CDR-001 | T011 |
| CDR-002 | T011, T014 |
| CDR-003 | T011 |
| CDR-004 | T025 |
| CDR-005 | T003 |
| CDR-006 | T010, T023 |
| CDR-007 | T010 |
| CDR-008 | T020, T021 |
| CDR-009 | T022 |
| CDR-010 | T015 |
| CDR-011 | T016 |
| CDR-012 | T026 |
| CDR-013 | T027 |
| CDR-014 | T004 |
| CDR-015 | T004 |
| CDR-016 | T024 |
| CDR-017 | T002 |
| CDR-018 | T005 |
| CDR-019 | T005, T017 |
| CDR-020 | T005, T006, T019 |
| CDR-021 | T013, T014 |
| CDR-022 | T012 |
| CDR-023 | T012 |

Every requirement has a task. No task closes nothing.
