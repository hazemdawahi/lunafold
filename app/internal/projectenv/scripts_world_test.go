package projectenv

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// here is the address of the database that Lunafold made for the project of a scene, and elsewhere one on another host.
const (
	password  = "quartz-5521"
	here      = "postgres://shop:" + password + "@127.0.0.1:55432/shop_dev"
	elsewhere = "postgres://shop:" + password + "@db.example.com:5432/shop"
)

var shopDatabase = needs.Service{Kind: needs.Postgres, Port: 55432, User: "shop", Password: password, Database: "shop_dev", From: "DATABASE_URL in .env"}

// scene is one machine with one project, for which Lunafold has just made an empty database. Its machine starts no program:
// it writes down each command, so the same tests hold on a Mac, on Linux, on Windows and for a server.
type scene struct {
	t         testing.TB
	dir, root string
	m         Machine
	o         order
	// on is asked when a command begins, by the command as shown; its error is how the command ends.
	on func(command string) error

	mu    sync.Mutex
	calls []Command
	ran   []string
}

// project reads one of testdata/scripts: a line about it, and then each file below a line with its name.
func project(t testing.TB, name string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "scripts", name+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	files, at := map[string]string{}, ""
	for line := range strings.Lines(strings.ReplaceAll(string(b), "\r\n", "\n")) {
		if s, ok := strings.CutPrefix(line, "-- "); ok && strings.HasSuffix(s, " --\n") {
			at = strings.TrimSuffix(s, " --\n")
			files[at] = ""
		} else if at != "" {
			files[at] += line
		}
	}
	return files
}

// newScene is a machine with a project of testdata/scripts and with more files. Its .env has the address of the new
// database, unless more says otherwise. A computer is a person's own, else it is a server. Everybody said yes to everything.
func newScene(t testing.TB, name string, computer bool, more map[string]string) *scene {
	t.Helper()
	dir := t.TempDir()
	s := &scene{t: t, dir: dir, root: filepath.Join(dir, "shop")}
	s.write(map[string]string{".env": "DATABASE_URL=" + here + "\n"})
	s.write(project(t, name))
	s.write(more)
	s.m = Machine{Data: filepath.Join(dir, "data"), User: os.Getuid(), Now: time.Now, HTTP: http.DefaultClient, Run: s.run,
		Free: func(string) (int64, int64, error) { return 90e9, 100e9, nil }, Busy: func() bool { return false }}
	if computer {
		s.m.Computer = &machine.Computer{Packages: func(context.Context, string, string) (machine.Allowed, error) {
			return machine.Allowed{There: true}, nil
		}}
	}
	s.o = order{made: []needs.Service{shopDatabase}, yes: func(string) bool { return true },
		empty: func(context.Context, needs.Service) (bool, error) { return true, nil }}
	return s
}

// write puts files of the project. What lies in bin or script can be run.
func (s *scene) write(files map[string]string) {
	s.t.Helper()
	for name, text := range files {
		at, mode := filepath.Join(s.root, filepath.FromSlash(name)), os.FileMode(0o644)
		if strings.HasPrefix(name, "bin/") || strings.HasPrefix(name, "script/") {
			mode = 0o755
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			s.t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), mode); err != nil {
			s.t.Fatal(err)
		}
	}
}

// get gives a value of an environment file as it is on the disk now.
func (s *scene) get(file, name string) (string, bool) {
	b, _ := os.ReadFile(filepath.Join(s.root, filepath.FromSlash(file)))
	for line := range strings.Lines(string(b)) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && k == name {
			return strings.Trim(v, `"`), true
		}
	}
	return "", false
}

// run is the machine's Run.
func (s *scene) run(_ context.Context, c Command) error {
	command := shown(s.root, c)
	s.mu.Lock()
	s.calls, s.ran = append(s.calls, c), append(s.ran, command)
	on := s.on
	s.mu.Unlock()
	if on != nil {
		return on(command)
	}
	return nil
}

// shown is a command as a person reads it: with its folder when that is not the project's, and a text for a shell alone.
func shown(root string, c Command) string {
	args := slices.Clone(c.Args)
	if len(args) == 3 && args[1] == "-c" && filepath.Base(args[0]) == "sh" {
		args = args[2:]
	} else if in, err := filepath.Rel(root, args[0]); err == nil && filepath.IsAbs(args[0]) && filepath.IsLocal(in) {
		args[0] = filepath.ToSlash(in)
	}
	text := strings.Join(args, " ")
	if in, err := filepath.Rel(root, c.Dir); err == nil && in != "." {
		text = filepath.ToSlash(in) + ": " + text
	}
	return text
}

// ready asks the part once, and gives what ran since the last time.
func (s *scene) ready() (report, []string) {
	s.t.Helper()
	r, err := part(context.Background(), s.m, s.root, s.get, s.o)
	if err != nil {
		s.t.Fatalf("the part failed: %v", err)
	}
	return r, s.since(r)
}

// since is what ran since the last time. No line of a report has a value, or a second line.
func (s *scene) since(r report) []string {
	s.t.Helper()
	if strings.Contains(r.says, password) || strings.Contains(r.says, "\n") && r.state != "none" {
		s.t.Errorf("a value is said, or more than one line: %q", r.says)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ran := s.ran
	s.ran = nil
	return ran
}

// is checks how it stands and what ran.
func (s *scene) is(what string, state string, commands ...string) report {
	s.t.Helper()
	r, ran := s.ready()
	if what += ": "; what == ": " {
		what = ""
	}
	if r.state != state {
		s.t.Errorf("%sstate %q, not %q (%q)", what, r.state, state, r.says)
	}
	if !slices.Equal(ran, commands) {
		s.t.Errorf("%sran %v, not %v", what, ran, commands)
	}
	return r
}

// everywhere calls f for a server and for a computer.
func everywhere(f func(on string, computer bool)) {
	f("server", false)
	f("computer", true)
}

// python is a program of a .venv as it is shown on this system.
func python(name string) string {
	if runtime.GOOS == "windows" {
		return `.venv\Scripts\` + name + ".exe"
	}
	return ".venv/bin/" + name
}

// copyOf is a copy of the machine's own folder as it is at this moment: what a machine has that loses its power. The locks go
// with the machine.
func (s *scene) copyOf(name string) string {
	s.t.Helper()
	to := filepath.Join(s.dir, name)
	for _, file := range filesBelow(s.m.Data) {
		in, _ := filepath.Rel(s.m.Data, file)
		if strings.HasSuffix(file, ".lock") {
			continue
		}
		b, err := os.ReadFile(file)
		if err == nil {
			err = os.MkdirAll(filepath.Dir(filepath.Join(to, in)), 0o700)
		}
		if err == nil {
			err = os.WriteFile(filepath.Join(to, in), b, 0o600)
		}
		if err != nil {
			s.t.Fatal(err)
		}
	}
	return to
}

// filesBelow are the files in a folder and below it.
func filesBelow(dir string) (all []string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			all = append(all, p)
		}
		return nil
	})
	return all
}
