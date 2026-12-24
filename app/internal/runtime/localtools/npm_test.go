//go:build !windows

package localtools

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestInstall(t *testing.T) {
	w := newWorld(t)
	ran := filepath.Join(w.dir, "ran")
	p := simple("hello")
	p.own["scripts"] = map[string]any{"preinstall": "touch " + ran, "install": "touch " + ran, "postinstall": "touch " + ran}
	w.reg.add("@acme/hello@1.2.3", p)
	w.reg.add("tsx@4.0.0", simple("tsx"))
	w.env = append(w.env, "ANTHROPIC_API_KEY=sk-ant-1", "LUNAFOLD_ROUTER=x", "NPM_TOKEN=y", "GITHUB_TOKEN=z", "MY_OWN=1",
		"npm_config_//registry.npmjs.org/:_authToken=q", "npm_config_cache="+w.dir+"/cache", "HTTPS_PROXY=http://127.0.0.1:1")
	var mem Memory
	got := w.pass(&mem, t0, tools("@acme/hello@1.2.3", "tsx@4.0.0"))
	if got["@acme/hello"].Step.Kind != Done || got["tsx"].Step.Kind != Done {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("an install script ran")
	}
	if _, err := os.Stat(filepath.Join(w.prefix, "bin", "hello")); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(filepath.Join(w.folder(), lockName)); err == nil {
		t.Error("the lock's file is left")
	}
	calls := w.installs()
	if len(calls) != 2 {
		t.Fatalf("%q", calls)
	}
	f := strings.Fields(calls[0])
	before, err := time.Parse(time.RFC3339, strings.TrimPrefix(f[6], "--before="))
	if err != nil || time.Since(before) < 24*time.Hour || time.Since(before) > 25*time.Hour {
		t.Errorf("%s: %v", f[6], err)
	}
	options := " --ignore-scripts --git=/usr/bin/false --script-shell=/usr/bin/false --registry=" + w.reg.URL + "/ " + f[6] +
		" --no-update-notifier @acme/hello@1.2.3"
	all := w.calls()
	at := slices.Index(all, "install -g"+options)
	if at < 1 || !strings.HasPrefix(all[at-1], "install --package-lock-only ") || !strings.HasSuffix(all[at-1], options) {
		t.Errorf("got %q", all)
	}
	var env []string
	data, _ := os.ReadFile(filepath.Join(w.prefix, "env.json"))
	w.must(json.Unmarshal(data, &env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains([]string{"PATH", "HOME", "npm_config_cache", "HTTPS_PROXY", "PWD", "SHLVL", "_", "OLDPWD", "__CF_USER_TEXT_ENCODING"}, name) {
			t.Errorf("npm got %s", name)
		}
	}
	// The next pass has nothing to do.
	if again := w.pass(&mem, t0, tools("@acme/hello@1.2.3", "tsx@4.0.0")); len(again) != 0 || len(w.installs()) != 2 {
		t.Errorf("%+v", again)
	}
}

func TestFind(t *testing.T) {
	t.Run("no npm", func(t *testing.T) {
		if _, err := Find(context.Background(), []string{"PATH=" + t.TempDir()}); !errors.Is(err, ErrNoNpm) {
			t.Error(err)
		}
	})
	t.Run("root", func(t *testing.T) {
		w := newWorld(t)
		n := w.find()
		geteuid = func() int { return 0 }
		defer func() { geteuid = func() int { return 501 } }()
		before := len(w.calls())
		if _, err := Find(context.Background(), w.env); !errors.Is(err, ErrRoot) {
			t.Error(err)
		}
		if r := n.Run(context.Background(), step("tsx@4.0.0"), io.Discard); r.Step.Kind != Cannot {
			t.Errorf("%+v", r)
		}
		if len(w.calls()) != before {
			t.Error("npm ran as root")
		}
	})
	t.Run("a folder that others may write", func(t *testing.T) {
		w := newWorld(t)
		open := filepath.Join(w.dir, "open")
		w.write(filepath.Join(open, "npm"), "#!/bin/sh\ntouch "+w.dir+"/stolen\n")
		w.must(os.Chmod(open, 0o777))
		link := filepath.Join(w.dir, "link")
		w.must(os.Symlink(open, link))
		project := filepath.Join(w.dir, "project", "node_modules", ".bin")
		w.write(filepath.Join(project, "npm"), "#!/bin/sh\ntouch "+w.dir+"/stolen\n")
		w.env[0] = "PATH=" + strings.Join([]string{open, link, project, ".", ""}, ":") + ":" + strings.TrimPrefix(w.env[0], "PATH=")
		n := w.find()
		if n.Path != filepath.Join(w.folder(), "npm", "bin", "npm-cli.js") {
			t.Error(n.Path)
		}
		if strings.Contains(n.Env[0], "open") || strings.Contains(n.Env[0], ".bin") {
			t.Error(n.Env[0])
		}
		if _, err := os.Stat(filepath.Join(w.dir, "stolen")); err == nil {
			t.Error("a program of others ran")
		}
	})
	t.Run("a folder in one that others may write", func(t *testing.T) {
		w := newWorld(t)
		for name, mode := range map[string]os.FileMode{"open": 0o777, "sticky": 0o777 | os.ModeSticky, "group": 0o775} {
			dir := filepath.Join(w.dir, name, "a", "bin")
			w.must(os.MkdirAll(dir, 0o755))
			w.must(os.Chmod(filepath.Join(w.dir, name), mode))
			link := filepath.Join(w.dir, "to-"+name)
			w.must(os.Symlink(dir, link))
			back := filepath.Join(w.dir, name, "back") // others can turn it when the folder that it stands in is theirs
			w.must(os.Symlink(filepath.Join(w.prefix, "bin"), back))
			for _, dir := range []string{dir, link, back} {
				if safeFolder(dir) != (name != "open") {
					t.Errorf("%s: %v", dir, safeFolder(dir))
				}
			}
		}
	})
	t.Run("two Node versions", func(t *testing.T) {
		w := newWorld(t)
		w.write(filepath.Join(w.folder(), "tsx", "package.json"), `{"name":"tsx","version":"4.0.0"}`)
		w.must(os.Symlink(w.dir, filepath.Join(w.folder(), "linked")))
		var mem Memory
		first := w.find()
		mem.See(first)
		if len(first.List.Tools) != 3 || !mem.Had["tsx"] || !mem.Had["linked"] {
			t.Errorf("%+v", first.List)
		}
		other := filepath.Join(w.dir, "node25")
		w.addNpm(other)
		w.env[0] = "PATH=" + filepath.Join(other, "bin") + ":" + strings.TrimPrefix(w.env[0], "PATH=")
		n := w.find()
		mem.See(n)
		if n.Folder != filepath.Join(other, "lib", "node_modules") {
			t.Error(n.Folder)
		}
		if s := Plan(n.List, []List{tools("tsx@4.0.0")}, mem, t0); len(s) != 1 || s[0].Kind != Install {
			t.Errorf("%+v", s)
		}
	})
}

func TestAge(t *testing.T) {
	defer func() { now = time.Now }()
	clock := t0
	now = func() time.Time { return clock }
	day := t0.Add(time.Minute - 24*time.Hour).Format(time.RFC3339)
	for _, c := range []struct {
		name    string
		set     map[string]any
		want    string
		refuses bool // this npm refuses --before
	}{
		{name: "nothing set", set: nil, want: "--before=" + day},
		{name: "a stricter date", set: map[string]any{"before": "2026-01-02T00:00:00.000Z"}, want: "--before=2026-01-02T00:00:00Z"},
		{name: "a looser date", set: map[string]any{"before": "2027-01-02T00:00:00.000Z"}, want: "--before=" + day},
		{name: "more days", set: map[string]any{"npm-version": "11.10.0", "min-release-age": 7}, want: "--min-release-age=7"},
		{name: "fewer days", set: map[string]any{"npm-version": "12.2.3", "min-release-age": 0.5}, want: "--min-release-age=1"},
		{name: "an npm that does not know the days", set: map[string]any{"npm-version": "10.9.4", "min-release-age": "7"}, want: "--before=" + day},
		{name: "both, the days stricter", set: map[string]any{"npm-version": "12.2.3", "min-release-age": 7, "before": "2026-11-30T00:00:00.000Z"}, want: "--min-release-age=7"},
		{name: "both, the date stricter", set: map[string]any{"npm-version": "12.2.3", "min-release-age": 7, "before": "2026-01-02T00:00:00.000Z"}, want: "--before=2026-01-02T00:00:00Z"},
		{name: "a date that npm made from the days", set: map[string]any{"npm-version": "11.10.0", "before": t0.Add(-72*time.Hour - time.Second)}, want: "--min-release-age=3", refuses: true},
		{name: "the days and a date that npm made from them", set: map[string]any{"npm-version": "11.14.0", "min-release-age": 3, "before": t0.Add(time.Second - 72*time.Hour)}, want: "--min-release-age=3", refuses: true},
		{name: "a date of the owner in the same npm", set: map[string]any{"npm-version": "11.10.0", "before": "2026-01-02T00:00:00.000Z"}, want: "--before=2026-01-02T00:00:00Z"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.setPlan(plan{Settings: c.set})
			if c.refuses {
				w.write(filepath.Join(w.prefix, "refuses-before"), "")
			}
			clock = t0
			n := w.find()
			clock = t0.Add(time.Minute) // npm answered, and the checks took their time
			if got := n.age(); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	with := func(p pkg, more map[string]any) pkg {
		p.record = more
		return p
	}
	// raw is a package whose own file has these keys, and whose record says that it adds tsx.
	raw := func(keys string) *pkg {
		p := simple("tsx")
		p.files["package.json"] = `{"name":"tsx","version":"4.0.0",` + keys + `}`
		return &p
	}
	profiles := contract.AgentProfiles()
	agent := profiles[len(profiles)-1].Find.Commands[0]
	here := system(runtime.GOOS)
	for _, c := range []struct {
		name  string
		tool  string
		p     *pkg
		set   map[string]any
		first func(http.ResponseWriter, *http.Request) bool
		kind  Kind
		why   string
		quiet bool // the registry is not asked
	}{
		{name: "good", p: ptr(simple("tsx")), kind: Install},
		{name: "one command by its name", p: &pkg{own: map[string]any{"bin": "./cli.js"}, files: map[string]string{"cli.js": ""}, record: map[string]any{"bin": map[string]any{"tsx": "cli.js"}}}, kind: Install},
		{name: "a name that npm unpublished", kind: Cannot, why: "does not have"},
		{name: "a scope of a company", tool: "@acme/x@1.0.0", set: map[string]any{"@acme:registry": "https://npm.acme.test/"}, kind: Cannot, why: "takes @acme from another registry", quiet: true},
		{name: "another registry for all", set: map[string]any{"registry": "https://npm.acme.test/"}, kind: Cannot, why: "another registry", quiet: true},
		{name: "a scope that names npm's own", tool: "@acme/x@1.0.0", p: ptr(simple("x")), set: map[string]any{"@acme:registry": "https://registry.npmjs.org"}, kind: Install},
		{name: "another system", p: ptr(with(simple("tsx"), map[string]any{"os": []string{"plan9"}})), kind: Cannot, why: "not made for"},
		{name: "not this system", p: ptr(with(simple("tsx"), map[string]any{"os": []string{"!" + here}})), kind: Cannot, why: "not made for"},
		{name: "another processor", p: ptr(with(simple("tsx"), map[string]any{"cpu": "mips"})), kind: Cannot, why: "not made for"},
		{name: "hides a command", p: ptr(with(simple("git"), map[string]any{"bin": map[string]any{"tsx": "cli.js"}})), kind: Cannot, why: "differ"},
		{name: "hides a script", p: ptr(with(pkg{own: map[string]any{"scripts": map[string]any{"postinstall": "x"}}}, map[string]any{"scripts": map[string]any{}})), kind: Cannot, why: "differ"},
		{name: "a binding.gyp is no secret", p: &pkg{files: map[string]string{"binding.gyp": "{}"}, record: map[string]any{"scripts": map[string]any{"install": "node-gyp rebuild"}}}, kind: Install},
		{name: "other files", p: ptr(with(simple("tsx"), map[string]any{"dist": map[string]any{"integrity": "sha512-AAAA", "tarball": "REG/files/tsx@4.0.0.tgz"}})), kind: Cannot, why: "differ"},
		{name: "no checksum", p: ptr(with(simple("tsx"), map[string]any{"dist": map[string]any{"tarball": "REG/files/tsx@4.0.0.tgz"}})), kind: Cannot, why: "differ"},
		{name: "files from elsewhere", p: ptr(with(simple("tsx"), map[string]any{"dist": map[string]any{"integrity": "sha512-AAAA", "tarball": "http://127.0.0.1:1/x.tgz"}})), kind: Cannot, why: "differ"},
		{name: "two package.json", p: &pkg{files: map[string]string{"Package.json": "{}"}}, kind: Cannot, why: "differ"},
		{name: "a command of the list", p: ptr(simple("Docker")), kind: Held, why: "named Docker"},
		{name: "a command of a folder", p: &pkg{own: map[string]any{"directories": map[string]any{"bin": "./b"}}, files: map[string]string{"b/sudo": ""}}, kind: Held, why: "named sudo"},
		{name: "a command by a path", p: ptr(simple("../../x/ssh")), kind: Held, why: "named ssh"},
		{name: "a command that is here", p: ptr(simple("mine")), kind: Held, why: "named mine, which this computer has already"},
		{name: "a command of another tool", p: ptr(simple("npm-link")), kind: Held, why: "has already"},
		{name: "a command of an agent", p: ptr(simple(agent)), kind: Held, why: "named " + agent},
		{name: "commands in a list", p: &pkg{own: map[string]any{"bin": []string{"./x/git"}}, files: map[string]string{"x/git": ""}}, kind: Held, why: "named git"},
		{name: "a word that is no key of npm", p: raw(`"bin":{"git":"cli.js"},"Bin":{"tsx":"cli.js"}`), kind: Cannot, why: "differ"},
		{name: "a key that is there twice", p: raw(`"bin":{"tsx":"cli.js"},"bin":{"git":"cli.js"}`), kind: Cannot, why: "differ"},
		{name: "a command that is no word", p: &pkg{own: map[string]any{"bin": map[string]any{"tsx": []string{"git"}}}}, kind: Cannot, why: "clearly"},
		{name: "commands that are a number", p: &pkg{own: map[string]any{"bin": 5}}, kind: Cannot, why: "clearly"},
		{name: "a company's scope for all", set: map[string]any{"scope": "@acme", "@acme:registry": "https://npm.acme.test/"}, kind: Cannot, why: "its tools from another registry", quiet: true},
		{name: "a scope without a registry", p: ptr(simple("tsx")), set: map[string]any{"scope": "acme"}, kind: Install},
		{name: "429", first: status(429), kind: Wait, why: noAnswer},
		{name: "503", first: status(503), kind: Wait, why: noAnswer},
		{name: "a login page", first: func(w http.ResponseWriter, r *http.Request) bool {
			_, _ = io.WriteString(w, "<html>Sign in</html>")
			return true
		}, kind: Wait, why: noAnswer},
		{name: "sent to a login page", first: func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/login" {
				t.Error("it followed")
			}
			http.Redirect(w, r, "/login", http.StatusFound)
			return true
		}, kind: Wait, why: noAnswer},
		{name: "the network goes in the middle", p: ptr(simple("tsx")), first: func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, ".tgz") {
				return false
			}
			w.Header().Set("Content-Length", "100000")
			_, _ = w.Write([]byte{0x1f, 0x8b, 8, 0})
			return true
		}, kind: Wait, why: noAnswer},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.setPlan(plan{Settings: c.set})
			w.write(filepath.Join(w.dir, "own", "mine"), "")
			w.must(os.Chmod(filepath.Join(w.dir, "own"), 0o777)) // a folder that npm does not get counts too
			w.must(os.Symlink("nowhere", filepath.Join(w.prefix, "bin", "npm-link")))
			w.env[0] += ":" + filepath.Join(w.dir, "own")
			tool := c.tool
			if tool == "" {
				tool = "tsx@4.0.0"
			}
			if c.p != nil {
				if dist, ok := c.p.record["dist"].(map[string]any); ok {
					dist["tarball"] = strings.Replace(dist["tarball"].(string), "REG", w.reg.URL, 1)
				}
				w.reg.add(tool, *c.p)
			}
			w.reg.first = c.first
			s := w.find().Check(context.Background(), step(tool))
			if s.Kind != c.kind || !strings.Contains(s.Why, c.why) || (c.why == "") != (s.Why == "") {
				t.Errorf("got %+v", s)
			}
			if asked := len(w.reg.asked) > 0; asked == c.quiet {
				t.Errorf("asked: %q", w.reg.asked)
			}
			if len(w.installs()) != 0 {
				t.Error("it installed")
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

func status(code int) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(code)
		return true
	}
}

func TestCheckStopped(t *testing.T) {
	w := newWorld(t)
	n := w.find()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if s := n.Check(ctx, step("tsx@4.0.0")); s.Kind != Install {
		t.Errorf("%+v", s)
	}
	if r := n.Run(ctx, step("tsx@4.0.0"), io.Discard); r.Step.Kind != Install || len(w.installs()) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestProxy(t *testing.T) {
	w := newWorld(t)
	w.reg.add("tsx@4.0.0", simple("tsx"))
	var seen []string
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.String())
		w.reg.ServeHTTP(rw, r)
	}))
	defer proxy.Close()
	for _, how := range []string{"environment", "settings"} {
		seen = nil
		env := w.env
		if how == "environment" {
			w.env = append(slices.Clone(env), "HTTP_PROXY="+proxy.URL)
		} else {
			w.setPlan(plan{Settings: map[string]any{"proxy": proxy.URL}})
		}
		n := w.find()
		n.Registry = "http://registry.test/"
		if _, err := n.record(context.Background(), step("tsx@4.0.0").Tool); err != nil || !slices.Equal(seen, []string{"http://registry.test/tsx/4.0.0"}) {
			t.Errorf("%s: %v %q", how, err, seen)
		}
		w.env = env
	}
}

// npm runs the scripts of a dependency from git and links its commands, whatever the options say. So such a tool does not come.
func TestOnlyFromTheRegistry(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	for from, kind := range map[string]Kind{
		"2.0.0":                                 Done,
		"bundled":                               Done,
		"git+ssh://git@github.com/x/y.git#0123": Cannot,
		"https://codeload.github.com/x/y/tar.gz/01":         Cannot,
		"bundled https://codeload.github.com/x/y/tar.gz/01": Cannot,
		"file:../y": Cannot,
	} {
		w := newWorld(t)
		p := simple("tsx")
		p.own["dependencies"] = map[string]any{"y": from}
		w.reg.add("tsx@4.0.0", p)
		n := w.find()
		s := n.Run(context.Background(), n.Check(context.Background(), step("tsx@4.0.0")), io.Discard).Step
		if s.Kind != kind || (kind == Cannot) != (s.Why == elsewhere && !s.At.IsZero()) || (kind == Cannot) != (len(w.installs()) == 0) {
			t.Errorf("%s: %+v, %q", from, s, w.installs())
		}
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "lunafold-npm-*")); len(left) != 0 {
		t.Errorf("left: %q", left)
	}
	for _, c := range []struct {
		do  plan
		why string
	}{
		{plan{Do: "EGIT", Say: "npm error command /usr/bin/false --no-replace-objects ls-remote ssh://git@github.com/x/y.git"}, elsewhere},
		{plan{Do: "old"}, "does not say"},
	} {
		w := newWorld(t)
		w.reg.add("tsx@4.0.0", simple("tsx"))
		w.setPlan(c.do)
		s := w.find().Run(context.Background(), step("tsx@4.0.0"), io.Discard).Step
		if s.Kind != Cannot || !strings.Contains(s.Why, c.why) || len(w.installs()) != 0 {
			t.Errorf("%+v: %+v", c.do, s)
		}
	}
}

func TestRunFails(t *testing.T) {
	day := 24 * time.Hour
	for _, c := range []struct {
		code string
		kind Kind
		why  string
		at   time.Duration // 0: Note says when
	}{
		{"ETARGET", Wait, "too new", day},
		{"E404", Cannot, "does not have", day},
		{"EBADPLATFORM", Cannot, "not made for", day},
		{"EBADENGINE", Cannot, "Node.js", day},
		{"EEXIST", Held, "has already", day},
		{"EALLOWGIT", Cannot, elsewhere, day},
		{"ENOSPC", Wait, "disk is full", 0},
		{"E503", Wait, noAnswer, 0},
		{"ENOTFOUND", Wait, noAnswer, 0},
		{"EINTEGRITY", Wait, "(EINTEGRITY)", 0},
	} {
		w := newWorld(t)
		w.setPlan(plan{Do: c.code})
		s := w.find().Run(context.Background(), step("tsx@4.0.0"), io.Discard).Step
		if s.Kind != c.kind || !strings.Contains(s.Why, c.why) || (c.at == 0) != s.At.IsZero() {
			t.Errorf("%s: %+v", c.code, s)
		}
		if c.at != 0 && time.Until(s.At).Round(time.Hour) != c.at {
			t.Errorf("%s: at %v", c.code, s.At)
		}
	}
	t.Run("too new", func(t *testing.T) {
		w := newWorld(t)
		p := simple("tsx")
		p.young = true
		w.reg.add("tsx@4.0.0", p)
		var mem Memory
		if r := w.pass(&mem, time.Now(), tools("tsx@4.0.0")); r["tsx"].Step.Kind != Wait || mem.Tries["tsx"].Failed != 0 {
			t.Errorf("%+v %+v", r, mem)
		}
	})
	t.Run("a name that is an option", func(t *testing.T) {
		w := newWorld(t)
		n := w.find()
		for _, name := range []string{"--force", "../x", "@a/../../x"} {
			s := Step{Tool: Tool{Name: name, Version: "1.0.0", Source: SourcePublic}, Kind: Install}
			if r := n.Run(context.Background(), s, io.Discard); r.Step.Kind != Cannot {
				t.Errorf("%+v", r)
			}
			if s := n.Check(context.Background(), s); s.Kind != Cannot {
				t.Errorf("%+v", s)
			}
		}
		if len(w.installs())+len(w.reg.asked) != 0 {
			t.Error("it was used")
		}
	})
	t.Run("the disk is nearly full", func(t *testing.T) {
		defer diskFree.Store(500)
		diskFree.Store(150)
		w := newWorld(t)
		var mem Memory
		r := w.pass(&mem, time.Now(), tools("tsx@4.0.0"))
		if s := r["tsx"].Step; s.Kind != Wait || len(w.installs())+len(w.reg.asked) != 0 {
			t.Errorf("%+v", s)
		}
	})
	t.Run("the disk of a folder that is not there yet", func(t *testing.T) {
		if free, whole := realDisk(filepath.Join(t.TempDir(), "a", "b")); free == 0 || free > whole {
			t.Errorf("%d of %d", free, whole)
		}
	})
	t.Run("the disk fills up", func(t *testing.T) {
		defer diskFree.Store(500)
		w := newWorld(t)
		w.reg.add("tsx@4.0.0", simple("tsx"))
		w.setPlan(plan{Do: "half"})
		n := w.find()
		done := make(chan Result, 1)
		go func() { done <- n.Run(context.Background(), step("tsx@4.0.0"), io.Discard) }()
		w.waitFor("half")
		diskFree.Store(100)
		if s := (<-done).Step; s.Kind != Wait || s.Why != errDisk.Error() || s.At.IsZero() {
			t.Errorf("%+v", s)
		}
		if left, _ := os.ReadDir(w.folder()); len(left) != 1 {
			t.Errorf("left: %v", left)
		}
	})
	t.Run("npm hangs", func(t *testing.T) {
		w := newWorld(t)
		w.setPlan(plan{Do: "half"})
		w.reg.add("tsx@4.0.0", simple("tsx"))
		n := w.find()
		defer func(old time.Duration) { limit = old }(limit)
		limit = 2 * time.Second
		if s := n.Run(context.Background(), step("tsx@4.0.0"), io.Discard).Step; s.Kind != Wait || s.Why != "npm took too long" {
			t.Errorf("%+v", s)
		}
		if left, _ := os.ReadDir(w.folder()); len(left) != 1 {
			t.Errorf("left: %v", left)
		}
	})
	t.Run("a folder of the administrator", func(t *testing.T) {
		if os.Getuid() == 0 {
			t.Skip("root may write everywhere")
		}
		w := newWorld(t)
		w.must(os.Chmod(w.folder(), 0o555))
		defer os.Chmod(w.folder(), 0o755)
		var mem Memory
		r := w.pass(&mem, time.Now(), tools("tsx@4.0.0"))["tsx"]
		if r.Step.Kind != Cannot || r.Fix != AdminFix || len(w.installs())+len(w.reg.asked) != 0 {
			t.Errorf("%+v", r)
		}
	})
}

func TestLogHasNoTokens(t *testing.T) {
	w := newWorld(t)
	secret := "npm_" + strings.Repeat("aB3", 12)
	w.setPlan(plan{Do: "E503", Say: "http://me:hunter22@proxy.test/ " + secret + "\n//registry.npmjs.org/:_authToken=abcdef123456\nAuthorization: Bearer abcdef123456\nend"})
	w.find().Run(context.Background(), step("tsx@4.0.0"), &w.log)
	text := w.log.String()
	for _, s := range []string{"hunter22", secret, "abcdef123456"} {
		if strings.Contains(text, s) {
			t.Errorf("%q in the log:\n%s", s, text)
		}
	}
	if !strings.Contains(text, "npm install -g tsx@4.0.0") || !strings.Contains(text, "\nend\n") || !strings.Contains(text, "npm error code E503") {
		t.Errorf("%s", text)
	}
}

// waitFor waits until the stand-in npm has unpacked the tool and hangs.
func (w *world) waitFor(file string) int {
	w.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		data, _ := os.ReadFile(filepath.Join(w.prefix, file))
		if pid, err := strconv.Atoi(string(data)); err == nil {
			return pid
		}
	}
	w.t.Fatal("npm did not come so far")
	return 0
}

func gone(pid int) bool {
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return true
		}
	}
	return false
}

func TestStopEndsNpmAndLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.reg.add("@acme/hello@1.0.0", simple("hello"))
	w.setPlan(plan{Do: "half"})
	n := w.find()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan Result, 1)
	go func() { done <- n.Run(ctx, step("@acme/hello@1.0.0"), io.Discard) }()
	npm, child := w.waitFor("half"), w.waitFor("child")
	cancel()
	if r := <-done; r.Step.Kind != Install {
		t.Errorf("a stop is no failure: %+v", r)
	}
	if !gone(npm) || !gone(child) {
		t.Error("npm, or what it started, is still there")
	}
	if left, _ := os.ReadDir(w.folder()); len(left) != 1 {
		t.Errorf("left: %v", left)
	}
	w.setPlan(plan{})
	var mem Memory
	if r := w.pass(&mem, t0, tools("@acme/hello@1.0.0")); r["@acme/hello"].Step.Kind != Done {
		t.Errorf("%+v", r)
	}
}

// The computer goes off in the middle: npm and the daemon are gone, and a half tool with its lock's file is left.
func TestKilledInTheMiddle(t *testing.T) {
	w := newWorld(t)
	w.reg.add("hello@1.0.0", simple("hello"))
	half := filepath.Join(w.folder(), "hello")
	w.write(filepath.Join(half, "package.json"), `{"name":"hello","version":"1.0.0","bin":"cli.js"}`)
	w.write(filepath.Join(w.folder(), lockName), "hello")
	var mem Memory
	if r := w.pass(&mem, t0, tools("hello@1.0.0")); r["hello"].Step.Kind != Done {
		t.Fatalf("%+v", r)
	}
	if _, err := os.Stat(filepath.Join(half, "cli.js")); err != nil {
		t.Error(err)
	}
	// A tool that is complete stays, also when the lock's file is left.
	w.write(filepath.Join(w.folder(), lockName), "hello")
	if n := w.find(); len(n.List.Tools) != 2 {
		t.Errorf("%+v", n.List)
	}
	// The file's text is no way out of the folder, and a folder that the owner linked stays.
	w.write(filepath.Join(w.dir, "keep"), "")
	w.write(filepath.Join(w.folder(), lockName), "../../../keep")
	w.find()
	w.must(os.Symlink(w.dir, filepath.Join(w.folder(), "linked")))
	w.write(filepath.Join(w.folder(), lockName), "linked")
	w.find()
	for _, file := range []string{filepath.Join(w.dir, "keep"), filepath.Join(w.folder(), "linked", "keep")} {
		if _, err := os.Stat(file); err != nil {
			t.Error(err)
		}
	}
}

func TestTwoDaemons(t *testing.T) {
	w := newWorld(t)
	w.reg.add("hello@1.0.0", simple("hello"))
	w.setPlan(plan{Do: "slow"})
	first := w.find()
	done := make(chan Result, 1)
	go func() { done <- first.Run(context.Background(), step("hello@1.0.0"), io.Discard) }()
	w.waitFor("half")
	var mem Memory
	if r := w.pass(&mem, time.Now(), tools("hello@1.0.0")); r["hello"].Step.Kind != Wait || mem.Had["hello"] {
		t.Errorf("a tool on its way: %+v %+v", r, mem)
	}
	w.write(filepath.Join(w.prefix, "go-on"), "")
	if r := <-done; r.Step.Kind != Done {
		t.Errorf("%+v", r)
	}
	if len(w.installs()) != 1 {
		t.Errorf("%q", w.installs())
	}
	// A daemon that planned it before finds it here.
	if r := first.Run(context.Background(), step("hello@1.0.0"), io.Discard); r.Step.Kind != Done || len(w.installs()) != 1 {
		t.Errorf("%+v", r)
	}
}

// The lock is npm's too: when its daemon dies, a second one still waits for that npm.
func TestLockLivesAsLongAsNpm(t *testing.T) {
	w := newWorld(t)
	w.reg.add("hello@1.0.0", simple("hello"))
	w.setPlan(plan{Do: "half"})
	n := w.find()
	file := filepath.Join(n.Folder, lockName)
	lock, err := takeLock(file)
	w.must(err)
	w.must(writeAt(lock, "hello"))
	cmd := n.command(context.Background(), lock, "install", "--registry="+n.Registry, "hello@1.0.0")
	w.must(cmd.Start())
	npm := w.waitFor("half")
	w.must(lock.Close()) // the daemon is dead
	if _, err := takeLock(file); !errors.Is(err, errBusy) {
		t.Errorf("the lock is free: %v", err)
	}
	if n := w.find(); len(n.List.Tools) != 1 {
		t.Errorf("a half tool counts as here: %+v", n.List)
	}
	w.must(syscall.Kill(-npm, syscall.SIGKILL))
	_ = cmd.Wait()
	w.find()
	if _, err := os.Lstat(filepath.Join(n.Folder, "hello")); err == nil {
		t.Error("the half tool is left")
	}
}
