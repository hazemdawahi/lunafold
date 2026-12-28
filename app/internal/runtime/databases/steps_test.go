//go:build !windows

package databases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases/dockertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// world is a computer with the stand-in for Docker and a project.
type world struct {
	*machinetest.World
	docker *dockertest.Docker
	Docker
	dir   string // of the project
	state string // of the container that his() made
}

// unhurried gives Compose longer to read than the daemon does: how busy this computer is, is not what a test is about.
func unhurried(t *testing.T) {
	usual := readLimit
	readLimit = time.Minute
	t.Cleanup(func() { readLimit = usual })
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{World: machinetest.New(t, t.TempDir()), docker: dockertest.New(t)}
	unhurried(t)
	// As the daemon does it: a session of its own, and more in the environment than Compose may fill in.
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + filepath.Join(w.World.Dir, "home"), "NPM_TOKEN=caller-secret", "COMPOSE_PROJECT_NAME=other"}
	w.Machine.Run = machine.ExecHere(env, filepath.Join(w.Data, "logs", "project"), true)
	t.Cleanup(func() { Apart("") })
	Apart(w.docker.Program)
	w.dir = filepath.Join(w.World.Dir, "shop")
	w.File(filepath.Join(w.dir, "compose.yaml"), 0o644, "services:\n  db:\n    image: postgres:17\n")
	w.find()
	return w
}

func (w *world) find() {
	w.T.Helper()
	if w.Docker = Find(w.T.Context(), w.Machine, nil, "/none"); w.State != Runs {
		w.T.Fatalf("%+v", w.Docker)
	}
	w.docker.Calls()
}

func (w *world) logs() string {
	all := ""
	names, _ := filepath.Glob(filepath.Join(w.Data, "logs", "project", "*"))
	for _, name := range names {
		b, _ := os.ReadFile(name)
		all += "== " + filepath.Base(name) + "\n" + string(b)
	}
	return all
}

// takes gives the description of a Postgres at a port, as the table makes it.
func (w *world) takes(port int) Description {
	w.T.Helper()
	c := config(w.T.(*testing.T), postgres(object{"environment": object{"POSTGRES_PASSWORD": "marked-password"}, "ports": []any{object{"target": 5432, "published": strconv.Itoa(port)}},
		"volumes": []any{object{"type": "volume", "source": "data", "target": "/var/lib/postgresql/data"}}}), object{"data": object{"name": "shop_data"}})
	c.Dir = w.dir
	x, err := c.Take("db")
	if err != nil {
		w.T.Fatal(err)
	}
	return x
}

func freePort(t testing.TB) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// server answers each call at a port with says, once it heard something; "" closes, and "-" says nothing.
func server(t testing.TB, port int, says string) (heard func() string) {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Error(err)
		return nil
	}
	t.Cleanup(func() { l.Close() })
	came := make(chan string, 100)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				b := make([]byte, 64)
				n, _ := conn.Read(b)
				came <- string(b[:n])
				if says == "-" {
					_, _ = io.Copy(io.Discard, conn)
				}
				for _, part := range strings.SplitAfter(says, "|") { // "|": a pause in the middle
					_, _ = io.WriteString(conn, strings.TrimSuffix(part, "|"))
					time.Sleep(10 * time.Millisecond)
				}
			}()
		}
	}()
	return func() string { return <-came }
}

func why(err error) string {
	var e *Error
	if !errors.As(err, &e) {
		return fmt.Sprint(err)
	}
	return strings.TrimSpace(fmt.Sprintln(e.Kind, e.What, e.File, e.Said))
}

func is(t *testing.T, what string, err error, kind restore.Kind) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != kind {
		t.Errorf("%s: %s, want kind %d", what, why(err), kind)
	}
}

func lines(calls []dockertest.Call) (all []string) {
	for _, c := range calls {
		all = append(all, c.Line())
	}
	return all
}

func TestFindOddPrograms(t *testing.T) {
	w := newWorld(t)
	dir := filepath.Join(w.World.Dir, "path")
	link := filepath.Join(dir, "docker")
	w.File(filepath.Join(dir, "x"), 0o644, "")
	find := func() Docker { return Find(t.Context(), w.Machine, []string{"relative", dir}, "/none") }

	if err := os.Symlink(w.docker.Program, link); err != nil {
		t.Fatal(err)
	}
	Places = []string{"docker"}
	if d := find(); d.State != Runs {
		t.Errorf("by a link on the PATH: %+v", d)
	}
	at, _ := filepath.EvalSymlinks(filepath.Dir(w.docker.Program))
	for _, c := range w.docker.Calls() {
		if !strings.HasPrefix(c.Path, at+":"+dir+":") {
			t.Errorf("%s: the PATH is %s", c.Line(), c.Path)
		}
	}
	old := wsl
	t.Cleanup(func() { wsl = old })
	_ = os.Remove(link)
	_ = os.Symlink(filepath.Join(dir, "gone"), link)
	for _, in := range []struct {
		wsl  bool
		want State
	}{{false, NotHere}, {true, Closed}} {
		wsl = func() bool { return in.wsl }
		if d := find(); d.State != in.want {
			t.Errorf("a link to nowhere, WSL2 %v: %+v", in.wsl, d)
		}
	}
	_ = os.Remove(link)
	if d := find(); d.State != NotHere {
		t.Errorf("no program in WSL2: %+v", d)
	}
	w.File(link, 0o755, "#!/bin/sh\necho 'Error: unrecognized command `podman context`' >&2\nexit 125\n")
	if d := find(); d.State != NotHere {
		t.Errorf("podman's: %+v", d)
	}
}

func TestPing(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "lfp") // short, for a socket
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	at := filepath.Join(dir, "s")
	if got := ping(t.Context(), at); got != Closed {
		t.Errorf("no socket: %d", got)
	}
	l, err := net.Listen("unix", at)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, end := context.WithTimeout(t.Context(), 100*time.Millisecond) // instead of projectServiceAskMs
	defer end()
	if got := ping(ctx, at); got != Closed {
		t.Errorf("one that takes the call and says nothing: %d", got)
	}
	if os.Getuid() != 0 {
		_ = os.Chmod(at, 0)
		if got := ping(t.Context(), at); got != NoRight {
			t.Errorf("without the right: %d", got)
		}
	}
}

func TestNotes(t *testing.T) {
	w := newWorld(t)
	day := time.Now().UTC().Truncate(24 * time.Hour).UnixMilli()
	began, ended := time.Now().Add(-50*time.Hour), time.Now().Add(-49*time.Hour).Truncate(time.Millisecond)
	first := filepath.Join(w.dir, "compose.yaml")
	w.File(filepath.Join(w.dir, "compose.override.yaml"), 0o644, "name: named-in-it\n")
	w.File(filepath.Join(w.dir, "docker", "compose.yml"), 0o644, "services: {}\n")
	w.File(filepath.Join(w.dir, "docker", ".env"), 0o644, "COMPOSE_PROJECT_NAME=from-env\n")
	w.File(filepath.Join(w.dir, "supabase", "config.toml"), 0o644, "")
	labels := func(change ...string) map[string]string {
		l := dockertest.Labels("shop", w.dir, "db", first)
		for i := 0; i < len(change); i += 2 {
			l["com.docker.compose."+change[i]] = change[i+1]
		}
		return l
	}
	for _, c := range []struct {
		name string
		c    dockertest.Container
		wish []string
		want string // kind, service, the files below the project, the day; "" for no note
	}{
		{"one that runs", dockertest.Container{}, nil, "postgres db compose.yaml today"},
		{"one that he stopped", dockertest.Container{State: "exited", Finished: ended}, nil, "postgres db compose.yaml ended"},
		{"with an override", dockertest.Container{Labels: labels("project.config_files", first+","+filepath.Join(w.dir, "compose.override.yaml"))}, nil, "postgres db compose.yaml compose.override.yaml today"},
		{"Redis Stack", dockertest.Container{Image: "redis/redis-stack:7", Ports: map[string]int{"6379/tcp": 6379, "8001/tcp": 8001}}, nil, "redis db compose.yaml today"},
		{"MySQL", dockertest.Container{Image: "mariadb:11", Ports: map[string]int{"3306/tcp": 3306}}, nil, "mysql db compose.yaml today"},
		{"by Lunafold", dockertest.Container{Labels: labels("project.config_files", "-", "project.environment_file", "/dev/null")}, []string{first}, "postgres db compose.yaml today"},
		{"without the .env, by himself", dockertest.Container{Labels: labels("project.environment_file", "/dev/null")}, nil, ""},
		{"a name in a file", dockertest.Container{Labels: labels("project", "named-in-it", "project.config_files", first+","+filepath.Join(w.dir, "compose.override.yaml"))}, nil, "postgres db compose.yaml compose.override.yaml today"},
		{"a name in the .env", dockertest.Container{Labels: labels("project", "from-env", "project.config_files", filepath.Join(w.dir, "docker", "compose.yml"), "project.working_dir", filepath.Join(w.dir, "docker"))}, nil, "postgres db docker/compose.yml today"},
		{"Supabase", dockertest.Container{Image: "public.ecr.aws/supabase/postgres:17", Labels: map[string]string{"com.supabase.cli.workdir": w.dir, "com.docker.compose.project": "shop"}, Ports: map[string]int{"5432/tcp": 54322}}, nil, "supabase supabase/config.toml today"},

		{"by a description that is not Lunafold's", dockertest.Container{Labels: labels("project.config_files", "-")}, nil, ""},
		{"without Compose", dockertest.Container{Labels: map[string]string{"x": "y"}}, nil, ""},
		{"never started", dockertest.Container{State: "created", Started: time.Time{}, Restarts: -1}, nil, ""},
		{"no port", dockertest.Container{Ports: map[string]int{}}, nil, ""},
		{"another port", dockertest.Container{Ports: map[string]int{"8080/tcp": 8080}}, nil, ""},
		{"another image", dockertest.Container{Image: "me/postgres"}, nil, ""},
		{"another folder", dockertest.Container{Labels: labels("project.working_dir", w.World.Dir)}, nil, ""},
		{"another environment file", dockertest.Container{Labels: labels("project.environment_file", ".env.local")}, nil, ""},
		{"another name", dockertest.Container{Labels: labels("project", "sho")}, nil, ""},
		{"a file that is gone", dockertest.Container{Labels: labels("project.config_files", first+","+filepath.Join(w.dir, "gone.yaml"))}, nil, ""},
		{"files and the standard input", dockertest.Container{Labels: labels("project.config_files", first+",-")}, nil, ""},
		{"docker compose run", dockertest.Container{Labels: labels("oneoff", "True")}, nil, ""},
		{"an odd service", dockertest.Container{Labels: labels("service", "-x")}, nil, ""},
		{"Supabase without its file", dockertest.Container{Labels: map[string]string{"com.supabase.cli.workdir": w.World.Dir}}, nil, ""},
	} {
		one := c.c
		if one.Labels == nil {
			one.Labels = labels()
		}
		if one.Ports == nil {
			one.Ports = map[string]int{"5432/tcp": 5432}
		}
		if one.Restarts == 0 {
			one.Started = began
		}
		one.ID, one.Name, one.State, one.Image = "a1", "x", nonEmpty(one.State, "running"), nonEmpty(one.Image, "postgres:17")
		w.docker.Change(func() { w.docker.Containers = []*dockertest.Container{&one} })
		all, err := w.Containers(t.Context(), w.Machine)
		if err != nil || len(all) != 1 {
			t.Fatalf("%s: %+v, %v", c.name, all, err)
		}
		got := ""
		if n, ok := Note(all[0], c.wish); ok {
			got = strings.TrimSpace(string(n.Kind) + " " + n.Service)
			for _, f := range n.Files {
				below, _ := filepath.Rel(w.dir, f)
				got += " " + below
			}
			switch n.At {
			case day:
				got += " today"
			case ended.UnixMilli():
				got += " ended"
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	for dir, name := range map[string]string{"My Shop_2.0": "myshop_20", "_x": "x", "-a-": "a-"} {
		if !named(name, []string{filepath.Join("/none", dir, "compose.yaml")}) {
			t.Errorf("the folder %q does not give %q", dir, name)
		}
	}
}

func nonEmpty(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func TestContainers(t *testing.T) {
	w := newWorld(t)
	if all, err := w.Containers(t.Context(), w.Machine); err != nil || all != nil {
		t.Errorf("none: %+v %v", all, err)
	}
	other := &dockertest.Container{ID: "b1", Name: "other-db-1", Image: "postgres:17", State: "exited", Started: time.Now(), Labels: dockertest.Labels("other", "/other", "db", "/other/compose.yaml"),
		Ports: map[string]int{"5432/tcp": 7001}, Volumes: []string{"other_data"}}
	mine := &dockertest.Container{ID: "a1", Name: "shop-db-1", Image: "postgres:17", State: "running", Restarts: 2, Started: time.Now(), Labels: dockertest.Labels("shop", w.dir, "db", "-"), Ports: map[string]int{"5432/tcp": 7000, "9/tcp": 6999}}
	old := &dockertest.Container{ID: "c1", Name: "shop-db-2", Image: "postgres:16", State: "exited", Labels: dockertest.Labels("shop", w.dir, "db", "-")}
	w.docker.Change(func() { w.docker.Containers = []*dockertest.Container{old, other, mine} })
	w.docker.Calls()
	all, err := w.Containers(t.Context(), w.Machine)
	if err != nil || len(all) != 3 || !slices.Equal(all[2].Ports, []int{6999, 7000}) || all[2].Port != 7000 || all[2].Restarts != 2 || all[1].Port != 7001 || all[1].Volumes[0] != "other_data" {
		t.Errorf("%+v %v", all, err)
	}
	if got, want := lines(w.docker.Calls()), []string{"container ls -aq", "container inspect c1 b1 a1"}; !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
	if c, ok := Own(all, w.dir+"/", "db"); !ok || c.ID != "a1" {
		t.Errorf("the one that runs: %+v", c)
	}
	link := filepath.Join(w.World.Dir, "link")
	_ = os.Symlink(w.dir, link)
	if c, ok := Own(all, link, "db"); !ok || c.ID != "a1" {
		t.Errorf("the folder by a link: %+v", c)
	}
	for _, c := range [][2]string{{w.dir, "web"}, {w.dir, ""}, {"/none", "db"}, {"", "db"}} {
		if got, ok := Own(all, c[0], c[1]); ok {
			t.Errorf("%q: %+v", c, got)
		}
	}
}

func TestContainersWhenDockerCloses(t *testing.T) {
	w := newWorld(t)
	w.docker.Close()
	w.docker.Change(func() { w.docker.Fails["container"] = "Cannot connect to the Docker daemon" })
	if _, err := w.Containers(t.Context(), w.Machine); !errors.Is(err, ErrClosed) {
		t.Errorf("%v", err)
	}
}

func TestRead(t *testing.T) {
	w := newWorld(t)
	first, second := filepath.Join(w.dir, "docker", "compose.yml"), filepath.Join(w.dir, "docker-compose.dev.yml")
	w.File(first, 0o644, "# extends: x\nservices:\n  db: {image: postgres}\n")
	w.File(second, 0o644, "services: {}\n")
	w.docker.Change(func() { w.docker.Configs[first] = `{"name":"docker","services":{}}` })
	c, err := w.Docker.Read(t.Context(), w.Machine, []string{first, second})
	if err != nil || string(*c.json) != `{"name":"docker","services":{}}` || c.Dir != filepath.Dir(first) || c.file != "compose.yml" {
		t.Errorf("%+v %v", c, err)
	}
	calls := w.docker.Calls()
	if want := []string{"compose --profile * --project-directory " + filepath.Dir(first) + " -f " + first + " -f " + second + " config --format json"}; !slices.Equal(lines(calls), want) {
		t.Fatalf("calls %q, want %q", lines(calls), want)
	}
	env := slices.DeleteFunc(calls[0].Env, func(kv string) bool { // the shell's own
		return strings.HasPrefix(kv, "PWD=") || strings.HasPrefix(kv, "SHLVL=") || strings.HasPrefix(kv, "_=") || strings.HasPrefix(kv, "OLDPWD=")
	})
	slices.Sort(env)
	if want := []string{"COMPOSE_EXPERIMENTAL_GIT_REMOTE=0", "COMPOSE_EXPERIMENTAL_OCI_REMOTE=0", "DOCKER_HOST=unix://" + w.docker.Socket, "HOME=" + filepath.Join(w.World.Dir, "home"), "PATH=" + calls[0].Path}; !slices.Equal(env, want) {
		t.Errorf("the environment is %q", env)
	}

	// Compose's own error has values of the .env: they are nowhere.
	w.docker.Change(func() {
		w.docker.Fails["config"] = "failed to read .env: line 2: unterminated quoted value 'marked-line"
	})
	_, err = w.Docker.Read(t.Context(), w.Machine, []string{first})
	is(t, "Compose refuses", err, restore.NotRead)
	if all := why(err) + err.Error() + w.logs(); strings.Contains(all, "marked-line") || strings.Contains(all, "caller-secret") {
		t.Errorf("a value is shown: %s", all)
	}
	_, err = w.Docker.Read(t.Context(), w.Machine, []string{first, filepath.Join(w.dir, "gone.yaml")})
	if got := why(err); got != fmt.Sprint(int(restore.NotRead))+"  gone.yaml" {
		t.Errorf("a file that is gone: %q", got)
	}
	w.docker.Change(func() {
		w.docker.Fails = map[string]string{}
		w.docker.Configs[first] = `{"name":"` + strings.Repeat("x", 20_000_000) + `"}`
	})
	_, err = w.Docker.Read(t.Context(), w.Machine, []string{first})
	is(t, "20 MB", err, restore.NotRead)
}

func TestReadTakesInNoOtherFile(t *testing.T) {
	w := newWorld(t)
	at := filepath.Join(w.dir, "compose.yaml")
	for text, want := range map[string]bool{
		"services:\n  db:\n    extends:\n      file: x\n": true, "include:\n  - x.yaml\n": true, "include: [x]": true, "services: {db: {extends: {file: x}}}": true, "services:\n  db: {image: a,extends: b}": true,
		"\"include\": [x]": true, "'extends' : x": true, "? include\n: [x]": true, "\"\\x69nclude\": [x]": true, "x: &k include\n*k : [x]": true, "{\"include\"\n: [x]}": true,
		"# include: x\nservices:\n  # extends: y\n  db: {}": false, "services:\n  db:\n    <<: *base\n    image: x\n": false, "services:\n  extends-it:\n    image: x\n": false, "x: 'please include'\n": false,
		// A comment that ends where Compose's reader sees a line end, and other ways to write a key.
		"services: {}\n# a comment\rinclude: [x.yaml]\n": true, "services: {}\n# a comment\u0085include: [x.yaml]\n": true, "services: {}\n# a comment\u2028include: [x.yaml]\n": true,
		"services: {}\n# a comment\u2029include: [x.yaml]\n": true, "services: {}\n# a comment\r": true, "\ufeffinclude: [x.yaml]\n": true, "services: {}\n\ufeffinclude: [x.yaml]\n": true,
		"? \"inc\\\n  lude\"\n: [x.yaml]\nservices: {}\n": true, "services:\n  db:\n    ? \"ext\\\n      ends\"\n    : {file: x.yaml, service: db}\n": true, "? include # why\n: [x.yaml]\n": true,
		"services: {db: {image: a, ? \"ext\\\n ends\" : {file: x.yaml}}}\n": true, "!!str include: [x.yaml]\n": true, "!!binary aW5jbHVkZQ==: [x.yaml]\n": true, "services: {db: {!!binary ZXh0ZW5kcw==: {file: x.yaml}}}\n": true,
		"!<tag:yaml.org,2002:binary> aW5jbHVkZQ==: [x.yaml]\n": true, "%TAG !y! tag:yaml.org,2002:\n---\n!y!binary aW5jbHVkZQ==: [x.yaml]\n": true, "%TAG ! tag:yaml.org,2002:\n---\n!binary aW5jbHVkZQ==: [x.yaml]\n": true,
		"\xff\xfei\x00n\x00c\x00l\x00u\x00d\x00e\x00:\x00 \x00x\x00\n\x00": true, "services: {} # caf\xe9\n": true, "x: &a.b include\n*a.b : [x.yaml]\n": true,
		"{services: {}, x: \"a\n  # \", include: [x.yaml]}\n": true, "{services: {}, x: 'a\n  # ', include: [x.yaml]}\n": true,
		// What good files have.
		"\ufeffservices: {}\n": false, "services:\r\n  # include: x\r\n  db: {}\r\n": false, "services:\n  db:\n    ports: !override\n      - \"5432:5432\"\n    volumes: !reset []\n": false,
		"x: ${A:?why}\ny: hello!!world\nz: \"really ? yes\"\n": false, "x: |\n  a ? b : c\n  ls *.sql\n": false, "# say \"hello\" ? to them!!\nservices: {}\n": false, "x: caf\u00e9 # \u2026\n": false,
		"services:\n  web:\n    label_file: /dev/zero\n": true, "services: {web: {label_file: [a, b]}}": true, "x: label_files\n": false,
		"services:\n  db:\n    environment:\n      A: \"{\\\"a\\\":1}\"\n": false,
	} {
		w.File(at, 0o644, text)
		w.docker.Change(func() { w.docker.Configs[at] = "{}" })
		_, err := w.Docker.Read(t.Context(), w.Machine, []string{at})
		calls := w.docker.Calls()
		if want {
			if is(t, text, err, restore.AsksMore); why(err) != fmt.Sprint(int(restore.AsksMore), " ", restore.AnotherFile, " compose.yaml") || len(calls) != 0 {
				t.Errorf("%q: %s, %d calls", text, why(err), len(calls))
			}
		} else if err != nil {
			t.Errorf("%q: %s", text, why(err))
		}
	}
}

// Compose says the files of env_file before it opens one, and the caller looks at them.
func TestEnvFiles(t *testing.T) {
	w := newWorld(t)
	at := filepath.Join(w.dir, "compose.yaml")
	w.File(filepath.Join(w.dir, "docker", "db.env"), 0o600, "X=1\n")
	w.File(filepath.Join(w.dir, "big.env"), 0o600, strings.Repeat("#", contract.JsonBodyMaxBytes+1))
	_ = os.Symlink("db.env", filepath.Join(w.dir, "docker", "link.env"))
	const named, whole, other = "config --no-env-resolution --format json", "config --format json", "takes in another file"
	names := func(files ...string) string { // as Compose does it: absolute
		all := []string{}
		for _, f := range files {
			if !filepath.IsAbs(f) {
				f = filepath.Join(w.dir, f)
			}
			all = append(all, `{"path":"`+f+`"}`)
		}
		return `"env_file":[` + strings.Join(all, ",") + `]`
	}
	const uses, password = "services: {db: {env_file: x}}\n", `"environment":{"POSTGRES_PASSWORD":"pw"}`
	for _, c := range []struct {
		name, text      string
		db, web, more   string   // of the answer that only names them
		files           []string // that db needs, below the project
		take, end       string   // "" when it can start: without them, and after ReadEnv
		calls, callsEnd []string
	}{
		{"none", "services: {}\n", "", "", "", nil, "", "", []string{whole}, nil},
		{"in a comment alone", "# env_file: x\nservices: {}\n", password, "", "", nil, "", "", []string{named, whole}, nil},
		{"its own", uses, names("docker/db.env", "a.env", "docker/db.env"), "", "", []string{"a.env", "docker/db.env"}, other, "", []string{named}, []string{whole}},
		{"by a path that is not whole", uses, `"env_file":["docker/db.env"]`, "", "", []string{"docker/db.env"}, other, "", []string{named}, []string{whole}},
		{"of another service", uses, password, names("/dev/zero"), "", nil, "", "", []string{named}, nil},
		{"a variable without a value, beside another service's", uses, `"environment":{"POSTGRES_PASSWORD":null}`, names("docker/db.env"), "", []string{"docker/db.env"}, other, "", []string{named}, []string{whole}},
		{"one without an end, of another service", uses, names("docker/db.env"), names("/dev/zero"), "", []string{"docker/db.env"}, other, other, []string{named}, nil},
		{"one without an end, of a job", uses, names("docker/db.env"), "", `"jobs":{"x":{` + names("/dev/zero") + `}},`, []string{"docker/db.env"}, other, other, []string{named}, nil},
		{"one without an end, of a hook", uses, names("docker/db.env"), `"pre_start":[{` + names("/dev/zero") + `}]`, "", []string{"docker/db.env"}, other, other, []string{named}, nil},
		{"a link", uses, names("docker/link.env"), "", "", []string{"docker/link.env"}, other, other, []string{named}, nil},
		{"a folder", uses, names("docker"), "", "", []string{"docker"}, other, other, []string{named}, nil},
		{"a big one", uses, names("big.env"), "", "", []string{"big.env"}, other, other, []string{named}, nil},
	} {
		w.File(at, 0o644, c.text)
		answer := func(db, web string) string {
			if db != "" {
				db += ","
			}
			return `{` + c.more + `"name":"shop","services":{"db":{` + db + `"image":"postgres:17","ports":[{"target":5432,"published":"5433"}]},"web":{` + web + `}}}`
		}
		w.docker.Change(func() { w.docker.Bare[at], w.docker.Configs[at] = answer(c.db, c.web), answer(password, "") })
		calls := func(want []string) {
			t.Helper()
			var got []string
			for _, l := range lines(w.docker.Calls()) {
				got = append(got, l[strings.Index(l, "config"):])
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s: calls %q, want %q", c.name, got, want)
			}
		}
		take := func(conf Config) string {
			var e *Error
			if _, err := conf.Take("db"); errors.As(err, &e) && e.Kind == restore.AsksMore && e.File == "compose.yaml" {
				return string(e.What)
			} else if err != nil {
				return why(err)
			}
			return ""
		}
		conf, err := w.Docker.Read(t.Context(), w.Machine, []string{at})
		if err != nil {
			t.Fatalf("%s: %s", c.name, why(err))
		}
		calls(c.calls)
		var files []string
		for _, f := range conf.EnvFiles("db") {
			below, _ := filepath.Rel(w.dir, f)
			files = append(files, below)
		}
		if !slices.Equal(files, c.files) || (files == nil) != (conf.EnvFiles("db") == nil) {
			t.Errorf("%s: the files are %q, want %q", c.name, files, c.files)
		}
		if got := take(conf); got != c.take {
			t.Errorf("%s: before they are read: %q, want %q", c.name, got, c.take)
		}
		if files == nil {
			continue
		}
		conf, err = w.Docker.ReadEnv(t.Context(), w.Machine, []string{at}, conf)
		calls(c.callsEnd)
		if c.end != "" {
			if is(t, c.name, err, restore.AsksMore); !strings.Contains(why(err), c.end) {
				t.Errorf("%s: %s", c.name, why(err))
			}
		} else if got := take(conf); err != nil || got != "" || conf.EnvFiles("db") != nil {
			t.Errorf("%s: %v %q %q", c.name, err, got, conf.EnvFiles("db"))
		}
	}

	// Before 5.0 Compose opens them although it is asked not to, or does not know the option.
	for version, may := range map[string]bool{"v5.0.0": true, "5.0.1": true, "v5.6.1-desktop.1": true, "v12.0.0": true, "v2.40.3-desktop.1": false, "2.37.1+ds1-0ubuntu2~24.04.1": false, "v2.5.1": false, "v1.29.2": false, "dev": false} {
		if got := namesRe.MatchString("Docker Compose version " + version); got != may {
			t.Errorf("%s says the files alone: %v", version, got)
		}
	}
	w.docker.Change(func() { w.docker.Compose = "v2.40.3" })
	w.find()
	w.File(at, 0o644, "services: {}\n")
	_, err := w.Docker.Read(t.Context(), w.Machine, []string{at})
	if got := lines(w.docker.Calls()); err != nil || len(got) != 1 || !strings.HasSuffix(got[0], whole) {
		t.Errorf("an old Compose, and no such file: %v %q", err, got)
	}
	w.File(at, 0o644, uses)
	_, err = w.Docker.Read(t.Context(), w.Machine, []string{at})
	if got := lines(w.docker.Calls()); !strings.Contains(why(err), other) || len(got) != 0 {
		t.Errorf("an old Compose: %s %q", why(err), got)
	}
}

// A docker that starts a child and hangs, both are gone after the limit.
func TestReadThatHangs(t *testing.T) {
	w := newWorld(t)
	program, pids := filepath.Join(w.World.Dir, "hang", "docker"), filepath.Join(w.World.Dir, "pids")
	w.File(program, 0o755, "#!/bin/sh\n/bin/sleep 300 &\necho $$ $! > '"+pids+"'\nwait\n")
	d := w.Docker
	d.Program = program
	var b []byte
	for readLimit = contract.DatabaseReadMs * time.Millisecond; len(b) == 0; readLimit *= 2 { // a busy computer can need longer to begin a program at all
		if readLimit > time.Minute {
			t.Fatal("the program never began")
		}
		began := time.Now()
		if _, err := d.Read(t.Context(), w.Machine, []string{filepath.Join(w.dir, "compose.yaml")}); !errors.Is(err, ErrSlow) {
			t.Errorf("%v", err)
		}
		if took := time.Since(began); took < readLimit {
			t.Errorf("it ended after %v", took)
		}
		b, _ = os.ReadFile(pids)
	}
	for _, f := range strings.Fields(string(b)) {
		pid, _ := strconv.Atoi(f)
		for end := time.Now().Add(10 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%d still lives", pid)
			}
		}
	}
}

func TestFree(t *testing.T) {
	w := newWorld(t)
	x := w.takes(freePort(t))
	free := func(all ...Container) error { return w.Free(t.Context(), w.Machine, x, all) }
	if err := free(Container{Name: "y-db-1", Project: "y", Service: "db", Dir: "/y", Ports: []int{1}}); err != nil {
		t.Errorf("free: %v", err)
	}
	if got, want := lines(w.docker.Calls()), []string{"volume inspect shop_data"}; !slices.Equal(got, want) {
		t.Errorf("calls %q", got)
	}
	is(t, "the port of one that is stopped", free(Container{Name: "y", Ports: []int{1, x.Port}}), restore.PortTaken)
	is(t, "its container", free(Container{Name: "z", Project: "shop", Service: "db", Dir: w.dir}), restore.IsHere)
	is(t, "its container by another name of the project", free(Container{Name: "z", Project: "other", Service: "db", Dir: w.dir + "/"}), restore.IsHere)
	is(t, "its name", free(Container{Name: "shop-db-1", Project: "shop", Service: "db", Dir: w.dir}), restore.IsHere)
	if err := free(Container{Name: "shop-web-1", Project: "shop", Service: "web", Dir: w.dir}); err != nil {
		t.Errorf("beside another service of its own: %v", err)
	}
	// What another folder or project has: his `docker compose up` in this folder would take it, or be refused.
	is(t, "the project's name, of another folder", free(Container{Name: "shop-web-1", Project: "shop", Service: "web", Dir: w.World.Dir}), restore.NameTaken)
	is(t, "the same with the service", free(Container{Name: "z", Project: "shop", Service: "db", Dir: "/gone"}), restore.NameTaken)
	is(t, "its name, of a container without Compose", free(Container{Name: "shop-db-1"}), restore.NameTaken)
	x.Container = "mine"
	is(t, "its container_name, of another service", free(Container{Name: "mine", Project: "shop", Service: "web", Dir: w.dir}), restore.NameTaken)
	is(t, "its container_name, of another project", free(Container{Name: "mine", Project: "other", Service: "db", Dir: "/other"}), restore.NameTaken)
	is(t, "both", free(Container{Name: "mine", Project: "other", Service: "db", Dir: "/other"}, Container{Name: "z", Project: "shop", Service: "db", Dir: w.dir}), restore.IsHere)
	w.docker.Change(func() { w.docker.Volumes = []string{"shop_data"} })
	is(t, "its volume without a container, made by hand", free(), restore.IsHere)
	x.Volumes = []string{"none", "shop_data"}
	is(t, "one of two volumes", free(), restore.IsHere)
	w.docker.Change(func() { w.docker.VolumeOf = map[string]string{"shop_data": "shop"} })
	is(t, "its volume", free(), restore.IsHere)
	w.docker.Change(func() { w.docker.VolumeOf["shop_data"] = "other" })
	is(t, "a volume of another project", free(), restore.NameTaken)
	w.docker.Close()
	if err := free(); !errors.Is(err, ErrClosed) {
		t.Errorf("closed: %v", err)
	}
	w.docker.Open()
	server(t, x.Port, "hello")
	is(t, "somebody answers", free(), restore.PortTaken)
}

func TestFetch(t *testing.T) {
	w := newWorld(t)
	x := w.takes(7000)
	fetch := func() error { return w.Fetch(t.Context(), w.Machine, x) }
	if err := fetch(); err != nil {
		t.Fatal(err)
	}
	calls := w.docker.Calls()
	if got, want := lines(calls), []string{"image inspect --format {{.Id}} postgres:17", "compose --project-directory " + w.dir + " --env-file /dev/null -f - pull db"}; !slices.Equal(got, want) {
		t.Fatalf("calls %q, want %q", got, want)
	}
	if calls[1].Stdin != string(*x.json) {
		t.Errorf("the description is %s", calls[1].Stdin)
	}
	if err := fetch(); err != nil || len(w.docker.Calls()) != 1 {
		t.Errorf("an image that is here: %v", err)
	}
	w.docker.Change(func() {
		w.docker.Images, w.docker.Fails["pull"] = nil, "db Pulling\nno matching manifest for linux/arm64/v8 in the manifest list entries"
	})
	if got := why(fetch()); got != fmt.Sprint(int(restore.NotFetched))+`   it said "no matching manifest for linux/arm64/v8 in the manifest list entries"` {
		t.Errorf("%q", got)
	}
	free := w.Machine.Free
	w.Machine.Free = func(string) (int64, int64, error) {
		return contract.DiskReserve(100e9) + contract.DatabaseRoomBytes - 1, 100e9, nil
	}
	var full *machine.NoRoom
	w.docker.Calls()
	if err := fetch(); !errors.As(err, &full) || len(w.docker.Calls()) != 1 {
		t.Errorf("without room: %v", err)
	}
	w.Machine.Free = free
	w.docker.Change(func() { w.docker.During["pull"] = w.docker.Close })
	if err := fetch(); !errors.Is(err, ErrClosed) {
		t.Errorf("Docker closed in the middle: %v", err)
	}
	if strings.Contains(w.logs(), "marked-password") {
		t.Error("the password is in a log")
	}
	if !strings.Contains(w.logs(), "== databases.log\n=== ") {
		t.Errorf("the logs: %s", w.logs())
	}
}

// quick makes the wait for an answer short.
func quick(t *testing.T, limit time.Duration) {
	old := answerLimit
	answerLimit = limit
	t.Cleanup(func() { answerLimit = old })
}

func TestStart(t *testing.T) {
	withSix(t, true)
	w := newWorld(t)
	const rm, stop = "container rm f1", "container stop "
	up := "compose --project-directory " + w.dir + " --env-file /dev/null -f - up -d --no-deps --no-build --pull never --no-recreate db"
	for _, c := range []struct {
		name   string
		before func(x Description)
		want   string
		calls  []string // up, rm and stop
	}{
		{"it answers", func(x Description) { w.docker.During["up -d"] = func() { server(t, x.Port, "N") } }, "<nil>", []string{up}},
		{"Docker has no ::1", func(x Description) {
			w.docker.Fails["up -d"] = "bind: can't assign requested address"
			w.docker.During["up -d"] = func() { w.put(x, "created", "-") }
			w.docker.During[rm] = func() {
				w.docker.Change(func() {
					w.docker.Fails, w.docker.During["up -d"] = map[string]string{}, func() { server(t, x.Port, "S") }
				})
			}
		}, "<nil>", []string{up, rm, up}},
		{"it is refused in both", func(x Description) {
			w.docker.Fails["up -d"] = "Error response from daemon: no"
			w.docker.During["up -d"] = func() { w.put(x, "created", "-") }
		}, fmt.Sprint(int(restore.StartRefused)) + `   it said "Error response from daemon: no"`, []string{up, rm, up}},
		{"it is refused, and nothing was made", func(x Description) { w.docker.Fails["up -d"] = "no" }, fmt.Sprint(int(restore.StartRefused)) + `   it said "no"`, []string{up}},
		{"his own came in the last second", func(x Description) {
			w.docker.Fails["up -d"] = "no"
			w.docker.During["up -d"] = func() { w.his(x, "created") }
		}, fmt.Sprint(int(restore.StartRefused)) + `   it said "no"`, []string{up}},
		{"his own came before the first is taken away", func(x Description) {
			w.docker.Fails["up -d"] = "no"
			w.docker.During["up -d"] = func() { w.put(x, "created", "-") }
			w.docker.During[rm] = func() { w.his(x, "running"); server(t, x.Port, "S") }
		}, "<nil>", []string{up, rm}},
		{"his own came before the second", func(x Description) {
			w.docker.Fails["up -d"] = "no"
			w.docker.During["up -d"] = func() { w.put(x, "created", "-") }
			w.docker.During[rm] = func() {
				w.docker.Change(func() {
					w.docker.Fails, w.docker.During["up -d"] = map[string]string{}, func() { w.his(x, "running"); server(t, x.Port, "S") }
				})
			}
		}, "<nil>", []string{up, rm, up}},
		{"he starts it before it is taken away", func(x Description) {
			w.docker.Fails["up -d"] = "no"
			w.docker.During["up -d"] = func() { w.put(x, "created", "-") }
			w.docker.During[rm] = func() { w.put(x, "running", "-"); server(t, x.Port, "S") }
		}, "<nil>", []string{up, rm}},
		{"it ran once and ended", func(x Description) {
			w.docker.Fails["up -d"] = "no"
			w.docker.During["up -d"] = func() { w.put(x, "exited", "-") }
		}, fmt.Sprint(int(restore.StartRefused)) + `   it said "no"`, []string{up}},
		{"it is slow", func(x Description) { w.docker.During["up -d"] = func() { server(t, x.Port, "") } }, fmt.Sprint(int(restore.NoAnswer)), []string{up}},
		{"it starts again and again", func(x Description) {
			w.docker.During["container ls"] = func() { w.docker.Change(func() { w.docker.Containers[0].Restarts = 3 }) }
		}, fmt.Sprint(int(restore.NotStarted)), []string{up, stop}},
		{"it ended", func(x Description) {
			w.docker.During["container ls"] = func() { w.docker.Change(func() { w.docker.Containers[0].State = "exited" }) }
		}, fmt.Sprint(int(restore.NotStarted)), []string{up, stop}},
		{"his own came before the stop", func(x Description) {
			w.docker.During["container ls"] = func() { w.docker.Change(func() { w.docker.Containers[0].State = "exited" }) }
			w.docker.During[stop] = func() { w.his(x, "running") }
		}, fmt.Sprint(int(restore.NotStarted)), []string{up, stop}},
		{"his own stands there at the end, and does not run", func(x Description) {
			w.docker.During["container ls"] = func() { w.his(x, "exited") }
		}, fmt.Sprint(int(restore.NotStarted)), []string{up}},
		{"Docker closes", func(x Description) {
			w.docker.During["up -d"] = w.docker.Close
			w.docker.Fails["container ls"] = "Cannot connect"
		}, ErrClosed.Error(), []string{up}},
	} {
		t.Run(c.name, func(t *testing.T) {
			quick(t, 500*time.Millisecond)
			w.docker.Open()
			x := w.takes(freePort(t))
			w.docker.Change(func() {
				w.docker.Containers, w.docker.Fails, w.docker.During = nil, map[string]string{}, map[string]func(){}
				c.before(x)
			})
			w.docker.Calls()
			err := w.Start(t.Context(), w.Machine, x)
			if got := why(err); got != c.want {
				t.Errorf("%q, want %q", got, c.want)
			}
			var got []string
			for _, call := range w.docker.Calls() {
				switch l := call.Line(); {
				case call.Args[0] == "compose":
					want := string(*x.json)
					if slices.Contains(got, rm) {
						want = string(*x.four)
					}
					if got = append(got, l); call.Stdin != want {
						t.Errorf("%s got %s", l, call.Stdin)
					}
				case strings.HasPrefix(l, stop):
					if got = append(got, stop); l == stop+"e5" || l == stop+"shop-db-1" {
						t.Errorf("it stops his own, or what has the name by then: %s", l)
					}
				case call.Args[1] == "rm":
					got = append(got, l)
				}
			}
			w.docker.Change(func() {
				if all := w.docker.Containers; strings.HasPrefix(c.name, "his own") && (len(all) != 1 || all[0].ID != "e5" || all[0].State != w.state) {
					t.Errorf("his own is not as it was: %+v", all)
				}
			})
			if !slices.Equal(got, c.calls) {
				t.Errorf("calls\n %q, want\n %q", got, c.calls)
			}
			if err != nil && strings.Contains(why(err), "marked") || strings.Contains(w.logs(), "marked-password") {
				t.Error("the password is shown")
			}
		})
	}
	t.Run("a stop in the middle", func(t *testing.T) {
		w.docker.Open()
		w.docker.Change(func() {
			w.docker.Containers, w.docker.Fails, w.docker.During = nil, map[string]string{}, map[string]func(){}
		})
		ctx, end := context.WithTimeout(t.Context(), 400*time.Millisecond)
		defer end()
		if err := w.Start(ctx, w.Machine, w.takes(freePort(t))); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%v", err)
		}
		for _, l := range lines(w.docker.Calls()) {
			if strings.Contains(l, " stop ") || strings.Contains(l, " rm ") {
				t.Errorf("it stopped: %s", l)
			}
		}
	})
}

// his makes x's container as his own `docker compose up` does it, in place of any other.
func (w *world) his(x Description, state string) {
	w.put(x, state, filepath.Join(w.dir, "compose.yaml"))
	w.docker.Change(func() { w.docker.Containers[0].ID, w.state = "e5", state })
}

// put makes x's container as one that somebody started with files.
func (w *world) put(x Description, state, files string) {
	w.docker.Change(func() {
		one := &dockertest.Container{ID: "f1", Name: "shop-db-1", Image: x.Image, State: state, Labels: dockertest.Labels(x.Project, x.Dir, x.Service, files), Ports: map[string]int{"5432/tcp": x.Port}}
		if state != "created" {
			one.Started = time.Now()
		}
		w.docker.Containers = []*dockertest.Container{one}
	})
}

// He can point his Docker to another machine in the middle: each call says the address that Find saw.
func TestEachCallNamesItsDocker(t *testing.T) {
	withSix(t, true)
	quick(t, 200*time.Millisecond)
	w := newWorld(t)
	at, x := filepath.Join(w.dir, "compose.yaml"), w.takes(freePort(t))
	if w.Docker = Find(t.Context(), w.Machine, nil, "/none"); w.State != Runs {
		t.Fatalf("%+v", w.Docker)
	}
	w.docker.Change(func() {
		w.docker.Host, w.docker.Configs[at] = "tcp://10.0.0.5:2375", "{}"
		w.docker.Containers = []*dockertest.Container{{ID: "a1"}}
		w.docker.Fails["up -d"] = "bind: can't assign requested address"
		w.docker.During["up -d"] = func() { w.put(x, "created", "-") }
		w.docker.During["container rm"] = func() {
			w.docker.Change(func() { w.docker.Fails, w.docker.During["up -d"] = map[string]string{}, func() {} })
		}
	})
	all, err := w.Containers(t.Context(), w.Machine)
	_, err2 := w.Docker.Read(t.Context(), w.Machine, []string{at})
	if err := errors.Join(err, err2, w.Free(t.Context(), w.Machine, x, all), w.Fetch(t.Context(), w.Machine, x)); err != nil {
		t.Fatal(why(err))
	}
	w.docker.Change(func() {
		w.docker.During["container ls"] = func() {
			w.docker.Change(func() {
				if one := w.docker.Containers[0]; one.State == "running" {
					one.State = "exited"
				}
			})
		}
	})
	is(t, "the start", w.Start(t.Context(), w.Machine, x), restore.NotStarted)
	seen := map[string]bool{}
	for _, c := range w.docker.Calls() {
		what := c.Args[0] + " " + c.Args[1]
		for _, word := range []string{"version", "config", "pull", "up"} {
			if c.Args[0] == "compose" && slices.Contains(c.Args, word) {
				what = word
			}
		}
		seen[what] = true
		want := []string{"DOCKER_HOST=unix://" + w.docker.Socket}
		if what == "context inspect" { // it asks for the address
			want = nil
		}
		if got := slices.DeleteFunc(slices.Clone(c.Env), func(v string) bool { return !strings.HasPrefix(v, "DOCKER_HOST=") }); !slices.Equal(got, want) {
			t.Errorf("%s names its Docker: %q", what, got)
		}
	}
	for _, what := range []string{"context inspect", "version", "container ls", "container inspect", "config", "volume inspect", "image inspect", "pull", "up", "container rm", "container stop"} {
		if !seen[what] {
			t.Errorf("no %s among %v", what, seen)
		}
	}
}

func TestFirstBytes(t *testing.T) {
	const pg, rd = contract.DatabasePostgres, contract.DatabaseRedis
	ssl := "\x00\x00\x00\x08\x04\xd2\x16\x2f"
	for _, c := range []struct {
		name, says string
		kind       contract.DatabaseKind
		want       Answer
		heard      string
	}{
		{"Postgres", "N", pg, Answers, ssl}, {"Postgres with TLS", "S", pg, Answers, ssl}, {"another server", "HTTP/1.1 400 Bad Request", pg, Another, ssl},
		{"Docker's proxy while it starts", "", pg, Another, ssl}, {"an error of Postgres", "E", pg, Another, ssl},
		{"Redis", "+PONG\r\n", rd, Answers, "PING\r\n"}, {"Redis with a password", "-NOAUTH Authentication required.\r\n", rd, Answers, "PING\r\n"}, {"Redis for itself alone", "-DENIED Redis is", rd, Answers, "PING\r\n"},
		{"Redis in two parts", "+PO|NG\r\n", rd, Answers, "PING\r\n"}, {"not Redis", "-ERR x", rd, Another, "PING\r\n"}, {"half of it", "+PO", rd, Another, "PING\r\n"}, {"Postgres to Redis's question", "", rd, Another, "PING\r\n"},
	} {
		port := freePort(t)
		heard := server(t, port, c.says)
		if got := Ask(t.Context(), c.kind, port); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
		if got := heard(); got != c.heard {
			t.Errorf("%s heard %q", c.name, got)
		}
	}
	if got := Ask(t.Context(), pg, freePort(t)); got != Nobody {
		t.Errorf("nobody: %d", got)
	}
	port := freePort(t)
	server(t, port, "-")
	ctx, end := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer end()
	if got := Ask(ctx, pg, port); got != Another {
		t.Errorf("one that says nothing: %d", got)
	}
	if got := Ask(t.Context(), contract.DatabaseMySQL, port); got != Another {
		t.Errorf("a kind that Lunafold does not start: %d", got)
	}
	if got := Ask(t.Context(), pg, 5432); got != Nobody { // the switch of the tests
		t.Errorf("a usual port: %d", got)
	}
}

var realData = Data // before TestMain takes it away

func TestHad(t *testing.T) {
	old := Data
	t.Cleanup(func() { Data = old })
	home, prefix, data := t.TempDir(), t.TempDir(), t.TempDir()
	Data = map[contract.DatabaseKind][]string{contract.DatabasePostgres: {filepath.Join(data, "postgresql")}, contract.DatabaseRedis: {filepath.Join(data, "redis")}}
	if b, _ := json.Marshal(Had(home, "", prefix)); string(b) != "[]" {
		t.Errorf("nothing: %s", b)
	}
	if !slices.Contains(realData[contract.DatabasePostgres], "/Library/PostgreSQL") {
		t.Errorf("the folder of the installer for a Mac is not among %q", realData)
	}
	for place, want := range map[string]string{prefix + "/var/postgresql@17": "[postgres]", prefix + "/var/postgres": "[postgres]", prefix + "/var/db/redis": "[redis]", prefix + "/var/db/valkey": "[redis]",
		prefix + "/etc/redis.conf": "[redis]", prefix + "/etc/valkey.conf": "[redis]", home + "/Library/Application Support/Postgres": "[postgres]", data + "/postgresql": "[postgres]", data + "/redis": "[redis]"} {
		if err := os.MkdirAll(filepath.Dir(place), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nowhere", place); err != nil { // a link counts too
			t.Fatal(err)
		}
		if got := fmt.Sprint(Had(home, "/none", prefix)); got != want { // no Homebrew has its program there
			t.Errorf("%s: %s", place, got)
		}
		if strings.HasPrefix(place, prefix) {
			if got := slices.Concat(Had(home), Had(home, ""), Had(home, "/none")); len(got) != 0 {
				t.Errorf("%s without its folder: %v", place, got)
			}
		}
		_ = os.Remove(place)
	}
}
