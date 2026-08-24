# Registry test fixtures

Two chains, so a test reads a fixture rather than building a `Chain` inline.

- `with-contract.json` — one chain carrying one contract. The resolve and verify
  paths read this.
- `no-contract.json` — one chain carrying none, and no `genesisS3URI`. This is
  the deploy case, and it proves the optional field is optional.

The addresses and hashes are not real. Nothing reads them from a chain; a test
supplies a fake `CodeReader` that returns whatever the case needs.
