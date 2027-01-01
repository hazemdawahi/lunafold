//go:build unix

package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/databases/dockertest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// databaseWorld is a readyWorld whose Docker is a stand-in.
type databaseWorld struct {
	*readyWorld
	docker *dockertest.Docker
	d      *Daemon
	c      *control.Client
	stop   func()
}

func newDatabaseWorld(t *testing.T) *databaseWorld {
	w := &databaseWorld{readyWorld: newReadyWorld(t), docker: dockertest.New(t)}
	databases.Apart(w.docker.Program)
	t.Cleanup(func() { databases.Apart("") })
	return w
}

func (w *databaseWorld) start() {
	w.t.Helper()
	w.d, w.c, w.stop = w.run(nil)
}

// again looks until the daemon says so.
func (w *databaseWorld) again(ok func(control.Back) bool) control.Back {
	w.t.Helper()
	w.d.ready.wake()
	return w.until(w.c, ok)
}

// looks waits for two whole looks: what they do not do, none does.
func (w *databaseWorld) looks() {
	w.t.Helper()
	for range 2 {
		w.d.ready.look(w.t.Context())
		w.d.ready.wake()
		w.soon(func() bool { return len(w.d.ready.working()) == 0 && !w.busy() })
	}
}

func (w *databaseWorld) busy() bool {
	w.d.ready.mu.Lock()
	defer w.d.ready.mu.Unlock()
	return len(w.d.ready.starting) > 0
}

// counts waits until the daemon says so many projects ready: a computer whose back.json is done has no counts in its answer.
func (w *databaseWorld) counts(here, all int) (f restore.Facts) {
	w.t.Helper()
	w.d.ready.wake()
	w.soon(func() bool {
		f = restore.Facts{}
		w.d.ready.fill(&f)
		return !f.Coming && f.Ready == restore.Count{Here: here, All: all}
	})
	return f
}

const secret = "marked-password"

// freePort is a port of this computer where nobody answers.
func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// answers makes a server at a port that begins as Postgres and as Redis do, until the test or its end closes it.
func answers(t *testing.T, port int) (end func()) {
	l, err := net.Listen("tcp", fmt.Sprint("127.0.0.1:", port))
	if err != nil {
		t.Error(err)
		return func() {}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				first, _ := bufio.NewReader(c).Peek(4)
				if string(first) == "PING" {
					_, _ = c.Write([]byte("+PONG\r\n"))
				} else {
					_, _ = c.Write([]byte("N"))
				}
			}()
		}
	}()
	t.Cleanup(func() { l.Close() })
	return func() { l.Close() }
}

// composed is a project with a Postgres in its Compose file, which ran on the old laptop, and with no package to bring.
func (w *databaseWorld) composed(name string, hours, port int) {
	files := map[string]string{"compose.yaml": "services:\n  db:\n    image: postgres:17\n    ports: [\"" + fmt.Sprint(port) + ":5432\"]\n"}
	w.project(name, hours, files)
	w.config(name, "postgres:17", port, "")
	w.note(name+"/compose.yaml", "db", contract.DatabasePostgres)
}

// config is what Compose says of the project's file.
func (w *databaseWorld) config(name, image string, port int, more string) {
	w.docker.Change(func() {
		w.docker.Configs[w.folder(name+"/compose.yaml")] = fmt.Sprintf(`{"name":%q,"services":{"db":{"image":%q,"environment":{"POSTGRES_PASSWORD":%q},`+
			`"ports":[{"mode":"ingress","target":5432,"published":"%d","protocol":"tcp"}],"volumes":[{"type":"volume","source":"data","target":"/var/lib/postgresql/data"}]%s}},`+
			`"volumes":{"data":{"name":"%s_data"}}}`, name, image, secret, port, more, name)
	})
}

func (w *databaseWorld) note(file, service string, kind contract.DatabaseKind) {
	w.list.Databases = append(w.list.Databases, contract.ListedDatabase{SpaceID: w.spaceID, Files: []string{file}, Service: service, Kind: kind, At: time.Now().UnixMilli()})
	w.tell()
}

// container is one of the owner's own.
func (w *databaseWorld) container(project, service, image, state string, port, inside int) *dockertest.Container {
	c := &dockertest.Container{ID: fmt.Sprintf("%064d", time.Now().UnixNano()), Name: project + "-" + service + "-1", Image: image, State: state, Started: time.Now().Add(-time.Hour),
		Ports: map[string]int{fmt.Sprint(inside, "/tcp"): port}, Labels: dockertest.Labels(project, w.folder(project), service, w.folder(project+"/compose.yaml"))}
	w.docker.Change(func() { w.docker.Containers = append(w.docker.Containers, c) })
	return c
}

// did are the calls that make something, and those that look right before them, since the last time. One more look may read the
// files once more: that is one "config".
func (w *databaseWorld) did() (all []string) {
	for _, c := range w.docker.Calls() {
		for _, word := range []string{"config", "pull", "up", "stop"} {
			if slices.Contains(c.Args, word) && (word != "config" || len(all) == 0 || all[len(all)-1] != word) {
				all = append(all, word)
			}
		}
	}
	return all
}

func (w *databaseWorld) states() string {
	var m readyMemory
	_ = json.Unmarshal([]byte(w.memory()), &m)
	var all []string
	for _, one := range m.Databases {
		all = append(all, string(one.State))
	}
	slices.Sort(all)
	return strings.Join(all, " ")
}

func told(words string) func(control.Back) bool {
	return func(b control.Back) bool {
		return slices.ContainsFunc(b.Told, func(n restore.Note) bool { return strings.Contains(n.Text, words) })
	}
}

func both(all ...func(control.Back) bool) func(control.Back) bool {
	return func(b control.Back) bool {
		return !slices.ContainsFunc(all, func(ok func(control.Back) bool) bool { return !ok(b) })
	}
}

// environment.md §11.7, the whole way: its .env, then Docker, then the image, then the one start.
func TestADatabaseComesToAComputerThatJoined(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	for name, text := range shop("") {
		w.file("shop/"+name, text)
	}
	w.proof("shop")
	w.docker.Close()
	w.envFiles = []contract.ValuesFile{{ValuesFileRef: contract.ValuesFileRef{SpaceID: w.spaceID, Root: "shop", Name: ".env"}, By: oldLaptop, At: 1, Left: "tracked", Copies: []contract.ValuesCopy{}}}
	env, memory := w.folder("shop/.env"), filepath.Join(w.paths.StateDir, "ready.json")
	w.docker.Watch = []string{env, memory}
	w.docker.During["up -d"] = func() { answers(t, port) }
	if err := os.Mkdir(databases.App, 0o755); err != nil {
		t.Fatal(err)
	}
	w.start()
	b := w.until(w.c, noted("shop: its Postgres starts by itself once its .env is here. See it: lunafold back"))
	if !readyAre(0, 1)(b) || !w.has("shop/node_modules/odd") {
		t.Errorf("ready %+v", b.Restore)
	}
	if did := w.did(); len(did) != 0 {
		t.Errorf("before the .env: %q", did)
	}
	w.until(w.c, in(contract.RestoreEverything))

	before := w.d.ready.reads(t.Context())
	w.file("shop/.env", "POSTGRES_PASSWORD="+secret+"\n")
	if w.d.ready.reads(t.Context()) == before {
		t.Error("the next look would come minutes after the .env")
	}
	b = w.again(noted("shop: its Postgres starts by itself once Docker runs here. See it: lunafold back"))
	if len(b.Notes) != 1 || b.Notes[0].Fix != "open -a Docker" {
		t.Errorf("notes %+v", b.Notes)
	}
	w.d.ready.looking.Lock()
	before = w.d.ready.reads(t.Context())
	w.docker.Open()
	if w.d.ready.reads(t.Context()) != before {
		t.Error("Docker is asked more than once in a minute")
	}
	w.d.ready.watched.at = time.Now().Add(-contract.ComputerInstallQuietMs * time.Millisecond)
	for end := time.Now().Add(time.Minute); w.d.ready.reads(t.Context()) == before; { // a busy computer can need longer than projectServiceAskMs for the answer
		if time.Now().After(end) {
			t.Error("nothing wakes a look once Docker runs")
			break
		}
		w.d.ready.watched.at = time.Time{}
	}
	w.d.ready.looking.Unlock()
	w.docker.Calls()
	b = w.again(both(readyAre(1, 1), quiet, told("The database of shop started empty. Run its migrations, or bring the data from your other computer.")))
	if len(b.Now) != 0 || len(b.Told) != 1 {
		t.Errorf("now %+v, told %+v", b.Now, b.Told)
	}
	calls, order := w.docker.Calls(), []string{}
	for _, c := range calls {
		if c.Args[0] == "compose" && c.Files[env] == "" {
			t.Errorf("%s: before the .env", c.Line())
		}
		if slices.Contains(c.Args, "up") {
			var m readyMemory
			if _ = json.Unmarshal([]byte(c.Files[memory]), &m); len(m.Databases) != 1 {
				t.Fatalf("on the disk before the start: %s", c.Files[memory])
			}
			for _, one := range m.Databases {
				if one.State != isBegun {
					t.Errorf("on the disk before the start: %s", one.State)
				}
			}
		}
		for _, word := range []string{"ls", "config", "pull", "up"} {
			if slices.Contains(c.Args, word) {
				order = append(order, word)
			}
		}
	}
	// Docker is asked again after the fetch, and it starts once. One more look, before the fetch, in between or after the start, asks once more.
	if !regexp.MustCompile(`^((ls|config) )*config( ls)* pull( ls)+ up( ls)*$`).MatchString(strings.Join(order, " ")) {
		t.Errorf("order %q", order)
	}
	logs, _ := filepath.Glob(filepath.Join(w.paths.LogDir, "project", "*"))
	for _, name := range append(logs, memory) {
		if data, _ := os.ReadFile(name); strings.Contains(string(data), secret) {
			t.Errorf("%s has the password", name)
		}
	}
}

// What was up once is over: he stopped it, he removed it, and no start of the daemon brings it back.
func TestADatabaseStartsOnce(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	end := func() {}
	w.docker.During["up -d"] = func() { end = answers(t, port) }
	w.start()
	w.until(w.c, both(readyAre(1, 1), in(contract.RestoreEverything)))
	if did := w.did(); !slices.Equal(did, []string{"config", "pull", "up"}) {
		t.Errorf("did %q", did)
	}
	end()
	for i, change := range []func(){func() { w.docker.Containers[0].State = "exited" }, func() {}, func() { w.docker.Containers, w.docker.Volumes = nil, nil }} {
		w.stop()
		w.docker.Change(change)
		w.start()
		w.counts(1, 1)
		w.looks()
		if did := w.did(); len(did) > 0 {
			t.Errorf("start %d: %q", i, did)
		}
	}
	// A project that comes later starts nothing. It is said, with the command.
	other := freePort(t)
	w.change(func() { w.composed("blog", 2, other) })
	f := w.counts(1, 2)
	if len(f.Notes) != 1 || f.Notes[0].Text != fmt.Sprintf("blog: it needs Postgres on port %d, and nothing answers there.", other) ||
		!strings.HasSuffix(f.Notes[0].Fix, "/blog && docker compose up -d db") {
		t.Errorf("notes %+v", f.Notes)
	}
	w.looks()
	if did := w.did(); len(did) != 0 {
		t.Errorf("a project that came later: %q", did)
	}
	answers(t, other)
	w.counts(2, 2)
}

// What keeps a start back, each with its line, and that nothing is fetched for it.
func TestWhatKeepsADatabaseFromStarting(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(w *databaseWorld, port int)
		line string
		fix  string // its end
	}{
		{"a file of a server", func(w *databaseWorld, _ int) { w.server("shop/compose.yaml") },
			"shop: its Postgres waits for you, since compose.yaml was changed on a server.", "/shop && docker compose up -d db"},
		{"a file that is a link", func(w *databaseWorld, _ int) {
			w.file("elsewhere.yaml", "services: {}\n")
			_ = os.Remove(w.folder("shop/compose.yaml"))
			if err := os.Symlink("../elsewhere.yaml", w.folder("shop/compose.yaml")); err != nil {
				w.t.Fatal(err)
			}
		}, "shop: its Postgres waits for you, since compose.yaml takes in another file.", "docker compose up -d db"},
		{"more than a database", func(w *databaseWorld, port int) { w.config("shop", "postgres:17", port, `,"privileged":true`) },
			"shop: its Postgres waits for you, since compose.yaml gives it more rights.", "docker compose up -d db"},
		{"its volume", func(w *databaseWorld, _ int) { w.docker.Volumes = []string{"shop_data"} },
			"shop: its Postgres waits for you, since one is here already and does not run.", "docker compose up -d db"},
		{"its container, stopped", func(w *databaseWorld, port int) { w.container("shop", "db", "postgres:17", "exited", port, 5432) },
			"shop: its Postgres waits for you, since one is here already and does not run.", "docker compose up -d db"},
		{"its container's name, of another project", func(w *databaseWorld, port int) {
			w.config("shop", "postgres:17", port, `,"container_name":"postgres"`)
			w.container("blog", "db", "postgres:17", "running", freePort(w.t), 5432).Name = "postgres"
		}, "shop: its Postgres waits for you, since another project uses its name here.", ""},
		{"a stopped container with its port", func(w *databaseWorld, port int) { w.container("other", "x", "nginx", "exited", port, 80) },
			"its Postgres wants port PORT, which another program has here.", ""},
		{"somebody at its port", func(w *databaseWorld, port int) { answers(w.t, port) },
			"its Postgres wants port PORT, which another program has here.", ""},
		{"his own Postgres, closed", func(w *databaseWorld, _ int) {
			w.config("shop", "postgres:17", 5432, "")
			w.file("../Library/Application Support/Postgres/x", "")
		}, "shop: its Postgres wants port 5432, which your own Postgres has here.", ""},
		{"no Compose", func(w *databaseWorld, _ int) { w.docker.NoCompose = true },
			"shop: its Postgres starts by itself once Docker Compose is here. See it: lunafold back", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.composed("shop", 1, port)
			c.set(w, port)
			w.start()
			line := strings.ReplaceAll(c.line, "PORT", fmt.Sprint(port))
			// The first look can come before the connection, and Compose is missing only at the second.
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
				if b, err := w.c.Back(t.Context()); err == nil && noted(line)(b) {
					break
				}
				w.d.ready.wake()
			}
			b := w.until(w.c, noted(line))
			if len(b.Notes) != 1 || !strings.HasSuffix(b.Notes[0].Fix, c.fix) || (c.fix == "") != (b.Notes[0].Fix == "") || !readyAre(0, 1)(b) {
				t.Errorf("notes %+v, ready %+v", b.Notes, b.Restore.Ready)
			}
			w.looks()
			if did := w.did(); slices.Contains(did, "pull") || slices.Contains(did, "up") {
				t.Errorf("did %q", did)
			}
			it := w.one(w.c)
			if !it.Yours || it.Command != b.Notes[0].Fix || w.states() != "waits" {
				t.Errorf("item %+v, %s", it, w.states())
			}
		})
	}
}

// The index has a file under the place where it lies. So a file that lies behind a folder that is a link, or that the index does
// not have, may be a server's, and nothing says so.
func TestAFileThatTheIndexDoesNotName(t *testing.T) {
	for _, c := range []struct {
		name, file string
		set        func(w *databaseWorld)
		line       string
	}{
		{"a server wrote it", "shop/docker/compose.yaml", func(w *databaseWorld) {
			w.file("shop/docker/compose.yaml", "services: {}\n")
			w.server("shop/docker/compose.yaml")
		}, "shop: its Postgres waits for you, since compose.yaml was changed on a server."},
		{"behind a link", "shop/docker/compose.yaml", func(w *databaseWorld) {
			w.file("shop/x/compose.yaml", "services: {}\n")
			if err := os.Symlink("x", w.folder("shop/docker")); err != nil {
				w.t.Fatal(err)
			}
			w.server("shop/x/compose.yaml", "shop/docker")
		}, "shop: its Postgres waits for you, since compose.yaml takes in another file."},
		{"not in the index", "shop/node_modules/compose.yaml", func(w *databaseWorld) { w.file("shop/node_modules/compose.yaml", "services: {}\n") },
			"shop: its Postgres waits for you, since compose.yaml takes in another file."},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.project("shop", 1, map[string]string{"notes.txt": "x"})
			c.set(w)
			w.note(c.file, "db", contract.DatabasePostgres)
			w.config("shop", "postgres:17", port, "")
			w.docker.Configs[w.folder(c.file)] = w.docker.Configs[w.folder("shop/compose.yaml")]
			w.docker.During["up -d"] = func() { answers(t, port) }
			w.start()
			b := w.until(w.c, noted(c.line))
			w.looks()
			if did := w.did(); len(did) != 0 || w.states() != "waits" || !readyAre(0, 1)(b) {
				t.Errorf("did %q, %s", did, w.states())
			}
		})
	}
}

// Only the .env beside the Compose file holds a start up, and a hub that does not answer has no line.
func TestTheEnvironmentFileOfADatabase(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.envFiles = []contract.ValuesFile{{ValuesFileRef: contract.ValuesFileRef{SpaceID: w.spaceID, Root: "shop", Name: ".env.test"}, Names: []string{"A"}, By: oldLaptop, Copies: []contract.ValuesCopy{}},
		{ValuesFileRef: contract.ValuesFileRef{SpaceID: w.spaceID, Root: "shop", Name: "web/.env"}, Names: []string{"A"}, By: oldLaptop, Copies: []contract.ValuesCopy{}},
		{ValuesFileRef: contract.ValuesFileRef{SpaceID: w.spaceID, Root: "shop", Name: ".env"}, Names: []string{"A"}, By: "dev_01test", Copies: []contract.ValuesCopy{}}}
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	w.until(w.c, readyAre(1, 1))
	if did := w.did(); !slices.Equal(did, []string{"config", "pull", "up"}) {
		t.Errorf("did %q", did)
	}
}

// The fetch takes minutes: what he does meanwhile counts, and there is no start.
func TestHeStartsHisOwnDuringTheFetch(t *testing.T) {
	for _, c := range []struct {
		name string
		then func(w *databaseWorld, port int)
		want string
	}{
		{"his container", func(w *databaseWorld, port int) {
			w.container("shop", "db", "postgres:17", "running", port, 5432)
			answers(w.t, port)
		}, "up"},
		{"his no", func(w *databaseWorld, _ int) {
			w.d.ready.mu.Lock()
			defer w.d.ready.mu.Unlock()
			w.d.ready.endWishes(projectKey(w.spaceID, "shop"))
		}, "over"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.composed("shop", 1, port)
			w.docker.During["pull"] = func() { c.then(w, port) }
			w.start()
			b := w.until(w.c, readyAre(1, 1))
			w.looks()
			if did := w.did(); slices.Contains(did, "up") || len(b.Told) != 0 || w.states() != c.want {
				t.Errorf("did %q, told %+v, %s", did, b.Told, w.states())
			}
		})
	}
}

// A file that changes during the fetch is read again: what starts is what it says now.
func TestTheFileChangesDuringTheFetch(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	first := true
	w.docker.During["pull"] = func() {
		if first {
			w.file("shop/compose.yaml", "services: {db: {image: \"postgres:18\"}}\n")
			w.config("shop", "postgres:18", port, "")
		}
		first = false
	}
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	w.until(w.c, readyAre(1, 1))
	if did := w.did(); !slices.Equal(did, []string{"config", "pull", "config", "pull", "up"}) || w.docker.Containers[0].Image != "postgres:18" {
		t.Errorf("did %q", did)
	}
}

// `n` ends it for good: a Docker that he opens later changes nothing.
func TestHeSaysNoToADatabase(t *testing.T) {
	w := newDatabaseWorld(t)
	w.composed("shop", 1, freePort(t))
	w.docker.Close()
	w.start()
	w.until(w.c, noted("once Docker runs here"))
	it := w.one(w.c)
	if err := w.c.BackLookYes(t.Context(), it.ID); contract.CodeOf(err) != contract.CodeBadRequest {
		t.Errorf("a yes to a database: %v", err)
	}
	if err := w.c.BackLookNot(t.Context(), it.ID); err != nil {
		t.Fatal(err)
	}
	w.until(w.c, both(readyAre(1, 1), quiet))
	w.docker.Open()
	w.looks()
	w.stop()
	w.start()
	if f := w.counts(1, 1); len(f.Notes) != 0 {
		t.Errorf("notes %+v", f.Notes)
	}
	w.looks()
	if did := w.did(); len(did) != 0 {
		t.Errorf("did %q", did)
	}
}

// Two projects want one port: the one used last has it, both count, and one quiet line says how to change over.
func TestTwoProjectsWithOnePort(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("blog", 9, port)
	w.composed("shop", 1, port)
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	b := w.until(w.c, both(readyAre(2, 2), quiet, told("blog and shop use the same port. One of them can run at a time.")))
	i := slices.IndexFunc(b.Told, func(n restore.Note) bool { return n.How == restore.ToChange })
	if len(b.Told) != 2 || i < 0 || !strings.Contains(b.Told[i].Fix, "/shop && docker compose stop db && cd ") || !strings.HasSuffix(b.Told[i].Fix, "/blog && docker compose up -d db") {
		t.Errorf("told %+v", b.Told)
	}
	w.looks()
	did := w.did()
	if n := len(slices.DeleteFunc(slices.Clone(did), func(s string) bool { return s != "up" })); n != 1 {
		t.Errorf("did %q", did)
	}
}

// He links another folder while a look goes on, or after it: what it saw still has its files, and the daemon does not end.
func TestHeLinksAnotherFolder(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("blog", 9, port)
	w.composed("shop", 1, port)
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	b := w.until(w.c, both(readyAre(2, 2), quiet, told("use the same port")))
	r := w.d.ready
	r.looking.Lock() // no look sees the other one yet
	defer r.looking.Unlock()
	if err := config.Update(w.paths.ConfigFile, func(c *contract.LaptopConfig) error {
		c.Spaces = []contract.LocalSpace{{SpaceID: contract.NewID(contract.IDPrefixSpace, time.Unix(1_800_000_100, 0)), Path: t.TempDir(), Name: "other"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var f restore.Facts
	if r.fill(&f); !slices.Equal(f.Told, b.Told) {
		t.Errorf("told %+v, before %+v", f.Told, b.Told)
	}
	for _, p := range r.seen {
		one, _ := r.wishOf(p.wishes[0])
		one.start = start{State: isWaiting}
		if s := r.newDatabaseLook(t.Context(), r.seen).step(p, one); s.State != isUp && s.State != isOver {
			t.Errorf("%s: %+v", p.path, s)
		}
	}
}

// Nothing is "done" while a list is on its way: its database would have no wish.
func TestTheListComesAnHourLater(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	list := w.list
	w.composed("shop", 1, port)
	all := w.list.Databases
	w.list = list
	w.tell()
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.back.Setup.All = 1
	w.start()
	w.until(w.c, func(b control.Back) bool { return b.Facts != nil && b.Facts.Listed })
	w.looks()
	if strings.Contains(w.marker(), backDone) || w.states() != "" {
		t.Fatalf("marker %s, %s", w.marker(), w.states())
	}
	w.list.Databases = all
	w.tell()
	w.change(func() { w.back.Setup.Here = 1 })
	w.again(both(readyAre(1, 1), in(contract.RestoreEverything)))
	if w.states() != "up" {
		t.Errorf("wishes %s", w.states())
	}
}

// A `docker` on the PATH is no database: the project is ready once something of the kind answered at the port of its .env.
func TestAProjectWithADatabaseIsNotReadyBefore(t *testing.T) {
	w := newDatabaseWorld(t)
	first, second := freePort(t), freePort(t)
	w.m.File(filepath.Join(w.m.Bin, "docker"), 0o755, "#!/bin/sh\n")
	w.m.File(filepath.Join(w.m.Bin, "psql"), 0o755, "#!/bin/sh\n")
	w.project("shop", 1, shop(""))
	w.proof("shop")
	w.project("api", 2, map[string]string{"notes.txt": "x", ".env": fmt.Sprintf("REDIS_URL=redis://localhost:%d\n", first)}) // no package to bring
	w.file("shop/.env", fmt.Sprintf("DATABASE_URL=postgres://u:%s@localhost:%d/shop\n", secret, first))
	w.start()
	b := w.until(w.c, noted(fmt.Sprintf("shop: it needs Postgres on port %d, and nothing answers there.", first)))
	if !readyAre(0, 2)(b) || len(b.Notes) != 2 || b.Notes[0].Fix != "" {
		t.Errorf("notes %+v, ready %+v", b.Notes, b.Restore.Ready)
	}
	w.file("shop/.env", fmt.Sprintf("DATABASE_URL=postgres://u:%s@localhost:%d/shop?longer=1\n", secret, second)) // no index says so
	w.again(noted(fmt.Sprintf("shop: it needs Postgres on port %d, and nothing answers there.", second)))
	end := answers(t, second)
	w.again(readyAre(1, 2))
	end()
	w.stop()
	w.start()
	w.counts(1, 2) // for good
	if len(w.did()) != 0 || strings.Contains(w.memory(), secret) {
		t.Error("something was started, or kept")
	}
}

// An image that does not come: once more by itself after an hour, and from the second time with the command.
func TestAnImageThatDoesNotCome(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.docker.Fails[" pull "] = "no matching manifest for linux/arm64/v8"
	w.start()
	const said = `shop: its Postgres did not come (Docker said "no matching manifest for linux/arm64/v8").`
	b := w.until(w.c, noted(said+" It is tried again by itself."))
	w.looks()
	if did := w.did(); len(b.Notes) != 1 || b.Notes[0].Fix != "" || strings.Count(strings.Join(did, " "), "pull") != 1 {
		t.Errorf("notes %+v, did %q", b.Notes, did)
	}
	due := func() {
		w.d.ready.mu.Lock()
		defer w.d.ready.mu.Unlock()
		for key, one := range w.d.ready.mem.Databases {
			one.Next = time.Now().Add(-time.Second)
			w.d.ready.mem.Databases[key] = one
		}
	}
	due()
	b = w.again(func(b control.Back) bool { return noted(said)(b) && !strings.Contains(b.Notes[0].Text, "tried again") })
	if !strings.HasSuffix(b.Notes[0].Fix, "/shop && docker compose up -d db") || b.Notes[0].How != restore.ToSee {
		t.Errorf("notes %+v", b.Notes)
	}
	due()
	w.docker.Change(func() { clear(w.docker.Fails) })
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.again(readyAre(1, 1))
}

// A Docker that closes in the middle of a fetch is no failure, and the fetch goes on when it runs again.
func TestDockerClosesDuringTheFetch(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.docker.Fails[" pull "] = "Cannot connect to the Docker daemon"
	w.docker.During[" pull "] = func() { w.docker.Close() }
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	w.until(w.c, noted("shop: its Postgres starts by itself once Docker runs here."))
	w.docker.Change(func() { clear(w.docker.Fails); delete(w.docker.During, " pull ") })
	w.docker.Open()
	w.again(readyAre(1, 1))
	if did := w.did(); strings.Count(strings.Join(did, " "), "pull") != 2 {
		t.Errorf("did %q", did)
	}
}

// The disk is full before the fetch, and gets room.
func TestNoRoomForADatabase(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.docker.Close()
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	w.until(w.c, noted("once Docker runs here"))
	w.free.Store(1e9)
	w.docker.Open()
	b := w.again(noted("shop: not enough room"))
	if len(b.Notes) != 1 || slices.Contains(w.did(), "pull") {
		t.Errorf("notes %+v", b.Notes)
	}
	before := w.d.ready.reads(t.Context())
	w.free.Store(90e9)
	if w.d.ready.reads(t.Context()) == before {
		t.Error("nothing wakes a look once there is room")
	}
	w.again(readyAre(1, 1))
}

// A daemon that ended between "begun" and the answer asks its container, and starts nothing when there is one.
func TestAStopInTheMiddleOfAStart(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(w *databaseWorld, port int)
		here int // of its one project
		line string
		fix  string
		ups  int
		want string
	}{
		{"it answers", func(w *databaseWorld, port int) {
			w.container("shop", "db", "postgres:17", "running", port, 5432)
			answers(w.t, port)
		}, 1, "The database of shop started empty. Run its migrations, or bring the data from your other computer.", "", 0, "up"},
		{"it ended", func(w *databaseWorld, port int) { w.container("shop", "db", "postgres:17", "exited", port, 5432) },
			0, "shop: its Postgres did not start.", "/shop && docker compose up -d db", 0, "failed"},
		{"it runs and says nothing", func(w *databaseWorld, port int) { w.container("shop", "db", "postgres:17", "running", port, 5432) },
			0, "shop: its Postgres does not answer.", "/shop && docker compose logs db", 0, "failed"},
		{"nothing was made", func(w *databaseWorld, port int) { w.docker.During["up -d"] = func() { answers(w.t, port) } },
			1, "The database of shop started empty. Run its migrations, or bring the data from your other computer.", "", 1, "up"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.composed("shop", 1, port)
			w.docker.Close()
			w.start()
			w.until(w.c, noted("once Docker runs here"))
			w.stop()
			var m readyMemory
			if err := json.Unmarshal([]byte(w.memory()), &m); err != nil {
				t.Fatal(err)
			}
			for key, one := range m.Databases {
				one.start = start{State: isBegun, Since: time.Now(), Port: port}
				m.Databases[key] = one
			}
			data, _ := json.Marshal(m)
			if err := os.WriteFile(filepath.Join(w.paths.StateDir, "ready.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			c.set(w, port)
			w.docker.Open()
			w.start()
			f := w.counts(c.here, 1)
			if all := append(f.Notes, f.Told...); len(all) != 1 || all[0].Text != c.line || !strings.HasSuffix(all[0].Fix, c.fix) {
				t.Errorf("lines %+v", all)
			}
			w.looks()
			if ups := strings.Count(strings.Join(w.did(), " "), "up"); ups != c.ups || w.states() != c.want {
				t.Errorf("%d starts, %s", ups, w.states())
			}
		})
	}
}

// Docker closes while a database starts, or Lunafold is switched off there: it is said, with the command that starts it, and
// nothing starts it a second time.
func TestAStartThatEndsInTheMiddle(t *testing.T) {
	for _, off := range []bool{false, true} {
		t.Run(fmt.Sprint("switched off: ", off), func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.composed("shop", 1, port)
			w.docker.During["up -d"] = func() {
				if off {
					w.setting(false)
					w.d.ready.wake()
					time.Sleep(time.Second) // the call is ended before Docker answers it
					return
				}
				w.docker.Close()
				const gone = "Cannot connect to the Docker daemon"
				w.docker.Change(func() { w.docker.Fails[" up "], w.docker.Fails["container"] = gone, gone })
			}
			w.docker.Close()
			w.start()
			w.until(w.c, noted("once Docker runs here"))
			w.docker.Open()
			w.d.ready.wake()
			w.soon(func() bool { return w.states() == "begun" && !w.busy() && w.d.ready.on() != off })
			if off {
				time.Sleep(time.Second)
			}
			w.docker.Change(func() {
				w.docker.Containers = nil
				clear(w.docker.During)
				clear(w.docker.Fails)
			})
			w.container("shop", "db", "postgres:17", "created", port, 5432) // as far as it came
			w.did()
			if off {
				w.setting(true)
			} else {
				w.docker.Open()
			}
			b := w.again(noted("shop: its Postgres did not start."))
			if len(b.Notes) != 1 || !strings.HasSuffix(b.Notes[0].Fix, "/shop && docker compose up -d db") {
				t.Errorf("notes %+v", b.Notes)
			}
			w.looks()
			if did := w.did(); len(did) != 0 || w.states() != "failed" {
				t.Errorf("did %q, %s", did, w.states())
			}
		})
	}
}

// Supabase and MySQL have a line until their container runs, also after everything else is back.
func TestDatabasesThatLunafoldDoesNotStart(t *testing.T) {
	w := newDatabaseWorld(t)
	w.project("shop", 1, map[string]string{"supabase/config.toml": "[db]\nport = 54322\n"})
	w.note("shop/supabase/config.toml", "", contract.DatabaseSupabase)
	w.project("old", 2, map[string]string{"compose.yaml": "services: {}\n"})
	w.note("old/compose.yaml", "sql", contract.DatabaseMySQL)
	w.formulae()
	w.list.Homebrew.Formulae = []contract.HomebrewPackage{{Name: "supabase", Version: "2", Tap: "supabase/tap"}}
	w.tell()
	w.docker.Close()
	w.start()
	b := w.until(w.c, noted("shop: its Supabase waits for you. Start Docker first."))
	if !readyAre(0, 2)(b) || len(b.Notes) != 2 || !strings.HasPrefix(b.Notes[0].Fix, "brew install supabase/tap/supabase && cd ") || !strings.HasSuffix(b.Notes[0].Fix, "/shop && supabase start") ||
		b.Notes[1].Text != "old: its MySQL waits for you. Start Docker first." || !strings.HasSuffix(b.Notes[1].Fix, "/old && docker compose up -d sql") {
		t.Errorf("notes %+v", b.Notes)
	}
	w.until(w.c, in(contract.RestoreEverything))
	w.docker.Open()
	w.again(noted("shop: its Supabase waits for you."))
	w.container("old", "sql", "mysql:9", "running", 3306, 3306)
	w.docker.Change(func() {
		w.docker.Containers = append(w.docker.Containers, &dockertest.Container{ID: strings.Repeat("a", 64), Name: "supabase_db_shop", Image: "public.ecr.aws/supabase/postgres:17",
			State: "running", Started: time.Now(), Labels: map[string]string{"com.docker.compose.project": "shop", "com.supabase.cli.workdir": w.folder("shop")}})
	})
	w.again(both(readyAre(2, 2), quiet))
	if did := w.did(); len(did) != 0 {
		t.Errorf("did %q", did)
	}
}

// Homebrew's Postgres ran on the other Mac as a service: it comes, and is started once.
func TestADatabaseOfHomebrew(t *testing.T) {
	for _, his := range []bool{false, true} {
		t.Run(fmt.Sprint("his own was here: ", his), func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.project("shop", 1, shop(""))
			w.proof("shop")
			prefix := filepath.Join(w.m.Dir, "homebrew")
			homebrew.Places = []string{prefix}
			w.brew(prefix, `if [ "$1" = services ]; then exit 0; fi`)
			w.m.File(filepath.Join(prefix, "var", "postgresql@18", "postgresql.conf"), 0o644, fmt.Sprintf("port = %d\n", port))
			if !his { // its settings come with it
				data := filepath.Join(prefix, "var")
				if err := os.Rename(data, data+".later"); err != nil {
					t.Fatal(err)
				}
				w.brew(prefix, `if [ "$1" = services ]; then exit 0; fi; mv '`+data+`.later' '`+data+`' 2>/dev/null`)
			}
			asked := filepath.Join(w.m.Dir, "psql.log")
			w.m.File(filepath.Join(prefix, "opt", "postgresql@18", "bin", "psql"), 0o755, "#!/bin/sh\necho x >> '"+asked+"'\necho '"+filepath.Join(prefix, "var", "postgresql@18")+"'\n")
			if !his { // a project that names its port is ready once it answers: its role and its database come with his data
				w.file("shop/.env", fmt.Sprintf("DATABASE_URL=postgres://shop:%s@localhost:%d/shop\n", secret, port))
			}
			w.formulae("postgresql@18")
			w.list.Homebrew.Formulae[0].Started = true
			w.tell()
			w.start()
			started := func() (n int) {
				for _, l := range w.m.Calls() {
					if strings.HasPrefix(l, "brew services start postgresql@18") {
						n++
					}
				}
				return n
			}
			if his {
				w.until(w.c, both(readyAre(1, 1), in(contract.RestoreEverything)))
				w.looks()
				if n := started(); n != 0 || strings.Contains(w.memory(), "formulae") {
					t.Errorf("%d starts of his own", n)
				}
				return
			}
			w.soon(func() bool { return strings.Contains(w.memory(), `"begun"`) })
			answers(t, port)
			b := w.until(w.c, both(readyAre(1, 1), told("postgresql@18 started empty. Bring its data from your other computer if you need it.")))
			w.stop()
			w.start()
			w.counts(1, 1)
			w.looks()
			if isThere(asked) {
				t.Error("his Postgres was asked with psql")
			}
			if n := started(); n != 1 || len(b.Notes) != 0 {
				t.Errorf("%d starts, notes %+v", n, b.Notes)
			}
		})
	}
}

// What the old computer writes down, and what keeps it.
func TestTheNotesOfDatabases(t *testing.T) {
	w := newListWorld(t)
	d := dockertest.New(t)
	databases.Apart(d.Program)
	t.Cleanup(func() { databases.Apart("") })
	w.d.opts.Env[0] += ":/usr/bin:/bin" // of the stand-in
	brew := filepath.Join(w.home, "brew")
	homebrew.Places = []string{brew}
	w.write("brew/bin/brew", "#!/bin/sh\n")
	w.write("brew/Cellar/postgresql@18/18.1/INSTALL_RECEIPT.json", `{"installed_on_request":true,"source":{"tap":"homebrew/core"}}`)
	for _, p := range []string{"shop", "mono", "mono/inner", "site"} {
		w.project(p, 1)
	}
	for _, f := range []string{"shop/compose.yaml", "mono/inner/compose.yaml", "outside/compose.yaml", "site/supabase/config.toml"} {
		w.write("work/"+f, "services: {}\n")
	}
	w.write("work/shop/.env", "POSTGRES_PASSWORD="+secret+"\n")
	if err := os.Symlink(filepath.Join(w.space.Path, "shop"), filepath.Join(w.space.Path, "mono", "shop")); err != nil {
		t.Fatal(err)
	}
	hour := time.Now().Add(-time.Hour)
	add := func(project, folder, image string, inside int, more func(*dockertest.Container)) *dockertest.Container {
		dir := filepath.Join(w.space.Path, filepath.FromSlash(folder))
		c := &dockertest.Container{ID: fmt.Sprintf("%064d", len(d.Containers)+1), Name: project + "-db-1", Image: image, State: "running", Started: hour,
			Ports: map[string]int{fmt.Sprint(inside, "/tcp"): 15432 + len(d.Containers)}, Labels: dockertest.Labels(project, dir, "db", filepath.Join(dir, "compose.yaml"))}
		if more != nil {
			more(c)
		}
		d.Containers = append(d.Containers, c)
		return c
	}
	d.Change(func() {
		add("shop", "shop", "postgres:17", 5432, nil)
		add("inner", "mono/inner", "mongo:8", 27017, func(c *dockertest.Container) { c.State, c.Finished = "exited", hour })
		add("outside", "outside", "redis:8", 6379, nil)
		add("shop", "mono/shop", "postgres:17", 5432, nil) // behind a link
		add("site", "site", "x", 1, func(c *dockertest.Container) {
			c.Labels = map[string]string{"com.docker.compose.project": "site", "com.supabase.cli.workdir": filepath.Join(w.space.Path, "site")}
		})
	})
	w.pass()
	files := func() (all []string) {
		for _, n := range w.list.Databases {
			all = append(all, n.Files[0]+" "+n.Service+" "+string(n.Kind))
		}
		slices.Sort(all)
		return all
	}
	want := []string{"mono/inner/compose.yaml db mongodb", "shop/compose.yaml db postgres", "site/supabase/config.toml  supabase"}
	if got := files(); !slices.Equal(got, want) {
		t.Fatalf("notes %q", got)
	}
	if w.list.Homebrew.Formulae[0].Started {
		t.Error("a formula that no file starts")
	}
	w.write("Library/LaunchAgents/homebrew.mxcl.postgresql@18.plist", "")
	d.Close()
	w.pass()
	if got := files(); !slices.Equal(got, want) || !w.list.Homebrew.Formulae[0].Started {
		t.Errorf("with Docker closed: %q, %+v", got, w.list.Homebrew.Formulae)
	}
	data, _ := json.Marshal(w.list)
	kept, _ := os.ReadFile(w.d.list.file)
	if all := string(data) + string(kept); strings.Contains(all, secret) || strings.Contains(all, "1543") {
		t.Errorf("the list says too much: %s", all)
	}
	// Taken away in the evening, it stays; without its file it goes, and after its days too.
	d.Open()
	d.Change(func() { d.Containers = nil })
	w.start()
	if w.pass(); !slices.Equal(files(), want) {
		t.Errorf("after `down`: %q", files())
	}
	if err := os.Remove(filepath.Join(w.space.Path, "shop", "compose.yaml")); err != nil {
		t.Fatal(err)
	}
	if w.pass(); slices.Contains(files(), want[1]) || len(files()) != 2 {
		t.Errorf("without its file: %q", files())
	}
	w.clock.Advance((contract.ComputerProjectDays + 1) * 24 * time.Hour)
	if w.pass(); len(files()) != 0 {
		t.Errorf("after its days: %q", files())
	}
}

// A container that Lunafold started has no files in its labels: they come from its wish.
func TestTheNoteOfADatabaseThatLunafoldStarted(t *testing.T) {
	w := newListWorld(t)
	d := dockertest.New(t)
	databases.Apart(d.Program)
	t.Cleanup(func() { databases.Apart("") })
	w.d.opts.Env[0] += ":/usr/bin:/bin" // of the stand-in
	w.project("shop", 1)
	w.write("work/shop/compose.yaml", "services: {}\n")
	n := contract.ListedDatabase{SpaceID: w.space.SpaceID, Files: []string{"shop/compose.yaml"}, Service: "db", Kind: contract.DatabasePostgres, At: 1}
	w.d.ready.mem.Databases = map[string]wish{"x": {ListedDatabase: n, start: start{State: isUp}}}
	d.Change(func() {
		for _, service := range []string{"db", "other"} {
			d.Containers = append(d.Containers, &dockertest.Container{ID: strings.Repeat(service[:1], 64), Name: service, Image: "postgres:17", State: "running", Started: time.Now(),
				Ports: map[string]int{"5432/tcp": 15432}, Labels: dockertest.Labels("shop", filepath.Join(w.space.Path, "shop"), service, "-")})
		}
	})
	w.d.list.pass(context.Background())
	if len(w.list.Databases) != 1 || w.list.Databases[0].Service != "db" || !slices.Equal(w.list.Databases[0].Files, n.Files) {
		t.Errorf("notes %+v", w.list.Databases)
	}
}

// A first computer never asks for a start: it has no wish and no line.
func TestAFirstComputerStartsNoDatabase(t *testing.T) {
	w := newDatabaseWorld(t)
	w.composed("shop", 1, freePort(t))
	w.devices = w.devices[2:]
	w.start()
	w.soon(func() bool { return strings.Contains(w.marker(), backDone) })
	w.d.ready.wake()
	time.Sleep(200 * time.Millisecond)
	b, err := w.c.Back(t.Context())
	if err != nil || len(b.Notes)+len(b.Told) != 0 || len(w.did()) != 0 || w.memory() != "" {
		t.Errorf("%v, %+v, %q", err, b, w.memory())
	}
}

// `lunafold back --off` ends a fetch and starts nothing. What was not made goes on once it is on again.
func TestOffEndsTheFetch(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.docker.During["pull"] = func() {
		w.setting(false)
		w.d.ready.wake()
		w.soon(func() bool { return !w.busy() }) // the program of the fetch was ended
	}
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	w.soon(func() bool { return strings.Contains(w.states(), "waits") && w.d.ready.on() == false && !w.busy() })
	time.Sleep(200 * time.Millisecond)
	if did := w.did(); slices.Contains(did, "up") || w.states() != "waits" || strings.Contains(w.memory(), `"times"`) {
		t.Errorf("did %q, %s", did, w.memory())
	}
	w.docker.Change(func() { delete(w.docker.During, "pull") })
	w.setting(true)
	w.counts(1, 1)
}

// A service that the file does not have any more is no database of the project, and one that he renamed is asked at its port.
func TestADatabaseThatTheFileHasNoMore(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.docker.Configs[w.folder("shop/compose.yaml")] = `{"name":"shop","services":{"web":{"image":"nginx"}}}`
	w.start()
	b := w.until(w.c, noted(fmt.Sprintf("shop: it needs Postgres on port %d, and nothing answers there.", port)))
	if !readyAre(0, 1)(b) || w.states() != "" {
		t.Errorf("ready %+v, %s", b.Restore.Ready, w.states())
	}
	w.until(w.c, in(contract.RestoreEverything))
}

// Which notes become wishes, of several computers whose clocks differ.
func TestWishes(t *testing.T) {
	w := newListWorld(t)
	r, now := w.d.ready, time.Now()
	ago := func(days int) int64 { return now.AddDate(0, 0, -days).UnixMilli() }
	for _, p := range []string{"shop", "blog", "gone", "no", "idle"} {
		w.project(p, 1)
	}
	for _, f := range []string{"shop/compose.yaml", "shop/more.yaml", "blog/compose.yaml", "no/compose.yaml", "idle/compose.yaml"} {
		w.write("work/"+f, "services: {}\n")
	}
	n := func(at int64, service string, files ...string) contract.ListedDatabase {
		return contract.ListedDatabase{SpaceID: w.space.SpaceID, Files: files, Service: service, Kind: contract.DatabasePostgres, At: at}
	}
	lists := map[string]contract.ToolingManifest{
		"a": {Databases: []contract.ListedDatabase{n(ago(3), "db", "shop/compose.yaml"), n(ago(contract.ComputerProjectDays+1), "old", "shop/compose.yaml"), n(ago(1), "db", "gone/compose.yaml"), n(ago(1), "db", "no/compose.yaml")}},
		"b": {Databases: []contract.ListedDatabase{n(ago(1), "db", "shop/compose.yaml", "shop/more.yaml"), n(ago(-1), "db", "blog/compose.yaml"), n(ago(1), "db", "idle/compose.yaml"), n(ago(1), "x", "shop/compose.yaml", "blog/compose.yaml")}},
	}
	// What Docker has on the other computers, also of a project whose files are not here yet. One of long ago does not count.
	w.project("late", ago(1))
	w.project("aged", ago(contract.ComputerProjectDays+1))
	redis, mysql := n(ago(1), "db", "late/compose.yaml"), n(ago(1), "db", "aged/compose.yaml")
	redis.Kind, mysql.Kind = contract.DatabaseRedis, contract.DatabaseMySQL
	lists["c"] = contract.ToolingManifest{Databases: []contract.ListedDatabase{redis, mysql}}
	key := func(p string) string { return projectKey(w.space.SpaceID, p) }
	r.mem.Projects[key("no")] = projectMemory{NoDatabases: true}
	use := func() (all []*readyProject) {
		for _, p := range []string{"shop", "blog", "gone", "no"} {
			all = append(all, &readyProject{key: key(p), space: w.space.SpaceID, path: p, root: w.space.Path, dir: filepath.Join(w.space.Path, p)})
		}
		return all
	}
	if in := r.wishes(now, use(), w.projects, lists, false); len(r.mem.Databases) != 0 || !in[contract.DatabaseRedis] || in[contract.DatabaseMySQL] {
		t.Errorf("after everything was back: %+v, in Docker %v", r.mem.Databases, in)
	}
	all := use()
	r.wishes(now, all, w.projects, lists, true)
	if len(r.mem.Databases) != 2 || len(all[0].wishes) != 1 || len(all[1].wishes) != 1 {
		t.Fatalf("wishes %+v", r.mem.Databases)
	}
	if one := r.mem.Databases[all[0].wishes[0]]; one.At != ago(1) || len(one.Files) != 2 || one.State != isWaiting {
		t.Errorf("of two computers %+v", one)
	}
	r.moveWish(all[0].wishes[0], start{State: isWaiting}, start{State: isUp})
	lists["b"].Databases[0].At, lists["b"].Databases[0].Files = ago(0), []string{"shop/compose.yaml"}
	r.wishes(now, use(), w.projects, lists, true)
	if one := r.mem.Databases[all[0].wishes[0]]; one.State != isUp || len(one.Files) != 2 {
		t.Errorf("one that was up: %+v", one)
	}
}
