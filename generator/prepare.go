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

// resolveTimeout bounds every chain read the preparation step makes: the code
// reads that verify recorded addresses, and the reads that record fresh ones.
//
// Without it the step inherits the run context, which carries a deadline only
// when --duration is set. An endpoint that accepts a connection and never
// answers would hold startup open with nothing logged. ethclient.Dial over HTTP
// performs no I/O and its client sets no timeout, so the dial cannot catch that
// case and this budget is the only thing that does.
const resolveTimeout = 60 * time.Second

// plan is what one scenario instance will bind, decided before anything deploys.
type plan struct {
	instance *scenarioInstance
	// address is the address to bind, or zero when this instance must deploy.
	address common.Address
	// deploy is true when the registry named nothing and the run must create it.
	deploy bool
}

// prepared reports what one scenario instance ended up bound to, so the caller
// can record a fresh deployment.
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
// It runs in three passes, and the order is the point. Every address is decided
// and every recorded address verified before anything deploys, so a stale entry
// on the last scenario cannot leave a contract from the first one on the chain,
// paid for and recorded nowhere. AS-3.3 requires that a failed run deployed
// nothing, and only the ordering makes it true for a profile of more than one.
//
// One client serves all three passes and the recording that follows. It reads
// code, and it binds. It is not the client that sends load: CreateTransactionOpts
// sets auth.NoSend, so a bound contract hands the transaction back rather than
// sending it, and the sender's own per-endpoint clients send.
func (g *generatorBuilder) prepareAll(ctx context.Context, deployer types.Account) ([]prepared, error) {
	if g.config.MockDeploy {
		return nil, g.mockPrepareAll()
	}
	if len(g.config.Endpoints) == 0 {
		return nil, errors.New("no endpoints configured, so no contract can be resolved")
	}

	reg, err := registry.Load(g.config.ChainFiles...)
	if err != nil {
		return nil, fmt.Errorf("load the contract registry: %w", err)
	}
	logRegistrySource(reg, g.config.ChainID, g.config.GenesisHash)

	client, err := ethclient.Dial(g.config.Endpoints[0])
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", g.config.Endpoints[0], err)
	}
	defer client.Close()

	var plans []plan
	err = loadutils.WithinBudget(ctx, resolveTimeout, "contract resolution",
		func(ctx context.Context) error {
			plans, err = g.planAll(ctx, reg, client)
			return err
		})
	if err != nil {
		return nil, err
	}

	results, err := g.deployPlanned(ctx, plans, deployer)
	if err != nil {
		return nil, err
	}
	if err := g.bindAll(client, results); err != nil {
		return nil, err
	}
	return results, g.recordDeployments(ctx, client, results)
}

// planAll decides what every instance binds, and verifies every recorded address.
// It deploys nothing and sends nothing.
func (g *generatorBuilder) planAll(ctx context.Context, reg *registry.Registry,
	client *ethclient.Client,
) ([]plan, error) {
	plans := make([]plan, 0, len(g.instances))
	for _, instance := range g.instances {
		if instance.Scenario.Binder() == nil {
			plans = append(plans, plan{instance: instance})
			continue
		}
		p, err := g.planOne(ctx, reg, client, instance)
		if err != nil {
			return nil, fmt.Errorf("prepare %s: %w", instance.Name, err)
		}
		plans = append(plans, p)
	}
	return plans, nil
}

// planOne decides which address one contract scenario binds, in a fixed order of
// precedence: an explicit address from the profile, a forced deployment, a
// registry entry, then a deployment because nothing named one.
func (g *generatorBuilder) planOne(ctx context.Context, reg *registry.Registry,
	client *ethclient.Client, instance *scenarioInstance,
) (plan, error) {
	cfg := instance.Config

	if cfg.ContractAddress != "" {
		address := common.HexToAddress(cfg.ContractAddress)
		// An explicit address skips the registry, and it must not skip the code
		// check. A typo would otherwise produce a full run of green metrics
		// against an address that holds nothing: the calls succeed at the EVM
		// layer, do nothing, and sei-load reads inclusion rather than execution.
		if err := registry.VerifyHasCode(ctx, client, address); err != nil {
			return plan{}, fmt.Errorf("contractAddress %s: %w", address, err)
		}
		log.Printf("📌 %s: binding the configured address %s", instance.Name, address)
		return plan{instance: instance, address: address}, nil
	}

	if cfg.ForceDeploy {
		log.Printf("🔁 %s: forceDeploy is set, deploying rather than resolving", instance.Name)
		return plan{instance: instance, deploy: true}, nil
	}

	name := contractNameFor(instance)
	address, mustDeploy, err := registry.Resolve(ctx, client, reg,
		g.config.ChainID, g.config.GenesisHash, name)
	if err != nil {
		return plan{}, err
	}
	if !mustDeploy {
		log.Printf("📖 %s: bound the recorded address %s, no deployment sent",
			instance.Name, address)
		return plan{instance: instance, address: address}, nil
	}

	// A miss because the run named no genesis hash is a misconfiguration, not a
	// new chain. Every valid entry carries one, so an empty hash matches nothing
	// and would deploy on every restart in silence — the behaviour this feature
	// exists to remove. Fail rather than degenerate.
	if g.config.GenesisHash == "" && reg.HasChainID(g.config.ChainID) {
		return plan{}, fmt.Errorf(
			"the registry describes chain %d but this run names no genesisHash, "+
				"so it matches nothing and would deploy %s again on every restart. "+
				"Set genesisHash in the profile, or set forceDeploy on this scenario",
			g.config.ChainID, name)
	}
	log.Printf("🆕 %s: no registry entry for %s on chain %d (genesisHash %s), deploying",
		instance.Name, name, g.config.ChainID, describeHash(g.config.GenesisHash))
	return plan{instance: instance, deploy: true}, nil
}

// deployPlanned creates every contract the plan says is missing. Every recorded
// address has already verified by the time this runs.
//
// It stays sequential: each deployment reads its nonce from the chain and is
// mined before the next is sent, so one deployer key stays in one ordered nonce
// stream. Deploying concurrently reintroduces the nonce collision the sequence
// prevents.
func (g *generatorBuilder) deployPlanned(ctx context.Context, plans []plan,
	deployer types.Account,
) ([]prepared, error) {
	results := make([]prepared, 0, len(plans))
	for _, p := range plans {
		if !p.deploy {
			results = append(results, prepared{instance: p.instance, address: p.address})
			continue
		}
		if deployer.PrivKey == nil {
			return nil, errors.New(
				"deployer has no private key (a live deployment must be signed)")
		}
		log.Printf("Deploying scenario %s", p.instance.Name)
		address, err := p.instance.Scenario.Deploy(ctx, g.config, deployer)
		if err != nil {
			return nil, fmt.Errorf("prepare %s: %w", p.instance.Name, err)
		}
		log.Printf("🚀 Deployed %s at address: %s", p.instance.Name, address)
		results = append(results, prepared{
			instance: p.instance, address: address, deployed: true,
		})
	}
	return results, nil
}

// bindAll marks every scenario ready and hands each contract scenario its bound
// instance, using the one client the step already holds.
func (g *generatorBuilder) bindAll(client *ethclient.Client, results []prepared) error {
	for _, result := range results {
		if err := result.instance.Scenario.Ready(g.config); err != nil {
			return err
		}
		binder := result.instance.Scenario.Binder()
		if binder == nil {
			continue
		}
		if err := binder(client, result.address); err != nil {
			return fmt.Errorf("prepare %s: %w", result.instance.Name, err)
		}
	}
	return nil
}

// contractNameFor is the key a scenario's contract is recorded under.
//
// It lowercases the profile's configured name, matching how the scenario factory
// resolves that same name. Every profile in this repo writes CamelCase, and the
// scenario constants are lowercase, so keying on the raw string would record
// "ERC20Conflict" from one profile and miss it from another that wrote
// "erc20conflict". One vocabulary, one case.
func contractNameFor(instance *scenarioInstance) string {
	return strings.ToLower(instance.Config.Name)
}

// describeHash renders a genesis hash for a log line, naming the empty case
// rather than printing nothing.
func describeHash(hash string) string {
	if hash == "" {
		return "(empty)"
	}
	return hash
}

// logRegistrySource says which chain this run matched, and which file supplied
// it. Listing every chain the registry holds would not answer the question an
// operator has, which is whether their own chain was found.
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

// mockPrepareAll marks every scenario ready and binds each contract against a
// nil backend, which is the unit-test path. A nil backend builds transactions
// and never sends one.
func (g *generatorBuilder) mockPrepareAll() error {
	for _, instance := range g.instances {
		if err := instance.Scenario.Ready(g.config); err != nil {
			return err
		}
		if binder := instance.Scenario.Binder(); binder != nil {
			if err := binder(nil, types.NewAccount(false).Address); err != nil {
				return err
			}
		}
	}
	return nil
}

// recordDeployments writes a chain file describing what this run deployed, for
// an operator to review and commit.
//
// It writes nothing when the run deployed nothing, and nothing when no path is
// configured. In a pod the only writable path is /dev/stdout: both the nightly
// Job and the canary Deployments mount their volumes read-only and set
// readOnlyRootFilesystem.
//
// An ephemeral chain's file is not committed. That chain disappears after the
// run, so an entry naming it could never verify again, and every later run
// reading it would fail.
func (g *generatorBuilder) recordDeployments(ctx context.Context,
	client *ethclient.Client, results []prepared,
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
			for _, result := range results {
				if !result.deployed {
					continue
				}
				contract, err := registry.Record(ctx, client,
					contractNameFor(result.instance), result.address)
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
