package tools

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

func world(t *testing.T) *machinetest.World {
	w := machinetest.New(t, t.TempDir())
	w.Managers()
	return w
}

func get(w *machinetest.World, u needs.Unit) ([]Tool, error) {
	return For(context.Background(), w.Machine, w.Root, u)
}

// nothing fails when a failed tool left something.
func nothing(t *testing.T, w *machinetest.World, name string) {
	t.Helper()
	left, _ := filepath.Glob(filepath.Join(w.Data, "tools", name, "*"))
	hidden, _ := filepath.Glob(filepath.Join(w.Data, "tools", name, ".*"))
	part, _ := filepath.Glob(filepath.Join(w.Data, "state", "project", "fetch-*"))
	if all := append(append(left, hidden...), part...); len(all) > 0 {
		t.Errorf("left: %v", all)
	}
}

func TestNodeOfTheMachineThenTheNewestThatFits(t *testing.T) {
	for _, tc := range []struct {
		asked, version string
		fetched, note  bool
	}{
		{"", "24.11.0", false, false},
		{">=18", "24.11.0", false, false},
		{"v24", "24.11.0", false, false},
		{"lts/*", "24.11.0", false, false},
		{"lts/krypton", "24.11.0", false, false},
		{"node", "24.11.0", false, false},
		{"something else", "24.11.0", false, true},
		{"22", "22.22.1", true, false},
		{"v22.5.0", "22.5.0", true, false},
		{"lts/jod", "22.22.1", true, false},
		{">=25", "26.1.0", true, false},
		{"25.x", "25.2.0", true, false},
	} {
		t.Run(tc.asked, func(t *testing.T) {
			t.Parallel()
			w := world(t)
			u := needs.Unit{Language: needs.Node, Manager: needs.Npm, Asked: tc.asked}
			all, err := get(w, u)
			if err != nil {
				t.Fatal(err)
			}
			n := all[len(all)-1]
			if n.Version != tc.version || (n.State == machine.Made) != tc.fetched || (n.Bin != "") != tc.fetched || (n.Note != "") != tc.note {
				t.Fatalf("got %+v", n)
			}
			if tc.fetched {
				if !ready(filepath.Join(n.Bin, "npm")) {
					t.Error("npm is not there")
				}
				asked := len(w.Web.Asked())
				if all, err = get(w, u); err != nil || all[0].State != machine.There || all[0].Version != tc.version || len(w.Web.Asked()) != asked {
					t.Errorf("again: %+v %v", all, err)
				}
			}
		})
	}
	w := world(t)
	if _, err := get(w, needs.Unit{Language: needs.Node, Manager: needs.Npm, Asked: "99"}); err == nil || !strings.Contains(err.Error(), "Node 99") {
		t.Errorf("err %v", err)
	}
	nothing(t, w, "node")
}

func TestABadDownloadLeavesNothing(t *testing.T) {
	name := "node-v22.5.0-" + runtime.GOOS + "-" + nodeArch()
	at := nodeDist + "v22.5.0/" + name + ".tar.gz"
	archive := func(e ...machinetest.Entry) func(*machinetest.World) {
		return func(w *machinetest.World) {
			b, sum := machinetest.Tar(append([]machinetest.Entry{{Name: name + "/bin/node", Content: "x"}}, e...)...)
			w.Web.Page(at, b)
			w.Web.Page(nodeDist+"v22.5.0/SHASUMS256.txt", []byte(sum+"  "+name+".tar.gz\n"))
		}
	}
	for what, tc := range map[string]struct {
		break_ func(*machinetest.World)
		want   string
	}{
		"another file":  {func(w *machinetest.World) { w.Web.Page(at, []byte("something else")) }, "wrong checksum"},
		"no sum":        {func(w *machinetest.World) { w.Web.Page(nodeDist+"v22.5.0/SHASUMS256.txt", nil) }, "no checksum"},
		"not there":     {func(w *machinetest.World) { w.Web.Handle(at, http.NotFound) }, "nodejs.org answered 404"},
		"up":            {archive(machinetest.Entry{Name: name + "/../../x", Content: "x"}), "leaves its folder"},
		"absolute":      {archive(machinetest.Entry{Name: "/tmp/x", Content: "x"}), "leaves its folder"},
		"link out":      {archive(machinetest.Entry{Name: name + "/l", Link: "../x"}), "leaves its folder"},
		"link absolute": {archive(machinetest.Entry{Name: name + "/l", Link: "/etc"}), "leaves its folder"},
		"through a link": {archive(machinetest.Entry{Name: name + "/l", Link: "bin"},
			machinetest.Entry{Name: name + "/l/x", Content: "x"}), "leaves its folder"},
		"link by a name": {archive(machinetest.Entry{Name: name + "/l", Link: "bin/../../x"}), "leaves its folder"},
		"no room": {func(w *machinetest.World) {
			w.Machine.Free = func(string) (int64, int64, error) { return 11e9, 100e9, nil }
		}, "not enough room"},
		"no tar": {func(w *machinetest.World) { w.Program("tar", "cat > /dev/null; echo tar: broken; exit 2") }, "tar: broken"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := world(t)
			tc.break_(w)
			_, err := get(w, needs.Unit{Language: needs.Node, Manager: needs.Npm, Asked: "22.5.0"})
			if err == nil || !strings.Contains(machine.Words(err), tc.want) {
				t.Errorf("err %v", err)
			}
			nothing(t, w, "node")
		})
	}
}

type noNet struct{}

func (noNet) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial tcp: lookup nodejs.org: no such host")
}

func TestWithoutANetwork(t *testing.T) {
	w := world(t)
	w.Machine.HTTP = &http.Client{Transport: noNet{}}
	_, err := get(w, needs.Unit{Language: needs.Node, Manager: needs.Npm, Asked: "22"})
	if err == nil || err.Error() != "Node: nodejs.org cannot be reached: dial tcp: lookup nodejs.org: no such host" {
		t.Errorf("err %v", err)
	}
	nothing(t, w, "node")
}

func TestACutDownloadGoesOn(t *testing.T) {
	content := []byte(strings.Repeat("0123456789", 1000))
	sum := sha512.Sum512(content)
	good := managerSumOf(t, "sha512."+hex.EncodeToString(sum[:]))
	cut := func(rw http.ResponseWriter, b []byte) {
		rw.Header().Set("Content-Length", "10000")
		_, _ = rw.Write(b)
		rw.(http.Flusher).Flush()
		c, _, _ := rw.(http.Hijacker).Hijack()
		_ = c.Close()
	}
	for what, second := range map[string]func(w *machinetest.World, rw http.ResponseWriter, r *http.Request){
		"with a range": func(w *machinetest.World, rw http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "bytes=4000-" {
				t.Errorf("range %q", r.Header.Get("Range"))
			}
			http.ServeContent(rw, r, "", w.Machine.Now(), strings.NewReader(string(content)))
		},
		"without ranges": func(w *machinetest.World, rw http.ResponseWriter, r *http.Request) { _, _ = rw.Write(content) },
		"another file since": func(w *machinetest.World, rw http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "" {
				rw.Header().Set("Content-Range", "bytes 4000-9999/10000")
				rw.WriteHeader(http.StatusPartialContent)
				_, _ = rw.Write([]byte(strings.Repeat("x", 6000)))
				return
			}
			_, _ = rw.Write(content)
		},
		"a range is refused": func(w *machinetest.World, rw http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "" {
				rw.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			_, _ = rw.Write(content)
		},
	} {
		t.Run(what, func(t *testing.T) {
			w := world(t)
			calls := 0
			w.Web.Handle("https://x.test/a", func(rw http.ResponseWriter, r *http.Request) {
				if calls++; calls == 1 {
					cut(rw, content[:4000])
					return
				}
				second(w, rw, r)
			})
			f, err := fetch(context.Background(), w.Machine, "a", "https://x.test/a", good)
			if err != nil {
				t.Fatal(err)
			}
			b := make([]byte, len(content))
			if _, err := f.ReadAt(b, 0); err != nil || string(b) != string(content) {
				t.Errorf("content %v", err)
			}
			_ = f.Close()
		})
	}
	w := world(t)
	w.Web.Handle("https://x.test/a", func(rw http.ResponseWriter, r *http.Request) { cut(rw, content[:4000]) })
	if _, err := fetch(context.Background(), w.Machine, "a", "https://x.test/a", good); err == nil || !strings.Contains(err.Error(), "x.test was cut") {
		t.Errorf("err %v", err)
	}
	nothing(t, w, "a")
}

func managerSumOf(t *testing.T, text string) sum {
	s, err := managerSum(text)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTwoAtOnceFetchOnce(t *testing.T) {
	w := world(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if _, err := get(w, needs.Unit{Language: needs.Node, Manager: needs.Npm, Asked: "22.5.0"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := strings.Count(strings.Join(w.Web.Asked(), "\n"), ".tar.gz"); n != 1 {
		t.Errorf("fetched %d times", n)
	}
}

func TestManagers(t *testing.T) {
	hash := func(b []byte) string { s := sha512.Sum512(b); return "sha512." + hex.EncodeToString(s[:]) }
	for what, tc := range map[string]struct {
		u        needs.Unit
		lock     string
		pkg      string // in the registry, "" for the manager's name
		version  string
		hash     func(archive []byte, w *machinetest.World) string
		env, bad string
	}{
		"pnpm of packageManager": {u: needs.Unit{Manager: needs.Pnpm, ManagerVersion: "9.1.0"}, version: "9.1.0",
			hash: func(b []byte, _ *machinetest.World) string { return hash(b) }, env: "npm_config_store_dir="},
		"pnpm with a wrong hash": {u: needs.Unit{Manager: needs.Pnpm, ManagerVersion: "9.1.0"}, version: "9.1.0",
			hash: func(b []byte, _ *machinetest.World) string { return hash([]byte("x")) }, bad: "wrong checksum"},
		"pnpm with an odd hash": {u: needs.Unit{Manager: needs.Pnpm, ManagerVersion: "9.1.0"}, version: "9.1.0",
			hash: func(b []byte, _ *machinetest.World) string { return "md5.00" }, bad: "could not be read"},
		"pnpm 12": {u: needs.Unit{Manager: needs.Pnpm, ManagerVersion: "12.0.0"}, version: "12.0.0",
			hash: func(b []byte, _ *machinetest.World) string { return hash(b) }, env: "pnpm_config_store_dir="},
		"pnpm 12 with a wrong hash": {u: needs.Unit{Manager: needs.Pnpm, ManagerVersion: "12.0.0"}, version: "12.0.0",
			hash: func(b []byte, _ *machinetest.World) string { return hash([]byte("x")) }, bad: "wrong checksum"},
		"pnpm of a lock 9": {u: needs.Unit{Manager: needs.Pnpm}, lock: "lockfileVersion: '9.0'\n", version: machine.ProjectPnpm},
		"pnpm of a lock 6": {u: needs.Unit{Manager: needs.Pnpm}, lock: "lockfileVersion: '6.0'\n", version: machine.ProjectPnpmLock6},
		"pnpm of a lock 5": {u: needs.Unit{Manager: needs.Pnpm}, lock: "lockfileVersion: 5.4\n", version: machine.ProjectPnpmLock5},
		"pnpm of no lock":  {u: needs.Unit{Manager: needs.Pnpm}, version: machine.ProjectPnpm},
		"yarn of a lock 1": {u: needs.Unit{Manager: needs.Yarn}, lock: "# yarn lockfile v1\n", version: machine.ProjectYarnClassic, env: "YARN_CACHE_FOLDER="},
		"yarn of a later":  {u: needs.Unit{Manager: needs.Yarn}, lock: "# x\n\n__metadata:\n  version: 10\n", pkg: "@yarnpkg/cli-dist", version: machine.ProjectYarn, env: "YARN_GLOBAL_FOLDER="},
		"yarn of a lock 8": {u: needs.Unit{Manager: needs.Yarn}, lock: "# x\n\n__metadata:\n  version: 8\n", pkg: "@yarnpkg/cli-dist", version: machine.ProjectYarnLock8},
		"yarn of a lock 6": {u: needs.Unit{Manager: needs.Yarn}, lock: "# x\r\n\r\n__metadata:\r\n  version: 6\r\n", pkg: "@yarnpkg/cli-dist", version: machine.ProjectYarnLock6},
		"bun":              {u: needs.Unit{Manager: needs.Bun}, version: machine.ProjectBun, env: "BUN_INSTALL_CACHE_DIR="},
		"yarn 4 with a hash": {u: needs.Unit{Manager: needs.Yarn, ManagerVersion: "4.1.0"}, pkg: "@yarnpkg/cli-dist", version: "4.1.0",
			hash: func(_ []byte, w *machinetest.World) string { return hash([]byte(w.YarnFile())) }},
		"yarn 4 with a wrong hash": {u: needs.Unit{Manager: needs.Yarn, ManagerVersion: "4.1.0"}, pkg: "@yarnpkg/cli-dist", version: "4.1.0",
			hash: func(b []byte, _ *machinetest.World) string { return hash(b) }, bad: "wrong checksum"},
		"a range that the pin is in":            {u: needs.Unit{Manager: needs.Pnpm, ManagerAsked: ">=9"}, lock: "lockfileVersion: '9.0'\n", version: machine.ProjectPnpm},
		"a range that it is not in":             {u: needs.Unit{Manager: needs.Pnpm, ManagerAsked: "^9.0.0"}, lock: "lockfileVersion: '9.0'\n", version: "9.1.0"},
		"a yarn of a lock 1, whatever is asked": {u: needs.Unit{Manager: needs.Yarn, ManagerAsked: ">=3"}, lock: "# yarn lockfile v1\n", version: machine.ProjectYarnClassic},
		"a later yarn without a lock":           {u: needs.Unit{Manager: needs.Yarn, ManagerAsked: "^4"}, pkg: "@yarnpkg/cli-dist", version: "4.1.0"},
		"a path for a version":                  {u: needs.Unit{Manager: needs.Pnpm, ManagerVersion: "9.1.0-../../x"}, version: "9.1.0", bad: "not an exact one"},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := world(t)
			if tc.pkg == "" {
				tc.pkg = string(tc.u.Manager)
			}
			for _, other := range [][2]string{{"pnpm", "9.0.4"}, {"pnpm", "9.1.0-rc.1"}, {"pnpm", "12.0.0"}, {"yarn", "1.0.0"}, {"yarn", "4.0.0"}, {"@yarnpkg/cli-dist", "4.0.2"}} {
				w.Package(other[0], other[1])
			}
			archive := w.Package(tc.pkg, tc.version)
			tc.u.Language = needs.Node
			if tc.hash != nil {
				tc.u.ManagerHash = tc.hash(archive, w)
			}
			if tc.lock != "" {
				tc.u.Lock = "lock"
				w.File(filepath.Join(w.Root, "lock"), 0o644, tc.lock)
			}
			all, err := get(w, tc.u)
			if tc.bad != "" {
				if err == nil || !strings.Contains(err.Error(), tc.bad) {
					t.Errorf("err %v", err)
				}
				nothing(t, w, string(tc.u.Manager))
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			m := all[0]
			if len(all) != 2 || m.Version != tc.version || m.State != machine.Made || !ready(filepath.Join(m.Bin, string(tc.u.Manager))) {
				t.Errorf("got %+v", all)
			}
			if tc.env != "" && !strings.HasPrefix(strings.Join(m.Env, " "), tc.env+w.Data) {
				t.Errorf("env %v", m.Env)
			}
			if all, err = get(w, tc.u); err != nil || all[0].State != machine.There {
				t.Errorf("again %+v %v", all, err)
			}
		})
	}
}

func TestPython(t *testing.T) {
	for _, tc := range []struct {
		asked, version string
		note           bool
	}{
		{"", "3.13.5", false}, {">=3.10", "3.13.5", false}, {"3.13.4", "3.13.4", false}, {">=3.14,<4.0", "3.15.0", false}, {"3.12", "3.12.9", false}, {"3.12.1", "3.12.9", false}, {"pypy", "3.13.5", true},
	} {
		w := world(t)
		all, err := get(w, needs.Unit{Language: needs.Python, Manager: needs.Pip, Asked: tc.asked})
		if err != nil {
			t.Fatal(err)
		}
		if p := all[0]; p.Version != tc.version || p.State != machine.Made || (p.Note != "") != tc.note || !ready(filepath.Join(p.Bin, "python3")) {
			t.Errorf("%q: %+v", tc.asked, p)
		}
		if all, err = get(w, needs.Unit{Language: needs.Python, Manager: needs.Pip, Asked: tc.asked}); err != nil || all[0].State != machine.There {
			t.Errorf("%q again: %+v %v", tc.asked, all, err)
		}
	}
	// The one of the .venv, then the one of the Dockerfile, as far as the project allows them.
	for _, tc := range [][4]string{{"", "3.12", "", "3.12.9"}, {">=3.13", "3.12", "", "3.13.5"}, {"", "3.12", "3.15", "3.15.0"}, {"<3.14", "3.12", "3.15", "3.12.9"}, {"", "3.11", "", "3.13.5"}} {
		w := world(t)
		w.File(filepath.Join(w.Root, "api/.venv/pyvenv.cfg"), 0o644, "home = /x\nversion_info = "+tc[2]+".1\n")
		all, err := get(w, needs.Unit{Folder: "api", Language: needs.Python, Manager: needs.Pip, Asked: tc[0], Hint: tc[1]})
		if err != nil || all[0].Version != tc[3] {
			t.Errorf("%q: %+v %v", tc, all, err)
		}
	}
	// One that is there and fits comes before a newer one.
	w := world(t)
	for _, asked := range []string{"3.14", ">=3.14"} {
		all, err := get(w, needs.Unit{Language: needs.Python, Manager: needs.Pip, Asked: asked})
		if err != nil || all[0].Version != "3.14.2" {
			t.Errorf("%q: %+v %v", asked, all, err)
		}
	}
	w = world(t)
	if _, err := get(w, needs.Unit{Language: needs.Python, Manager: needs.Pip, Asked: "2.7"}); err == nil || err.Error() != "Python: uv has no Python 2.7 for this system" {
		t.Errorf("err %v", err)
	}
	if err := os.Remove(filepath.Join(w.Bin, "uv")); err != nil {
		t.Fatal(err)
	}
	if _, err := get(w, needs.Unit{Language: needs.Python, Manager: needs.Pip}); err == nil || !strings.Contains(err.Error(), "uv") {
		t.Errorf("err %v", err)
	}
}

func TestAnOlderPython(t *testing.T) {
	for asked, want := range map[string]string{"": "3.12.9 3.10.8", ">=3.9,<3.15": "3.12.9 3.10.8", "^3.11": "3.12.9", ">=3.13": "", "3.13.5": "", "~3.13.0 || 3.10.*": "3.10.8", "pypy": "3.12.9 3.10.8"} {
		w := world(t)
		u := needs.Unit{Language: needs.Python, Manager: needs.Poetry, Asked: asked}
		with, err := get(w, u)
		if err != nil || with[1].Version != "3.13.5" {
			t.Fatalf("%q: %+v %v", asked, with, err)
		}
		var got []string
		for with = Older(context.Background(), w.Machine, u, with); with != nil; with = Older(context.Background(), w.Machine, u, with) {
			if len(with) != 2 || with[0].Name != "poetry" || !ready(filepath.Join(with[1].Bin, "python3")) {
				t.Errorf("%q: %+v", asked, with)
			}
			got = append(got, with[1].Version)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %v", asked, got)
		}
	}
}

func TestPoetryOfTheLockFile(t *testing.T) {
	w := world(t)
	u := needs.Unit{Language: needs.Python, Manager: needs.Poetry, Lock: "poetry.lock"}
	if all, err := get(w, u); err != nil || all[0].Version != machine.ProjectPoetryLock1 {
		t.Fatalf("%+v %v", all, err)
	}
	u.ManagerVersion = "1.8.2" // needs read it
	all, err := get(w, u)
	if err != nil || len(all) != 2 || all[0].Version != "1.8.2" || !ready(filepath.Join(all[0].Bin, "poetry")) {
		t.Fatalf("%+v %v", all, err)
	}
	// One that a stop left half made is made again.
	if err := os.Remove(filepath.Join(w.Data, "tools", "poetry", "1.8.2", ".made")); err != nil {
		t.Fatal(err)
	}
	if all, err = get(w, u); err != nil || all[0].State != machine.Made {
		t.Fatalf("%+v %v", all, err)
	}
	// Its own `packaging` is one that an older Python of the project can read, unless this poetry wants a newer one.
	if calls := strings.Join(w.Calls(), "\n"); !strings.Contains(calls, "poetry==1.8.2 --with packaging<"+machine.ProjectPackaging) {
		t.Errorf("%s", calls)
	}
	u.ManagerVersion = "3.0.0"
	if all, err = get(w, u); err != nil || !ready(filepath.Join(all[0].Bin, "poetry")) {
		t.Errorf("%+v %v", all, err)
	}
}

func TestGo(t *testing.T) {
	w := world(t)
	u := needs.Unit{Language: needs.Go, Manager: needs.GoMod, Asked: "1.24.0"}
	all, err := get(w, u)
	if err != nil || all[0].Version != "1.27.5" || all[0].State != machine.Made || !strings.HasPrefix(all[0].Env[0], "GOMODCACHE="+w.Data) {
		t.Fatalf("%+v %v", all, err)
	}
	// A newer one Go fetches itself.
	w.File(filepath.Join(w.Dir, "toolchain"), 0o644, "go1.28.1\n")
	u.Asked = "1.28"
	if all, err = get(w, u); err != nil || all[0].Version != "1.28.1" || all[0].State != machine.There {
		t.Fatalf("%+v %v", all, err)
	}
}

// Only the new tool's disk is flushed: a Mac's sync flushes every volume there is, and nothing can end it while one does not answer.
func TestNoOtherDiskIsFlushed(t *testing.T) {
	w := world(t)
	w.Program("sync", "")
	w.File(filepath.Join(w.Data, "tools", "node", "22.22.1", "half"), 0o644, "x")
	if all, err := get(w, needs.Unit{Language: needs.Node, Manager: needs.Npm, Asked: "22"}); err != nil || all[0].State != machine.Made || w.Has("data/tools/node/22.22.1/half") {
		t.Fatalf("%+v %v", all, err)
	}
	var want []string
	if runtime.GOOS != "darwin" {
		want = []string{"sync -f " + filepath.Join(w.Data, "tools", "node", ".new-22.22.1")}
	}
	if got := slices.DeleteFunc(w.Calls(), func(call string) bool { return !strings.HasPrefix(call, "sync") }); !slices.Equal(got, want) {
		t.Errorf("flushed with %q, want %q", got, want)
	}
}

// A computer gets its own uv from the maker's release, and only with the sum that this program knows.
func TestUvOfAComputer(t *testing.T) {
	system := runtime.GOOS + "/" + runtime.GOARCH
	from := uvArchives[system]
	defer func() { uvArchives[system] = from }()
	w := machinetest.New(t, t.TempDir())
	w.Machine.Computer = &machine.Computer{}
	archive, sum := machinetest.Tar(machinetest.Entry{Name: "uv-x/uv", Content: w.Script("uv", "")}, machinetest.Entry{Name: "uv-x/uvx", Content: w.Script("uvx", "")})
	at := uvReleases + contract.ProjectUv + "/uv-" + from.target + ".tar.gz"
	w.Web.Page(at, archive)
	if _, err := Uv(context.Background(), w.Machine); !errors.Is(err, errWrongSum) || w.Has("data/tools/uv") {
		t.Fatalf("a wrong sum: %v", err)
	}
	uvArchives[system] = struct{ target, sum string }{from.target, sum}
	for range 2 {
		program, err := Uv(context.Background(), w.Machine)
		if err != nil || program != filepath.Join(UvFolder(w.Data), "uv") || !ready(program) {
			t.Fatalf("%q %v", program, err)
		}
	}
	if asked := w.Web.Asked(); len(asked) != 2 {
		t.Errorf("asked %q", asked)
	}
}

// A computer's managers keep their own stores.
func TestNoStoresOnAComputer(t *testing.T) {
	w := machinetest.New(t, t.TempDir())
	w.Managers()
	w.UvHere()
	w.Package("pnpm", machine.ProjectPnpm)
	w.Machine.Computer = &machine.Computer{}
	for _, u := range []needs.Unit{{Language: needs.Node, Manager: needs.Pnpm}, {Language: needs.Python, Manager: needs.Pip}, {Language: needs.Go, Manager: needs.GoMod}} {
		with, err := For(context.Background(), w.Machine, w.Root, u)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range with {
			for _, kv := range tool.Env {
				if strings.Contains(kv, "/cache") {
					t.Errorf("%s gets %s", tool.Name, kv)
				}
			}
		}
	}
}
