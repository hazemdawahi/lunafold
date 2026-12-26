package installed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// project is a folder with files, each written after the one before it.
type project struct {
	t    *testing.T
	dir  string
	next time.Time
}

func newProject(t *testing.T) *project {
	return &project{t, t.TempDir(), time.Now().Add(-time.Hour).Truncate(time.Second)}
}

func (p *project) write(name, text string) {
	p.t.Helper()
	at := filepath.Join(p.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
	p.next = p.next.Add(time.Second)
	if err := os.Chtimes(at, p.next, p.next); err != nil {
		p.t.Fatal(err)
	}
}

// look gives the entries of the units that have a proof, by their lock file.
func (p *project) look(uv string) map[string]contract.InstalledLock {
	p.t.Helper()
	root, err := os.OpenRoot(p.dir)
	if err != nil {
		p.t.Fatal(err)
	}
	defer root.Close()
	n, err := needs.Look(context.Background(), root, nil)
	if err != nil {
		p.t.Fatal(err)
	}
	all := map[string]contract.InstalledLock{}
	for _, u := range n.Units {
		if l, ok := Look(context.Background(), root, u, uv); ok {
			all[l.Lock] = l
		}
	}
	return all
}

const (
	npmLock = `{"name":"shop","lockfileVersion":3,"packages":{"":{"name":"shop","dependencies":{"a":"1"}},
"node_modules/a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz","integrity":"sha512-a"},
"node_modules/b":{"version":"2.0.0","resolved":"https://registry.npmjs.org/b/-/b-2.0.0.tgz","integrity":"sha512-b","dev":true},
"node_modules/other-system":{"version":"1.0.0","resolved":"https://registry.npmjs.org/o/-/o-1.0.0.tgz","integrity":"sha512-o","optional":true}}}`
	npmA       = `"node_modules/a":{"version":"1.0.0","resolved":"https://registry.npmjs.org/a/-/a-1.0.0.tgz","integrity":"sha512-a"}`
	npmB       = `"node_modules/b":{"version":"2.0.0","resolved":"https://registry.npmjs.org/b/-/b-2.0.0.tgz","integrity":"sha512-b","dev":true}`
	pnpmLock   = "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      a:\n        specifier: ^1\n        version: 1.0.0\n"
	pnpmAll    = "hoistPattern:\n  - '*'\nincluded:\n  dependencies: true\n  devDependencies: true\n  optionalDependencies: true\nlayoutVersion: 5\n"
	yarnLock   = "# yarn lockfile v1\n\n\n\"@s/a@^1\", \"@s/a@^1.2\":\n  version \"1.2.0\"\n  resolved \"https://registry.yarnpkg.com/@s/a/-/a-1.2.0.tgz#aaa\"\n  integrity sha512-a\n  dependencies:\n    b \"^2\"\n\nb@^2:\n  version \"2.0.0\"\n  resolved \"https://registry.yarnpkg.com/b/-/b-2.0.0.tgz#bbb\"\n\n\"c@file:../c\":\n  version \"0.0.0\"\n"
	yarnRecord = `{"systemParams":"darwin-arm64-127","flags":[%s],"lockfileEntries":{"@s/a@^1":"https://registry.yarnpkg.com/@s/a/-/a-1.2.0.tgz#aaa","@s/a@^1.2":"https://registry.yarnpkg.com/@s/a/-/a-1.2.0.tgz#aaa","b@^2":"https://registry.yarnpkg.com/b/-/b-2.0.0.tgz#%s","c@file:../c":""},"files":[]}`
	aPackage   = `{"name":"shop","dependencies":{"a":"1"}}`
)

// sharp is a package with a part for one system, which needs another package; "" for the record of an install that left the
// two out.
func sharp(system string) string {
	const one = `"node_modules/sharp":{"version":"1.0.0","integrity":"sha512-s","optionalDependencies":{"sharp-x":"1"}}`
	if system == "" {
		return one
	}
	return one + `,"node_modules/sharp-x":{"version":"1.0.0","optional":true,"os":["` + system + `"],"dependencies":{"deep":"1"}},"node_modules/deep":{"version":"1.0.0","optional":true}`
}

var mine, other = map[string]string{"windows": "win32"}[runtime.GOOS], "aix"

func init() {
	if mine == "" {
		mine = runtime.GOOS
	}
}

// failing is a package with an optional one, which has an install script or not; "" for the record that lacks it.
func failing(script string) string {
	const one = `"node_modules/watch":{"version":"1.0.0","integrity":"sha512-w","optionalDependencies":{"events":"1"}}`
	if script == "" {
		return one
	}
	return one + `,"node_modules/events":{"version":"1.0.0","integrity":"sha512-e","optional":true,"hasInstallScript":` + script + `,"os":["` + mine + `"]}`
}

func hidden(packages ...string) string {
	return `{"name":"shop","lockfileVersion":3,"packages":{` + strings.Join(packages, ",") + `}}`
}

func TestAWholeInstallProvesItsLockFile(t *testing.T) {
	type step func(p *project)
	npm := func(record string) step {
		return func(p *project) {
			p.write("package.json", aPackage)
			p.write("package-lock.json", npmLock)
			p.write("node_modules/a/index.js", strings.Repeat("x", 1_500_000))
			p.write("node_modules/.package-lock.json", record)
		}
	}
	pnpm := func(copied, modules string) step {
		return func(p *project) {
			p.write("package.json", aPackage)
			p.write("pnpm-lock.yaml", pnpmLock)
			p.write("node_modules/.pnpm/lock.yaml", copied)
			p.write("node_modules/.modules.yaml", modules)
		}
	}
	yarn := func(flags, sum string) step {
		return func(p *project) {
			p.write("package.json", aPackage)
			p.write("node_modules/.yarn-integrity", fmt.Sprintf(yarnRecord, flags, sum))
			p.write("yarn.lock", yarnLock) // yarn writes it after its record
		}
	}
	then := func(all ...step) step {
		return func(p *project) {
			for _, one := range all {
				one(p)
			}
		}
	}
	file := func(name, text string) step { return func(p *project) { p.write(name, text) } }
	later := func(p *project) { p.next = p.next.Add(10 * time.Minute) }
	locks := func(more string) step {
		return file("package-lock.json", strings.Replace(npmLock, `"node_modules/a"`, more+`,"node_modules/a"`, 1))
	}
	record := func(packages ...string) step { return file("node_modules/.package-lock.json", hidden(packages...)) }
	for name, c := range map[string]struct {
		make step
		lock string // proven, "" for none
	}{
		"npm":                                       {npm(hidden(npmA, npmB)), "package-lock.json"},
		"npm, its lock file with CRLF":              {then(npm(hidden(npmA, npmB)), file("package-lock.json", strings.ReplaceAll(npmLock, "\n", "\r\n"))), "package-lock.json"},
		"npm without dev packages":                  {npm(hidden(npmA)), ""},
		"npm, one left out for another system":      {then(npm(hidden(npmA, npmB, sharp(""))), file("package-lock.json", strings.Replace(npmLock, `"node_modules/a"`, sharp(other)+`,"node_modules/a"`, 1))), "package-lock.json"},
		"npm, one left out that is for this system": {then(npm(hidden(npmA, npmB, sharp(""))), file("package-lock.json", strings.Replace(npmLock, `"node_modules/a"`, sharp(mine)+`,"node_modules/a"`, 1))), ""},
		"npm, one whose own install failed":         {then(npm(""), locks(failing("true")), record(npmA, npmB, failing(""))), "package-lock.json"},
		"npm, the same without an install script":   {then(npm(""), locks(failing("false")), record(npmA, npmB, failing(""))), ""},
		"npm, one that came into the lock later":    {then(npm(""), record(npmA, npmB, failing("")), locks(failing("true"))), ""},
		"npm, one that an install did not look at":  {then(npm(""), locks(failing("true")), later, record(npmA, npmB, failing(""))), ""},
		"npm, one that another wants beside it":     {then(npm(hidden(npmA, npmB)), file("package-lock.json", strings.Replace(strings.Replace(npmLock, `"integrity":"sha512-a"`, `"integrity":"sha512-a","peerDependencies":{"x":"1"}`, 1), `"node_modules/b"`, `"node_modules/x":{"version":"1.0.0","optional":true},"node_modules/b"`, 1))), ""},
		"npm, a dev package that says optional":     {then(npm(hidden(npmA, npmB)), file("package-lock.json", strings.Replace(strings.Replace(npmLock, `{"a":"1"}`, `{"a":"1"},"devDependencies":{"x":"1"}`, 1), `"node_modules/b"`, `"node_modules/x":{"version":"1.0.0","optional":true},"node_modules/b"`, 1))), ""},
		"npm, one more by hand":                     {npm(hidden(npmA, npmB, `"node_modules/c":{"version":"1.0.0"}`)), ""},
		"npm, another version":                      {npm(hidden(strings.Replace(npmA, "1.0.0\"", "1.0.1\"", 1), npmB)), ""},
		"npm, another sum":                          {npm(hidden(strings.Replace(npmA, "sha512-a", "sha512-z", 1), npmB)), ""},
		"npm, another address":                      {npm(hidden(strings.Replace(npmA, "registry.npmjs.org", "evil.example", 1), npmB)), ""},
		"npm, a torn record":                        {npm(`{"packages":{`), ""},
		"npm, a lock file of version 1":             {then(npm(hidden()), file("package-lock.json", `{"lockfileVersion":1,"dependencies":{"a":{"version":"1.0.0"}}}`)), ""},
		"npm, then pnpm":                            {then(npm(hidden(npmA, npmB)), file("node_modules/.modules.yaml", pnpmAll)), ""},
		"npm after pnpm":                            {then(file("node_modules/.modules.yaml", pnpmAll), npm(hidden(npmA, npmB))), "package-lock.json"},
		"packages of pnpm, asked for npm":           {then(npm(hidden(npmA, npmB)), func(p *project) { _ = os.Remove(filepath.Join(p.dir, "node_modules/.package-lock.json")) }, file("node_modules/.modules.yaml", pnpmAll)), ""},
		"no packages":                               {then(file("package.json", aPackage), file("package-lock.json", npmLock)), ""},
		"pnpm":                                      {pnpm(pnpmLock, pnpmAll), "pnpm-lock.yaml"},
		"pnpm, its record in JSON":                  {pnpm(pnpmLock, `{"hoistPattern":["*"],"included":{"dependencies":true,"devDependencies":true,"optionalDependencies":true},"x":{"dependencies":false}}`), "pnpm-lock.yaml"},
		"pnpm --prod":                               {pnpm(pnpmLock, strings.Replace(pnpmAll, "devDependencies: true", "devDependencies: false", 1)), ""},
		"pnpm, another lock file":                   {pnpm(pnpmLock+"#", pnpmAll), ""},
		"pnpm, a record without a word":             {pnpm(pnpmLock, "layoutVersion: 5\n"), ""},
		"yarn":                                      {yarn("", "bbb"), "yarn.lock"},
		"yarn --production":                         {yarn(`"production"`, "bbb"), ""},
		"yarn, another sum":                         {yarn("", "zzz"), ""},
		"yarn, one more in the lock file":           {then(yarn("", "bbb"), file("yarn.lock", yarnLock+"\nd@^1:\n  version \"1.0.0\"\n  resolved \"https://registry.yarnpkg.com/d#d\"\n")), ""},
		"yarn 4": {then(file("package.json", aPackage), file("yarn.lock", "__metadata:\n  version: 8\n"), file(".yarnrc.yml", "nodeLinker: node-modules\n"),
			file("node_modules/.yarn-state.yml", "__metadata:\n  version: 1\n")), ""},
		"Bun": {then(file("package.json", aPackage), file("bun.lock", `{"lockfileVersion":1}`), file("node_modules/a/index.js", "x")), ""},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			c.make(p)
			got := p.look("")
			if l, ok := got[c.lock]; len(got) > 1 || ok != (c.lock != "") || !ok && len(got) > 0 {
				t.Fatalf("proven: %v, want %q", got, c.lock)
			} else if ok {
				l.SpaceID = contract.NewID(contract.IDPrefixSpace, time.Now())
				if b, _ := os.ReadFile(filepath.Join(p.dir, c.lock)); l.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) || !l.Valid() {
					t.Errorf("the entry %+v has not the form of a list, or not the sum of its lock file", l)
				}
			}
		})
	}
}

func TestTheEntryHasItsFields(t *testing.T) {
	p := newProject(t)
	p.write("package.json", `{ "scripts": {"test": "x"}, "dependencies": {"a": "1"}, "name": "shop" }`)
	p.write(".npmrc", "save-exact=true\n")
	p.write("package-lock.json", npmLock)
	p.write("node_modules/a/index.js", strings.Repeat("x", 1_500_000))
	p.write("node_modules/.package-lock.json", hidden(npmA, npmB))
	at := p.next
	first := p.look("")["package-lock.json"]
	if first.Manager != contract.LockNpm || first.At != at.UnixMilli() || first.Bytes != 2_000_000 || first.Runtime != "" || first.Seq != 0 || first.System != runtime.GOOS+"/"+runtime.GOARCH {
		t.Errorf("entry %+v", first)
	}
	p.write("package.json", `{"name":"shop","dependencies":{"a":"1"},"scripts":{"test":"another"}}`)
	if l := p.look("")["package-lock.json"]; l.Reads != first.Reads {
		t.Error("a script that no install runs is another digest")
	}
	p.write("package.json", `{"name":"shop","dependencies":{"a":"1"},"scripts":{"postinstall":"node x.js"}}`)
	if l := p.look("")["package-lock.json"]; l.Reads == first.Reads || l.SHA256 != first.SHA256 {
		t.Error("a script that an install runs is the same digest, or the lock file another one")
	}
}

// The digest is the one of §11.2, line by line, wherever the unit lies.
func TestDigestIsTheSameWhereverTheUnitLies(t *testing.T) {
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	want := sum(".nvmrc -\npackage.json " + sum(string(needs.Installs("package.json", []byte(aPackage)))) + "\n")
	for _, folder := range []string{"", "apps/web/"} {
		p := newProject(t)
		p.write(folder+"package.json", aPackage)
		p.write(folder+".npmrc", "x=1\n")
		p.write(folder+"package-lock.json", npmLock)
		root, err := os.OpenRoot(p.dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		u := needs.Unit{Folder: strings.TrimSuffix(folder, "/"), Manager: needs.Npm, Lock: folder + "package-lock.json",
			Reads: []string{folder + "package.json", folder + "package-lock.json", folder + ".nvmrc", folder + ".npmrc"}}
		sha, reads, err := Digest(root, u)
		if err != nil || sha != sum(npmLock) || reads != want {
			t.Errorf("in %q: %s, %s, %v; want %s", folder, sha, reads, err, want)
		}
	}
}

func TestAWorkspaceCountsAllItsPackages(t *testing.T) {
	p := newProject(t)
	big := strings.Repeat("x", 1_000_000)
	p.write("package.json", `{"name":"shop","workspaces":["packages/*"]}`)
	p.write("package-lock.json", `{"packages":{"":{}}}`)
	p.write("packages/a/package.json", `{"name":"a"}`)
	p.write("packages/a/node_modules/x/index.js", big)
	p.write("packages/a/node_modules/x/node_modules/y/index.js", big)
	p.write("examples/b/node_modules/x/index.js", big) // no package of the workspace
	p.write("node_modules/x/index.js", big)
	p.write("node_modules/.package-lock.json", hidden())
	if l := p.look("")["package-lock.json"]; l.Bytes != 4_000_000 { // the three, and the small record
		t.Errorf("%d bytes, want 4000000", l.Bytes)
	}
}

func TestSevenLockFilesInOneRepository(t *testing.T) {
	p := newProject(t)
	for i := range 7 {
		folder := fmt.Sprintf("part%d/", i)
		p.write(folder+"package.json", aPackage)
		p.write(folder+"package-lock.json", npmLock)
		if i != 3 {
			p.write(folder+"node_modules/.package-lock.json", hidden(npmA, npmB))
		}
	}
	if got := p.look(""); len(got) != 6 || got["part6/package-lock.json"].SHA256 == "" || got["part3/package-lock.json"].SHA256 != "" {
		t.Errorf("proven: %v, want six of the seven", got)
	}
}

func TestALinkOutOfTheProjectIsNoProof(t *testing.T) {
	other := newProject(t)
	other.write("a/index.js", "x")
	other.write(".package-lock.json", hidden(npmA, npmB))
	link := func(p *project, to, name string) {
		if err := os.Symlink(to, filepath.Join(p.dir, name)); err != nil {
			t.Skip("no links here: ", err)
		}
	}
	p := newProject(t)
	p.write("package.json", aPackage)
	p.write("package-lock.json", npmLock)
	link(p, other.dir, "node_modules")
	if got := p.look(""); len(got) != 0 {
		t.Errorf("the packages of another folder prove %v", got)
	}
	p = newProject(t)
	other.write("package-lock.json", npmLock)
	p.write("package.json", aPackage)
	p.write("node_modules/.package-lock.json", hidden(npmA, npmB))
	link(p, filepath.Join(other.dir, "package-lock.json"), "package-lock.json")
	if got := p.look(""); len(got) != 0 {
		t.Errorf("a lock file outside of the project is proven: %v", got)
	}
}

func TestUvIsAsked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	t.Setenv("HOME", t.TempDir())
	bin := t.TempDir()
	// It has all archives of the lock file, unless a file more is there.
	uv := func(exit int) string {
		at := filepath.Join(bin, fmt.Sprint("uv", exit))
		if err := os.WriteFile(at, fmt.Appendf(nil, `#!/bin/sh
echo "$PATH $UV_PROJECT_ENVIRONMENT $*" >> '%s/asked'
case "$*" in *--dry-run*) echo "Would create project environment at: x" >&2; [ -f '%[1]s/more' ] && echo "Would download 1 package" >&2; echo "Would install 1 package" >&2 ;; esac
exit %d
`, bin, exit), 0o755); err != nil {
			t.Fatal(err)
		}
		return at
	}
	p := newProject(t)
	p.write("pyproject.toml", "[project]\nname = \"x\"\nversion = \"1\"\n")
	const of = "version = 1\n[[package]]\nname = \"a\"\nversion = \"1.0\"\nsource = { registry = \"%s\" }\n"
	p.write("uv.lock", fmt.Sprintf(of, "https://pypi.org/simple"))
	p.write(".venv/pyvenv.cfg", "home = /x\nimplementation = CPython\nversion_info = 3.12.14\n")
	p.write(".venv/lib/python3.12/site-packages/a-1.0.dist-info/METADATA", "x")
	l, ok := p.look(uv(0))["uv.lock"]
	if !ok || l.Manager != contract.LockUv || l.Runtime != "3.12.14" || l.At < time.Now().Add(-time.Minute).UnixMilli() {
		t.Fatalf("entry %+v, %v", l, ok)
	}
	asked, _ := os.ReadFile(filepath.Join(bin, "asked"))
	const all = " --frozen --offline --no-install-local --no-python-downloads --no-config "
	want := "/var/empty  sync --directory " + p.dir + all + "--check --inexact\n" +
		"/var/empty " + p.dir + "/.venv/lunafold-none sync --directory " + p.dir + all + "--dry-run --python " + p.dir + "/.venv/bin/python\n"
	if string(asked) != want {
		t.Errorf("uv was asked %q, want %q", asked, want)
	}
	p.write("uv.lock", fmt.Sprintf(of, "https://packages.example/simple"))
	p.write(".venv/lib/python3.12/site-packages/a-1.1.dist-info/METADATA", "x") // the packages are younger again
	_ = os.Remove(filepath.Join(bin, "asked"))
	_, ok = p.look(uv(0))["uv.lock"]
	if asked, _ := os.ReadFile(filepath.Join(bin, "asked")); !ok || !strings.HasSuffix(string(asked), " --index=https://packages.example/simple\n") {
		t.Errorf("a registry of the lock file: proven %v, uv was asked %q", ok, asked)
	}
	p.write("../"+filepath.Base(bin)+"/more", "")
	if got := p.look(uv(0)); len(got) != 0 {
		t.Errorf("uv's store has not all archives, and %v is proven", got)
	}
	if got := p.look(uv(1)); len(got) != 0 {
		t.Errorf("uv says no, and %v is proven", got)
	}
	if got := p.look(""); len(got) != 0 {
		t.Errorf("without uv %v is proven", got)
	}
	if err := os.Remove(filepath.Join(bin, "more")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // a later time on this disk
	p.write("uv.lock", fmt.Sprintf(of, "https://pypi.org/simple"))
	if got := p.look(uv(0)); len(got) != 0 {
		t.Errorf("a lock file that came after the packages is proven: %v", got)
	}
}

func TestStands(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	type step func(p *project)
	file := func(name, text string) step { return func(p *project) { p.write(name, text) } }
	npm := []step{file("package.json", aPackage), file("package-lock.json", npmLock)}
	record := file("node_modules/.package-lock.json", hidden(npmA, npmB))
	link := func(p *project) {
		if err := os.Symlink("x", filepath.Join(p.dir, "node_modules")); err != nil {
			t.Skip("no links here: ", err)
		}
	}
	later := func(*project) { time.Sleep(20 * time.Millisecond) } // on this disk: Linux counts it in steps of some milliseconds
	for what, tc := range map[string]struct {
		steps []step
		want  State
	}{
		"nothing":                       {nil, None},
		"only what a tool keeps":        {[]step{file("node_modules/.cache/x", "x")}, None},
		"a link":                        {[]step{link}, Link},
		"an install that broke off":     {[]step{file("node_modules/a/index.js", "x")}, Half},
		"whole":                         {[]step{file("node_modules/a/index.js", "x"), record}, Good},
		"another manager's":             {[]step{file("node_modules/a/index.js", "x"), file("node_modules/.modules.yaml", "x")}, Good},
		"the same lock file came again": {[]step{file("node_modules/a/index.js", "x"), record, later, file("package-lock.json", npmLock)}, Good},
		"another lock file came":        {[]step{file("node_modules/a/index.js", "x"), record, later, file("package-lock.json", strings.Replace(npmLock, "a-1.0.0", "a-1.0.1", 1))}, Old},
		"one whose own install failed": {[]step{file("node_modules/a/index.js", "x"), file("node_modules/.package-lock.json", hidden(npmA, npmB, failing(""))),
			later, file("package-lock.json", strings.Replace(npmLock, `"node_modules/a"`, failing("true")+`,"node_modules/a"`, 1))}, Good},
		"an older one of another record": {[]step{file("node_modules/a/index.js", "x"), file("node_modules/.package-lock.json", hidden(npmA))}, Good},
	} {
		p := newProject(t)
		for _, one := range append(slices.Clone(npm), tc.steps...) {
			one(p)
		}
		root, err := os.OpenRoot(p.dir)
		if err != nil {
			t.Fatal(err)
		}
		u := needs.Unit{Language: needs.Node, Manager: needs.Npm, Lock: "package-lock.json", Reads: []string{"package.json", "package-lock.json"}}
		if got := Stands(context.Background(), root, u, ""); got != tc.want {
			t.Errorf("%s: %s, want %s", what, got, tc.want)
		}
		if ended := Ended(root, u); (ended == 0) != (what == "nothing") {
			t.Errorf("%s: it ended at %d", what, ended)
		}
		root.Close()
	}
}

func TestScriptsThatTheOwnerSwitchedOff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, tc := range []struct {
		user, project, modules string
		m                      needs.Manager
		want                   bool
	}{
		{"", "", "", needs.Npm, false},
		{"ignore-scripts=true\n", "", "", needs.Npm, true},
		{"x=1\r\n ignore-scripts\r\n", "", "", needs.Npm, true},
		{"ignore-scripts=true\n", "ignore-scripts = false\n", "", needs.Npm, false},
		{"", "ignore-scripts = true", "", needs.Npm, true},
		{"#ignore-scripts=true\n", "", "", needs.Npm, false},
		{"", "", "pendingBuilds: []\n", needs.Pnpm, false},
		{"", "", "pendingBuilds:\n  - esb@1.0.0\nregistries: {}\n", needs.Pnpm, true},
		{"", "", `{"pendingBuilds":["esb@1.0.0"]}`, needs.Pnpm, true},
	} {
		p := newProject(t)
		if err := os.WriteFile(filepath.Join(home, ".npmrc"), []byte(tc.user), 0o600); err != nil {
			t.Fatal(err)
		}
		p.write(".npmrc", tc.project)
		p.write("node_modules/.modules.yaml", tc.modules)
		root, err := os.OpenRoot(p.dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := (unit{Unit: needs.Unit{Manager: tc.m}, project: root}).noScripts(); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
		root.Close()
	}
}
