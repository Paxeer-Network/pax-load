package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path"
	"path/filepath"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// CodeReader is the one chain call this package makes. *ethclient.Client
// satisfies it, and a test supplies a fake, so this package imports no Ethereum
// client of its own.
type CodeReader interface {
	CodeAt(ctx context.Context, account common.Address, block *big.Int) ([]byte, error)
}

// MismatchError reports that the code at a recorded address is not the code that
// was recorded. It is a distinct type so a caller can tell a stale registry from
// a dial failure.
//
// Got holds the zero hash when the address holds no code at all. One type
// therefore covers both cases, and Error tells them apart.
type MismatchError struct {
	ChainName    string
	ChainID      int64
	ContractName string
	Address      common.Address
	Want         common.Hash // recorded at deployment
	Got          common.Hash // observed now; the zero hash means no code
}

func (e *MismatchError) Error() string {
	if e.Got == (common.Hash{}) {
		return fmt.Sprintf(
			"%s (chain %d): contract %s is recorded at %s, and that address holds no code. "+
				"The registry entry is stale, most likely because the chain was re-genesised. "+
				"Recorded code hash %s.",
			e.ChainName, e.ChainID, e.ContractName, e.Address, e.Want)
	}
	return fmt.Sprintf(
		"%s (chain %d): contract %s at %s holds different code than recorded. "+
			"Recorded %s, found %s. The binding would encode against the wrong ABI.",
		e.ChainName, e.ChainID, e.ContractName, e.Address, e.Want, e.Got)
}

// Verify checks that the code at the recorded address hashes to the recorded
// hash. It returns a *MismatchError when it does not, and it never deploys.
//
// A run calls this before it sends any transaction. A call to an address holding
// no code succeeds at the EVM layer and does nothing, and a call to an address
// holding different code encodes against the wrong ABI. Neither shows up as a
// failed transaction, so neither is visible after the fact.
func Verify(ctx context.Context, code CodeReader, chain Chain, name string) error {
	contract, ok := chain.Contract(name)
	if !ok {
		return fmt.Errorf("%s (chain %d): no contract named %s",
			chain.ChainName, chain.ChainID, name)
	}

	observed, err := codeHashAt(ctx, code, contract.Address)
	if err != nil {
		return fmt.Errorf("%s (chain %d): read code for %s at %s: %w",
			chain.ChainName, chain.ChainID, name, contract.Address, err)
	}
	if observed == contract.CodeHash {
		return nil
	}
	return &MismatchError{
		ChainName:    chain.ChainName,
		ChainID:      chain.ChainID,
		ContractName: name,
		Address:      contract.Address,
		Want:         contract.CodeHash,
		Got:          observed,
	}
}

// codeHashAt reads the runtime code at addr and hashes it the way the EVM
// defines an account's code hash. An address holding no code hashes to the zero
// hash rather than to Keccak-256 of the empty string, so a caller can tell
// "absent" from "present but different" by comparing against the zero value.
func codeHashAt(ctx context.Context, code CodeReader, addr common.Address) (common.Hash, error) {
	runtime, err := code.CodeAt(ctx, addr, nil)
	if err != nil {
		return common.Hash{}, err
	}
	if len(runtime) == 0 {
		return common.Hash{}, nil
	}
	return crypto.Keccak256Hash(runtime), nil
}

// VerifyHasCode reports whether an address holds any contract code. It is the
// check for an address the registry does not describe, where there is no
// recorded hash to compare against.
//
// A call to an address holding no code succeeds at the EVM layer and does
// nothing, and a load generator that reads inclusion rather than execution
// cannot see that. This is the difference between an address nobody verified and
// a run that measures nothing.
func VerifyHasCode(ctx context.Context, code CodeReader, addr common.Address) error {
	hash, err := codeHashAt(ctx, code, addr)
	if err != nil {
		return fmt.Errorf("read code at %s: %w", addr, err)
	}
	if hash == (common.Hash{}) {
		return fmt.Errorf("%s holds no code", addr)
	}
	return nil
}

// Resolve returns the address for a named contract, and reports whether the
// caller needs to deploy. It verifies before it returns an address.
//
// It returns (addr, false, nil) to bind, (zero, true, nil) to deploy, and an
// error when a recorded address failed verification. A profile that forces a
// deployment does not call it.
func Resolve(ctx context.Context, code CodeReader, r *Registry,
	chainID int64, genesisHash, name string,
) (common.Address, bool, error) {
	chain, ok := r.Chain(chainID, genesisHash)
	if !ok {
		return common.Address{}, true, nil
	}
	contract, ok := chain.Contract(name)
	if !ok {
		return common.Address{}, true, nil
	}
	if err := Verify(ctx, code, chain, name); err != nil {
		return common.Address{}, false, err
	}
	return contract.Address, false, nil
}

// Record reads the code at a freshly deployed address and returns the entry to
// write. It writes nothing itself.
//
// The code hash comes from the chain rather than from the compiled bytecode,
// because the two differ: creation bytecode runs the constructor and returns the
// runtime code, and only the runtime code is what eth_getCode serves.
func Record(ctx context.Context, code CodeReader, name string,
	addr common.Address,
) (Contract, error) {
	if name == "" {
		return Contract{}, errors.New("record a contract: name is required")
	}
	if addr == (common.Address{}) {
		return Contract{}, errors.New("record a contract: address is required")
	}

	hash, err := codeHashAt(ctx, code, addr)
	if err != nil {
		return Contract{}, fmt.Errorf("record %s at %s: %w", name, addr, err)
	}
	if hash == (common.Hash{}) {
		return Contract{}, fmt.Errorf(
			"record %s at %s: that address holds no code, so the deployment did not take effect",
			name, addr)
	}
	return Contract{Name: name, Address: addr, CodeHash: hash}, nil
}

// embeddedDirName is the directory whose contents compile into the binary, and
// packageDirName is the package directory holding it. WriteChain refuses to
// write into "chains" or "registry/chains".
const (
	embeddedDirName = "chains"
	packageDirName  = "registry"
)

// errWriteToEmbedded is what WriteChain returns for a path inside the
// compiled-in registry.
var errWriteToEmbedded = errors.New(
	"refusing to write inside the compiled-in " + embeddedDirName + " directory")

// checkWritePath refuses a path that names a file inside the compiled-in chains
// directory. That refusal is what makes the read-only rule enforceable rather
// than a convention: a run pointed at the committed registry still cannot edit
// it.
//
// The binary does not know where its own source tree is, so this matches the two
// paths a run can realistically be given from inside the repo: "registry/chains"
// and a bare "chains". It is a guardrail against that mistake, not a sandbox —
// an absolute path to the same directory under another name still writes.
func checkWritePath(p string) error {
	dir := path.Dir(path.Clean(filepath.ToSlash(p)))
	if dir == embeddedDirName || path.Base(dir) == embeddedDirName &&
		path.Base(path.Dir(dir)) == packageDirName {
		return fmt.Errorf("%s: %w", p, errWriteToEmbedded)
	}
	return nil
}

// WriteChain writes a chain file for an operator to review and commit. It
// refuses a path inside the compiled-in chains directory, and it writes nothing
// when it refuses.
//
// The file it writes is the same format Load reads, so a run can be pointed at
// its own output. Load validates what it reads, so a file this function wrote is
// a file Load accepts.
func WriteChain(p string, chain Chain) error {
	if err := checkWritePath(p); err != nil {
		return err
	}
	if err := chain.validate(); err != nil {
		return fmt.Errorf("write chain file %s: %w", p, err)
	}

	data, err := json.MarshalIndent(chain, "", "  ")
	if err != nil {
		return fmt.Errorf("write chain file %s: %w", p, err)
	}
	data = append(data, '\n')

	if err := os.WriteFile(p, data, 0o600); err != nil {
		return fmt.Errorf("write chain file %s: %w", p, err)
	}
	return nil
}
