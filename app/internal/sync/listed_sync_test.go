package sync

import (
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The never-synced list on a device (state.md §10.3): a listed file and its copies stay home (D-560,
// D-561), an allowed one goes to laptops only, and one that synced before its name was on the list
// stays where it is (D-562).

// diskFiles are the files on d's disk with their texts.
func diskFiles(d *device) map[string]string {
	d.t.Helper()
	out := map[string]string{}
	if err := fs.WalkDir(os.DirFS(d.root), ".", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			out[p], _ = d.read(p)
		}
		return err
	}); err != nil {
		d.t.Fatal(err)
	}
	return out
}

// Every name on the list stays on the device that has it: as spelled, as a conflict copy, with a
// number, as an editor's backup that a .lunafoldignore brings back, and in capitals, whether the space
// folds case or only the disk. Their neighbours sync.
func TestListedNamesStayHome(t *testing.T) {
	last := func(name func(string) string) func(string) string {
		return func(p string) string { return joinPath(parentOf(p), name(baseOf(p))) }
	}
	forms := map[string]func(string) string{
		"plain":    func(p string) string { return p },
		"conflict": last(func(n string) string { return conflictName(n, "MacBook", time.UnixMilli(1_766_000_000_000), nil) }),
		"number":   last(func(n string) string { stem, ext := splitExt(n); return stem + " (1)" + ext }),
		"backup":   last(func(n string) string { return n + "~" }),
		"capitals": strings.ToUpper,
	}
	open := map[string]string{".lunafoldignore": "!*~\n", "main.go": "package main", ".codex/config.toml": "model = \"x\"\n",
		".env copy.example": "KEY=\n", "notes.md~": "an older note"}
	goesOn := regexp.MustCompile(`\b\*$`) // the star of id_rsa*, not that of .env.*
	stayHome := func(t *testing.T, kind contract.DeviceKind, diskFolds bool) {
		c := newCluster(t)
		var opts []deviceOption
		if diskFolds {
			c.base.SetCaseInsensitive(testNS, false)
			opts = append(opts, withCaseSensitiveSpace())
		}
		d := c.device("Owner", kind, opts...)
		d.setFoldFS(diskFolds)
		for p, text := range open {
			d.write(p, text)
		}
		var home []string
		for form, name := range forms {
			for _, pattern := range contract.NeverSyncedPatterns {
				p := strings.ReplaceAll(goesOn.ReplaceAllString(pattern, ""), "*", "x")
				p = form + "/" + name(strings.TrimSuffix(p, "/"))
				if strings.HasSuffix(pattern, "/") {
					p += "/login"
				}
				d.write(p, "secret of "+p)
				home = append(home, p)
			}
		}
		d.flush()
		if got := diskFiles(c.device("Mach", contract.DeviceMachine, opts...)); !maps.Equal(got, open) {
			t.Errorf("the machine has %q", slices.Sorted(maps.Keys(got)))
		}
		for _, p := range home {
			d.mustRead(p, "secret of "+p)
			neverUploaded(c, "secret of "+p)
		}
	}
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		t.Run(string(kind)+"/the space folds case", func(t *testing.T) { stayHome(t, kind, false) })
		t.Run(string(kind)+"/only the disk folds case", func(t *testing.T) { stayHome(t, kind, true) })
	}
}

// Two laptops change allowed files while they are apart. When both allow them, both versions end up on
// every laptop, each entry says that it is for laptops only, and a machine has none. A laptop that got
// the files without allowing them itself keeps its own versions.
func TestConflictCopyOfAnAllowedFile(t *testing.T) {
	names := []string{"my-app/.env", "my-app/.env.local", "my-app/credentials.json", "my-app/.npmrc", "my-app/deploy.key"}
	for _, both := range []bool{true, false} {
		t.Run(map[bool]string{true: "both allow it", false: "one allows it"}[both], func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, withOverrides(names...))
			var allow []deviceOption
			if both {
				allow = append(allow, withOverrides(names...))
			}
			b := c.device("Beta", contract.DeviceLaptop, allow...)
			a.write("my-app/main.go", "package main")
			for _, p := range names {
				a.write(p, "first "+p)
			}
			a.flush()
			b.apply()
			for _, p := range names {
				b.mustRead(p, "first "+p)
				a.write(p, "alpha "+p)
				b.write(p, "beta "+p)
			}
			for range 2 {
				a.flush()
				b.flush()
			}

			shared, own := []string{"package main"}, []string{"package main"}
			for _, p := range names {
				shared, own = append(shared, "alpha "+p), append(own, "beta "+p)
				if both {
					shared = append(shared, "beta "+p)
				}
			}
			if both {
				own = shared
			}
			for d, want := range map[*device][]string{a: shared, b: own, c.device("New", contract.DeviceLaptop): shared,
				c.device("Mach", contract.DeviceMachine): {"package main"}} {
				slices.Sort(want)
				if got := slices.Sorted(maps.Values(diskFiles(d))); !slices.Equal(got, want) {
					t.Errorf("%s has %q, want %q", d.name, got, want)
				}
			}
			for _, p := range c.remotePaths("my-app") {
				if e := c.mustEntry(p); e.Kind == contract.EntryFile && e.NeverSyncOverride != (p != "my-app/main.go") {
					t.Errorf("the router has %s with neverSyncOverride %v", p, e.NeverSyncOverride)
				}
			}
		})
	}
}

// A laptop that got an allowed file without allowing it itself deletes it like any other file, and takes
// the delete of the laptop that allows it: the entry's flag is its permission.
func TestDeleteOfAnAllowedFile(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withOverrides("my-app/.env", "my-app/deploy.key"))
	b := c.device("Beta", contract.DeviceLaptop)
	a.write("my-app/main.go", "package main")
	a.write("my-app/.env", "KEY=1")
	a.write("my-app/deploy.key", "KEY=2")
	a.flush()
	b.apply()
	b.mustRead("my-app/.env", "KEY=1")
	b.mustRead("my-app/deploy.key", "KEY=2")

	b.remove("my-app/.env")
	b.flush()
	a.apply()
	if a.exists("my-app/.env") {
		t.Error("the laptop that only got the file deleted it, and it is still on the one that allows it")
	}
	a.remove("my-app/deploy.key")
	a.flush()
	b.apply()
	if b.exists("my-app/deploy.key") {
		t.Error("the laptop that allows the file deleted it, and it is still on the one that only got it")
	}
	for _, p := range []string{"my-app/.env", "my-app/deploy.key"} {
		if _, ok := c.entry(p); ok {
			t.Errorf("the router still has %s", p)
		}
	}
}

// A permission is for the file it names, its conflict copies and what a program saves it through. An older
// version that the owner kept beside it, and the same file in a copy of the folder, which may be another
// project's, stay home.
func TestPermissionIsForOneFile(t *testing.T) {
	const conflict = " (conflict from MacBook 2026-12-21 101010)"
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withOverrides("my-app/.env", "my-app/secrets.json"))
	allowed := []string{"my-app/.env", "my-app/.env" + conflict, "my-app/.env" + conflict + conflict,
		"my-app/secrets.json", "my-app/secrets.json.tmp.41.0a1b2c"} // the last: a program saves the file through it (D-592)
	home := []string{"my-app/.env.old", "my-app/secrets.json.bak", "my-app/secrets (2).json", "my-app/.env copy", "my-app/.env" + conflict + ".bak", "my-app 2/.env", "my-app copy/.env" + conflict}
	for _, p := range append(slices.Clone(allowed), home...) {
		a.write(p, "secret of "+p)
	}
	a.flush()
	var got []string
	for _, p := range c.remotePaths("") {
		if e := c.mustEntry(p); e.Kind == contract.EntryFile {
			got = append(got, p)
			if !e.NeverSyncOverride {
				t.Errorf("%s was uploaded without neverSyncOverride", p)
			}
		}
	}
	if !slices.Equal(got, allowed) {
		t.Errorf("the router has %q, want %q", got, allowed)
	}
	for _, p := range home {
		neverUploaded(c, "secret of "+p)
	}
}

// fromBefore are logins that synced before their names were on the list, each in a project of its
// own: a listed file, files one and two folders deep in a listed folder, and copies, one of them named in another language.
var fromBefore = []string{"p1/.codex/auth.json", "p2/.config/gcloud/credentials.db", "p3/.azd/auth/msal/cache.bin", "p4/.codex copy/auth.json",
	"p5/.aws — копия/config", "p6/.env-local/values"}

// storeLogins gives each of them a version on the router. No commit writes such a name any more, so the
// folder above it takes its name there. A hub with signed changes took them from a computer whose list was shorter.
func storeLogins(c *cluster, text string) {
	c.t.Helper()
	if c.signs != nil {
		c.base.SetUnchecked(true)
		defer c.base.SetUnchecked(false)
	}
	for _, p := range fromBefore {
		project, rest, _ := strings.Cut(p, "/")
		folder, file, _ := strings.Cut(rest, "/")
		c.commitAs(c.web(), "Web", c.fileChange(project+"/new/"+file, text, contract.BaseAbsent()))
		c.commitAs(c.web(), "Web", contract.Move(project+"/new", project+"/"+folder, contract.BaseAny(), contract.BaseAny()))
	}
}

// updatedWith is a router with those logins, and a device that has them as it did before the list grew:
// on its disk and in its records. It is stopped, and its next start knows the longer list.
func updatedWith(t *testing.T, kind contract.DeviceKind) (*cluster, *device) {
	t.Helper()
	c := newCluster(t)
	open := []string{"notes.txt", "p1/main.go", "p2/main.go", "p3/main.go", "p4/main.go", "p5/main.go", "p6/main.go"}
	for _, p := range open {
		c.commitAs(c.web(), "Web", c.fileChange(p, "synced", contract.BaseAbsent()))
	}
	storeLogins(c, "the login")
	d := c.device("Dev", kind)
	if got := slices.Sorted(maps.Keys(diskFiles(d))); !slices.Equal(got, open) {
		t.Errorf("a device without the logins got %q", got)
	}
	d.stop()
	for _, p := range fromBefore {
		d.write(p, "the login")
	}
	root, err := openRoot(d.root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s, err := openStore(d.stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	recs, former, _, err := s.load(testNS)
	if err != nil {
		t.Fatal(err)
	}
	for p, r := range recs {
		if r.Local, err = root.lstat(p); err != nil || !r.observed() {
			t.Fatalf("no file for the record of %s: %v", p, err)
		}
	}
	if err := s.save(testNS, recs, former, nil); err != nil {
		t.Fatal(err)
	}
	return c, d
}

// After the update no device loses such a login, sends an edit or a delete of it, or takes the router's
// version of it, whatever happened while the device was away; and the owner can still delete it there.
func TestLoginFromBeforeTheListGrew(t *testing.T) { asThePage(t, testLoginFromBeforeTheListGrew) }

func testLoginFromBeforeTheListGrew(t *testing.T, _ string) {
	deletes := func(recursive bool, paths ...string) func(*cluster, *device) {
		return func(c *cluster, _ *device) {
			for _, p := range paths {
				c.commitAs(c.web(), "Web", contract.Delete(p, contract.BaseAny(), recursive))
			}
		}
	}
	removes := func(paths ...string) func(*cluster, *device) {
		return func(_ *cluster, d *device) {
			for _, p := range paths {
				d.remove(p)
			}
		}
	}
	projects := []string{"p1", "p2", "p3", "p4", "p5", "p6"}
	cases := []struct {
		meanwhile    string
		do           func(*cluster, *device)
		remote       string // the login on the router afterwards, "" for none
		onDisk, code bool   // the login on the disk; the project's other file, there and on the router
	}{
		{"nothing happened", func(*cluster, *device) {}, "the login", true, true},
		{"changed on the router", func(c *cluster, _ *device) { storeLogins(c, "another login") }, "another login", true, true},
		{"deleted on the router", deletes(false, fromBefore...), "", true, true},
		{"projects deleted on the router", deletes(true, projects...), "", true, false},
		{"deleted here", removes(fromBefore...), "the login", false, true},
		{"projects deleted here", removes(projects...), "the login", false, false},
	}
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, tc := range cases {
			t.Run(string(kind)+"/"+tc.meanwhile, func(t *testing.T) {
				c, d := updatedWith(t, kind)
				check := func(when, text string) {
					t.Helper()
					for _, p := range fromBefore {
						if got, ok := d.read(p); ok != tc.onDisk || ok && got != text {
							t.Errorf("%s: %s is on the disk: %v, with %q", when, p, ok, got)
						}
						if _, ok := c.entry(p); ok != (tc.remote != "") || ok && c.remoteContent(p) != tc.remote {
							t.Errorf("%s: %s is on the router: %v", when, p, ok)
						}
						if slices.Contains(d.st.committedPaths(), p) {
							t.Errorf("%s: the device sent a change of %s", when, p)
						}
					}
				}
				tc.do(c, d)
				// The first round knows the router's head, so it reads what changed there before it looks at the
				// disk, as a machine's always does.
				w, _ := d.router.Welcome()
				w.Heads = contract.SeqMap{testNS: c.base.Head(testNS)}
				d.router.SetWelcome(w)
				d.start()
				for range 2 {
					d.flush()
				}
				check("after the update", "the login")
				for _, p := range projects {
					if _, ok := c.entry(p + "/main.go"); ok != tc.code || d.exists(p+"/main.go") != tc.code {
						t.Errorf("%s/main.go is on the router: %v, on the disk: %v", p, ok, d.exists(p+"/main.go"))
					}
				}

				for _, p := range fromBefore {
					d.write(p, "a new login")
				}
				tc.onDisk = true
				d.flush()
				check("after a new sign-in", "a new login")
				neverUploaded(c, "a new login")

				if tc.remote != "" {
					deletes(false, fromBefore...)(c, d)
					tc.remote = ""
				}
				d.apply()
				d.flush()
				check("after the owner deleted it on the router", "a new login")
			})
		}
	}
}
