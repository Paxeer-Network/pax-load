package registry

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/ethereum/go-ethereum/common"
)

// embeddedChains holds every chain file the binary carries. The directory ships
// empty: an entry belongs here only once its contracts exist on a long-lived
// chain, and an entry naming a contract that is not there fails every run that
// reads it.
//
//go:embed chains
var embeddedChains embed.FS

// embeddedSource is the source name Sources reports for a compiled-in chain.
const embeddedSource = "embedded"

// Contract is one named contract on one chain. A scenario is a list of these,
// and a list of one is ordinary.
type Contract struct {
	Name    string         `json:"name"`
	Address common.Address `json:"address"`
	// CodeHash is Keccak-256 of the runtime code, observed at deployment. See
	// the package doc for why this is Keccak-256 while GenesisHash is SHA-256.
	CodeHash common.Hash `json:"codeHash"`
}

// Chain is one chain and the contracts deployed on it.
type Chain struct {
	ChainID   int64  `json:"chainId"`
	ChainName string `json:"chainName"`
	// GenesisHash is bare hex with no algorithm prefix, matching
	// SeiNetwork.Status.GenesisHash.
	GenesisHash string `json:"genesisHash"`
	// GenesisS3URI records where the genesis came from. The registry never
	// resolves it, which keeps S3 credentials out of a load generator.
	GenesisS3URI string     `json:"genesisS3URI,omitempty"`
	Contracts    []Contract `json:"contracts"`
}

// Contract returns one named contract. It reports false when the chain carries
// no entry for that name, which is the deploy case rather than a failure.
func (c Chain) Contract(name string) (Contract, bool) {
	for _, contract := range c.Contracts {
		if contract.Name == name {
			return contract, true
		}
	}
	return Contract{}, false
}

// chainKey is the whole of a chain's identity. An EVM chain id alone does not
// identify a chain instance, because a devnet keeps its id across a re-genesis.
type chainKey struct {
	chainID     int64
	genesisHash string
}

// Registry holds every chain the binary carries, plus any the deployment
// supplied.
type Registry struct {
	chains  map[chainKey]Chain
	sources map[chainKey]string
}

// Load returns the registry the binary carries, with any supplied files layered
// over it in the order given. A supplied file naming a chain the binary carries
// replaces that chain's entry.
//
// Load with no paths returns the embedded registry alone. That is the
// long-lived chain case, and it touches no disk and no network.
func Load(paths ...string) (*Registry, error) {
	r := &Registry{
		chains:  make(map[chainKey]Chain),
		sources: make(map[chainKey]string),
	}

	if err := r.addEmbedded(); err != nil {
		return nil, err
	}

	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read chain file %s: %w", p, err)
		}
		if err := r.add(data, p); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// addEmbedded reads every chain file compiled into the binary.
func (r *Registry) addEmbedded() error {
	entries, err := fs.ReadDir(embeddedChains, "chains")
	if err != nil {
		return fmt.Errorf("read embedded chains: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".json" {
			continue
		}
		name := path.Join("chains", entry.Name())
		data, err := embeddedChains.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read embedded chain file %s: %w", name, err)
		}
		if err := r.add(data, embeddedSource); err != nil {
			return err
		}
	}
	return nil
}

// add parses one chain file and records it under its identity, noting which
// source supplied it. A later source replaces an earlier one.
func (r *Registry) add(data []byte, source string) error {
	var chain Chain
	if err := decodeStrict(data, &chain); err != nil {
		return fmt.Errorf("parse chain file %s: %w", source, err)
	}
	if err := chain.validate(); err != nil {
		return fmt.Errorf("chain file %s: %w", source, err)
	}

	key := chainKey{chainID: chain.ChainID, genesisHash: chain.GenesisHash}
	r.chains[key] = chain
	r.sources[key] = source
	return nil
}

// validate rejects a chain file missing a field the format requires. A file
// missing its identity would match nothing, and a contract missing its address
// would resolve to the zero address, which holds no code on any chain.
func (c Chain) validate() error {
	if c.ChainID == 0 {
		return errors.New("chainId is required")
	}
	if c.ChainName == "" {
		return errors.New("chainName is required")
	}
	if c.GenesisHash == "" {
		return errors.New("genesisHash is required")
	}
	seen := make(map[string]int, len(c.Contracts))
	for i, contract := range c.Contracts {
		if contract.Name == "" {
			return fmt.Errorf("contracts[%d]: name is required", i)
		}
		if first, ok := seen[contract.Name]; ok {
			return fmt.Errorf(
				"contracts[%d] %s: already named at contracts[%d]. A lookup "+
					"returns the first match, so the later entry is unreachable",
				i, contract.Name, first)
		}
		seen[contract.Name] = i
		if contract.Address == (common.Address{}) {
			return fmt.Errorf("contracts[%d] %s: address is required",
				i, contract.Name)
		}
		if contract.CodeHash == (common.Hash{}) {
			return fmt.Errorf("contracts[%d] %s: codeHash is required",
				i, contract.Name)
		}
	}
	return nil
}

// Chain returns the entry matching both the chain id and the genesis hash. It
// reports false when no entry matches either.
func (r *Registry) Chain(chainID int64, genesisHash string) (Chain, bool) {
	chain, ok := r.chains[chainKey{chainID: chainID, genesisHash: genesisHash}]
	return chain, ok
}

// HasChainID reports whether the registry holds any chain with this EVM chain
// id, whatever its genesis hash.
//
// A caller uses it to tell two cases apart that a Chain miss collapses: the
// registry describes this chain and the run named the wrong genesis hash, or the
// registry does not describe this chain at all. The first is a misconfiguration
// and the second is an ordinary deploy.
func (r *Registry) HasChainID(chainID int64) bool {
	for key := range r.chains {
		if key.chainID == chainID {
			return true
		}
	}
	return false
}

// Sources reports which file supplied each chain, keyed by chain name, for the
// run to log. A compiled-in chain reports "embedded".
func (r *Registry) Sources() map[string]string {
	sources := make(map[string]string, len(r.sources))
	for key, source := range r.sources {
		sources[r.chains[key].ChainName] = source
	}
	return sources
}

// decodeStrict unmarshals JSON into v. It rejects a key that maps to no field,
// and data after the value, which json.Unmarshal also rejects.
//
// This mirrors config.decodeStrict deliberately. A chain file that silently
// ignores a misspelled key would resolve a contract nobody configured.
func decodeStrict(data []byte, v any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the top-level JSON value")
	}
	return nil
}
