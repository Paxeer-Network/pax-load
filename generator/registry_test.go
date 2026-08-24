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

// TestTwoRunsOnOneChainDeployTheirOwn asserts CDR-013. Two runs against one
// ephemeral chain must each drive their own contract: sharing one would put
// contention in neither profile, so both would measure a workload nobody
// configured.
func TestTwoRunsOnOneChainDeployTheirOwn(t *testing.T) {
	chain := newMockChain(t, mockChainConfig{})

	addresses := make([]common.Address, 0, 2)
	for range 2 {
		deployer := types.NewAccount(false)
		cfg := oneContractConfig(chain, scenarios.StorageRW)
		gen, err := generator.NewGenerator(t.Context(), newTestRng(1), cfg, deployer)
		require.NoError(t, err)

		txs := generateN(t, newTestRng(1), gen, 3)
		require.NotEmpty(t, txs)
		addresses = append(addresses, *txs[0].EthTx.To())
	}

	require.NotEqual(t, addresses[0], addresses[1],
		"both runs drove the contract at %s, so each measured contention the "+
			"other created", addresses[0])
}
