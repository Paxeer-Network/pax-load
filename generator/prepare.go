package generator

import (
	"context"
	"errors"
	"fmt"
	"log"

	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/sei-protocol/sei-load/registry"
	"github.com/sei-protocol/sei-load/types"
)

// prepared reports what one scenario instance ended up bound to, so the caller
// can record a deployment and log which source supplied an address.
type prepared struct {
	instance *scenarioInstance
	address  common.Address
	// deployed is true when this run created the contract, which is what makes
	// it worth recording. A resolved address is already recorded.
	deployed bool
}

// prepareAll gives every scenario instance the contract it drives, and reports
// what it deployed.
//
// One client serves the whole step. It reads code, and it binds. It is not the
// client that sends load: CreateTransactionOpts sets auth.NoSend, so a bound
// contract hands the transaction back rather than sending it, and the sender's
// own per-endpoint clients send.
//
// The step resolves only the contracts the profile drives. A contract in the
// registry that no scenario needs is never read and never verified.
func (g *generatorBuilder) prepareAll(ctx context.Context, deployer types.Account) ([]prepared, error) {
	if g.config.MockDeploy {
		return nil, g.mockPrepareAll()
	}

	reg, err := registry.Load(g.config.ChainFiles...)
	if err != nil {
		return nil, fmt.Errorf("load the contract registry: %w", err)
	}
	logRegistrySources(reg)

	client, err := ethclient.Dial(g.config.Endpoints[0])
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", g.config.Endpoints[0], err)
	}
	defer client.Close()

	results := make([]prepared, 0, len(g.instances))
	for _, instance := range g.instances {
		result, err := g.prepareOne(ctx, reg, client, instance, deployer)
		if err != nil {
			return nil, fmt.Errorf("prepare %s: %w", instance.Name, err)
		}
		results = append(results, result)
	}
	return results, nil
}

// prepareOne resolves, deploys if needed, and binds one scenario instance.
//
// A scenario that drives no contract is marked ready and nothing else. That is
// what keeps a registry lookup from happening for an ETH transfer.
func (g *generatorBuilder) prepareOne(ctx context.Context, reg *registry.Registry,
	client *ethclient.Client, instance *scenarioInstance, deployer types.Account,
) (prepared, error) {
	binder := instance.Scenario.Binder()
	if binder == nil {
		return prepared{instance: instance}, instance.Scenario.Ready(g.config)
	}

	address, deployed, err := g.addressFor(ctx, reg, client, instance, deployer)
	if err != nil {
		return prepared{}, err
	}
	if err := instance.Scenario.Ready(g.config); err != nil {
		return prepared{}, err
	}
	if err := binder(client, address); err != nil {
		return prepared{}, err
	}
	return prepared{instance: instance, address: address, deployed: deployed}, nil
}

// addressFor decides which address a contract scenario binds, in a fixed order
// of precedence: an explicit address from the profile, a forced deployment, a
// registry entry, then a deployment because nothing named one.
func (g *generatorBuilder) addressFor(ctx context.Context, reg *registry.Registry,
	client *ethclient.Client, instance *scenarioInstance, deployer types.Account,
) (common.Address, bool, error) {
	cfg := instance.Config

	if cfg.ContractAddress != "" {
		if !common.IsHexAddress(cfg.ContractAddress) {
			return common.Address{}, false, fmt.Errorf(
				"contractAddress %q is not an address", cfg.ContractAddress)
		}
		address := common.HexToAddress(cfg.ContractAddress)
		log.Printf("📌 %s: binding the configured address %s", instance.Name, address)
		return address, false, nil
	}

	if cfg.ForceDeploy {
		log.Printf("🔁 %s: forceDeploy is set, deploying rather than resolving", instance.Name)
		address, err := g.deployOne(ctx, instance, deployer)
		return address, true, err
	}

	address, mustDeploy, err := registry.Resolve(ctx, client, reg,
		g.config.ChainID, g.config.GenesisHash, contractNameFor(instance))
	if err != nil {
		return common.Address{}, false, err
	}
	if !mustDeploy {
		log.Printf("📖 %s: bound the recorded address %s, no deployment sent",
			instance.Name, address)
		return address, false, nil
	}

	address, err = g.deployOne(ctx, instance, deployer)
	return address, true, err
}

// deployOne deploys the contract one instance drives. It keeps the sequential
// deployment the package doc describes: one deployer key stays in one ordered
// nonce stream.
func (g *generatorBuilder) deployOne(ctx context.Context, instance *scenarioInstance,
	deployer types.Account,
) (common.Address, error) {
	if deployer.PrivKey == nil {
		return common.Address{}, errors.New(
			"deployer has no private key (a live deployment must be signed)")
	}
	log.Printf("Deploying scenario %s", instance.Name)
	address, err := instance.Scenario.Deploy(ctx, g.config, deployer)
	if err != nil {
		return common.Address{}, err
	}
	if address != (common.Address{}) {
		log.Printf("🚀 Deployed %s at address: %s", instance.Name, address)
	}
	return address, nil
}

// contractNameFor is the key a scenario's contract is recorded under. The
// scenario's configured name is that key, so a profile and a chain file agree
// without a second vocabulary to keep in step.
func contractNameFor(instance *scenarioInstance) string {
	return instance.Config.Name
}

// logRegistrySources says which file supplied each chain the registry holds. A
// run against the wrong chain file is otherwise silent.
func logRegistrySources(reg *registry.Registry) {
	sources := reg.Sources()
	if len(sources) == 0 {
		log.Printf("📖 contract registry: no chains, so every contract deploys")
		return
	}
	for name, source := range sources {
		log.Printf("📖 contract registry: %s from %s", name, source)
	}
}

// mockPrepareAll marks every scenario ready and binds each contract against a
// nil backend, which is the unit-test path. A nil backend builds transactions
// and never sends one.
func (g *generatorBuilder) mockPrepareAll() error {
	for _, instance := range g.instances {
		if err := instance.Scenario.Ready(g.config); err != nil {
			return err
		}
		if binder := instance.Scenario.Binder(); binder != nil {
			addr := types.NewAccount(false).Address
			if err := binder(nilBackend(), addr); err != nil {
				return err
			}
		}
	}
	return nil
}

// nilBackend is the backend the mock path binds against. abigen stores it and
// touches it only when a call needs the chain, which the mock path never does.
func nilBackend() bind.ContractBackend { return nil }

// recordDeployments writes a chain file describing what this run deployed, for
// an operator to review and commit.
//
// It writes nothing when the run deployed nothing, and nothing when the profile
// names no path. The file is not committed automatically, and an ephemeral
// chain's file should not be committed at all: that chain disappears after the
// run, so an entry naming it could never verify again.
func (g *generatorBuilder) recordDeployments(ctx context.Context, results []prepared) error {
	if g.config.MockDeploy || g.config.ChainRecordPath == "" {
		return nil
	}

	deployed := make([]prepared, 0, len(results))
	for _, result := range results {
		if result.deployed {
			deployed = append(deployed, result)
		}
	}
	if len(deployed) == 0 {
		return nil
	}

	client, err := ethclient.Dial(g.config.Endpoints[0])
	if err != nil {
		return fmt.Errorf("dial %s: %w", g.config.Endpoints[0], err)
	}
	defer client.Close()

	chain := registry.Chain{
		ChainID:     g.config.ChainID,
		ChainName:   g.config.SeiChainID,
		GenesisHash: g.config.GenesisHash,
	}
	if chain.ChainName == "" {
		chain.ChainName = fmt.Sprintf("chain-%d", g.config.ChainID)
	}
	for _, result := range deployed {
		contract, err := registry.Record(ctx, client,
			contractNameFor(result.instance), result.address)
		if err != nil {
			return err
		}
		chain.Contracts = append(chain.Contracts, contract)
	}

	if err := registry.WriteChain(g.config.ChainRecordPath, chain); err != nil {
		return err
	}
	log.Printf("📝 wrote %d deployed contract(s) to %s — review it before committing",
		len(chain.Contracts), g.config.ChainRecordPath)
	return nil
}
