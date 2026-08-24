// Package registry answers one question: does this contract already exist on
// this chain? It looks a contract up by chain identity, verifies that the code
// at the recorded address is the code that was recorded, and produces the entry
// to write after a fresh deployment.
//
// It does not deploy, and it does not bind. A preparation step outside this
// package calls Resolve for each contract a profile needs, deploys where the
// registry has nothing, binds every result with one client, and hands each
// scenario its bound contract. A scenario therefore never holds an address.
//
// # Import boundary
//
// This package imports no sei-load package at all today. The contract bindings
// are the only one it may, and boundary_test.go asserts that ceiling. The rule
// is what keeps this package extractable: reaching for config or types would tie
// the registry to the load generator it exists to stay independent of.
//
// The one chain call this package makes is CodeReader.CodeAt. A caller supplies
// an *ethclient.Client, or a test supplies a fake, so this package imports no
// Ethereum client either.
//
// # Chain identity
//
// A chain is identified by its EVM chain id and its genesis hash together, and
// by nothing else. An EVM chain id alone does not identify a chain instance: a
// devnet keeps its id across a re-genesis, so an entry recorded before the
// re-genesis names an address that no longer holds its contract.
//
// chainName and genesisS3URI ride along for a human reading a failure. Neither
// is ever matched on.
//
// # The chain file (FROZEN one-way door)
//
// One file per chain. Files the binary carries live in chains/ and compile in.
// A deployment supplies an extra file by path.
//
//	{
//	  "chainId": 713715,
//	  "chainName": "arctic-1",
//	  "genesisHash": "3f1a...",
//	  "genesisS3URI": "s3://prod-sei-k8s-genesis-artifacts/arctic-1/genesis.json",
//	  "contracts": [
//	    {
//	      "name": "storagerw",
//	      "address": "0x1234567890123456789012345678901234567890",
//	      "codeHash": "0xabcd..."
//	    }
//	  ]
//	}
//
// Once a committed chain file exists, changing this shape is a migration. Add a
// field, never rename or repurpose one.
//
// Two hashes, two algorithms. codeHash is Keccak-256, because the EVM already
// defines an account's code hash that way, so a reader can check the value
// against chain state rather than only against eth_getCode. genesisHash stays
// SHA-256, because the controller defines it and this file does not redefine it.
package registry
