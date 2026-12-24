package agentlist

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Every byte that npm brings has a hash (agent-profiles.md §11.2, D-730): the lockfile of an agent holds the package of the
// list with its integrity, and each other package has one too or lies inside the archive of a package that has.
func TestLockfiles(t *testing.T) {
	files, err := locks.ReadDir("locks")
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, f := range files {
		kind := strings.TrimSuffix(f.Name(), ".json")
		raw, err := Lockfile(kind)
		if err != nil {
			t.Fatal(err)
		}
		total += len(raw)
		var lock struct {
			LockfileVersion int
			Packages        map[string]struct {
				Version, Resolved, Integrity string
				InBundle, Link               bool
				Dependencies                 map[string]string
			}
		}
		if err := json.Unmarshal(raw, &lock); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		a, ok := contract.ListedAgentOf(kind)
		if !ok || a.Npm == nil {
			t.Errorf("%s has a lockfile and no npm package in the list", kind)
			continue
		}
		if own := lock.Packages["node_modules/"+a.Npm.Package]; lock.LockfileVersion != 3 || own.Version != a.Version || own.Integrity != a.Npm.Integrity {
			t.Errorf("%s: the lockfile has version %s of %s, the list %s", kind, own.Version, a.Npm.Package, a.Version)
		}
		if root := lock.Packages[""].Dependencies; len(root) != 1 || root[a.Npm.Package] != a.Version {
			t.Errorf("%s: the lockfile is for %v", kind, root)
		}
		for name, p := range lock.Packages {
			if name != "" && !p.InBundle && (p.Link || !strings.HasPrefix(p.Integrity, "sha512-") || !strings.HasPrefix(p.Resolved, "https://registry.npmjs.org/")) {
				t.Errorf("%s: %s comes from %q with the hash %q", kind, name, p.Resolved, p.Integrity)
			}
		}
	}
	if total > 3<<20 {
		t.Errorf("the lockfiles are %d bytes together: pack them", total)
	}
	for _, a := range contract.AgentList() {
		if _, err := Lockfile(a.Kind); a.Npm != nil && err != nil {
			t.Errorf("%s has no lockfile", a.Kind)
		}
	}
}

// tools/agents/merge.mjs counts only a result that says that it passed.
func TestResultSaysPassed(t *testing.T) {
	raw, err := json.Marshal(Results{System: "linux-arm64", Agents: []Result{{Kind: "acme", Version: "1.0.0", Job: true}, {Kind: "acme", Error: "start: no"}}})
	want := `{"system":"linux-arm64","day":"","agents":[{"kind":"acme","version":"1.0.0","job":true,"passed":true},{"kind":"acme","version":"","error":"start: no","passed":false}]}`
	if err != nil || string(raw) != want {
		t.Errorf("%s, %v", raw, err)
	}
}
