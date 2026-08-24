# Compiled-in chain files

One JSON file per long-lived chain, named for the chain: `arctic-1.json`.
Everything here compiles into the binary, so a run against one of these chains
needs no file supplied at deploy time.

This directory is empty of chain files today. No contracts exist on arctic-1,
atlantic-2 or pacific-1 yet, and an entry naming a contract that is not there
fails every run that reads it.

## Adding a chain

Bootstrap a long-lived chain locally, not from a deployed pod. Run seiload
against the chain with `--chain-record-path ./deployed.json`. It deploys what the
registry does not name, reads each address back, and writes the file. Review it
and commit it here.

Do not write one by hand: the code hash has to be the hash the chain actually
serves, and a run observes it rather than guessing.

Do not commit a file from an ephemeral chain. That chain disappears after the
run, so the entry could never verify again and every later run reading it would
fail.

`WriteChain` refuses a path under `chains/` or `registry/chains/`. That is a
guardrail against pointing a run at the committed registry, not a sandbox: a
symlink still reaches it.

## Which chains belong here

Split by how long the chain lives, not by convenience.

**Commit here: pacific-1 and atlantic-2.** They are never re-genesised, so a
recorded address stays true. Committing puts the address in a reviewed pull
request and in a signed image, next to the bindings that encode against it.

**Supply by `--chain-file` instead: arctic-1, and every devnet.** arctic-1 is
re-genesised on a devnet cadence, and each re-genesis changes its genesis hash
and invalidates a committed entry. Recovering from that here means a sei-load
pull request, a CI build, and a hand-edited image pin in each cell — where the
three canary cells are pinned independently on purpose. A file the deployment
supplies recovers with one reconcile.

The cost of supplying it is real and worth stating: anyone who can edit that
source can point a run at a contract of their choosing, and the code-hash check
cannot catch it — the check proves the address holds the code the *file*
recorded, not that the code is ours. The canary mounts a funded key, so the loss
is bounded by that key's balance. That bound is the reason this is acceptable for
arctic-1 and not for pacific-1.

**Never commit an ephemeral chain's file.** It disappears after the run, so the
entry could never verify again.

## Two runs on one chain

Two runs that drive one chain must not share a contract: they would write the
same storage slots, and that contention is in neither profile.

Give each one its own `contractKey` in its profile, and one entry per key in the
chain file. The three arctic-1 canary cells are the case this exists for.

## The format is frozen

Renaming or repurposing a field is forbidden — every committed file, and every
file a deployment supplies by path, has to change with it.

Adding one is not free either. The registry rejects an unknown field, so a binary
older than the field fails to parse a file that carries it. Ship the reading
binary before the writing one. See `registry/doc.go`.
