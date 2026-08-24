# Transaction outcome tracking

Status: DRAFT
Owner: platform
Linear: PLT-466

## Anchors

EARS · RFC 2119 · Spec Kit · goodput · coordinated omission · back-pressure ·
conservation identity · fail-closed

## Why this needs a specification

sei-load reports how many transactions it offered, and how many reached a block.
It does not report how many did what the workload asked.

A run can report a million accepted, near-perfect inclusion, and a healthy p99
while every transaction reverted. Nothing in the output says so.

One missing metric does not cause this. Two properties of the design do.

**Two ledgers, and nothing joins them.** `stats.Collector` counts what the sender
submitted. `stats.InclusionTracker` counts what became of those submissions. The
tracker holds no reference to the collector. The collector never learns an
outcome. Neither one can produce a ratio of committed to offered.

**The tracker observes delivery, not execution.** Its terminal states say whether
a transaction arrived. It derives `Included` from the transaction hashes in a
block, and a hash carries no execution status. `Included` therefore covers a
transaction that committed and one that reverted and burned its gas.

This lands hardest where a revert is the expected failure. A contract call with a
bad argument reverts. A precompile call from an unassociated account reverts. Each
produces an included transaction and no effect. sei-load is growing exactly those
workloads.

## Clarifications

### Session 2026-08-23

- Q: Where does the tracker get execution status? → A: Replace the block fetch
  with `eth_getBlockReceipts`. Receipts carry the transaction hash and the
  status, so one call returns what two would.
- Q: How does the sender hand a transaction to the tracker? → A: Through a
  channel. The overflow policy becomes a terminal state.
- Q: Does the tracker own the accounting or feed it? → A: It feeds the collector,
  which already holds the per-scenario and per-operation counts.

## Scope

This specification covers how sei-load records the outcome of a transaction it
submitted, and how that outcome reaches the run's accounting.

Out of scope: which workloads sei-load drives, how the sender schedules arrival,
and how the report presents these counts. The report consumes what this produces.

## Current behaviour

Stated so a reader sees what changes and what does not.

- `sender.ShardedSender` calls `InclusionTracker.Register` after a successful
  send, which makes `registered` a subset of `accepted`.
- `Register` is a synchronous call. It takes the tracker's mutex, and the tracker
  holds that same mutex while it matches a block.
- The tracker subscribes to new heads. It fetches each block's transaction hashes
  once per block, not once per transaction.
- An earlier design fetched a receipt per transaction. The rewrite removed that
  path, because its cost grew with the throughput the run offered.
- A reap loop evicts a transaction still in flight after `reapAfter`, as
  `Expired`. Registration past the registry cap becomes `DroppedAtCap`.
- `sender/doc.go` states a conservation identity:
  `registered = included + expired + inflight_at_shutdown`.
- `Collector.RecordTransaction` records the submission and its send latency.

## User stories

**Story 1. An operator reads a run and learns whether the workload worked.**

Today the operator reads an inclusion rate. A run whose transactions all reverted
looks like a run that succeeded.

**Independent Test**: drive a mock chain that reverts every transaction. The run
report states zero committed. It does not state a healthy inclusion rate alone.

**Story 2. An engineer compares two runs and trusts the difference.**

A change that raises the revert rate looks like a change that raised throughput,
because a reverted transaction still counts as delivered.

**Independent Test**: drive two mock runs with the same offered rate and different
revert rates. The reported goodput differs. The reported inclusion rate does not
carry the difference alone.

**Story 3. The load generator does not slow itself down while measuring.**

The sender hands each successful send to the tracker under a shared mutex. It
waits behind a block match in progress.

**Independent Test**: measure the hand-off latency while the tracker matches a
block. The tail stays within the stated budget. The current design fails this.

## Requirements

Every requirement carries an ID. A test names the ID it covers.

### Outcome states

**TOT-001.** The tracker MUST distinguish a transaction that committed from one
that reverted. It MUST NOT report one state that covers both.

**TOT-002.** WHEN the tracker matches a registered transaction in a block, the
tracker MUST resolve it to exactly one terminal state.

**TOT-003.** The terminal states MUST partition every registered transaction. The
conservation identity MUST hold at shutdown over the new states.

**TOT-014.** The hand-off from sender to tracker is a channel. IF the channel is
full, THEN the sender MUST NOT block. The run MUST count that transaction under a
terminal state naming the hand-off.

Rationale for TOT-014: a channel that blocks when full brings back the stall
TOT-010 removes. A channel that drops in silence breaks TOT-003, because a
registered transaction would reach no terminal state. Naming the drop keeps both
true. It also makes the queue size a number an operator sees, rather than a
constant nobody revisits.

**TOT-004.** IF the tracker matches a transaction but cannot determine its
execution status, THEN the tracker MUST record a state that names the missing
status. It MUST NOT record that transaction as committed.

Rationale for TOT-004: a status source can fail on its own, while the block fetch
succeeds. Counting an unknown as a success is the defect this specification
removes. Counting it as a revert would invent a chain outcome.

### Accounting

**TOT-005.** The run's accounting MUST report offered, accepted, rejected,
committed, reverted, and dropped.

**TOT-006.** The accounting MUST report those counts per scenario and per
operation. It MUST use the key the send path already labels its metrics with.

**TOT-007.** The accounting MUST expose the ratio of committed to offered.

**TOT-016.** The tracker MUST report each terminal outcome to the collector. The
collector MUST own the counts that TOT-005 to TOT-007 report.

Rationale for TOT-016: the collector already holds per-scenario and
per-operation counts, so one ledger produces the ratio and one report reads it.
The alternative makes the collector key by transaction, which is state it does
not carry.

**TOT-008.** The accounting MUST separate a reverted transaction from a dropped
one. The system under test produces a revert. The mempool or the run's own
timeout produces a drop.

### Cost

**TOT-009.** The tracker MUST NOT issue one request per transaction to determine
execution status. It MUST read status at block granularity.

**TOT-015.** The tracker MUST get hashes and status from one call per block. It
MUST NOT keep a separate call for hashes.

Rationale for TOT-015: `eth_getBlockReceipts` returns the transaction hash and
the status together. The call the tracker already makes per block becomes the
call that carries status. Sei serves it, and a `sei_` variant as well. Keeping
the hash-only call beside it would add a round trip, and a second thing to keep
consistent.

Rationale for TOT-009: the rewrite removed the per-transaction receipt path. One
extra request per transaction scaled the tool's own load with the load it
offered. A block-granular source keeps the fixed per-block cost.

**TOT-010.** Handing a submitted transaction to the tracker MUST NOT block the
send path behind work the tracker performs for another transaction.

Rationale for TOT-010: `Register` shares one mutex with block matching. A sender
completing a send waits behind a match. The reported send latency hides that
wait, because the sender measures latency before the call. A load generator that
stalls its own send path understates the number it exists to report.

**TOT-011.** WHILE a run is in progress, the registry cap MUST bound the
tracker's memory. Memory MUST NOT grow with the number of transactions sent.

### Reporting

**TOT-012.** WHERE a run writes a report, the report MUST state which counts
cover execution and which cover delivery only.

**TOT-013.** IF execution status is unavailable for a whole run, THEN the report
MUST say so. It MUST NOT omit the execution counts silently.

Rationale for TOT-013: an absent number reads as zero. A run against an endpoint
that serves no status MUST NOT look like a run with no reverts.

## Success Criteria

The specification closes when all of the following hold.

1. A run against a chain that reverts every transaction reports zero committed
   and a non-zero reverted count.
2. A run reports a goodput ratio, per scenario and per operation.
3. Every requirement ID above has at least one test that names it.
4. The tracker issues no more requests per block than it issues today.
5. The hand-off tail latency from sender to tracker stays inside a budget the
   implementation states and measures.
6. `sender/doc.go` states the conservation identity over the new terminal states,
   and a test asserts it.
7. `make verify` passes.

## Decisions this specification makes

The clarification session settled three. This section names the alternative each
one rejected, because each alternative reads as reasonable.

**The status source is `eth_getBlockReceipts`.** Sei serves it, and it carries
the transaction hash beside the status. It replaces the tracker's per-block hash
fetch rather than adding to it, so the request count per block does not move.
TOT-015 states this.

Rejected: a receipts-root derivation, and a trace call. Both are block-granular.
Both need more from the endpoint than a call Sei already serves.

**The hand-off is a channel, not a shortened lock hold.** A channel decouples the
sender from block matching. Shortening the lock hold leaves the tail in place,
and that tail is the defect TOT-010 removes.

The cost is a new terminal state. A full channel MUST NOT block the sender, so a
drop needs a name to keep TOT-003 true. TOT-014 states this.

**The tracker feeds the collector.** The collector already holds the per-scenario
and per-operation counts. One ledger produces the ratio, and one report reads it.
TOT-016 states this.

Rejected: the collector reads the tracker at report time. That needs the
collector to key by transaction, which is state it does not carry.

## Decisions this specification does not make

Both concern the channel from TOT-014. Neither changes an interface, so neither
blocks the design.

**D-1. The queue depth.** The depth sets how long a tracker stall the sender
absorbs before it drops. Too small drops under ordinary jitter. Too large hides a
tracker that cannot keep up.

An implementation MUST state the depth and report the drop count. An operator
then reads a number rather than inheriting a constant.

**D-2. Whether a hand-off drop voids the run.** A drop means the run cannot
account for a transaction it submitted. A few drops leave the goodput ratio
usable. Many make it a lower bound rather than a measurement.

The verdict rule needs a threshold. Nothing yet says what that threshold is.

## Verification

A requirement with no test that names its ID is not done.

- TOT-001 to TOT-004 and TOT-008: drive a mock block source that returns a block
  holding a reverted transaction. The tracker's tests already use a mock source.
- TOT-005 to TOT-007: assert the counts and the ratio from the collector.
- TOT-009: count the requests the tracker issues per block against a mock.
- TOT-010: measure the hand-off tail while the tracker matches a block.
- TOT-011: register past the cap, then assert the registry size.
- TOT-012 and TOT-013: assert against the report text.
