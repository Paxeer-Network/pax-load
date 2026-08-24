// Package generator turns a load profile into a stream of transactions.
//
// # Build order
//
// NewGenerator runs three steps once, at startup:
//
//  1. createScenarios — one scenario instance per config entry, each bound to an
//     account pool (its own, or the shared top-level pool).
//  2. prepareAll — give each instance the contract it drives, from the registry
//     where one is recorded and by deploying where none is. It also writes the
//     chain file when the run is configured to record what it deployed, which is
//     the one step that touches the operator's filesystem.
//  3. build — expand the instances by weight and shuffle them into the
//     round-robin the run draws from.
//
// An error in any step fails the run. A generator that cannot resolve or deploy
// has nothing valid to generate, so the failure surfaces as a startup error
// rather than as a run that sends transactions to an address holding no
// contract.
//
// # Resolution before deployment
//
// prepareAll decides every address and verifies every recorded one before it
// deploys anything. The ordering is the contract: a stale entry on the last
// scenario must not leave a contract from the first one on the chain, paid for
// and recorded nowhere. See prepare.go.
//
// # The deployer is received, not minted
//
// prepareAll signs its deployments with the account NewGenerator is handed.
// Paying for a deployment is a funding concern, and the funder package owns the
// run's funded identity, so funder.Deployer names the account and this package
// spends it. Minting a key here cannot work: no account pool holds it, so
// funding never reaches it, and a chain that charges for gas rejects every
// deployment it signs.
//
// # Deployment nonces
//
// A deployment leaves its nonce unset, so go-ethereum reads the deployer's
// pending nonce from the chain, and deployMissing waits for the receipt before
// it sends the next one. This is what makes a deployer with on-chain history safe:
// the funding root has spent nonces before the run, and spends more right after
// these deployments when it funds the pool. A nonce derived from the instance
// index is correct only for a key that starts at zero. Deploying concurrently
// reintroduces the collision the sequence prevents; the funder package doc makes
// the same argument for the same key.
//
// # Per-run contract isolation is not guaranteed
//
// Two runs against one chain each deploy their own contract only when they hold
// different deployer keys. A creation address derives from the sender and its
// nonce, and every other input to a deployment here is a constant: the gas caps,
// the gas limit, and the constructor arguments.
//
// funder.Deployer hands every pod in a release the same funding root account. Two
// pods starting together therefore read the same pending nonce and produce
// byte-identical deployment transactions, so they bind one contract and contend
// on its storage. That contention is in neither profile, so both runs measure a
// workload nobody configured.
//
// Sequential runs on one key are safe, because the second reads a nonce the first
// advanced. Concurrent runs are not, and a profile cannot avoid it: funder.Deployer
// returns the funding root, so an operator has no way to give two pods different
// deployer keys. Closing this needs a code change, not configuration.
//
// # Mock deploy
//
// Under config.MockDeploy no deployment reaches a chain. Each contract gets one
// random address, shared by the instances that drive it exactly as a live run
// shares a resolved one, and the bind backend is nil, which is enough to shape
// calldata. The deployer goes unused. This is the path --dry-run and the unit
// tests take.
package generator
