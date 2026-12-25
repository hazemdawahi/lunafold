// Package projects is the bench of a project's environment (contracts/environment.md): does a real project run on a
// server the first time? Each folder with a README.md here is a small project as a person has it, with lock files that the
// real tools wrote. A file dot.<name> is .<name> there: this repository ignores environment files.
//
// run.sh builds the image and the caller of projectenv.Make and starts these tests; without LUNAFOLD_TEST_IMAGE they are
// skipped. They fetch from the public registries.
package projects

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The projects in the order of the bench. words are secrets of its files, which no output and no log may show.
var projects = []struct {
	name  string
	words []string
}{
	{"express", []string{"green-secret"}},
	{"next", []string{"notes:notes"}},
	{"vite", nil},
	{"fastapi", []string{"change this"}},
	{"django", nil},
	{"flask", []string{"p@ss-word", "p%40ss-word"}},
	{"go", []string{"birds:birds"}},
	{"two", nil},
}

const (
	againMax = 2 * time.Second // a second time, with all there
	stopMax  = 5 * time.Second // ProjectServicesStopMs
	newMax   = 120e6           // what the image may grow by, packed
)

func image(t *testing.T) string {
	t.Helper()
	name := os.Getenv("LUNAFOLD_TEST_IMAGE")
	if name == "" {
		t.Skip("LUNAFOLD_TEST_IMAGE is not set; machine/test/projects/run.sh builds the image and sets it")
	}
	return name
}

func TestProjects(t *testing.T) {
	img, only := image(t), strings.Fields(os.Getenv("LUNAFOLD_TEST_PROJECTS"))
	var table strings.Builder
	for _, p := range projects {
		if len(only) == 0 || slices.Contains(only, p.name) {
			t.Run(p.name, func(t *testing.T) { bench(t, &table, img, p.name, p.words) })
		}
	}
	t.Logf("project   first  page | again | killed  page | offline  page | stop | MB: tools services project\n%s", &table)
}

// box is a container of one project, with volumes as a server has them.
type box struct {
	t                *testing.T
	container, where string
	words            []string
}

func bench(t *testing.T, table io.Writer, img, name string, words []string) {
	prefix := os.Getenv("LUNAFOLD_TEST_PREFIX") + "projects-" + name
	b := box{t, prefix, "/Users/dev/" + name, words}
	clean := func() {
		_ = exec.Command("docker", "rm", "-f", prefix).Run()
		_ = exec.Command("docker", "volume", "rm", "-f", prefix+"-data", prefix+"-users").Run()
	}
	clean()
	t.Cleanup(clean)
	docker(t, "run", "-d", "--name", prefix, "-v", prefix+"-data:/data", "-v", prefix+"-users:/Users",
		"-v", os.Getenv("LUNAFOLD_TEST_TOOLS")+":/opt/lunafold-test:ro", "--no-healthcheck",
		"--entrypoint", "/usr/bin/tini", img, "-s", "-g", "--", "sleep", "infinity")
	docker(t, "exec", prefix, "install", "-d", "-o", "luna", "-g", "luna", "/Users/dev")
	docker(t, "cp", project(t, name), prefix+":"+b.where)
	docker(t, "exec", prefix, "chown", "-R", "luna:luna", b.where)
	b.luna(nil, "git init -q && git add -A && git -c user.name=t -c user.email=t@example.com commit -qm first")

	first, r := b.make("first")
	for _, s := range r.Steps {
		if s.State == "there" && (strings.HasPrefix(s.What, "Packages") || s.What == "Postgres") {
			t.Errorf("%s was there the first time", s.What)
		}
	}
	if len(r.Steps) < 2 {
		t.Errorf("only %d steps the first time", len(r.Steps))
	}
	b.luna(r, "bash /opt/lunafold-test/agent.sh first")
	page := b.page(r)
	again := b.there("again")
	if again > againMax {
		t.Errorf("the second time took %s", again)
	}

	docker(t, "kill", prefix)
	docker(t, "start", prefix)
	killed := b.there("after a hard stop")
	killedPage := b.page(r)

	began := time.Now()
	docker(t, "exec", prefix, "/opt/lunafold-test/caller", "stop")
	stop := time.Since(began)
	if stop > stopMax {
		t.Errorf("the end of the databases took %s", stop)
	}
	docker(t, "restart", prefix)
	docker(t, "network", "disconnect", "bridge", prefix)
	offline := b.there("without a network")
	offlinePage := b.page(r)

	mb := strings.Fields(docker(t, "exec", prefix, "sh", "-c",
		"for d in /data/tools /data/services "+b.where+"; do mkdir -p $d; du -sm $d | cut -f1; done"))
	s := time.Duration.Seconds
	fmt.Fprintf(table, "%-8s %6.1f %5.1f | %5.2f | %6.2f %5.1f | %7.2f %5.1f | %4.1f | %9s %8s %7s\n", name, s(first), s(page), s(again),
		s(killed), s(killedPage), s(offline), s(offlinePage), s(stop), mb[0], mb[1], mb[2])
}

// project copies the project to a folder of the test, with the names that a person's copy has.
func project(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(dir, os.DirFS(name)); err != nil {
		t.Fatal(err)
	}
	err := filepath.WalkDir(dir, func(path string, _ os.DirEntry, err error) error {
		if rest, ok := strings.CutPrefix(filepath.Base(path), "dot."); ok && err == nil {
			err = os.Rename(path, filepath.Join(filepath.Dir(path), "."+rest))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

type step struct {
	What, Folder, State, Why string
	Took                     time.Duration
}

type result struct {
	Path, Env, NotDone []string
	Steps              []step
}

// make runs projectenv.Make once, checks what holds every time, and says each step.
func (b box) make(when string) (time.Duration, *result) {
	b.t.Helper()
	began := time.Now()
	out := docker(b.t, "exec", b.container, "/opt/lunafold-test/caller", "make", b.where)
	took := time.Since(began)
	var answer struct {
		Needs struct {
			Missing []struct {
				Name    string
				Example bool
			}
			Other []struct{ What, In string }
		}
		Result result
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		b.t.Fatalf("%v in %s", err, out)
	}
	r := &answer.Result
	b.t.Logf("%s: %.2f s", when, took.Seconds())
	for _, s := range r.Steps {
		b.t.Logf("  %-7s %5.1f s  %s %s %s", s.State, s.Took.Seconds(), s.What, s.Folder, s.Why)
		if s.State != "made" && s.State != "there" {
			b.t.Errorf("%s: %s is %s: %s", when, s.What, s.State, s.Why)
		}
	}
	if n := answer.Needs; len(n.Missing)+len(n.Other) > 0 {
		b.t.Logf("  without a value: %v; found too: %v", n.Missing, n.Other)
	}
	for _, line := range r.NotDone {
		b.t.Logf("  for the agent: %s", line)
	}
	if status := b.luna(nil, "git status --porcelain"); status != "" {
		b.t.Errorf("%s: git status is not clean:\n%s", when, status)
	}
	for _, w := range b.words {
		grep := exec.Command("docker", "exec", b.container, "grep", "-rlF", "--", w, "/data/logs", "/data/state")
		if files, _ := grep.Output(); strings.Contains(out, w) || len(files) > 0 {
			b.t.Errorf("%s: a value of the project shows in the answer or in: %s", when, files)
		}
	}
	return took, r
}

// there runs Make where all is there already: no step may make anything.
func (b box) there(when string) time.Duration {
	b.t.Helper()
	took, r := b.make(when)
	for _, s := range r.Steps {
		if s.State == "made" {
			b.t.Errorf("%s: %s was made again", when, s.What)
		}
	}
	return took
}

// page starts the project as its README says and waits for its page.
func (b box) page(r *result) time.Duration {
	b.t.Helper()
	began := time.Now()
	b.luna(r, "bash /opt/lunafold-test/agent.sh start")
	return time.Since(began)
}

// luna runs a line of shell as the agents' user in the project, with the PATH and the variables of r.
func (b box) luna(r *result, line string) string {
	b.t.Helper()
	args := []string{"exec", "-u", "luna", "-w", b.where, "-e", "HOME=/home/luna"}
	if r != nil {
		path := docker(b.t, "exec", b.container, "printenv", "PATH")
		args = append(args, "-e", "PATH="+strings.Join(append(slices.Clone(r.Path), strings.TrimSpace(path)), ":"))
		for _, v := range r.Env {
			args = append(args, "-e", v)
		}
	}
	return docker(b.t, append(args, b.container, "bash", "-c", line)...)
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		var e *exec.ExitError
		if errors.As(err, &e) {
			t.Fatalf("docker %s: %v\n%s%s", strings.Join(args, " "), err, out, e.Stderr)
		}
		t.Fatal(err)
	}
	return string(out)
}

// TestSizes says what each new part adds to the image, and holds the sum to newMax.
func TestSizes(t *testing.T) {
	save := exec.Command("docker", "save", image(t))
	pipe, err := save.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := save.Start(); err != nil {
		t.Fatal(err)
	}
	type size struct{ packed, unpacked int64 }
	sizes, texts := map[string]size{}, map[string][]byte{}
	files := tar.NewReader(pipe)
	for {
		h, err := files.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		head := make([]byte, min(h.Size, 1<<20))
		if _, err := io.ReadFull(files, head); err != nil {
			t.Fatal(err)
		}
		texts[h.Name] = head
		sizes[h.Name] = measure(t, io.MultiReader(bytes.NewReader(head), files), h.Size, bytes.HasPrefix(head, []byte{0x1f, 0x8b}))
	}
	if err := save.Wait(); err != nil {
		t.Fatal(err)
	}
	var manifest []struct {
		Config string
		Layers []string
	}
	var config struct {
		History []struct {
			CreatedBy  string `json:"created_by"`
			EmptyLayer bool   `json:"empty_layer"`
		}
	}
	if err := json.Unmarshal(texts["manifest.json"], &manifest); err != nil || len(manifest) != 1 {
		t.Fatalf("manifest.json: %v", err)
	}
	if err := json.Unmarshal(texts[manifest[0].Config], &config); err != nil {
		t.Fatal(err)
	}
	// uv lies in the venv's layer, so it is packed for itself.
	packed := exec.Command("docker", "run", "--rm", "--name", os.Getenv("LUNAFOLD_TEST_PREFIX")+"projects-uv", "--entrypoint", "bash", image(t), "-c",
		"cd /opt/lunafold/venv && tar -cz bin/uv bin/uvx lib/python3*/site-packages/uv*")
	uv, err := packed.Output()
	if err != nil {
		t.Fatal(err)
	}
	sum := size(measure(t, bytes.NewReader(uv), int64(len(uv)), true))
	t.Logf("%-16s %6.1f MB packed %6.1f MB unpacked", "uv", float64(sum.packed)/1e6, float64(sum.unpacked)/1e6)
	layers, parts := manifest[0].Layers, 0
	for _, h := range config.History {
		if h.EmptyLayer {
			continue
		}
		layer := sizes[layers[0]]
		layers = layers[1:]
		for _, part := range []string{"build-essential", "postgresql-17"} {
			if strings.HasPrefix(h.CreatedBy, "RUN") && strings.Contains(h.CreatedBy, part) {
				t.Logf("%-16s %6.1f MB packed %6.1f MB unpacked", part, float64(layer.packed)/1e6, float64(layer.unpacked)/1e6)
				parts++
				sum.packed += layer.packed
				sum.unpacked += layer.unpacked
			}
		}
	}
	t.Logf("%-16s %6.1f MB packed %6.1f MB unpacked", "in all", float64(sum.packed)/1e6, float64(sum.unpacked)/1e6)
	if parts != 2 || sum.packed > newMax {
		t.Errorf("the image grows by %.1f MB packed in %d layers, want at most %.0f in 2", float64(sum.packed)/1e6, parts, newMax/1e6)
	}
}

// measure reads a layer, which one image store of Docker keeps packed and the other one does not.
func measure(t *testing.T, layer io.Reader, size int64, packed bool) (s struct{ packed, unpacked int64 }) {
	t.Helper()
	var err error
	if packed {
		var r *gzip.Reader
		if r, err = gzip.NewReader(layer); err == nil {
			s.packed = size
			s.unpacked, err = io.Copy(io.Discard, r)
		}
	} else {
		var n counter
		w := gzip.NewWriter(&n)
		if s.unpacked, err = io.Copy(w, layer); err == nil {
			err = w.Close()
		}
		s.packed = int64(n)
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type counter int64

func (c *counter) Write(p []byte) (int, error) { *c += counter(len(p)); return len(p), nil }
