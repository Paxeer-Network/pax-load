# Quickstart

Phase 1 output, corrected 2026-08-24 against the shipped implementation. Four
tasks an operator does, and what each one costs.

## Run against a chain the binary knows

Name the chain in the profile, with **both** halves of its identity:

```json
{
  "chainId": 713715,
  "genesisHash": "…from SeiNetwork.Status.GenesisHash…"
}
```

A chain id alone matches nothing. Every committed entry carries a genesis hash,
so a profile without one misses every entry. Where the registry describes that
chain id, the run refuses to start rather than redeploying in silence.

With both set, the run finds the entry, verifies the code, binds, and sends no
deployment. It logs the chain it matched and the file that supplied it, so a
reader confirms which source won.

## Add a chain the binary does not know

Two steps, and a human between them.

**Deploy.** Bootstrap from a machine with a writable filesystem, not from a
deployed pod:

```sh
seiload --config profile.json \
        --chain-file ./newchain.json \
        --chain-record-path ./deployed.json
```

The supplied file needs the chain's identity and an empty contract set:

```json
{
  "chainId": 713714,
  "chainName": "devnet-nightly",
  "genesisHash": "…from SeiNetwork.Status.GenesisHash…",
  "genesisS3URI": "…from SeiNetwork.Status.GenesisS3URI…",
  "contracts": []
}
```

The run finds no entry for each contract, deploys, reads each address back, and
writes `deployed.json`. **Without `--chain-record-path` the run writes nothing.**
It does not place a file beside its report.

**Commit.** Review the written file. Move it into `registry/chains/` to make the
binary carry that chain. Never commit a nightly chain's file. That chain
disappears after the run, so its addresses leave an entry that can never verify.
Every later run reading it fails.

`registry/chains/README.md` says which chains belong there. In short: commit
pacific-1 and atlantic-2, supply arctic-1 and every devnet by `--chain-file`.

## Add a chain from the nightly harness

The harness holds the `SeiNetwork` it created, so it fills the chain file from
the resource's status rather than by hand:

```go
chain := registry.Chain{
    ChainID:      network.Spec.EVMChainID,
    ChainName:    network.Name,
    GenesisHash:  network.Status.GenesisHash,
    GenesisS3URI: network.Status.GenesisS3URI,
    Contracts:    nil,
}
```

It writes that file, mounts it into the sei-load pods, and passes `--chain-file`.
The pods deploy on first run.

Two notes the harness needs. A `--chain-file` path that does not resolve is a
**hard startup failure**, so a ConfigMap key typo is a CrashLoop rather than a
silent skip. And `--chain-record-path` cannot write in either deployed pod shape
except to `/dev/stdout`: both the Job template and the canary Deployments mount
their volumes read-only and set `readOnlyRootFilesystem`.

This is the case the separation exists for. The harness imports `registry` and
gets no scenario, no sender, and no metrics with it.

## Drive two contracts on one chain

Two runs against one chain share a contract by default, and that means they write
the same storage slots. Neither profile asks for that contention, so
both runs measure a workload nobody configured.

Give each run its own `contractKey`, and write one entry per key in the chain
file:

```json
{ "name": "storagerw", "contractKey": "storagerw-euw1" }
```

The same applies inside one profile. A profile naming one scenario twice drives
one contract unless each entry sets its own key. Startup rejects two
entries that share a key and disagree on how to choose its address, where one
sets `forceDeploy` and the other does not. It does not pick one for you.

## When a run fails at startup

A `MismatchError` names the chain, the contract, the address, and both hashes.

**The address holds no code.** Either the entry is stale, or the endpoint this
run read is behind the chain. A re-genesis is the usual cause of a stale entry,
because a devnet keeps its chain id across one. The run reads one endpoint at its
latest block.

**The code differs from the recorded hash.** Either someone deployed over the
address, or the entry predates a change to the contract.

Neither case redeploys, and that is deliberate. A run that repaired itself would
turn a stale entry into a second deployment nobody recorded. It would also hide
that the registry no longer describes the chain.

For a configured `contractAddress` the run checks that the address holds code. It
compares no hash, because the registry records none for it.

## What this does not do

It does not fetch the genesis from S3, so it needs no credentials. It does not
read a Kubernetes API. It does not discover a chain it was not told about.
