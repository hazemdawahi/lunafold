//go:build !windows

package projectenv

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/deps"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/installed"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/tools"
)

// registry is a small npm and Python registry on this machine. It has the package odd, which needs even, and whose own
// install script writes a file. While slow is set, no archive comes, and asked gets a word.
type registry struct {
	url   string
	files map[string][]byte
	slow  atomic.Bool
	asked chan string
}

func newRegistry(t *testing.T) *registry {
	r := &registry{files: map[string][]byte{}, asked: make(chan string, 100)}
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	r.url = s.URL
	r.npm("even", "", "")
	r.npm("odd", `"dependencies":{"even":"1.0.0"},"scripts":{"postinstall":"node build.js"},`, "require('fs').writeFileSync('built', '')")
	const wheel = "odd-1.0.0-py3-none-any.whl"
	r.files["/files/"+wheel] = zipped(map[string]string{"odd/__init__.py": "", "odd-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: odd\nVersion: 1.0.0\n",
		"odd-1.0.0.dist-info/WHEEL":  "Wheel-Version: 1.0\nGenerator: x\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
		"odd-1.0.0.dist-info/RECORD": "odd/__init__.py,,\nodd-1.0.0.dist-info/METADATA,,\nodd-1.0.0.dist-info/WHEEL,,\nodd-1.0.0.dist-info/RECORD,,\n"})
	r.files["/simple/odd/"] = fmt.Appendf(nil, `<!DOCTYPE html><a href="/files/%s#sha256=%x">%[1]s</a>`, wheel, sha256.Sum256(r.files["/files/"+wheel]))
	return r
}

func (r *registry) npm(name, more, build string) {
	about := fmt.Sprintf(`{%s"name":%q,"version":"1.0.0"`, more, name)
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	for _, f := range [][2]string{{"package.json", about + "}"}, {"build.js", build}} {
		_ = w.WriteHeader(&tar.Header{Name: "package/" + f[0], Mode: 0o644, Size: int64(len(f[1]))})
		_, _ = w.Write([]byte(f[1]))
	}
	_, _ = w.Close(), z.Close()
	file, sum := "/"+name+"/-/"+name+"-1.0.0.tgz", sha512.Sum512(b.Bytes())
	r.files[file] = b.Bytes()
	r.files["/"+name] = fmt.Appendf(nil, `{"name":%q,"dist-tags":{"latest":"1.0.0"},"time":{"1.0.0":"2020-01-01T00:00:00.000Z"},"versions":{"1.0.0":%s,"hasInstallScript":%t,"dist":{"tarball":%q,"integrity":"sha512-%s"}}}}`,
		name, about, build != "", r.url+file, base64.StdEncoding.EncodeToString(sum[:]))
}

func zipped(files map[string]string) []byte {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, text := range files {
		f, _ := w.Create(name)
		_, _ = f.Write([]byte(text))
	}
	_ = w.Close()
	return b.Bytes()
}

func (r *registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	data, ok := r.files[req.URL.Path]
	if !ok {
		http.NotFound(w, req)
		return
	}
	switch path := req.URL.Path; {
	case strings.HasSuffix(path, ".tgz"), strings.HasSuffix(path, ".whl"):
		if r.slow.Load() {
			r.asked <- path
			<-req.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
	case strings.HasPrefix(path, "/simple/"):
		w.Header().Set("Content-Type", "text/html")
	default:
		w.Header().Set("Content-Type", "application/json")
	}
	_, _ = w.Write(data)
}

// TestRealManagersOnAComputer installs small projects with the real npm, pnpm, yarn 1 and uv, as environment.md §11 has it on
// a person's computer: what one computer installed and proved, the next one installs from a registry on this machine. The
// tools themselves come from their makers, so it runs only with LUNAFOLD_TEST_REAL_TOOLS=1.
func TestRealManagersOnAComputer(t *testing.T) {
	if os.Getenv("LUNAFOLD_TEST_REAL_TOOLS") != "1" {
		t.Skip("LUNAFOLD_TEST_REAL_TOOLS is not 1: it fetches Node.js, Python, Go and the managers from their makers")
	}
	r, dir := newRegistry(t), t.TempDir()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	has := func(name string) bool { _, err := os.Lstat(filepath.Join(dir, name)); return err == nil }
	write("no-sudo/sudo", "#!/bin/sh\ntouch '"+dir+"/sudo-ran'\nexit 1\n", 0o755)
	env := func(home string) []string {
		write(home+"/.npmrc", "registry="+r.url+"/\n", 0o600)
		return []string{"HOME=" + filepath.Join(dir, home), "LANG=C", "PATH=" + filepath.Join(dir, "no-sudo") + ":/usr/bin:/bin:/usr/sbin:/sbin", "DEVELOPER_DIR=/var/empty/lunafold"}
	}
	var may machine.Allowed
	copies := 0
	m := Machine{Data: filepath.Join(dir, "new/.lunafold"), User: os.Getuid(), HTTP: &http.Client{}, Now: time.Now, Busy: func() bool { return false },
		Free: func(string) (int64, int64, error) { return 50e9, 100e9, nil }, Run: machine.ExecHere(env("new"), filepath.Join(dir, "new/logs"), false),
		Computer: &machine.Computer{Packages: func(context.Context, string, string) (machine.Allowed, error) { return may, nil }}}
	if err := os.MkdirAll(m.Data, 0o755); err != nil {
		t.Fatal(err)
	}
	older := env("old")
	t.Setenv("HOME", filepath.Join(dir, "old")) // whose managers' stores the proof looks into

	const backend = `import os, zipfile
def build_editable(where, config_settings=None, metadata_directory=None):
    open("own-ran", "w").close()
    name, info = "api-1-py3-none-any.whl", "api-1.dist-info/"
    with zipfile.ZipFile(os.path.join(where, name), "w") as z:
        z.writestr(info + "METADATA", "Metadata-Version: 2.1\nName: api\nVersion: 1\n")
        z.writestr(info + "WHEEL", "Wheel-Version: 1.0\nGenerator: x\nRoot-Is-Purelib: true\nTag: py3-none-any\n")
        z.writestr(info + "RECORD", "")
    return name
`
	js := func(more string) map[string]string {
		return map[string]string{"package.json": `{"name":"x","version":"1.0.0"` + more + `,"dependencies":{"odd":"1.0.0"},"scripts":{"postinstall":"node own.js"}}`,
			"own.js": "require('fs').writeFileSync('own-ran', '')"}
	}
	for _, p := range []struct {
		name, installs string
		files          map[string]string
	}{
		{"npm", "npm install", js("")},
		{"pnpm", "pnpm install", js(`,"packageManager":"pnpm@10.11.0","pnpm":{"onlyBuiltDependencies":["odd"]}`)},
		{"yarn", "yarn install", js(`,"packageManager":"yarn@1.22.22"`)},
		{"uv", "uv sync", map[string]string{"back.py": backend, "pyproject.toml": "[project]\nname = \"api\"\nversion = \"1\"\nrequires-python = \">=3.12\"\ndependencies = [\"odd\"]\n" +
			"[[tool.uv.index]]\nurl = \"" + r.url + "/simple\"\ndefault = true\n[build-system]\nrequires = []\nbuild-backend = \"back\"\nbackend-path = [\".\"]\n"}},
	} {
		t.Run(p.name, func(t *testing.T) {
			at := "dev/" + p.name
			for name, text := range p.files {
				write(at+"/"+name, text, 0o644)
			}
			project, err := os.OpenRoot(filepath.Join(dir, at))
			if err != nil {
				t.Fatal(err)
			}
			defer project.Close()
			look := func() needs.Needs {
				n, err := needs.Look(context.Background(), project, nil)
				if err != nil || len(n.Units) != 1 {
					t.Fatalf("%v, needs %+v", err, n)
				}
				return n
			}
			folder, done := "node_modules", "node_modules/odd/built"
			if p.name == "uv" {
				folder, done = ".venv", ".venv/lib/python3*/site-packages/odd/__init__.py"
			}
			came := func() bool { all, _ := filepath.Glob(filepath.Join(dir, at, done)); return len(all) > 0 }

			// The computer from before.
			with, err := tools.For(context.Background(), m, project.Name(), look().Units[0])
			if err != nil {
				t.Fatal(err)
			}
			run := slices.Clone(older)
			for _, tool := range with {
				run = append(run, tool.Env...)
				run[2] = strings.Replace(run[2], "PATH=", "PATH="+tool.Bin+":", 1)
			}
			out, err := (&exec.Cmd{Path: "/bin/sh", Args: []string{"sh", "-c", p.installs}, Dir: project.Name(), Env: run}).CombinedOutput()
			if err != nil || !came() || !has(at+"/own-ran") {
				t.Fatalf("%v: %s", err, out)
			}
			uv := tools.UvFolder(m.Data) + "/uv"
			unit := look().Units[0]
			first, ok := installed.Look(context.Background(), project, unit, uv)
			if !ok || first.Bytes == 0 {
				t.Fatalf("no proof of %+v", unit)
			}

			// The new one has its files only.
			lose := func() {
				for _, name := range []string{folder, "own-ran"} {
					if err := os.RemoveAll(filepath.Join(dir, at, name)); err != nil {
						t.Fatal(err)
					}
				}
			}
			lose()
			n := Needs{Root: project.Name(), Units: []needs.Unit{unit}}
			step := func(ctx context.Context, want ...string) {
				t.Helper()
				began := time.Now()
				res, err := Make(ctx, m, n, nil)
				var got []string
				for _, s := range res.Steps[min(1, len(res.Steps)):] {
					got = append(got, string(s.State))
				}
				if err != nil && ctx.Err() == nil || !slices.Equal(got, want) {
					t.Fatalf("%v, steps %+v", err, res.Steps)
				}
				if left, _ := filepath.Glob(filepath.Join(dir, at, ".lunafold-tmp-*")); len(left) > 0 {
					t.Errorf("left %q", left)
				}
				t.Logf("%v, whole %v: %.2f s", want, may.Whole, time.Since(began).Seconds())
			}
			allow := func(whole, replace bool) {
				copies++
				may = machine.Allowed{Copy: filepath.Join(dir, fmt.Sprintf("new/.lunafold/ready/%d/%s", copies, p.name)), Whole: whole, Replace: func() bool { return replace }, Bytes: 1e6, At: time.Now()}
				names := unit.Reads
				if whole {
					names = append(slices.Collect(maps.Keys(p.files)), unit.Lock)
				}
				for _, name := range names {
					b, err := os.ReadFile(filepath.Join(project.Name(), name))
					if err != nil {
						t.Fatal(err)
					}
					write(strings.TrimPrefix(may.Copy, dir+"/")+"/"+name, string(b), 0o644)
				}
				if !whole {
					if err := deps.Alone(may.Copy, unit); err != nil {
						t.Fatal(err)
					}
				}
			}
			may = machine.Allowed{}
			if step(context.Background()); has(at + "/" + folder) {
				t.Error("it was installed")
			}

			allow(false, false)
			r.slow.Store(true)
			ctx, stop := context.WithCancel(context.Background())
			go func() { <-r.asked; stop() }()
			if step(ctx, "failed"); has(at + "/" + folder) {
				t.Error("the stop left a half folder")
			}
			r.slow.Store(false)
			for len(r.asked) > 0 {
				<-r.asked
			}

			// It works in the project, the entry proves the same, and the manager of the owner has nothing to add.
			works := func() {
				t.Helper()
				if again, ok := installed.Look(context.Background(), project, unit, uv); !ok || again.SHA256 != first.SHA256 || again.Reads != first.Reads {
					t.Errorf("proof %v\n%+v\n%+v", ok, first, again)
				}
				if state := installed.Stands(context.Background(), project, unit, uv); state != installed.Good {
					t.Errorf("it stands %s", state)
				}
				for _, line := range []string{map[bool]string{true: ".venv/bin/python -c 'import odd'", false: "node -e 'require(\"odd/package.json\")'"}[p.name == "uv"], p.installs} {
					if out, err := (&exec.Cmd{Path: "/bin/sh", Args: []string{"sh", "-c", line}, Dir: project.Name(), Env: run}).CombinedOutput(); err != nil {
						t.Errorf("%s: %v %s", line, err, out)
					}
				}
			}
			allow(false, false)
			if step(context.Background(), "made"); !came() || has(at+"/own-ran") {
				t.Errorf("packages %v, own part %v", came(), has(at+"/own-ran"))
			}
			works()
			allow(false, false)
			step(context.Background(), "there")

			lose()
			allow(true, false)
			if step(context.Background(), "made"); !came() || !has(at+"/own-ran") {
				t.Errorf("packages %v, own part %v", came(), has(at+"/own-ran"))
			}
			works()
			write(at+"/"+folder+"/old", "x", 0o644)
			allow(true, true)
			if step(context.Background(), "made"); has(at + "/" + folder + "/old") {
				t.Error("the owner asked for a new folder")
			}
			if out, err := exec.Command("grep", "-rlF", filepath.Join(dir, "new/.lunafold/ready"), filepath.Join(project.Name(), folder)).Output(); len(out) > 0 {
				t.Logf("%v, files that name the copy: %s", err, out)
			}
			for name, text := range p.files {
				if b, err := os.ReadFile(filepath.Join(project.Name(), name)); err != nil || string(b) != text {
					t.Errorf("%s changed: %v", name, err)
				}
			}
		})
	}

	t.Run("go", func(t *testing.T) {
		write("dev/go/go.mod", "module x\n\ngo 1.24.0\n", 0o644)
		write("dev/go/main.go", "package main\n\nfunc main() {}\n", 0o644)
		project, err := os.OpenRoot(filepath.Join(dir, "dev/go"))
		if err != nil {
			t.Fatal(err)
		}
		defer project.Close()
		n, err := needs.Look(context.Background(), project, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := Make(context.Background(), m, Needs{Root: project.Name(), Units: n.Units}, nil)
		if err != nil || len(res.Steps) != 1 || res.Steps[0].State != machine.Made {
			t.Fatalf("%v %+v", err, res)
		}
		c := exec.Command(filepath.Join(filepath.SplitList(strings.Join(res.Path, ":"))[0], "go"), "build", "-o", filepath.Join(dir, "x"), ".")
		c.Dir, c.Env = project.Name(), append(env("new"), res.Env...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	})
	if has("sudo-ran") {
		t.Error("something called sudo")
	}
	// The Go cache is not writable.
	_ = filepath.Walk(dir, func(p string, st os.FileInfo, err error) error {
		if err == nil && st.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
}
