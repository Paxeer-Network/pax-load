# Compiled-in chain files

One JSON file per long-lived chain, named for the chain: `arctic-1.json`.
Everything here compiles into the binary, so a run against one of these chains
needs no file supplied at deploy time.

This directory is empty of chain files today. No contracts exist on arctic-1,
atlantic-2 or pacific-1 yet, and an entry naming a contract that is not there
fails every run that reads it.

## Adding a chain

A run against a chain with no entry deploys its contracts and writes a chain
file next to its run report. Review that file and commit it here. Do not write
one by hand: the code hash has to be the hash the chain actually serves, and a
run observes it rather than guessing.

`WriteChain` refuses to write into this directory. Pointing a run at the
committed registry does not let it edit the committed registry.

## The format is frozen

Adding a field is fine. Renaming or repurposing one is a migration, because
every committed file has to change with it. See `registry/doc.go`.
