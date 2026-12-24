//go:build !windows

package localtools

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The tests never start the owner's npm: the first npm on their PATH is this test program (standInNpm), and the registry is
// one on 127.0.0.1.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "stand-in-npm" {
		os.Exit(standInNpm(os.Args[2], os.Args[3:]))
	}
	geteuid = func() int { return 501 }
	realDisk = disk
	disk = func(string) (free, whole uint64) { return uint64(diskFree.Load()), 1000 }
	os.Exit(m.Run())
}

// diskFree is what is free of a disk of 1000 blocks.
var (
	diskFree atomic.Int64
	realDisk func(string) (free, whole uint64)
)

func init() { diskFree.Store(500) }

// pkg is one version of a package in the registry.
type pkg struct {
	own    map[string]any    // its package.json; name and version are filled in
	record map[string]any    // what the registry's record says else
	files  map[string]string // more files
	young  bool              // published an hour ago
}

type registry struct {
	*httptest.Server
	mu    sync.Mutex
	pkgs  map[string]pkg // by name@version
	asked []string
	first func(http.ResponseWriter, *http.Request) bool // answers in its place when it returns true
}

func newRegistry(t *testing.T) *registry {
	r := &registry{pkgs: map[string]pkg{}}
	r.Server = httptest.NewServer(r)
	t.Cleanup(r.Close)
	return r
}

func (r *registry) add(tool string, p pkg) {
	name, version := splitTool(tool)
	own := map[string]any{"name": name, "version": version}
	maps.Copy(own, p.own)
	p.own = own
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pkgs[tool] = p
}

func splitTool(tool string) (name, version string) {
	at := strings.LastIndex(tool, "@")
	return tool[:at], tool[at+1:]
}

func (p pkg) tgz() []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	own, _ := json.Marshal(p.own)
	files := map[string]string{"package.json": string(own)}
	maps.Copy(files, p.files)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		_ = tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0o755, Size: int64(len(files[name])), Typeflag: tar.TypeReg})
		_, _ = io.WriteString(tw, files[name])
	}
	_ = tw.Close()
	_ = gz.Close()
	return out.Bytes()
}

func (r *registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.asked = append(r.asked, req.URL.EscapedPath())
	first := r.first
	r.mu.Unlock()
	if first != nil && first(w, req) {
		return
	}
	if tool, ok := strings.CutPrefix(req.URL.Path, "/files/"); ok {
		r.mu.Lock()
		p := r.pkgs[strings.TrimSuffix(tool, ".tgz")]
		r.mu.Unlock()
		_, _ = w.Write(p.tgz())
		return
	}
	path := strings.TrimPrefix(req.URL.Path, "/")
	at := strings.LastIndex(path, "/")
	if at < 0 {
		http.Error(w, `"Not Found"`, http.StatusNotFound)
		return
	}
	tool := path[:at] + "@" + path[at+1:]
	r.mu.Lock()
	p, ok := r.pkgs[tool]
	r.mu.Unlock()
	if !ok {
		http.Error(w, `"version not found"`, http.StatusNotFound)
		return
	}
	sum := sha512.Sum512(p.tgz())
	record := maps.Clone(p.own)
	record["dist"] = map[string]any{"tarball": r.URL + "/files/" + tool + ".tgz", "integrity": "sha512-" + base64.StdEncoding.EncodeToString(sum[:])}
	record["young"] = p.young
	maps.Copy(record, p.record)
	_ = json.NewEncoder(w).Encode(record)
}

// world is one computer: a home, an npm with its folder, and the registry.
type world struct {
	t      *testing.T
	dir    string
	prefix string
	reg    *registry
	env    []string
	log    bytes.Buffer
}

// plan is what the stand-in npm does at an install.
type plan struct {
	Settings map[string]any `json:"-"`
	Do       string         // "", "half" (unpacks and stops), "slow", "old" (its plan names no package), or the error code it ends with
	Say      string
}

func newWorld(t *testing.T) *world {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, dir: dir, prefix: filepath.Join(dir, "node"), reg: newRegistry(t)}
	w.addNpm(w.prefix)
	w.setPlan(plan{})
	w.env = []string{"PATH=" + filepath.Join(w.prefix, "bin") + ":/usr/bin:/bin", "HOME=" + dir}
	return w
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// npmScript answers the questions by itself, since a test program starts slowly.
const npmScript = `#!/bin/sh
p='%s'
echo "$*" >>"$p/calls" || exit 1
case "$*" in *--before*) [ ! -e "$p/refuses-before" ] || exit 1 ;; esac
case $1 in
root) echo "$p/lib/node_modules" ;;
config) cat "$p/settings.json" ;;
*) exec '%s' stand-in-npm "$p" "$@" ;;
esac
`

// addNpm puts a stand-in npm at prefix, as Node.js does: bin/npm is a link into the package.
func (w *world) addNpm(prefix string) {
	w.write(filepath.Join(prefix, "settings.json"), `{"npm-version":"10.9.4"}`)
	self, err := os.Executable()
	w.must(err)
	real := filepath.Join(prefix, "lib", "node_modules", "npm", "bin", "npm-cli.js")
	w.must(os.MkdirAll(filepath.Dir(real), 0o755))
	w.must(os.MkdirAll(filepath.Join(prefix, "bin"), 0o755))
	w.write(filepath.Join(prefix, "lib", "node_modules", "npm", "package.json"), `{"name":"npm","version":"10.9.4"}`)
	w.write(real, fmt.Sprintf(npmScript, prefix, self))
	w.must(os.Symlink("../lib/node_modules/npm/bin/npm-cli.js", filepath.Join(prefix, "bin", "npm")))
}

func (w *world) write(file, text string) {
	w.t.Helper()
	w.must(os.MkdirAll(filepath.Dir(file), 0o755))
	w.must(os.WriteFile(file, []byte(text), 0o755))
}

func (w *world) setPlan(p plan) {
	settings := map[string]any{"registry": Registry, "npm-version": "10.9.4", "before": nil}
	maps.Copy(settings, p.Settings)
	for file, what := range map[string]any{"plan.json": p, "settings.json": settings} {
		data, _ := json.Marshal(what)
		w.write(filepath.Join(w.prefix, file), string(data))
	}
}

func (w *world) find() *Npm {
	w.t.Helper()
	n, err := Find(context.Background(), w.env)
	w.must(err)
	n.Registry = w.reg.URL + "/"
	return n
}

func (w *world) folder() string { return filepath.Join(w.prefix, "lib", "node_modules") }

// calls are the npm calls so far, one text each.
func (w *world) calls() []string {
	data, _ := os.ReadFile(filepath.Join(w.prefix, "calls"))
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// installs are the calls that put a tool into npm's folder; npm's plan comes before each.
func (w *world) installs() (out []string) {
	for _, c := range w.calls() {
		if strings.HasPrefix(c, "install -g ") {
			out = append(out, c)
		}
	}
	return out
}

// pass is one pass of a daemon, as the package's comment shows it.
func (w *world) pass(mem *Memory, at time.Time, others ...List) map[string]Result {
	w.t.Helper()
	n := w.find()
	mem.See(n)
	out := map[string]Result{}
	for _, s := range Plan(n.List, others, *mem, at) {
		r := Result{Step: s}
		if s.Kind == Install {
			r.Step = n.Check(context.Background(), s)
		}
		if r.Step.Kind == Install {
			r = n.Run(context.Background(), r.Step, &w.log)
		}
		mem.Note(r.Step, at)
		out[s.Name] = r
	}
	return out
}

func tools(names ...string) List {
	l := List{Computer: "MacBook Air"}
	for _, tool := range names {
		name, version := splitTool(tool)
		l.Tools = append(l.Tools, Tool{Name: name, Version: version, Source: SourcePublic})
	}
	return l
}

func step(tool string) Step { return Step{Tool: tools(tool).Tools[0], Kind: Install} }

func bin(name string) map[string]any { return map[string]any{"bin": map[string]any{name: "cli.js"}} }

func simple(name string) pkg {
	return pkg{own: bin(name), files: map[string]string{"cli.js": "#!/bin/sh\necho hello\n"}}
}

// standInNpm is the npm of the tests. It does what npm does with a package: unpack, run its scripts when it may, and link its
// commands last.
func standInNpm(prefix string, args []string) int {
	data, _ := os.ReadFile(filepath.Join(prefix, "plan.json"))
	var p plan
	_ = json.Unmarshal(data, &p)
	env, _ := json.Marshal(os.Environ())
	_ = os.WriteFile(filepath.Join(prefix, "env.json"), env, 0o644)
	folder := filepath.Join(prefix, "lib", "node_modules")
	fail := func(code string) int {
		fmt.Fprintf(os.Stderr, "npm error code %s\nnpm error something else\n", code)
		return 1
	}
	fmt.Println(p.Say)
	if p.Do != "" && p.Do != "half" && p.Do != "slow" && p.Do != "old" {
		return fail(p.Do)
	}
	name, version := splitTool(args[len(args)-1])
	registry, scripts, aged, planOnly := "", true, false, false
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--registry="); ok {
			registry = v
		}
		scripts = scripts && a != "--ignore-scripts"
		planOnly = planOnly || a == "--package-lock-only"
		aged = aged || strings.HasPrefix(a, "--before=") || strings.HasPrefix(a, "--min-release-age=")
	}
	res, err := http.Get(registry + name + "/" + version)
	if err != nil {
		return fail("ECONNREFUSED")
	}
	var record manifest
	var more struct {
		Young        bool              `json:"young"`
		Dependencies map[string]string `json:"dependencies"`
	}
	if text, _ := io.ReadAll(res.Body); json.Unmarshal(text, &record) != nil || json.Unmarshal(text, &more) != nil {
		return fail("E503")
	}
	if more.Young && aged {
		return fail("ETARGET")
	}
	if planOnly {
		packages := map[string]any{"": map[string]any{}, "node_modules/" + name: map[string]any{"version": version, "resolved": record.Tarball}}
		for dep, from := range more.Dependencies { // "bundled", an address, both, or a version in the registry
			entry := map[string]any{"version": from, "resolved": registry + dep + "/-/" + dep + "-" + from + ".tgz"}
			address, bundled := strings.CutPrefix(from, "bundled")
			if bundled {
				entry = map[string]any{"version": "1.0.0", "inBundle": true}
			}
			if strings.Contains(from, ":") {
				entry["resolved"] = strings.TrimSpace(address)
			}
			packages["node_modules/"+name+"/node_modules/"+dep] = entry
		}
		if p.Do == "old" {
			packages = nil
		}
		lock, _ := json.Marshal(map[string]any{"lockfileVersion": 3, "packages": packages})
		if os.WriteFile("package-lock.json", lock, 0o644) != nil {
			return fail("EACCES")
		}
		return 0
	}
	if res, err = http.Get(record.Tarball); err != nil {
		return fail("ECONNRESET")
	}
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return fail("EINTEGRITY")
	}
	dir := filepath.Join(folder, name)
	for files := tar.NewReader(gz); ; {
		h, err := files.Next()
		if err != nil {
			break
		}
		file := filepath.Join(dir, strings.TrimPrefix(h.Name, "package/"))
		_ = os.MkdirAll(filepath.Dir(file), 0o755)
		text, _ := io.ReadAll(files)
		_ = os.WriteFile(file, text, 0o755)
	}
	if p.Do != "" {
		child := exec.Command("/bin/sleep", "60") // what npm started ends with it
		_ = child.Start()
		_ = os.WriteFile(filepath.Join(prefix, "child"), []byte(fmt.Sprint(child.Process.Pid)), 0o644)
		_ = os.WriteFile(filepath.Join(prefix, "half"), []byte(fmt.Sprint(os.Getpid())), 0o644)
		if p.Do == "half" {
			time.Sleep(time.Minute)
		}
		for i := 0; i < 1000; i++ { // slow: goes on when the test says so
			if _, err := os.Stat(filepath.Join(prefix, "go-on")); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		_ = child.Process.Kill()
	}
	if s := record.scripts(false); scripts {
		for _, text := range s {
			cmd := exec.Command("/bin/sh", "-c", text)
			cmd.Dir = dir
			_ = cmd.Run()
		}
	}
	tool := name
	bins, _ := record.bins(nil)
	for name, file := range bins {
		if os.Symlink(filepath.Join("../lib/node_modules", tool, file), filepath.Join(prefix, "bin", name)) != nil {
			return fail("EEXIST")
		}
	}
	fmt.Println("added 1 package")
	return 0
}
