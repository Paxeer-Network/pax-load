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

## The format is frozen

Renaming or repurposing a field is forbidden — every committed file, and every
file a deployment supplies by path, has to change with it.

Adding one is not free either. The registry rejects an unknown field, so a binary
older than the field fails to parse a file that carries it. Ship the reading
binary before the writing one. See `registry/doc.go`.
