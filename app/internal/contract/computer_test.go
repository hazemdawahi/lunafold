package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The writer of a computer's list and its reader use the forms in Go, everybody else those of the schema: they are the same.
func TestFormsOfAComputersList(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(contractsDir, "schema", "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	type rule struct {
		Pattern  string          `json:"pattern"`
		Enum     json.RawMessage `json:"enum"`
		MaxItems int             `json:"maxItems"`
	}
	var schema struct {
		Defs map[string]struct {
			rule
			Properties map[string]rule `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	list := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	in := func(def, name string) rule { return schema.Defs[def].Properties[name] }
	plain := func(r rule) string {
		var all []string
		_ = json.Unmarshal(r.Enum, &all)
		return list(all)
	}
	for _, c := range []struct{ what, schema, own string }{
		{"a formula's name", in("HomebrewPackage", "name").Pattern, homebrewNameRe.String()},
		{"a formula's version", in("HomebrewPackage", "version").Pattern, toolVersionRe.String()},
		{"a tap", schema.Defs["HomebrewTap"].Pattern, homebrewTapRe.String()},
		{"a runtime's version", schema.Defs["RuntimeVersion"].Pattern, runtimeVersionRe.String()},
		{"the runtimes", plain(in("Runtime", "name")), list(listedRuntimes)},
		{"their managers", plain(in("Runtime", "manager")), list(listedManagers)},
		{"the managers with a proof", plain(in("InstalledLock", "manager")), list(listedLockManager)},
		{"the most runtimes", list(in("ToolingManifest", "runtimes").MaxItems), list(ComputerListNamesMax)},
		{"the most formulae", list(in("HomebrewList", "formulae").MaxItems), list(ComputerListNamesMax)},
		{"the most casks", list(in("HomebrewList", "casks").MaxItems), list(ComputerListNamesMax)},
		{"the most taps", list(in("HomebrewList", "taps").MaxItems), list(ComputerListNamesMax)},
		{"the most lock files", list(in("ToolingManifest", "installed").MaxItems), list(ComputerRecordsMax)},
		{"the most databases", list(in("ToolingManifest", "databases").MaxItems), list(ComputerRecordsMax)},
		{"the kinds of a database", plain(in("ListedDatabase", "kind")), list(listedDatabases)},
		{"a service", in("ListedDatabase", "service").Pattern, listedServiceRe.String()},
		{"the most Compose files", list(in("ListedDatabase", "files").MaxItems), list(DatabaseFilesMax)},
	} {
		if c.schema != c.own {
			t.Errorf("%s: the schema has %s, Go %s", c.what, c.schema, c.own)
		}
	}
}

// A list of another computer can hold anything: what could be read as an option, a command or another folder goes.
func TestCleanLeavesOutWhatHasNotTheForm(t *testing.T) {
	good := InstalledLock{SpaceID: "spc_01m4ct3ve8hmpcbsmmqz5y9jyz", Lock: "shop/package-lock.json", Manager: LockNpm,
		SHA256: "9f29a3f22aff771cb5695eb5e3f77e359177e6d09ea0278b0aa3928ec6b63fb1", Reads: "07fdb9ee2c47f75a690aa112499a47795d16f4d4c6003e1fb039d129a7f75f45"}
	with := func(change func(*InstalledLock)) InstalledLock { l := good; change(&l); return l }
	m := ToolingManifest{
		Homebrew: &HomebrewList{
			Formulae: []HomebrewPackage{{Name: "git", Version: "2.54.0"}, {Name: "--HEAD", Version: "1"}, {Name: "a b", Version: "1"},
				{Name: "x;rm", Version: "1"}, {Name: "evil/tap/x", Version: "1"}, {Name: "jq", Version: "1.8\n"}, {Name: "tf", Version: "1", Tap: "../x"}},
			Casks: []HomebrewPackage{},
			Taps:  []string{"hashicorp/tap", "https://example.com/x", "-a/b"},
		},
		Runtimes: []Runtime{{Name: "node", Version: "22.22.1", Manager: RuntimeNvm}, {Name: "perl", Version: "5.1", Manager: RuntimeNvm},
			{Name: "node", Version: "$(id)", Manager: RuntimeNvm}},
		Installed: []InstalledLock{good, with(func(l *InstalledLock) { l.Lock = "../package-lock.json" }), with(func(l *InstalledLock) { l.Lock = "/etc/x" }),
			with(func(l *InstalledLock) { l.Manager = "bun" }), with(func(l *InstalledLock) { l.SHA256 = "ab" }), with(func(l *InstalledLock) { l.Seq = -1 })},
	}
	m.Clean()
	if h := m.Homebrew; len(h.Formulae) != 1 || h.Formulae[0].Name != "git" || h.Casks == nil || len(h.Taps) != 1 {
		t.Errorf("Homebrew's list after Clean: %+v", h)
	}
	if len(m.Runtimes) != 1 || len(m.Installed) != 1 || m.Installed[0] != good {
		t.Errorf("after Clean: runtimes %+v, installed %+v", m.Runtimes, m.Installed)
	}

	ran := ListedDatabase{SpaceID: good.SpaceID, Files: []string{"shop/compose.yaml"}, Service: "db", Kind: DatabasePostgres, At: 1}
	supabase := ListedDatabase{SpaceID: good.SpaceID, Files: []string{"site/supabase/config.toml"}, Kind: DatabaseSupabase, At: 1}
	but := func(change func(*ListedDatabase)) ListedDatabase { l := ran; change(&l); return l }
	d := ToolingManifest{Databases: []ListedDatabase{
		but(func(l *ListedDatabase) { l.Service = "--build" }), but(func(l *ListedDatabase) { l.Service = "" }),
		but(func(l *ListedDatabase) { l.Files = nil }), but(func(l *ListedDatabase) { l.Files = []string{"../compose.yaml"} }),
		but(func(l *ListedDatabase) { l.Files = []string{"a", "b", "c", "d", "e"} }), but(func(l *ListedDatabase) { l.Kind = "oracle" }),
		but(func(l *ListedDatabase) { l.Kind = DatabaseSupabase }), but(func(l *ListedDatabase) { l.SpaceID = "x" }), ran, supabase}}
	if d.Clean(); len(d.Databases) != 2 || d.Databases[0].Service != "db" || d.Databases[1].Kind != DatabaseSupabase {
		t.Errorf("databases after Clean: %+v", d.Databases)
	}

	many := ToolingManifest{Installed: make([]InstalledLock, ComputerRecordsMax+5)}
	for i := range many.Installed {
		many.Installed[i] = good
	}
	if many.Clean(); len(many.Installed) != ComputerRecordsMax {
		t.Errorf("%d records stay, the most is %d", len(many.Installed), ComputerRecordsMax)
	}
	var none ToolingManifest
	if none.Clean(); none.Homebrew != nil || none.Runtimes != nil || none.Installed != nil {
		t.Errorf("a computer without any of it: %+v", none)
	}
}
