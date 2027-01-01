package sync

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (d *device) wantHome(folder string, want ...contract.HomeFiles) {
	d.t.Helper()
	if got := d.s.AtHome(testNS, folder); !reflect.DeepEqual(got, want) {
		d.t.Errorf("at home in %q: %+v\nwant %+v", folder, got, want)
	}
}

// What the rules keep here for good is named with its reason, each folder once, and goes from the list with the file or the rule.
func TestAtHomeNamesWhatNeverGoes(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/main.py", "1")
	a.write("shop/key.pem", "k")
	a.write("shop/api/.npmrc", "t")
	a.write("shop/api/credentials.json", "{}")
	a.write("shop/api/deep/tls.key", "k")
	a.write("shop/.aws/config", "x")
	a.write("shop/.env", "A=1") // its values travel sealed
	a.write("shop/node_modules/a/index.js", "x")
	a.write("shop/.git/hooks/pre-commit", "x")
	a.write("shop/.gitignore", "data/\n*.log\nmine.pem\n")
	a.write("shop/data/train.csv", "1")
	a.write("shop/run.log", "1")
	a.write("shop/mine.pem", "k")
	a.write("other/cert.key", "k")
	a.flush()
	private := contract.HomeFiles{Why: contract.HomePrivate, Count: 5, Files: []string{"shop/.aws/", "shop/key.pem", "shop/api/.npmrc"}}
	a.wantHome("shop", private, contract.HomeFiles{Why: contract.HomeIgnored, Count: 3, Files: []string{"shop/data/", "shop/mine.pem", "shop/run.log"}})
	a.wantHome("other", contract.HomeFiles{Why: contract.HomePrivate, Count: 1, Files: []string{"other/cert.key"}})

	a.remove("shop/.aws")
	a.remove("shop/api/.npmrc")
	a.write("shop/.gitignore", "api/\n")
	a.inSpace("shop/data/train.csv", "shop/run.log")
	a.wantHome("shop", contract.HomeFiles{Why: contract.HomePrivate, Count: 2, Files: []string{"shop/key.pem", "shop/mine.pem"}},
		contract.HomeFiles{Why: contract.HomeIgnored, Count: 1, Files: []string{"shop/api/"}})
}

// A link syncs, and what is behind one that leads out does not. One that leads nowhere here either misses nothing.
func TestAtHomeNamesLinksThatLeadOut(t *testing.T) {
	c := newCluster(t)
	a := c.device("Mac", contract.DeviceLaptop)
	a.write("shop/main.py", "1")
	a.write("lib/x.py", "1")
	outside := t.TempDir()
	for name, target := range map[string]string{"shop/inside": "../lib", "shop/whole": outside, "shop/broken": filepath.Join(outside, "nothing"),
		"shop/up": filepath.Join("..", "..")} {
		if err := os.Symlink(target, a.abs(name)); err != nil {
			t.Skip("this user may not make links: ", err)
		}
	}
	a.flush()
	if runtime.GOOS == "windows" { // there a link with a whole path does not go up itself (state.md §5.3)
		a.wantHome("shop", contract.HomeFiles{Why: contract.HomeLink, Count: 1, Files: []string{"shop/up"}},
			contract.HomeFiles{Why: contract.HomeElsewhere, Count: 2, Files: []string{"shop/broken", "shop/whole"}})
		return
	}
	a.wantHome("shop", contract.HomeFiles{Why: contract.HomeLink, Count: 2, Files: []string{"shop/up", "shop/whole"}})
	a.remove("shop/up")
	a.remove("shop/whole")
	a.flush()
	a.wantHome("shop")
}

func TestLeadsOut(t *testing.T) {
	for link, out := range map[string]bool{"a/b>../c": false, "a>../c": true, "a/b>../../c": true, "a>/etc/x": true, "a>b/../../c": true, "a>b/../c": false,
		`a>C:\data`: true, `a/b>..\c`: false, `a>..\c`: true, `a>\\nas\data`: true, "a>.": false, "a>..": true, "a>..b": false, "a>": false} {
		if p, target, _ := strings.Cut(link, ">"); leadsOut(p, target) != out {
			t.Errorf("%s: %v", link, !out)
		}
	}
}

// A junction, a disk in a folder or a file of a cloud program on a Windows PC.
func TestAtHomeNamesWhatIsElsewhere(t *testing.T) {
	var away atomic.Bool
	old := statEntry
	statEntry = func(fd dirHandle, name string) (localStat, error) {
		st, err := old(fd, name)
		if away.Load() && st.Kind != kindNone && slices.Contains([]string{"cloud.txt", "skipped"}, name) {
			st.Kind = kindReparse
		}
		return st, err
	}
	t.Cleanup(func() { statEntry = old })
	away.Store(true)
	c := newCluster(t)
	a := c.device("PC", contract.DeviceLaptop)
	a.write("shop/cloud.txt", "c")
	a.write("shop/skipped", "c")
	a.write("shop/.gitignore", "skipped\n")
	a.flush()
	a.wantHome("shop", contract.HomeFiles{Why: contract.HomeElsewhere, Count: 1, Files: []string{"shop/cloud.txt"}},
		contract.HomeFiles{Why: contract.HomeIgnored, Count: 1, Files: []string{"shop/skipped"}})
	away.Store(false)
	a.rescan()
	a.wantHome("shop", contract.HomeFiles{Why: contract.HomeIgnored, Count: 1, Files: []string{"shop/skipped"}})
}

// Each new environment file is told of once, wherever it lies, and none of them syncs.
func TestANewEnvironmentFileIsToldOf(t *testing.T) {
	c := newCluster(t)
	var told atomic.Int64
	a := c.device("Mac", contract.DeviceLaptop, func(cfg *deviceConfig) { cfg.envFile = func() { told.Add(1) } })
	says := func(what string, want bool) {
		t.Helper()
		a.flush()
		if got := told.Swap(0) > 0; got != want {
			t.Errorf("%s: told %v, want %v", what, got, want)
		}
	}
	a.write("shop/main.py", "1")
	a.write("shop/.env.example", "A=")
	says("no environment file", false)
	a.write("shop/api/.env", "A=1")
	says("the first one of a folder", true)
	a.write("shop/main.py", "2")
	says("another file", false)
	a.write("tools/deep/.env.local", "A=1")
	a.write(".gitignore", ".env.local\n")
	says("one that git ignores", true)
	a.write("tools/deep/.env.local", "A=2")
	says("an edit, which its own look sees", false)
	a.remove("shop/api/.env")
	says("one that went", false)
	a.write("shop/api/.env", "A=1")
	says("and came again", true)
	a.wantHome("")
}
