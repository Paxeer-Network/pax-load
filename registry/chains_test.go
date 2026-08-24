package registry_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sei-protocol/sei-load/registry"
)

// TestCommittedChainFilesParse is the gate on the compiled-in registry. Every
// file in registry/chains/ must parse and hold each field the format names.
//
// An unparseable committed entry fails every run that reads it, and it would
// otherwise reach main unnoticed: the directory ships empty, so no other test
// exercises a real file. This runs in CI as part of the package's tests.
func TestCommittedChainFilesParse(t *testing.T) {
	entries, err := os.ReadDir("chains")
	if err != nil {
		t.Fatalf("read the compiled-in chains directory: %v", err)
	}

	var found int
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		found++
		path := filepath.Join("chains", entry.Name())
		t.Run(entry.Name(), func(t *testing.T) {
			// Load applies the same parse and the same validation a run applies,
			// so this gate cannot drift from what a run accepts.
			r, err := registry.Load(path)
			if err != nil {
				t.Fatalf("%s does not parse, so it would fail every run that "+
					"reads it: %v", path, err)
			}
			if len(r.Sources()) == 0 {
				t.Fatalf("%s parsed and produced no chain", path)
			}
		})
	}

	if found == 0 {
		t.Log("registry/chains/ holds no chain files yet. This gate becomes " +
			"load-bearing when the first one is committed.")
	}
}
