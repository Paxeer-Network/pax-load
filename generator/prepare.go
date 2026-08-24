package generator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"

	"github.com/sei-protocol/sei-load/registry"
	"github.com/sei-protocol/sei-load/types"
	loadutils "github.com/sei-protocol/sei-load/utils"
)

// resolveTimeout bounds every chain read the preparation step makes.
//
// Nothing else does. ethclient.Dial over HTTP performs no I/O and its client
// sets no timeout, so an endpoint that accepts a connection and never answers
// would hold startup open with nothing logged.
const resolveTimeout = 60 * time.Second

// binding is one contract the profile drives: the instances that share it, the
// address they bind, and whether this run created it.
//
// Instances are grouped by contract name rather than listed one per scenario. A
// profile may name one scenario twice, and both entries drive the same contract
// unless each sets its own contractKey — so the run resolves once, deploys once,
// and binds both. Deploying per instance instead would give a covered chain one
// contract and a fresh chain two, from the same profile.
type binding struct {
	name      string
	instances []*scenarioInstance
	// address is the zero address until deployMissing fills it in. A contract
	// nothing named has no address, and no chain holds code at the zero address,
	// so the zero value is the signal to deploy.
	address common.Address
	// deployed is true when this run created the contract, which is what makes it
	// worth recording. A resolved address is already recorded.
	deployed bool
}

// prepareAll gives every scenario instance the contract it drives.
//
// The order is the point. Every address is decided
// and every recorded address verified before anything deploys, so a stale entry
// on the last scenario cannot leave a contract from the first one on the chain,
// paid for and recorded nowhere. AS-3.3 requires that a failed run deployed
// nothing, and only the ordering makes it true for a profile of more than one.
//
// One client serves every step here. It reads
// code, and it binds. It is not the client that sends load: CreateTransactionOpts
// sets auth.NoSend, so a bound contract hands the transaction back rather than
// sending it, and the sender's own per-endpoint clients send.
func (g *generatorBuilder) prepareAll(ctx context.Context, deployer types.Account) error {
	if g.config.MockDeploy {
		return g.mockPrepareAll()
	}
	if len(g.config.Endpoints) == 0 {
		return errors.New("no endpoints configured, so no contract can be resolved")
	}
	// Here as well as in main: this is the function every caller of the package
	// reaches, and the check exists to fire before the first deployment.
	if err := g.config.ValidateRecording(); err != nil {
		return err
	}

	reg, err := registry.Load(g.config.ChainFiles...)
	if err != nil {
		return fmt.Errorf("load the contract registry: %w", err)
	}
	logRegistrySource(reg, g.config.ChainID, g.config.GenesisHash)

	client, err := ethclient.Dial(g.config.Endpoints[0])
	if err != nil {
		return fmt.Errorf("dial %s: %w", g.config.Endpoints[0], err)
	}
	defer client.Close()

	bindings, err := g.planAll(ctx, reg, client)
	if err != nil {
		return err
	}
	if err := g.deployMissing(ctx, bindings, deployer); err != nil {
		return err
	}
	if err := g.readyAll(); err != nil {
		return err
	}
	if err := g.bindAll(client, bindings); err != nil {
		return err
	}
	return g.recordDeployments(ctx, client, bindings)
}

// planAll decides one address per contract the profile drives. It deploys
// nothing and sends nothing, which is what makes AS-3.3 hold for a profile of
// more than one.
func (g *generatorBuilder) planAll(ctx context.Context, reg *registry.Registry,
	client *ethclient.Client,
) ([]*binding, error) {
	bindings, err := groupByContractName(g.instances)
	if err != nil {
		return nil, err
	}
	// The budget covers the chain reads and nothing else. Grouping touches no
	// network.
	return bindings, loadutils.WithinBudget(ctx, resolveTimeout, "contract resolution",
		func(ctx context.Context) error {
			for _, b := range bindings {
				if err := g.planOne(ctx, reg, client, b); err != nil {
					return fmt.Errorf("prepare %s: %w", b.name, err)
				}
			}
			return nil
		})
}

// groupByContractName groups the contract scenarios by the name their contract
// is recorded under. Instances in one group share one address, so they must
// agree on how that address is chosen.
func groupByContractName(instances []*scenarioInstance) ([]*binding, error) {
	var bindings []*binding
	byName := make(map[string]*binding)

	for _, instance := range instances {
		if instance.Scenario.Binder() == nil {
			continue
		}
		name := contractNameFor(instance)
		existing, ok := byName[name]
		if !ok {
			b := &binding{name: name, instances: []*scenarioInstance{instance}}
			byName[name] = b
			bindings = append(bindings, b)
			continue
		}
		if err := sameSelection(existing.instances[0], instance); err != nil {
			return nil, err
		}
		existing.instances = append(existing.instances, instance)
	}
	return bindings, nil
}

// sameSelection rejects two instances of one contract that disagree on how its
// address is chosen. The group resolves once, so one selection would be dropped
// in silence, and the scenario that lost would measure against a contract nobody
// configured for it.
func sameSelection(first, next *scenarioInstance) error {
	a, b := first.Config, next.Config
	if a.ContractAddress == b.ContractAddress && a.ForceDeploy == b.ForceDeploy {
		return nil
	}
	return fmt.Errorf(
		"%s and %s both drive the contract named %q but choose its address "+
			"differently (contractAddress %q/%q, forceDeploy %v/%v). Give them "+
			"distinct contractKeys, or make the two agree",
		first.Name, next.Name, contractNameFor(first),
		a.ContractAddress, b.ContractAddress, a.ForceDeploy, b.ForceDeploy)
}

// planOne decides which address one contract binds, in a fixed order of
// precedence: an explicit address from the profile, a forced deployment, a
// registry entry, then a deployment because nothing named one.
//
// It reads the config of the group's first instance. groupByContractName has
// already rejected a group whose instances disagree on how the address is
// chosen, so any instance would answer the same.
func (g *generatorBuilder) planOne(ctx context.Context, reg *registry.Registry,
	client *ethclient.Client, b *binding,
) error {
	cfg := b.instances[0].Config

	if cfg.ContractAddress != "" {
		address := common.HexToAddress(cfg.ContractAddress)
		if err := registry.VerifyHasCode(ctx, client, address); err != nil {
			return fmt.Errorf("contractAddress %s: %w", address, err)
		}
		log.Printf("📌 %s: binding the configured address %s", b.name, address)
		b.address = address
		return nil
	}

	if cfg.ForceDeploy {
		log.Printf("🔁 %s: forceDeploy is set, deploying rather than resolving", b.name)
		return nil
	}

	address, mustDeploy, err := registry.Resolve(ctx, client, reg,
		g.config.ChainID, g.config.GenesisHash, b.name)
	if err != nil {
		return err
	}
	if !mustDeploy {
		log.Printf("📖 %s: bound the recorded address %s, no deployment sent",
			b.name, address)
		b.address = address
		return nil
	}

	// A miss because the run named no genesis hash is a misconfiguration, not a
	// new chain. Every valid entry carries one, so an empty hash matches nothing
	// and would deploy on every restart in silence — the behaviour this feature
	// exists to remove. Fail rather than degenerate.
	if g.config.GenesisHash == "" && reg.HasChainID(g.config.ChainID) {
		return fmt.Errorf(
			"the registry describes chain %d but this run names no genesisHash, "+
				"so it matches nothing and would deploy again on every restart. "+
				"Set genesisHash in the profile, or set forceDeploy on this scenario",
			g.config.ChainID)
	}
	log.Printf("🆕 %s: no registry entry on chain %d (genesisHash %s), deploying",
		b.name, g.config.ChainID, describeHash(g.config.GenesisHash))
	return nil
}

// deployMissing creates every contract the plan left without an address. Every
// recorded address has already verified by the time this runs.
//
// It stays sequential: each deployment reads its nonce from the chain and is
// mined before the next is sent, so one deployer key stays in one ordered nonce
// stream. Deploying concurrently reintroduces the nonce collision the sequence
// prevents.
func (g *generatorBuilder) deployMissing(ctx context.Context, bindings []*binding,
	deployer types.Account,
) error {
	for _, b := range bindings {
		if b.address != (common.Address{}) {
			continue
		}
		if deployer.PrivKey == nil {
			return errors.New(
				"deployer has no private key (a live deployment must be signed)")
		}
		log.Printf("Deploying %s", b.name)
		address, err := b.instances[0].Scenario.Deploy(ctx, g.config, deployer)
		if err != nil {
			return fmt.Errorf("prepare %s: %w", b.name, err)
		}
		log.Printf("🚀 Deployed %s at address: %s", b.name, address)
		b.address = address
		b.deployed = true
	}
	return nil
}

// readyAll marks every scenario able to generate, including the ones that drive
// no contract. Those are the instances groupByContractName skipped, so this is
// the only step that reaches them.
func (g *generatorBuilder) readyAll() error {
	for _, instance := range g.instances {
		if err := instance.Scenario.Ready(g.config); err != nil {
			return err
		}
	}
	return nil
}

// bindAll hands every instance its bound contract, using the one client the step
// already holds.
func (g *generatorBuilder) bindAll(client *ethclient.Client, bindings []*binding) error {
	for _, b := range bindings {
		for _, instance := range b.instances {
			if err := instance.Scenario.Binder()(client, b.address); err != nil {
				return fmt.Errorf("prepare %s: %w", instance.Name, err)
			}
		}
	}
	return nil
}

// contractNameFor is the key a scenario's contract is recorded under: its
// contractKey, or its scenario name.
//
// It lowercases either, matching how the scenario factory resolves a name. Every
// profile in this repo writes CamelCase and the scenario constants are
// lowercase, so keying on the raw string would record "ERC20Conflict" from one
// profile and miss it from another that wrote "erc20conflict".
func contractNameFor(instance *scenarioInstance) string {
	if key := instance.Config.ContractKey; key != "" {
		return strings.ToLower(key)
	}
	return strings.ToLower(instance.Config.Name)
}

func describeHash(hash string) string {
	if hash == "" {
		return "(empty)"
	}
	return hash
}

// logRegistrySource reports the chain this run matched, not every chain the
// registry holds: the operator's question is whether their own chain was found.
func logRegistrySource(reg *registry.Registry, chainID int64, genesisHash string) {
	chain, ok := reg.Chain(chainID, genesisHash)
	if !ok {
		log.Printf("📖 contract registry: no entry for chain %d (genesisHash %s); "+
			"the registry holds %d chain(s)",
			chainID, describeHash(genesisHash), len(reg.Sources()))
		return
	}
	log.Printf("📖 contract registry: matched %s (chain %d) from %s, %d contract(s)",
		chain.ChainName, chainID, reg.Sources()[chain.ChainName], len(chain.Contracts))
}

// mockPrepareAll binds against a nil backend, which builds transactions and
// never sends one.
//
// It groups by contract name the way the live path does, so a --dry-run of a
// profile naming one scenario twice previews the one shared contract that a real
// run would give it.
func (g *generatorBuilder) mockPrepareAll() error {
	bindings, err := groupByContractName(g.instances)
	if err != nil {
		return err
	}
	if err := g.readyAll(); err != nil {
		return err
	}
	for _, b := range bindings {
		b.address = types.NewAccount(false).Address
	}
	return g.bindAll(nil, bindings)
}

// recordDeployments writes a chain file describing what this run deployed, for
// an operator to review and commit.
//
// An ephemeral chain's file is not committed. That chain disappears after the
// run, so an entry naming it could never verify again, and every later run
// reading it would fail.

func (g *generatorBuilder) recordDeployments(ctx context.Context,
	client *ethclient.Client, bindings []*binding,
) error {
	if g.config.ChainRecordPath == "" {
		return nil
	}

	chain := registry.Chain{
		ChainID:     g.config.ChainID,
		ChainName:   g.config.SeiChainID,
		GenesisHash: g.config.GenesisHash,
	}
	if chain.ChainName == "" {
		chain.ChainName = fmt.Sprintf("chain-%d", g.config.ChainID)
	}

	err := loadutils.WithinBudget(ctx, resolveTimeout, "recording deployments",
		func(ctx context.Context) error {
			for _, b := range bindings {
				if !b.deployed {
					continue
				}
				contract, err := registry.Record(ctx, client, b.name, b.address)
				if err != nil {
					return err
				}
				chain.Contracts = append(chain.Contracts, contract)
			}
			return nil
		})
	if err != nil {
		return err
	}
	if len(chain.Contracts) == 0 {
		return nil
	}

	if err := registry.WriteChain(g.config.ChainRecordPath, chain); err != nil {
		return err
	}
	log.Printf("📝 wrote %d deployed contract(s) to %s — review it before committing",
		len(chain.Contracts), g.config.ChainRecordPath)
	return nil
}
