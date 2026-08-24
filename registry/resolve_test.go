package registry_test

import (
	"context"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/sei-protocol/sei-load/registry"
)

// fakeCode is a CodeReader a test drives. It serves code per address, and counts
// its calls so a test can assert the startup request count.
type fakeCode struct {
	code map[common.Address][]byte
	err  error

	calls int
	seen  []common.Address
}

func (f *fakeCode) CodeAt(_ context.Context, addr common.Address, _ *big.Int) ([]byte, error) {
	f.calls++
	f.seen = append(f.seen, addr)
	if f.err != nil {
		return nil, f.err
	}
	return f.code[addr], nil
}

// serving returns a reader that serves runtime for addr and nothing elsewhere.
func serving(addr common.Address, runtime []byte) *fakeCode {
	return &fakeCode{code: map[common.Address][]byte{addr: runtime}}
}

// chainRecording returns a chain whose one contract records the hash of runtime,
// so Verify against a reader serving runtime succeeds.
func chainRecording(runtime []byte, addr common.Address) registry.Chain {
	return registry.Chain{
		ChainID:     withContractID,
		ChainName:   withContractName,
		GenesisHash: withContractHash,
		Contracts: []registry.Contract{{
			Name:     fixtureContract,
			Address:  addr,
			CodeHash: crypto.Keccak256Hash(runtime),
		}},
	}
}

// TestVerifyAcceptsTheCodeItRecorded asserts CDR-006 and CDR-007: Verify hashes
// the code the chain serves and compares it to the recorded hash.
func TestVerifyAcceptsTheCodeItRecorded(t *testing.T) {
	runtime := []byte{0x60, 0x80, 0x60, 0x40, 0x52}
	addr := common.HexToAddress(fixtureAddressText)
	chain := chainRecording(runtime, addr)

	if err := registry.Verify(context.Background(), serving(addr, runtime), chain, fixtureContract); err != nil {
		t.Fatalf("Verify rejected the code it recorded: %v", err)
	}
}

// TestVerifyReportsAbsentCodeAndWrongCodeApart asserts CDR-008: one error type
// covers both mismatches, and the message tells them apart.
func TestVerifyReportsAbsentCodeAndWrongCodeApart(t *testing.T) {
	runtime := []byte{0x60, 0x80, 0x60, 0x40, 0x52}
	addr := common.HexToAddress(fixtureAddressText)
	chain := chainRecording(runtime, addr)

	cases := []struct {
		name        string
		reader      registry.CodeReader
		wantGotZero bool
		wantPhrase  string
	}{
		{
			name:        "the address holds no code",
			reader:      &fakeCode{code: map[common.Address][]byte{}},
			wantGotZero: true,
			wantPhrase:  "holds no code",
		},
		{
			name:        "the address holds different code",
			reader:      serving(addr, []byte{0xfe, 0xfe}),
			wantGotZero: false,
			wantPhrase:  "different code than recorded",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := registry.Verify(context.Background(), tc.reader, chain, fixtureContract)
			if err == nil {
				t.Fatal("Verify accepted a mismatch")
			}

			var mismatch *registry.MismatchError
			if !errors.As(err, &mismatch) {
				t.Fatalf("error is %T, want *registry.MismatchError. A caller "+
					"cannot tell a stale registry from a dial failure.", err)
			}
			if got := mismatch.Got == (common.Hash{}); got != tc.wantGotZero {
				t.Errorf("Got is zero = %v, want %v", got, tc.wantGotZero)
			}
			if !strings.Contains(err.Error(), tc.wantPhrase) {
				t.Errorf("message %q does not contain %q", err, tc.wantPhrase)
			}

			// CDR-008: the message names all four facts a reader needs.
			for _, want := range []string{
				chain.ChainName,
				fixtureContract,
				addr.String(),
				mismatch.Want.String(),
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("message %q does not name %q", err, want)
				}
			}
		})
	}
}

// TestVerifyDistinguishesAReadFailureFromAMismatch asserts CDR-008's purpose. A
// dial failure must not read as a stale registry, because the two need different
// responses from an operator.
func TestVerifyDistinguishesAReadFailureFromAMismatch(t *testing.T) {
	runtime := []byte{0x60, 0x80}
	addr := common.HexToAddress(fixtureAddressText)
	chain := chainRecording(runtime, addr)

	wantErr := errors.New("dial tcp: connection refused")
	err := registry.Verify(context.Background(), &fakeCode{err: wantErr}, chain, fixtureContract)
	if err == nil {
		t.Fatal("Verify succeeded against a reader that cannot read")
	}

	var mismatch *registry.MismatchError
	if errors.As(err, &mismatch) {
		t.Error("a read failure surfaced as *MismatchError, so an operator " +
			"would go looking for a stale entry instead of a broken endpoint")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("error %q does not wrap the reader's own error", err)
	}
}

// TestResolveReportsDeployRatherThanFailing asserts CDR-003: a chain the registry
// does not cover, and a contract it does not name, both lead to a deployment.
func TestResolveReportsDeployRatherThanFailing(t *testing.T) {
	r, err := registry.Load(withContractPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	code := &fakeCode{code: map[common.Address][]byte{}}

	cases := []struct {
		name        string
		chainID     int64
		genesisHash string
		contract    string
	}{
		{"the registry does not cover the chain", 999, "unknown", fixtureContract},
		{"the chain does not name the contract", withContractID, withContractHash, "absent"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr, deploy, err := registry.Resolve(context.Background(), code, r,
				tc.chainID, tc.genesisHash, tc.contract)
			if err != nil {
				t.Fatalf("Resolve returned an error for an ordinary miss: %v", err)
			}
			if !deploy {
				t.Error("Resolve did not report that the caller needs to deploy")
			}
			if addr != (common.Address{}) {
				t.Errorf("Resolve returned address %s alongside a deploy signal", addr)
			}
		})
	}

	if code.calls != 0 {
		t.Errorf("Resolve issued %d code reads for a chain it has no entry for, want 0",
			code.calls)
	}
}

// TestResolveVerifiesBeforeItReturnsAnAddress asserts CDR-002 and CDR-006: an
// address the caller would bind is verified first, and a mismatch is an error
// rather than a deploy signal.
func TestResolveVerifiesBeforeItReturnsAnAddress(t *testing.T) {
	runtime := []byte{0x60, 0x80, 0x60, 0x40}
	addr := common.HexToAddress(fixtureAddressText)

	// Write a fixture recording the hash of runtime, so the happy path matches.
	chain := chainRecording(runtime, addr)
	p := filepath.Join(t.TempDir(), "chain.json")
	if err := registry.WriteChain(p, chain); err != nil {
		t.Fatalf("WriteChain: %v", err)
	}
	r, err := registry.Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	t.Run("the code matches", func(t *testing.T) {
		got, deploy, err := registry.Resolve(context.Background(), serving(addr, runtime), r,
			withContractID, withContractHash, fixtureContract)
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if deploy {
			t.Error("Resolve reported a deploy for an entry it could verify")
		}
		if got != addr {
			t.Errorf("Resolve returned %s, want %s", got, addr)
		}
	})

	t.Run("the address holds nothing", func(t *testing.T) {
		_, deploy, err := registry.Resolve(context.Background(),
			&fakeCode{code: map[common.Address][]byte{}}, r,
			withContractID, withContractHash, fixtureContract)
		if err == nil {
			t.Fatal("Resolve accepted an address holding no code")
		}
		if deploy {
			t.Error("Resolve reported a deploy after a mismatch. CDR-009 forbids " +
				"redeploying over a stale entry: it hides the staleness.")
		}
	})
}

// TestRecordReadsTheCodeTheChainServes asserts CDR-010: the recorded hash comes
// from the chain, not from the compiled bytecode.
func TestRecordReadsTheCodeTheChainServes(t *testing.T) {
	runtime := []byte{0x60, 0x80, 0x60, 0x40, 0x52, 0x34}
	addr := common.HexToAddress(fixtureAddressText)

	contract, err := registry.Record(context.Background(), serving(addr, runtime),
		fixtureContract, addr)
	if err != nil {
		t.Fatalf("Record: %v", err)
	}
	if contract.Name != fixtureContract {
		t.Errorf("Name = %q, want %q", contract.Name, fixtureContract)
	}
	if contract.Address != addr {
		t.Errorf("Address = %s, want %s", contract.Address, addr)
	}
	if want := crypto.Keccak256Hash(runtime); contract.CodeHash != want {
		t.Errorf("CodeHash = %s, want %s (Keccak-256 of the runtime code)",
			contract.CodeHash, want)
	}
}

// TestRecordRejectsAnAddressHoldingNothing asserts that a deployment which did
// not take effect fails here rather than producing an entry no run can verify.
func TestRecordRejectsAnAddressHoldingNothing(t *testing.T) {
	addr := common.HexToAddress(fixtureAddressText)
	_, err := registry.Record(context.Background(),
		&fakeCode{code: map[common.Address][]byte{}}, fixtureContract, addr)
	if err == nil {
		t.Fatal("Record accepted an address holding no code, so it would write " +
			"an entry that fails every later run")
	}
	if !strings.Contains(err.Error(), "holds no code") {
		t.Errorf("error %q does not say why", err)
	}
}

// TestWriteChainRefusesTheCompiledInDirectory asserts CDR-011, and that the
// refusal writes nothing. Asserting only the success path would leave the rule a
// convention.
//
// Each case runs from a temp working directory with the target's parents already
// created, so a broken guard fails this test by writing the file rather than by
// hitting a missing directory. The two control cases prove that.
func TestWriteChainRefusesTheCompiledInDirectory(t *testing.T) {
	runtime := []byte{0x60, 0x80}
	chain := chainRecording(runtime, common.HexToAddress(fixtureAddressText))

	// The paths a run can realistically be given from inside the repo: from the
	// repo root, and from the registry package directory.
	refused := []string{
		filepath.Join("registry", "chains", "arctic-1.json"),
		filepath.Join("chains", "arctic-1.json"),
	}
	// Allowed: a directory that is not the compiled-in one, however it is named.
	// The guard protects a location, not a word.
	allowed := []string{
		filepath.Join("my-chains", "arctic-1.json"),
		filepath.Join("out", "chains-backup", "arctic-1.json"),
	}

	run := func(t *testing.T, rel string) error {
		t.Helper()
		t.Chdir(t.TempDir())
		if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		return registry.WriteChain(rel, chain)
	}

	for _, rel := range refused {
		t.Run("refused "+rel, func(t *testing.T) {
			err := run(t, rel)
			if err == nil {
				t.Fatalf("WriteChain accepted %s, so a run could edit the "+
					"committed registry", rel)
			}
			if !strings.Contains(err.Error(), "refusing to write") {
				t.Errorf("error %q does not say it refused, so it may have "+
					"failed for an unrelated reason", err)
			}
			if _, statErr := os.Stat(rel); statErr == nil {
				t.Error("WriteChain refused and wrote the file anyway")
			}
		})
	}

	for _, rel := range allowed {
		t.Run("allowed "+rel, func(t *testing.T) {
			if err := run(t, rel); err != nil {
				t.Fatalf("WriteChain refused a legitimate path: %v", err)
			}
			if _, err := os.Stat(rel); err != nil {
				t.Errorf("WriteChain reported success and wrote nothing: %v", err)
			}
		})
	}
}

// TestWriteChainRoundTripsThroughLoad asserts a written file is a file Load
// accepts. A run pointed at its own output must work, because that is the
// operator workflow: run, review, commit.
func TestWriteChainRoundTripsThroughLoad(t *testing.T) {
	runtime := []byte{0x60, 0x80, 0x60, 0x40}
	addr := common.HexToAddress(fixtureAddressText)
	chain := chainRecording(runtime, addr)
	chain.GenesisS3URI = "s3://bucket/genesis.json"

	p := filepath.Join(t.TempDir(), "written.json")
	if err := registry.WriteChain(p, chain); err != nil {
		t.Fatalf("WriteChain: %v", err)
	}

	r, err := registry.Load(p)
	if err != nil {
		t.Fatalf("Load could not read what WriteChain wrote: %v", err)
	}
	got, ok := r.Chain(withContractID, withContractHash)
	if !ok {
		t.Fatal("the written chain did not match its own identity after reloading")
	}
	if got.GenesisS3URI != chain.GenesisS3URI {
		t.Errorf("GenesisS3URI = %q, want %q", got.GenesisS3URI, chain.GenesisS3URI)
	}
	contract, ok := got.Contract(fixtureContract)
	if !ok {
		t.Fatal("the written contract is missing after reloading")
	}
	if contract.CodeHash != crypto.Keccak256Hash(runtime) {
		t.Errorf("CodeHash did not survive the round trip")
	}
}
