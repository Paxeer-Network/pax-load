package registry_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/sei-protocol/sei-load/registry"
)

// The fixture chains, by identity. A test naming one of these reads the file in
// testdata rather than building a Chain inline.
const (
	withContractPath = "testdata/with-contract.json"
	noContractPath   = "testdata/no-contract.json"

	withContractID     = int64(713715)
	withContractHash   = "3f1a9c4e2b7d8f0a1c3e5b7d9f0a2c4e6b8d0f2a4c6e8b0d2f4a6c8e0b2d4f6a"
	withContractName   = "fixture-with-contract"
	noContractID       = int64(328)
	noContractHash     = "9f8e7d6c5b4a39281706f5e4d3c2b1a09f8e7d6c5b4a39281706f5e4d3c2b1a0"
	fixtureContract    = "storagerw"
	fixtureAddressText = "0x1234567890123456789012345678901234567890"
)

// TestLoadWithNoPathsReadsOnlyTheBinary asserts CDR-018: Load with no paths
// returns the compiled-in registry, and reaches for nothing else.
//
// chains/ ships with no chain files, so the registry is empty today. The
// assertion is that Load succeeds and finds nothing, not that it finds nothing
// forever.
func TestLoadWithNoPathsReadsOnlyTheBinary(t *testing.T) {
	r, err := registry.Load()
	if err != nil {
		t.Fatalf("Load(): %v", err)
	}
	if got := len(r.Sources()); got != 0 {
		t.Errorf("compiled-in registry holds %d chains, want 0. A chain file "+
			"in registry/chains/ needs its own test naming it.", got)
	}
}

// TestChainMatchesOnIdentityAlone asserts CDR-014 and CDR-015: a lookup matches
// on the chain id and the genesis hash together, and on nothing else.
func TestChainMatchesOnIdentityAlone(t *testing.T) {
	r, err := registry.Load(withContractPath)
	if err != nil {
		t.Fatalf("Load(%s): %v", withContractPath, err)
	}

	cases := []struct {
		name        string
		chainID     int64
		genesisHash string
		want        bool
	}{
		{"both fields match", withContractID, withContractHash, true},
		{"right id, wrong hash", withContractID, noContractHash, false},
		{"wrong id, right hash", noContractID, withContractHash, false},
		{"neither matches", 1, "deadbeef", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := r.Chain(tc.chainID, tc.genesisHash)
			if ok != tc.want {
				t.Errorf("Chain(%d, %q) matched %v, want %v",
					tc.chainID, tc.genesisHash, ok, tc.want)
			}
		})
	}
}

// TestChainNameAndURIAreNeverMatchedOn asserts the other half of CDR-015. Both
// fields exist for a human reading a failure, and a later reader must not turn
// either into a key.
func TestChainNameAndURIAreNeverMatchedOn(t *testing.T) {
	renamed := filepath.Join(t.TempDir(), "renamed.json")
	original, err := os.ReadFile(withContractPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	edited := strings.ReplaceAll(string(original), withContractName, "renamed-chain")
	edited = strings.ReplaceAll(edited, "s3://fixture-genesis-artifacts", "s3://elsewhere")
	if err := os.WriteFile(renamed, []byte(edited), 0o600); err != nil {
		t.Fatalf("write renamed fixture: %v", err)
	}

	r, err := registry.Load(renamed)
	if err != nil {
		t.Fatalf("Load(renamed): %v", err)
	}
	chain, ok := r.Chain(withContractID, withContractHash)
	if !ok {
		t.Fatal("a chain with a different name and URI did not match its own " +
			"identity, so one of those fields is being matched on")
	}
	if chain.ChainName != "renamed-chain" {
		t.Errorf("ChainName = %q, want the edited name", chain.ChainName)
	}
}

// TestContractLookupReportsAMissRatherThanFailing asserts CDR-005 and the deploy
// case: a chain carrying no entry for a name reports false, which leads to a
// deployment rather than an error.
func TestContractLookupReportsAMissRatherThanFailing(t *testing.T) {
	r, err := registry.Load(withContractPath, noContractPath)
	if err != nil {
		t.Fatalf("Load(both fixtures): %v", err)
	}

	populated, ok := r.Chain(withContractID, withContractHash)
	if !ok {
		t.Fatal("the populated fixture chain did not match its own identity")
	}
	contract, ok := populated.Contract(fixtureContract)
	if !ok {
		t.Fatalf("Contract(%q) missed on a chain that carries it", fixtureContract)
	}
	if want := common.HexToAddress(fixtureAddressText); contract.Address != want {
		t.Errorf("Address = %s, want %s", contract.Address, want)
	}
	if contract.CodeHash == (common.Hash{}) {
		t.Error("CodeHash is the zero hash, so the fixture did not round-trip")
	}

	if _, ok := populated.Contract("absent"); ok {
		t.Error("Contract(\"absent\") matched, so the name is not being compared")
	}

	empty, ok := r.Chain(noContractID, noContractHash)
	if !ok {
		t.Fatal("the empty fixture chain did not match its own identity")
	}
	if _, ok := empty.Contract(fixtureContract); ok {
		t.Error("a chain carrying no contracts reported one")
	}
}

// TestSuppliedFileWinsOverTheBinary asserts CDR-019 and CDR-020: a supplied file
// replaces an entry for the same chain, and Sources reports which file won.
func TestSuppliedFileWinsOverTheBinary(t *testing.T) {
	moved := filepath.Join(t.TempDir(), "moved.json")
	original, err := os.ReadFile(withContractPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	edited := strings.ReplaceAll(string(original), fixtureAddressText,
		"0x9999999999999999999999999999999999999999")
	if err := os.WriteFile(moved, []byte(edited), 0o600); err != nil {
		t.Fatalf("write moved fixture: %v", err)
	}

	r, err := registry.Load(withContractPath, moved)
	if err != nil {
		t.Fatalf("Load(fixture, moved): %v", err)
	}
	chain, ok := r.Chain(withContractID, withContractHash)
	if !ok {
		t.Fatal("the chain did not match after layering")
	}
	contract, ok := chain.Contract(fixtureContract)
	if !ok {
		t.Fatalf("Contract(%q) missed after layering", fixtureContract)
	}
	want := common.HexToAddress("0x9999999999999999999999999999999999999999")
	if contract.Address != want {
		t.Errorf("Address = %s, want %s. The last file supplied must win.",
			contract.Address, want)
	}
	if got := r.Sources()[withContractName]; got != moved {
		t.Errorf("Sources()[%q] = %q, want %q", withContractName, got, moved)
	}
}

// TestLoadRejectsAFileItCannotTrust asserts that a chain file which would
// resolve to the wrong thing fails at load rather than at send time.
//
// A misspelled key is the case worth naming: JSON that ignores it would leave a
// field at its zero value, and a contract at the zero address holds no code on
// any chain.
func TestLoadRejectsAFileItCannotTrust(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "a misspelled key",
			body: `{"chainId":1,"chainName":"x","genesisHash":"h","contract":[]}`,
			want: "unknown field",
		},
		{
			name: "data after the value",
			body: `{"chainId":1,"chainName":"x","genesisHash":"h","contracts":[]}{}`,
			want: "unexpected data",
		},
		{
			name: "no chain id",
			body: `{"chainName":"x","genesisHash":"h","contracts":[]}`,
			want: "chainId is required",
		},
		{
			name: "no genesis hash",
			body: `{"chainId":1,"chainName":"x","contracts":[]}`,
			want: "genesisHash is required",
		},
		{
			name: "a contract with no address",
			body: `{"chainId":1,"chainName":"x","genesisHash":"h","contracts":[{"name":"c","codeHash":"0x` + strings.Repeat("a", 64) + `"}]}`,
			want: "address is required",
		},
		{
			name: "a contract with no name",
			body: `{"chainId":1,"chainName":"x","genesisHash":"h","contracts":[{"address":"0x` + strings.Repeat("b", 40) + `","codeHash":"0x` + strings.Repeat("a", 64) + `"}]}`,
			want: "name is required",
		},
		{
			name: "a contract with no code hash",
			body: `{"chainId":1,"chainName":"x","genesisHash":"h","contracts":[{"name":"c","address":"0x` + strings.Repeat("b", 40) + `"}]}`,
			want: "codeHash is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "chain.json")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			_, err := registry.Load(p)
			if err == nil {
				t.Fatalf("Load accepted %s", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

// TestLoadReportsAMissingFile asserts a supplied path that does not exist fails
// with the path named, rather than silently falling back to the binary.
func TestLoadReportsAMissingFile(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent.json")
	_, err := registry.Load(absent)
	if err == nil {
		t.Fatal("Load accepted a path that does not exist, so a typo in " +
			"--chain-file would silently run against the compiled-in registry")
	}
	if !strings.Contains(err.Error(), absent) {
		t.Errorf("error %q does not name the missing path", err)
	}
}
