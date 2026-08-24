package generator_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"github.com/sei-protocol/sei-load/config"
	"github.com/sei-protocol/sei-load/generator"
	"github.com/sei-protocol/sei-load/generator/scenarios"
	"github.com/sei-protocol/sei-load/registry"
	"github.com/sei-protocol/sei-load/types"
)

const (
	testChainID     = int64(7777)
	testGenesisHash = "aa11bb22cc33dd44ee55ff6600778899aa11bb22cc33dd44ee55ff6600778899"
	testChainName   = "fixture-chain"
)

// recordedCode is the runtime a recorded contract is expected to hold. The mock
// chain serves it, and the chain file records its hash, so verification passes.
var recordedCode = []byte{0x60, 0x80, 0x60, 0x40, 0x52}

// chainFileFor writes a chain file naming one contract at addr, and returns its
// path. The recorded hash is the hash of runtime, so a chain serving runtime at
// addr verifies.
func chainFileFor(t *testing.T, contract string, addr common.Address, runtime []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chain.json")
	require.NoError(t, registry.WriteChain(path, registry.Chain{
		ChainID:     testChainID,
		ChainName:   testChainName,
		GenesisHash: testGenesisHash,
		Contracts: []registry.Contract{{
			Name:     contract,
			Address:  addr,
			CodeHash: crypto.Keccak256Hash(runtime),
		}},
	}))
	return path
}

// oneContractConfig is a single-scenario profile, so a test can reason about
// exactly one contract.
func oneContractConfig(chain *mockChain, scenario string) *config.LoadConfig {
	return &config.LoadConfig{
		ChainID:     testChainID,
		GenesisHash: testGenesisHash,
		Endpoints:   []string{chain.url},
		Accounts:    &config.AccountConfig{Accounts: 4},
		Scenarios:   []config.Scenario{{Name: scenario, Weight: 1}},
	}
}

// recordedAddress is the address the fixtures record. Nothing derives it; the
// mock chain simply serves code there.
var recordedAddress = common.HexToAddress("0x00000000000000000000000000000000000000AA")

// TestRegistryHitSendsNoDeployment asserts AS-1.1 and SC-001: a recorded
// contract whose code verifies is bound, and no deployment is sent.
func TestRegistryHitSendsNoDeployment(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{recordedAddress: recordedCode},
	})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.ChainFiles = []string{chainFileFor(t, scenarios.StorageRW, recordedAddress, recordedCode)}

	deployer := types.NewAccount(false)
	gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, deployer)
	require.NoError(t, err)

	require.Zero(t, chain.txCount(),
		"the run sent %d transactions against a chain whose contract is already recorded",
		chain.txCount())

	// AS-1.1: and it generates against the recorded address, not some other one.
	for _, tx := range generateN(t, newTestRng(1), gen, 5) {
		require.Equal(t, recordedAddress, *tx.EthTx.To())
	}
}

// TestRegistryHitBreaksWhenTheAddressIsWrong is the control for the test above.
// A no-deployment assertion is worthless unless it fails when the fixture stops
// matching, so this asserts the failure directly.
func TestRegistryHitBreaksWhenTheAddressIsWrong(t *testing.T) {
	elsewhere := common.HexToAddress("0x00000000000000000000000000000000000000BB")
	chain := newMockChain(t, mockChainConfig{
		// The chain serves the code at the recorded address, but the file names
		// a different one, which holds nothing.
		code: map[common.Address][]byte{recordedAddress: recordedCode},
	})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.ChainFiles = []string{chainFileFor(t, scenarios.StorageRW, elsewhere, recordedCode)}

	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, types.NewAccount(false))
	require.Error(t, err, "a recorded address holding no code started the run")
	require.ErrorContains(t, err, "holds no code")
}

// TestStaleEntryFailsBeforeAnyTransaction asserts AS-3.1, AS-3.3 and SC-003: a
// mismatch stops the run at startup, names what a reader needs, and leaves the
// chain untouched.
func TestStaleEntryFailsBeforeAnyTransaction(t *testing.T) {
	cases := []struct {
		name       string
		served     []byte
		wantPhrase string
	}{
		{"the address holds no code", nil, "holds no code"},
		{"the address holds different code", []byte{0xfe, 0xfe}, "different code than recorded"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := newMockChain(t, mockChainConfig{
				code: map[common.Address][]byte{recordedAddress: tc.served},
			})
			cfg := oneContractConfig(chain, scenarios.StorageRW)
			cfg.ChainFiles = []string{
				chainFileFor(t, scenarios.StorageRW, recordedAddress, recordedCode),
			}

			_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
				types.NewAccount(false))
			require.Error(t, err)
			require.ErrorContains(t, err, tc.wantPhrase)

			// AS-3.1: the message names the chain, the contract, and the address.
			require.ErrorContains(t, err, testChainName)
			require.ErrorContains(t, err, scenarios.StorageRW)
			require.ErrorContains(t, err, recordedAddress.String())

			// AS-3.3, CDR-009: nothing was deployed, and nothing was sent.
			// Redeploying over a stale entry looks like a fix and is not: it
			// hides that the registry no longer describes the chain.
			require.Zero(t, chain.txCount(),
				"the run sent %d transactions after a mismatch", chain.txCount())
		})
	}
}

// TestMissingEntryDeploysAndRecords asserts AS-2.1, AS-2.2 and SC-002: no entry
// means deploy, and the run writes a reviewable chain file describing what it
// deployed.
func TestMissingEntryDeploysAndRecords(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	recordPath := filepath.Join(t.TempDir(), "deployed.json")
	cfg.ChainRecordPath = recordPath
	cfg.SeiChainID = testChainName

	deployer := types.NewAccount(false)
	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, deployer)
	require.NoError(t, err)

	// AS-2.1: it deployed.
	require.Equal(t, 1, chain.txCount(), "the run deployed a different number of contracts")
	deployedAt := crypto.CreateAddress(deployer.Address, 0)

	// AS-2.2: and wrote what it deployed.
	raw, err := os.ReadFile(recordPath)
	require.NoError(t, err, "the run deployed and wrote no chain file")

	var written registry.Chain
	require.NoError(t, json.Unmarshal(raw, &written))
	require.Equal(t, testChainID, written.ChainID)
	require.Equal(t, testGenesisHash, written.GenesisHash)
	require.Len(t, written.Contracts, 1)
	require.Equal(t, scenarios.StorageRW, written.Contracts[0].Name)
	require.Equal(t, deployedAt, written.Contracts[0].Address)
	require.Equal(t, crypto.Keccak256Hash(defaultCode), written.Contracts[0].CodeHash,
		"the recorded hash must be the code the chain serves, not the compiled bytecode")

	// The file it wrote is a file it can read: that is the operator workflow.
	reloaded, err := registry.Load(recordPath)
	require.NoError(t, err)
	_, ok := reloaded.Chain(testChainID, testGenesisHash)
	require.True(t, ok, "the written file does not match its own identity")
}

// TestSuppliedFileBeatsTheBinary asserts AS-2.4 and CDR-020. The compiled-in
// registry ships empty, so this asserts the layering rule directly: the last
// file supplied wins for a chain two files both name.
func TestSuppliedFileBeatsTheBinary(t *testing.T) {
	first := common.HexToAddress("0x00000000000000000000000000000000000000CC")
	second := common.HexToAddress("0x00000000000000000000000000000000000000DD")
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{first: recordedCode, second: recordedCode},
	})

	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.ChainFiles = []string{
		chainFileFor(t, scenarios.StorageRW, first, recordedCode),
		chainFileFor(t, scenarios.StorageRW, second, recordedCode),
	}

	gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, types.NewAccount(false))
	require.NoError(t, err)
	require.Zero(t, chain.txCount())

	for _, tx := range generateN(t, newTestRng(1), gen, 5) {
		require.Equal(t, second, *tx.EthTx.To(), "the later chain file did not win")
	}
}

// TestForceDeployIgnoresARecordedEntry asserts SC-005 and CDR-016.
func TestForceDeployIgnoresARecordedEntry(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{recordedAddress: recordedCode},
	})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.ChainFiles = []string{chainFileFor(t, scenarios.StorageRW, recordedAddress, recordedCode)}
	cfg.Scenarios[0].ForceDeploy = true

	deployer := types.NewAccount(false)
	gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, deployer)
	require.NoError(t, err)

	require.Equal(t, 1, chain.txCount(), "forceDeploy did not deploy")
	fresh := crypto.CreateAddress(deployer.Address, 0)
	for _, tx := range generateN(t, newTestRng(1), gen, 5) {
		require.Equal(t, fresh, *tx.EthTx.To(),
			"forceDeploy deployed and then bound the recorded address anyway")
	}
}

// TestExplicitAddressBindsAndDeploysNothing asserts CDR-004: a contract deployed
// outside this repo binds without a registry entry and without a deployment.
func TestExplicitAddressBindsAndDeploysNothing(t *testing.T) {
	outside := common.HexToAddress("0x00000000000000000000000000000000000000EE")
	chain := newMockChain(t, mockChainConfig{})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.Scenarios[0].ContractAddress = outside.Hex()

	gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, types.NewAccount(false))
	require.NoError(t, err)
	require.Zero(t, chain.txCount(), "an explicit address still deployed")

	for _, tx := range generateN(t, newTestRng(1), gen, 5) {
		require.Equal(t, outside, *tx.EthTx.To())
	}
}

// TestStartupReadsCodeOncePerContract asserts CDR-012 and SC-004: startup cost
// is fixed per contract, and does not move with the account count.
func TestStartupReadsCodeOncePerContract(t *testing.T) {
	countFor := func(t *testing.T, accounts int) int {
		t.Helper()
		chain := newMockChain(t, mockChainConfig{
			code: map[common.Address][]byte{recordedAddress: recordedCode},
		})
		cfg := oneContractConfig(chain, scenarios.StorageRW)
		cfg.Accounts = &config.AccountConfig{Accounts: accounts}
		cfg.ChainFiles = []string{
			chainFileFor(t, scenarios.StorageRW, recordedAddress, recordedCode),
		}
		_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, types.NewAccount(false))
		require.NoError(t, err)
		return len(chain.codeReads())
	}

	few := countFor(t, 4)
	many := countFor(t, 400)
	require.Equal(t, few, many,
		"startup issued %d code reads for 4 accounts and %d for 400, so the cost "+
			"scales with the account pool", few, many)
	require.Equal(t, 1, few, "one contract should cost one code read, not %d", few)
}

// TestUndrivenContractIsNeverRead asserts CDR-022: a run resolves only what its
// profile drives.
func TestUndrivenContractIsNeverRead(t *testing.T) {
	other := common.HexToAddress("0x00000000000000000000000000000000000000FF")
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{recordedAddress: recordedCode, other: recordedCode},
	})

	// A chain file naming two contracts, against a profile driving one.
	path := filepath.Join(t.TempDir(), "two.json")
	require.NoError(t, registry.WriteChain(path, registry.Chain{
		ChainID:     testChainID,
		ChainName:   testChainName,
		GenesisHash: testGenesisHash,
		Contracts: []registry.Contract{
			{Name: scenarios.StorageRW, Address: recordedAddress,
				CodeHash: crypto.Keccak256Hash(recordedCode)},
			{Name: scenarios.ERC20, Address: other,
				CodeHash: crypto.Keccak256Hash(recordedCode)},
		},
	}))

	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.ChainFiles = []string{path}
	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, types.NewAccount(false))
	require.NoError(t, err)

	require.Equal(t, []common.Address{recordedAddress}, chain.codeReads(),
		"the run read a contract no scenario in its profile drives")
}

// TestTwoRunsWithDistinctKeysDeployTheirOwn asserts what the code actually
// guarantees, which is narrower than CDR-013 as written.
//
// Isolation comes from the deployer key, not from anything this package does.
// Two runs holding DIFFERENT keys deploy to different addresses, because a
// creation address is derived from the sender and its nonce. Two runs holding
// the SAME key produce byte-identical deployment transactions — same nonce, same
// constant gas, same empty constructor args — and therefore one contract.
//
// That matters because funder.Deployer hands every pod in a release the same
// funding root account. Sequential runs on one key still differ, because the
// second reads a nonce the first advanced. CONCURRENT runs on one key do not:
// both read pending nonce zero, and every other input to the deployment is a
// constant, so they produce byte-identical transactions and one contract.
//
// No test here asserts that. Reproducing it needs a race, and a test that
// asserts a bad property by winning a race is worse than the gap it documents.
// The limitation is stated in the package doc instead.
func TestTwoRunsWithDistinctKeysDeployTheirOwn(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{})

	addresses := make([]common.Address, 0, 2)
	for range 2 {
		cfg := oneContractConfig(chain, scenarios.StorageRW)
		gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
			types.NewAccount(false))
		require.NoError(t, err)

		txs := generateN(t, newTestRng(1), gen, 3)
		require.NotEmpty(t, txs)
		addresses = append(addresses, *txs[0].EthTx.To())
	}

	require.NotEqual(t, addresses[0], addresses[1],
		"two runs with distinct keys drove the contract at %s", addresses[0])
}

// TestMismatchAfterAnEarlierDeployLeavesNothing asserts AS-3.3 for a profile of
// more than one scenario, which is the case that exposes ordering.
//
// The first scenario has no entry and would deploy; the second has a stale one.
// Resolution runs to completion before anything deploys, so the mismatch stops
// the run with nothing on the chain. Interleaving the two would leave the first
// contract deployed, paid for, and recorded nowhere — the litter this feature
// exists to remove.
func TestMismatchAfterAnEarlierDeployLeavesNothing(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{recordedAddress: nil},
	})
	path := filepath.Join(t.TempDir(), "chain.json")
	require.NoError(t, registry.WriteChain(path, registry.Chain{
		ChainID: testChainID, ChainName: testChainName, GenesisHash: testGenesisHash,
		Contracts: []registry.Contract{{
			Name: scenarios.StorageRW, Address: recordedAddress,
			CodeHash: crypto.Keccak256Hash(recordedCode),
		}},
	}))

	cfg := &config.LoadConfig{
		ChainID: testChainID, GenesisHash: testGenesisHash,
		Endpoints: []string{chain.url},
		Accounts:  &config.AccountConfig{Accounts: 4},
		Scenarios: []config.Scenario{
			{Name: scenarios.ERC20, Weight: 1},
			{Name: scenarios.StorageRW, Weight: 1},
		},
		ChainFiles: []string{path},
	}

	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
		types.NewAccount(false))
	require.Error(t, err)
	require.ErrorContains(t, err, "holds no code")
	require.Zero(t, chain.txCount(),
		"AS-3.3: the run deployed %d contract(s) before the mismatch stopped it, "+
			"and recorded none of them", chain.txCount())
}

// TestMissingGenesisHashFailsRatherThanDeploying asserts the fail-closed rule for
// the one path that used to fail open.
//
// Every valid chain file carries a genesis hash, so a run that names none
// matches nothing. Deploying would look identical to a chain the registry does
// not describe, and would repeat on every restart in silence.
func TestMissingGenesisHashFailsRatherThanDeploying(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{recordedAddress: recordedCode},
	})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.GenesisHash = ""
	cfg.ChainFiles = []string{chainFileFor(t, scenarios.StorageRW, recordedAddress, recordedCode)}

	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
		types.NewAccount(false))
	require.Error(t, err, "a run with no genesisHash silently deployed over a recorded contract")
	require.ErrorContains(t, err, "genesisHash")
	require.Zero(t, chain.txCount())
}

// TestExplicitAddressIsVerified asserts CDR-004's escape hatch still checks that
// something is there. A typo would otherwise produce a full run of green metrics
// against an address that holds nothing.
func TestExplicitAddressIsVerified(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{code: map[common.Address][]byte{}})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.Scenarios[0].ContractAddress = "0x000000000000000000000000000000000000dEaD"

	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
		types.NewAccount(false))
	require.Error(t, err, "the run bound an address holding no code and started")
	require.ErrorContains(t, err, "holds no code")
}

// TestContractNameIsCaseInsensitive asserts the registry key matches how the
// scenario factory resolves the same name. Every profile in this repo writes
// CamelCase; the scenario constants are lowercase.
func TestContractNameIsCaseInsensitive(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{recordedAddress: recordedCode},
	})
	cfg := oneContractConfig(chain, "StorageRW") // as a real profile writes it
	cfg.ChainFiles = []string{chainFileFor(t, scenarios.StorageRW, recordedAddress, recordedCode)}

	gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
		types.NewAccount(false))
	require.NoError(t, err)
	require.Zero(t, chain.txCount(),
		"a CamelCase profile name missed a lowercase registry entry and redeployed")
	for _, tx := range generateN(t, newTestRng(1), gen, 3) {
		require.Equal(t, recordedAddress, *tx.EthTx.To())
	}
}

// TestContractKeySeparatesTwoRunsOnOneChain asserts the per-cell identity rule.
// Two profiles driving the same scenario against the same chain get their own
// contracts when they set distinct contractKeys, which is what keeps each cell's
// contention its own.
func TestContractKeySeparatesTwoRunsOnOneChain(t *testing.T) {
	first := common.HexToAddress("0x0000000000000000000000000000000000000A01")
	second := common.HexToAddress("0x0000000000000000000000000000000000000A02")
	chain := newMockChain(t, mockChainConfig{
		code: map[common.Address][]byte{first: recordedCode, second: recordedCode},
	})

	// One chain file, two entries, one per cell.
	path := filepath.Join(t.TempDir(), "chain.json")
	require.NoError(t, registry.WriteChain(path, registry.Chain{
		ChainID: testChainID, ChainName: testChainName, GenesisHash: testGenesisHash,
		Contracts: []registry.Contract{
			{Name: "storagerw-euw1", Address: first, CodeHash: crypto.Keccak256Hash(recordedCode)},
			{Name: "storagerw-use2", Address: second, CodeHash: crypto.Keccak256Hash(recordedCode)},
		},
	}))

	bound := func(t *testing.T, key string) common.Address {
		t.Helper()
		cfg := oneContractConfig(chain, scenarios.StorageRW)
		cfg.Scenarios[0].ContractKey = key
		cfg.ChainFiles = []string{path}
		gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
			types.NewAccount(false))
		require.NoError(t, err)
		txs := generateN(t, newTestRng(1), gen, 3)
		require.NotEmpty(t, txs)
		return *txs[0].EthTx.To()
	}

	require.Equal(t, first, bound(t, "storagerw-euw1"))
	require.Equal(t, second, bound(t, "storagerw-use2"))
	require.Zero(t, chain.txCount(), "a keyed lookup deployed instead of binding")
}

// TestDuplicateScenarioNamesShareOneContract asserts that a profile naming one
// scenario twice deploys once and binds both instances to it.
//
// The two paths must agree. Deploying per instance would give a fresh chain two
// contracts and a covered chain one, from the same profile — so the same profile
// would measure a different workload depending on which chain it ran against.
// An operator who wants two contracts sets a distinct contractKey on each.
func TestDuplicateScenarioNamesShareOneContract(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{})
	recordPath := filepath.Join(t.TempDir(), "out.json")
	cfg := &config.LoadConfig{
		ChainID: testChainID, GenesisHash: testGenesisHash,
		SeiChainID: testChainName,
		Endpoints:  []string{chain.url},
		Accounts:   &config.AccountConfig{Accounts: 4},
		Scenarios: []config.Scenario{
			{Name: scenarios.StorageRW, Weight: 1},
			{Name: scenarios.StorageRW, Weight: 1},
		},
		ChainRecordPath: recordPath,
	}

	deployer := types.NewAccount(false)
	gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, deployer)
	require.NoError(t, err, "the run deployed and then failed to record")

	require.Equal(t, 1, chain.txCount(),
		"two instances of one scenario deployed %d contracts", chain.txCount())

	deployedAt := crypto.CreateAddress(deployer.Address, 0)
	for _, tx := range generateN(t, newTestRng(1), gen, 8) {
		require.Equal(t, deployedAt, *tx.EthTx.To(),
			"an instance bound something other than the one deployed contract")
	}

	// And the record it wrote is a file Load accepts, with one entry.
	reloaded, err := registry.Load(recordPath)
	require.NoError(t, err)
	written, ok := reloaded.Chain(testChainID, testGenesisHash)
	require.True(t, ok)
	require.Len(t, written.Contracts, 1)
}

// TestGroupedInstancesMustAgreeOnSelection asserts the guard on the group.
//
// Two instances sharing a contract name share its address, so only one
// selection can win. Without the guard the loser is dropped in silence: an
// operator sets forceDeploy for virgin storage and gets a contract carrying
// another run's state, with the profile asking for the right thing.
func TestGroupedInstancesMustAgreeOnSelection(t *testing.T) {
	elsewhere := "0x00000000000000000000000000000000000000EE"

	cases := []struct {
		name   string
		second config.Scenario
	}{
		{"forceDeploy on only one", config.Scenario{
			Name: scenarios.StorageRW, Weight: 1, ForceDeploy: true}},
		{"contractAddress on only one", config.Scenario{
			Name: scenarios.StorageRW, Weight: 1, ContractAddress: elsewhere}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chain := newMockChain(t, mockChainConfig{})
			cfg := &config.LoadConfig{
				ChainID: testChainID, GenesisHash: testGenesisHash,
				Endpoints: []string{chain.url},
				Accounts:  &config.AccountConfig{Accounts: 4},
				Scenarios: []config.Scenario{
					{Name: scenarios.StorageRW, Weight: 1},
					tc.second,
				},
			}

			_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
				types.NewAccount(false))
			require.Error(t, err, "one instance's selection was dropped in silence")
			require.ErrorContains(t, err, "distinct contractKeys")
			require.Zero(t, chain.txCount(),
				"the run deployed before rejecting the config")
		})
	}

	// Two instances that agree still share one contract, which is the case
	// TestDuplicateScenarioNamesShareOneContract covers. The guard rejects
	// disagreement, not duplication.
	t.Run("agreement is allowed", func(t *testing.T) {
		chain := newMockChain(t, mockChainConfig{})
		cfg := &config.LoadConfig{
			ChainID: testChainID, GenesisHash: testGenesisHash,
			Endpoints: []string{chain.url},
			Accounts:  &config.AccountConfig{Accounts: 4},
			Scenarios: []config.Scenario{
				{Name: scenarios.StorageRW, Weight: 1, ForceDeploy: true},
				{Name: scenarios.StorageRW, Weight: 1, ForceDeploy: true},
			},
		}
		_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
			types.NewAccount(false))
		require.NoError(t, err)
		require.Equal(t, 1, chain.txCount())
	})
}

// TestRecordingIsRefusedBeforeAnyDeployment asserts the recording precondition
// fires at the choke point, not only in main.
//
// A run configured to record but naming no genesisHash used to deploy every
// contract and then fail on the write, leaving them on-chain and unrecorded.
func TestRecordingIsRefusedBeforeAnyDeployment(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{})
	cfg := oneContractConfig(chain, scenarios.StorageRW)
	cfg.GenesisHash = ""
	cfg.ChainRecordPath = filepath.Join(t.TempDir(), "out.json")

	_, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg,
		types.NewAccount(false))
	require.Error(t, err)
	require.ErrorContains(t, err, "genesisHash")
	require.Zero(t, chain.txCount(),
		"the run deployed %d contract(s) before refusing to record", chain.txCount())
}
