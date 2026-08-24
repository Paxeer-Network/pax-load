# Quickstart

Phase 1 output. Three tasks an operator does, and what each one costs.

## Run against a chain the binary knows

Nothing to do. Name the chain in the profile as today. The run finds the entry,
verifies the code, attaches, and sends no deployment.

The run logs which source supplied each chain, so a reader confirms it used the
compiled registry rather than a file someone left behind.

## Add a chain the binary does not know

Two steps, and a human between them.

**Deploy.** Point a run at the new chain, supplying its chain file:

```sh
seiload --config profile.json --chain-file ./newchain.json
```

The file needs the chain's identity and an empty contract set:

```json
{
  "chainId": 713714,
  "chainName": "devnet-nightly",
  "genesisHash": "…from SeiNetwork.Status.GenesisHash…",
  "genesisS3URI": "…from SeiNetwork.Status.GenesisS3URI…",
  "contracts": {}
}
```

The run finds no entry for each role, deploys, and writes a completed file
alongside its report.

**Commit.** Review the written file. Move it into `registry/chains/` if the binary needs to
carry that chain. A nightly chain is not: it disappears after
the run, and committing its addresses would leave an entry that can never verify.

## Add a chain from the nightly harness

The harness holds the `SeiNetwork` it created, so it fills the chain file from
the resource's status rather than by hand:

```go
chain := registry.Chain{
    ChainID:      network.Spec.EVMChainID,
    ChainName:    network.Name,
    GenesisHash:  network.Status.GenesisHash,
    GenesisS3URI: network.Status.GenesisS3URI,
    Contracts:    map[registry.Role]registry.Deployment{},
}
```

It writes that file, mounts it into the sei-load pods, and passes `--chain-file`.
The pods deploy on first run.

This is the case the separation exists for. The harness imports `registry` and
gets no scenario, no sender, and no metrics with it.

## When a run fails at startup

A `MismatchError` names the chain, the role, the address, and both hashes.

**Got is the zero hash.** The address holds no code. Either the chain was
re-created and kept its id, or the entry names an address from a different chain.
Check the genesis hash in the entry against the chain's own.

**Got differs from Want.** The address holds different code. Either someone
deployed over it, or the entry predates a change to the contract.

Neither case redeploys, and that is deliberate. A run that repaired itself would
turn a stale entry into a second deployment nobody recorded.

## What this does not do

It does not fetch the genesis from S3, so it needs no credentials. It does not
read a Kubernetes API. It does not discover a chain it was not told about.
