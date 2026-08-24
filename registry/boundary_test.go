package registry_test

import (
	"os/exec"
	"strings"
	"testing"
)

// modulePath is this repo's module path. A dependency starting with it is a
// sei-load package; anything else is the standard library or a third party.
const modulePath = "github.com/sei-protocol/sei-load"

// allowedInternalDeps are the sei-load packages the registry may import.
//
// generator/bindings holds the ABI and the bytecode the registry hashes against.
// Nothing else belongs here: reaching for config or types would tie the registry
// to the load generator, and CDR-017 exists to stop that.
var allowedInternalDeps = map[string]bool{
	modulePath + "/generator/bindings": true,
}

// TestImportBoundary asserts CDR-017: the registry imports no sei-load package
// except the contract bindings.
//
// It shells out to go list rather than walking imports by hand, because -deps
// reports the transitive set. A package this one imports cannot smuggle a
// forbidden dependency in behind it.
func TestImportBoundary(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list -deps .: %v", err)
	}

	for _, dep := range strings.Fields(string(out)) {
		if !strings.HasPrefix(dep, modulePath) {
			continue
		}
		if dep == modulePath+"/registry" || allowedInternalDeps[dep] {
			continue
		}
		t.Errorf("registry imports %s, which CDR-017 forbids.\n"+
			"The registry may import only the contract bindings. Depending on "+
			"another sei-load package ties it to the load generator.", dep)
	}
}
