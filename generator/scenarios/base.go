package scenarios

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/big"
	mrand "math/rand/v2"
	"time"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/sei-protocol/sei-load/config"
	"github.com/sei-protocol/sei-load/generator/utils"
	"github.com/sei-protocol/sei-load/types"
	loadutils "github.com/sei-protocol/sei-load/utils"
)

// bigOne is 1 in big.Int.
var bigOne = big.NewInt(1)

// TxGenerator defines the interface for generating transactions.
type TxGenerator interface {
	Name() string
	// Operation names the call shape this scenario issues, from the frozen
	// vocabulary in config. A scenario that draws from a basket returns the draw's
	// default and overwrites it per transaction in Generate.
	//
	// ScenarioBase does not implement this. Every scenario declares its own, so
	// adding a scenario without naming its operation does not compile, and no
	// transaction reaches the metrics without the dimension.
	Operation() string
	Generate(rng *mrand.Rand, scenario *types.TxScenario) (*ethtypes.Transaction, error)
	// Ready marks the scenario able to generate, and records the config it
	// generates against. It takes no address: an address is a fact about
	// deployment, and a scenario's job is to shape a transaction.
	Ready(config *config.LoadConfig) error
	// Binder returns the hand-off a preparation step drives to give this
	// scenario its contract, or nil for a scenario that drives none. The step
	// supplies the backend and the address, so no scenario opens a connection.
	Binder() ContractBinder
	Deploy(ctx context.Context, config *config.LoadConfig, deployer types.Account) (common.Address, error)
}

// ContractBinder binds one contract and hands the instance to the scenario that
// drives it. A scenario builds one at construction, where its contract type is
// known, so a preparation step can drive it without knowing that type.
//
// The step owns the backend and the address. That is what keeps a scenario from
// dialing its own client and from holding an address as state.
type ContractBinder func(backend bind.ContractBackend, address common.Address) error

// ScenarioDeployer defines the interface for scenario-specific deployment logic
// This can be implemented by both contract and non-contract scenarios
type ScenarioDeployer interface {
	// DeployScenario handles any setup required for the scenario.
	// For contracts: deploys the contract from deployer's account and returns its
	// address, erroring if the deployment does not mine successfully.
	// For non-contracts: performs any initialization and returns zero address.
	DeployScenario(ctx context.Context, config *config.LoadConfig, deployer types.Account) (common.Address, error)

	// CreateTransaction creates a transaction for this scenario
	CreateTransaction(rng *mrand.Rand, config *config.LoadConfig, scenario *types.TxScenario) (*ethtypes.Transaction, error)
}

// ContractBindFunc defines a function that creates a contract instance from an address
type ContractBindFunc[T any] func(address common.Address, backend bind.ContractBackend) (*T, error)

// ContractDeployer defines the interface for contract-specific deployment logic
// This extends ScenarioDeployer with contract-specific methods
type ContractDeployer[T any] interface {
	ScenarioDeployer

	// DeployContract deploys the contract with specific constructor arguments
	DeployContract(opts *bind.TransactOpts, client *ethclient.Client) (common.Address, *ethtypes.Transaction, error)

	// GetBindFunc returns the function to bind the contract instance
	GetBindFunc() ContractBindFunc[T]

	// SetContract stores the bound contract instance
	SetContract(contract *T)

	// CreateContractTransaction creates a contract interaction transaction
	CreateContractTransaction(rng *mrand.Rand, auth *bind.TransactOpts, scenario *types.TxScenario) (*ethtypes.Transaction, error)
}

// ScenarioBase holds no contract address. CDR-021 keeps an address out of a
// scenario: an address is a fact about deployment, and a scenario's job is to
// shape a transaction. The preparation step holds it, binds with it, and hands
// over the bound instance.
type ScenarioBase struct {
	config   *config.LoadConfig
	deployed bool
	deployer ScenarioDeployer

	scenarioConfig config.Scenario
}

// NewScenarioBase creates a new base scenario with the given deployer
func NewScenarioBase(deployer ScenarioDeployer, cfg config.Scenario) *ScenarioBase {
	return &ScenarioBase{
		deployer:       deployer,
		scenarioConfig: cfg,
	}
}

// Deploy handles the common deployment flow. A scenario whose deployment fails
// stays undeployed, so Generate reports it rather than shaping transactions
// against an address that holds no contract.
func (s *ScenarioBase) Deploy(ctx context.Context, config *config.LoadConfig, deployer types.Account) (common.Address, error) {
	s.config = config
	address, err := s.deployer.DeployScenario(ctx, config, deployer)
	if err != nil {
		return common.Address{}, err
	}
	s.deployed = true
	return address, nil
}

// Ready marks the scenario able to generate, against the config supplied. A
// scenario that drives a contract is bound separately, through Binder.
func (s *ScenarioBase) Ready(config *config.LoadConfig) error {
	s.config = config
	s.deployed = true
	return nil
}

// Binder reports that this scenario drives no contract. A contract scenario
// overrides it.
func (s *ScenarioBase) Binder() ContractBinder { return nil }

// Generate handles the common transaction generation flow
func (s *ScenarioBase) Generate(rng *mrand.Rand, scenario *types.TxScenario) (*ethtypes.Transaction, error) {
	if !s.deployed {
		return nil, fmt.Errorf("scenario not deployed/initialized")
	}
	// Create transaction using scenario-specific logic
	return s.deployer.CreateTransaction(rng, s.config, scenario)
}

// GetConfig returns the configuration
func (s *ScenarioBase) GetConfig() *config.LoadConfig {
	return s.config
}

// ContractScenarioBase provides common functionality for contract scenarios
type ContractScenarioBase[T any] struct {
	*ScenarioBase
	deployer ContractDeployer[T]
}

// NewContractScenarioBase creates a new base scenario with the given contract deployer
func NewContractScenarioBase[T any](deployer ContractDeployer[T], cfg config.Scenario) *ContractScenarioBase[T] {
	base := &ContractScenarioBase[T]{deployer: deployer}
	base.ScenarioBase = NewScenarioBase(base, cfg)
	return base
}

func dial(config *config.LoadConfig) (*ethclient.Client, error) {
	if len(config.Endpoints) == 0 {
		return ethclient.NewClient(nil), nil
	}
	return ethclient.Dial(config.Endpoints[0])
}

// Binder returns the hand-off that binds this scenario's contract and stores the
// instance. The preparation step supplies its own backend and the address it
// resolved, so this scenario opens no connection and keeps no address.
//
// It replaces AttachScenario, which dialed a client of its own and panicked when
// either the dial or the bind failed. A startup failure now names the contract
// that could not bind instead of unwinding the process.
func (c *ContractScenarioBase[T]) Binder() ContractBinder {
	return func(backend bind.ContractBackend, address common.Address) error {
		contract, err := c.deployer.GetBindFunc()(address, backend)
		if err != nil {
			return fmt.Errorf("bind contract at %s: %w", address, err)
		}
		c.deployer.SetContract(contract)
		return nil
	}
}

// deployTimeout bounds one deployment end to end: the nonce fetch, the send, and
// the wait for the receipt. Nothing else bounds startup, so a chain that never
// mines the transaction would hold the run open.
const deployTimeout = 30 * time.Second

// DeployScenario implements ScenarioDeployer interface for contract scenarios.
// It bounds the deployment at deployTimeout and reports an expiry of that budget
// without a context sentinel in the error chain: main reads those sentinels as a
// clean shutdown, so a deployment that never mined would otherwise be reported
// as a successful run that did nothing. A sentinel from the caller's own context
// is passed through, because that one really is a shutdown.
func (c *ContractScenarioBase[T]) DeployScenario(ctx context.Context, config *config.LoadConfig, deployer types.Account) (common.Address, error) {
	var address common.Address
	err := loadutils.WithinBudget(ctx, deployTimeout, "deployment", func(ctx context.Context) error {
		var err error
		address, err = c.deployWithin(ctx, config, deployer)
		return err
	})
	return address, err
}

func (c *ContractScenarioBase[T]) deployWithin(ctx context.Context, config *config.LoadConfig, deployer types.Account) (common.Address, error) {
	client, err := dial(config)
	if err != nil {
		return common.Address{}, fmt.Errorf("dial: %w", err)
	}

	auth, err := utils.CreateDeploymentOpts(ctx, config.GetChainID(), deployer)
	if err != nil {
		return common.Address{}, fmt.Errorf("deployment options for %s: %w", deployer.Address.Hex(), err)
	}

	address, tx, err := c.deployer.DeployContract(auth, client)
	if err != nil {
		return common.Address{}, fmt.Errorf("send deployment from %s: %w", deployer.Address.Hex(), err)
	}
	log.Printf("📤 Deployment transaction sent: %s", tx.Hash().Hex())

	receipt, err := bind.WaitMined(ctx, client, tx)
	if err != nil {
		return common.Address{}, fmt.Errorf("wait for deployment %s: %w", tx.Hash().Hex(), err)
	}
	if receipt.Status != ethtypes.ReceiptStatusSuccessful {
		return common.Address{}, failedDeployment(ctx, client, tx, receipt)
	}
	log.Printf("✅ Deployment successful at block %d (gas used: %d)", receipt.BlockNumber.Uint64(), receipt.GasUsed)

	contract, err := c.deployer.GetBindFunc()(address, client)
	if err != nil {
		return common.Address{}, fmt.Errorf("bind contract at %s: %w", address.Hex(), err)
	}
	c.deployer.SetContract(contract)
	return address, nil
}

// failedDeployment reports a deployment that mined with a failed status. It
// replays the transaction with eth_call and asks the node for the transaction
// error, so the message carries the revert reason when the node offers one.
func failedDeployment(
	ctx context.Context,
	client *ethclient.Client,
	tx *ethtypes.Transaction,
	receipt *ethtypes.Receipt,
) error {
	msg := fmt.Sprintf(
		"deployment transaction failed with status %d (tx: %s, block: %d, gas used: %d/%d, contract: %s)",
		receipt.Status,
		tx.Hash().Hex(),
		receipt.BlockNumber.Uint64(),
		receipt.GasUsed,
		tx.Gas(),
		receipt.ContractAddress.Hex(),
	)

	if receipt.GasUsed == tx.Gas() {
		msg += " [gas used hit gas limit]"
	}

	callMsg := ethereum.CallMsg{
		From:  deployerAddress(tx),
		To:    tx.To(),
		Gas:   tx.Gas(),
		Value: tx.Value(),
		Data:  tx.Data(),
	}
	if tx.Type() == ethtypes.AccessListTxType {
		callMsg.AccessList = tx.AccessList()
	}
	if tx.Type() == ethtypes.LegacyTxType || tx.Type() == ethtypes.AccessListTxType {
		callMsg.GasPrice = tx.GasPrice()
	} else {
		callMsg.GasFeeCap = tx.GasFeeCap()
		callMsg.GasTipCap = tx.GasTipCap()
	}

	prevBlock := new(big.Int).Sub(receipt.BlockNumber, common.Big1)
	if prevBlock.Sign() < 0 {
		prevBlock = big.NewInt(0)
	}
	if _, err := client.CallContract(ctx, callMsg, prevBlock); err != nil {
		msg += fmt.Sprintf(" [eth_call replay: %v]", err)
	}
	if txErr := fetchTransactionErrorByHash(ctx, client, tx.Hash()); txErr != "" {
		msg += fmt.Sprintf(" [eth_getTransactionErrorByHash: %s]", txErr)
	}

	return errors.New(msg)
}

func deployerAddress(tx *ethtypes.Transaction) common.Address {
	signer := ethtypes.LatestSignerForChainID(tx.ChainId())
	from, err := ethtypes.Sender(signer, tx)
	if err != nil {
		return common.Address{}
	}
	return from
}

func fetchTransactionErrorByHash(ctx context.Context, client *ethclient.Client, hash common.Hash) string {
	rpcClient := client.Client()
	if rpcClient == nil {
		return ""
	}

	var result string
	if err := rpcClient.CallContext(ctx, &result, "eth_getTransactionErrorByHash", hash); err != nil {
		return fmt.Sprintf("rpc error: %v", err)
	}
	return result
}

// CreateTransaction implements ScenarioDeployer interface for contract scenarios
func (c *ContractScenarioBase[T]) CreateTransaction(rng *mrand.Rand, config *config.LoadConfig, scenario *types.TxScenario) (*ethtypes.Transaction, error) {
	auth := utils.CreateTransactionOpts(config.GetChainID(), scenario)
	return c.deployer.CreateContractTransaction(rng, auth, scenario)
}
