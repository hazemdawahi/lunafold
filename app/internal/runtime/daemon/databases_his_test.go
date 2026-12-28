//go:build unix

package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/homebrew"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// What is the owner's own, on a computer that joined: his databases, his no, and the files that a server wrote.

// usual makes port the one where the owner's own database of a kind answers: nobody is asked at the real one.
func usual(t *testing.T, kind contract.DatabaseKind, port int) {
	was := usualPort[kind]
	usualPort[kind] = port
	t.Cleanup(func() { usualPort[kind] = was })
}

// databaseBrew is a stand-in of Homebrew whose databases bring their settings, and whose services are files in LaunchAgents.
type databaseBrew struct {
	w           *databaseWorld
	prefix      string
	fails       string // while this file is there, no install goes well
	busy        string // while this one is, another program has Homebrew's lock
	port, agent string
}

// homebrew has the old laptop start these as services. Homebrew itself is not here before comes, and they answer at port.
func (w *databaseWorld) homebrew(port int, formulae ...string) *databaseBrew {
	b := &databaseBrew{w: w, prefix: filepath.Join(w.m.Dir, "homebrew"), port: fmt.Sprint(port), agent: filepath.Join(w.opts.Home, "Library", "LaunchAgents")}
	b.fails, b.busy = filepath.Join(w.m.Dir, "brew.fails"), filepath.Join(w.m.Dir, "brew.busy")
	homebrew.Places = []string{b.prefix}
	if len(formulae) > 0 {
		w.formulae(formulae...)
		for i := range w.list.Homebrew.Formulae {
			w.list.Homebrew.Formulae[i].Started = homebrew.Database(w.list.Homebrew.Formulae[i].Name) != ""
		}
		w.tell()
	}
	return b
}

func (b *databaseBrew) comes() {
	b.w.brew(b.prefix, `
if [ "$1" = services ] && [ -e '`+b.busy+`' ]; then echo 'Please wait for it to finish or terminate it to continue.' >&2; exit 1; fi
if [ "$1" = services ]; then mkdir -p '`+b.agent+`'; echo > '`+b.agent+`/homebrew.mxcl.'$name.plist; exit 0; fi
if [ -e '`+b.fails+`' ]; then echo 'Error: no bottle' >&2; exit 1; fi
case $name in
postgresql*) mkdir -p '`+b.prefix+`/var/'$name; echo 'port = `+b.port+`' > '`+b.prefix+`/var/'$name/postgresql.conf ;;
*) mkdir -p '`+b.prefix+`/etc'; echo 'port `+b.port+`' > '`+b.prefix+`/etc/'$name.conf ;;
esac`)
}

// byHand is what an install of the owner's own leaves, with its data.
func (b *databaseBrew) byHand(formula string) {
	b.w.m.File(filepath.Join(b.prefix, "var", formula, "postgresql.conf"), 0o644, "port = "+b.port+"\n")
	b.w.m.File(filepath.Join(b.prefix, "Cellar", formula, "1", "INSTALL_RECEIPT.json"), 0o644, `{"installed_on_request":true,"source":{"tap":"homebrew/core"}}`)
}

func (b *databaseBrew) here(formula string) bool {
	return isThere(filepath.Join(b.prefix, "Cellar", formula))
}

// did are the calls of brew that begin so, since the test began. World.Calls would take their file away, and with it a line that
// comes in that moment.
func (b *databaseBrew) did(words string) (n int) {
	all, _ := os.ReadFile(filepath.Join(b.w.m.Dir, "calls"))
	for l := range strings.Lines(string(all)) {
		if strings.HasPrefix(l, "brew "+words) {
			n++
		}
	}
	return n
}

// formula is how far one of Homebrew's is, as ready.json has it.
func (w *databaseWorld) formula(name string) startState {
	var m readyMemory
	_ = json.Unmarshal([]byte(w.memory()), &m)
	return m.Formulae[name].State
}

func lines(b control.Back) (all []string) {
	for _, n := range slices.Concat(b.Notes, b.Told) {
		all = append(all, n.Text)
	}
	return all
}

// A command that starts something from the project's own files never stands there without a word when a server wrote one of
// them. While nobody can say it, there is no line.
func TestACommandForAServersFile(t *testing.T) {
	const his, mysql = "ghcr.io/somebody/postgres:17", "mysql:9"
	for _, c := range []struct {
		name, file, image string
		set               func(w *databaseWorld, port int)
		line, fix         string
	}{
		{"no note", "compose.yaml", his, func(*databaseWorld, int) {},
			"shop: its Postgres waits for you, since compose.yaml was changed on a server.", "/shop && docker compose up -d db"},
		{"a MySQL", "compose.yaml", mysql, func(w *databaseWorld, _ int) { w.note("shop/compose.yaml", "db", contract.DatabaseMySQL) },
			"shop: its MySQL waits for you, since compose.yaml was changed on a server.", "/shop && docker compose up -d db"},
		{"a MySQL, and Docker is closed", "compose.yaml", mysql, func(w *databaseWorld, _ int) {
			w.note("shop/compose.yaml", "db", contract.DatabaseMySQL)
			w.docker.Close()
		}, "shop: its MySQL waits for you, since compose.yaml was changed on a server.", "/shop && docker compose up -d db"},
		{"a Postgres that is here and stopped", "compose.yaml", his, func(w *databaseWorld, port int) {
			w.note("shop/compose.yaml", "db", contract.DatabasePostgres)
			w.container("shop", "db", "postgres:17", "exited", port, 5432)
		}, "shop: its Postgres waits for you, since compose.yaml was changed on a server.", "/shop && docker compose up -d db"},
		{"a Supabase", "supabase/config.toml", "", func(w *databaseWorld, _ int) { w.note("shop/supabase/config.toml", "", contract.DatabaseSupabase) },
			"shop: its Supabase waits for you, since config.toml was changed on a server.", "/shop && supabase start"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.project("shop", 1, map[string]string{c.file: fmt.Sprintf("services:\n  db:\n    image: %s\n    privileged: true\n    ports: [\"%d:5432\"]\n", c.image, port)})
			w.server("shop/" + c.file)
			c.set(w, port)
			w.old = true
			w.start()
			w.until(w.c, readyAre(0, 1))
			w.looks()
			if b, err := w.c.Back(t.Context()); err != nil || len(b.Notes) != 0 {
				t.Errorf("while the index is not read: %v, %+v", err, b.Notes)
			}
			w.change(func() { w.old = false })
			b := w.again(noted(c.line))
			if len(b.Notes) != 1 || b.Notes[0].How != restore.LookFirst || !strings.HasSuffix(b.Notes[0].Fix, c.fix) {
				t.Errorf("notes %+v", b.Notes)
			}
			if did := w.did(); len(did) != 0 {
				t.Errorf("did %q", did)
			}
		})
	}
}

// The same of a start that failed, once a server changes the file, and of a file that nobody could read.
func TestACommandAfterAFailure(t *testing.T) {
	w := newDatabaseWorld(t)
	w.composed("shop", 1, freePort(t))
	w.docker.Fails[" up "] = "Error response from daemon: no"
	w.start()
	b := w.until(w.c, noted("shop: its Postgres did not start (Docker said"))
	if !strings.HasSuffix(b.Notes[0].Fix, "/shop && docker compose up -d db") || b.Notes[0].How != restore.ToSee {
		t.Errorf("notes %+v", b.Notes)
	}
	w.file("shop/compose.yaml", "services: {db: {image: x}}\n")
	w.server("shop/compose.yaml")
	w.again(noted("shop: its Postgres waits for you, since compose.yaml was changed on a server."))
	if err := os.Remove(w.folder("shop/compose.yaml")); err != nil {
		t.Fatal(err)
	}
	if f := w.counts(1, 1); len(f.Notes) != 0 { // the project has no such database any more
		t.Errorf("notes %+v", f.Notes)
	}
	w.file("shop/compose.yaml", "services: {db: {image: x}}\n")
	w.looks()
	if did := w.did(); strings.Count(strings.Join(did, " "), "up") != 1 || w.states() != "over" {
		t.Errorf("did %q, %s", did, w.states())
	}

	w.stop()
	w = newDatabaseWorld(t)
	w.composed("shop", 1, freePort(t))
	w.file("shop/compose.yaml", "services: {db: {image: x, privileged: true}}\n#"+strings.Repeat("x", contract.JsonBodyMaxBytes))
	w.start()
	b = w.until(w.c, noted("shop: its Postgres waits for you, since Docker cannot read compose.yaml."))
	if !strings.HasSuffix(b.Notes[0].Fix, "/shop && docker compose config -q") {
		t.Errorf("notes %+v", b.Notes)
	}
}

// The files of an env_file belong to the project like the Compose file, and Compose opens none of them before Lunafold looked.
func TestTheFilesOfAnEnvFile(t *testing.T) {
	const text = "services: {db: {image: \"postgres:17\", env_file: %s}}\n"
	begin := func(t *testing.T, file string) (*databaseWorld, func(...string)) {
		w := newDatabaseWorld(t)
		port := freePort(t)
		w.composed("shop", 1, port)
		at := w.folder("shop/compose.yaml")
		w.file("shop/compose.yaml", fmt.Sprintf(text, file))
		w.docker.Bare[at] = fmt.Sprintf(`{"name":"shop","services":{"db":{"image":"postgres:17","env_file":[{"path":%q}]}}}`, w.folder("shop/"+file))
		w.docker.During["up -d"] = func() { answers(t, port) }
		return w, func(want ...string) {
			t.Helper()
			if did := w.did(); !slices.Equal(did, want) {
				t.Errorf("did %q", did)
			}
		}
	}
	link := func(w *databaseWorld) {
		w.file("shop/x/db.env", "A=1\n")
		if err := os.Symlink("x", w.folder("shop/env")); err != nil {
			w.t.Fatal(err)
		}
		w.server("shop/x/db.env", "shop/env")
	}
	const other = "shop: its Postgres waits for you, since compose.yaml takes in another file."
	for _, c := range []struct {
		name, file string
		set        func(w *databaseWorld)
		line       string // "": it starts
	}{
		{"a server wrote it", "db.env", func(w *databaseWorld) { w.file("shop/db.env", "A=1\n"); w.server("shop/db.env") },
			"shop: its Postgres waits for you, since db.env was changed on a server."},
		{"behind a link", "env/db.env", link, other},
		{"outside of the project", "../db.env", func(w *databaseWorld) { w.file("db.env", "A=1\n") }, other},
		{"not in the index", "node_modules/db.env", func(w *databaseWorld) { w.file("shop/node_modules/db.env", "A=1\n") }, other},
		{"the .env", ".env", func(w *databaseWorld) { w.file("shop/.env", "A=1\n") }, ""},
		{"one that is not here", "db.env", func(*databaseWorld) {}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, did := begin(t, c.file)
			c.set(w)
			w.start()
			if c.line == "" {
				w.until(w.c, readyAre(1, 1))
				did("config", "pull", "up")
				return
			}
			w.until(w.c, noted(c.line))
			for _, call := range w.docker.Calls() { // before looks: each look may ask it again
				if slices.Contains(call.Args, "config") && !slices.Contains(call.Args, "--no-env-resolution") {
					t.Errorf("Compose opened it: %s", call.Line())
				}
			}
			w.looks()
			if all := w.did(); slices.Contains(all, "pull") || slices.Contains(all, "up") || w.states() != "waits" {
				t.Errorf("did %q, %s", all, w.states())
			}
		})
	}
	t.Run("it changes during the fetch", func(t *testing.T) {
		w, did := begin(t, "db.env")
		w.file("shop/db.env", "A=1\n")
		first := true
		w.docker.During["pull"] = func() {
			if first {
				w.file("shop/db.env", "A=12\n")
			}
			first = false
		}
		w.start()
		w.until(w.c, readyAre(1, 1))
		did("config", "pull", "config", "up") // the image is here now
	})
}

// What the owner installs after the join is his: his port stays free, running or not.
func TestHisOwnDatabaseCameLater(t *testing.T) {
	for _, c := range []struct {
		name string
		his  func(w *databaseWorld, b *databaseBrew)
	}{
		{"by an installer", func(w *databaseWorld, _ *databaseBrew) {
			w.file("../Library/Application Support/Postgres/var-18/PG_VERSION", "18\n")
		}},
		{"by Homebrew, as a service", func(w *databaseWorld, b *databaseBrew) {
			b.comes()
			b.byHand("postgresql@17")
			w.file("../Library/LaunchAgents/homebrew.mxcl.postgresql@17.plist", "")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			usual(t, contract.DatabasePostgres, port)
			w.composed("shop", 1, port)
			w.docker.During["up -d"] = func() { answers(t, port) }
			w.docker.Close()
			b := w.homebrew(5432)
			w.start()
			w.until(w.c, noted("once Docker runs here"))
			c.his(w, b)
			w.looks() // one that began before his came can still run: with Docker there it would fetch the image, and only then see his
			w.docker.Open()
			w.again(noted(fmt.Sprintf("shop: its Postgres wants port %d, which your own Postgres has here.", port)))
			w.looks()
			if did := w.did(); slices.Contains(did, "pull") || slices.Contains(did, "up") {
				t.Errorf("did %q", did)
			}
		})
	}
	t.Run("during the fetch", func(t *testing.T) {
		w := newDatabaseWorld(t)
		port := freePort(t)
		usual(t, contract.DatabasePostgres, port)
		w.composed("shop", 1, port)
		w.docker.During["up -d"] = func() { answers(t, port) }
		w.docker.During["pull"] = func() { w.file("../Library/Application Support/Postgres/var-18/PG_VERSION", "18\n") }
		w.start()
		w.until(w.c, noted("which your own Postgres has here."))
		w.looks()
		if did := w.did(); slices.Contains(did, "up") {
			t.Errorf("did %q", did)
		}
	})
	t.Run("between a look and Homebrew's start", func(t *testing.T) {
		w := newDatabaseWorld(t)
		b := w.homebrew(freePort(t))
		b.comes()
		b.byHand("postgresql@18")
		w.start()
		r, was := w.d.ready, start{State: isWaiting, Brought: true}
		r.looking.Lock()
		defer r.looking.Unlock()
		r.mu.Lock()
		r.mem.Formulae = map[string]start{"postgresql@18": was}
		r.mu.Unlock()
		w.file("../Library/Application Support/Postgres/var-18/PG_VERSION", "18\n")
		if r.startFormula(t.Context(), "postgresql@18", was, freePort(t)); b.did("services") != 0 || w.formula("postgresql@18") == isBegun {
			t.Errorf("it started: %s", w.memory())
		}
	})
}

// Homebrew was taken away and left his rows behind. Its Postgres comes back with the tools, and is not started on them.
func TestHisOldRowsBelowAHomebrewThatIsGone(t *testing.T) {
	w := newDatabaseWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	b := w.homebrew(freePort(t), "postgresql@18")
	w.m.File(filepath.Join(b.prefix, "var", "postgresql@18", "PG_VERSION"), 0o644, "18\n")
	w.start()
	w.until(w.c, noted("Homebrew, which is not here"))
	b.comes()
	w.d.ready.wake()
	w.soon(func() bool { return b.here("postgresql@18") })
	if f := w.counts(1, 1); len(f.Notes)+len(f.Told) != 0 {
		t.Errorf("lines %+v %+v", f.Notes, f.Told)
	}
	w.looks()
	if n := b.did("services"); n != 0 || w.formula("postgresql@18") != "" {
		t.Errorf("%d starts, %s", n, w.memory())
	}
}

// Only what Lunafold itself installed starts: not after his no, and not what he installs with his own hand.
func TestAFormulaThatLunafoldDidNotBring(t *testing.T) {
	for _, no := range []bool{true, false} {
		t.Run(fmt.Sprint("his no: ", no), func(t *testing.T) {
			w := newDatabaseWorld(t)
			w.project("shop", 1, shop(""))
			w.proof("shop")
			b := w.homebrew(freePort(t), "postgresql@18")
			w.m.File(b.fails, 0o644, "")
			b.comes()
			w.start()
			w.until(w.c, noted("postgresql@18 did not install"))
			if w.formula("postgresql@18") != isWaiting {
				t.Fatalf("before: %s", w.memory())
			}
			if no {
				if err := w.c.BackLookNot(t.Context(), w.one(w.c).ID); err != nil {
					t.Fatal(err)
				}
				if w.formula("postgresql@18") != isOver {
					t.Errorf("after his no: %s", w.memory())
				}
			}
			b.byHand("postgresql@18")
			w.d.ready.wake()
			w.soon(func() bool { return w.formula("postgresql@18") == isOver })
			w.looks()
			if n := b.did("services"); n != 0 {
				t.Errorf("%d starts", n)
			}
			if f := w.counts(1, 1); len(f.Notes)+len(f.Told) != 0 {
				t.Errorf("lines %+v %+v", f.Notes, f.Told)
			}
		})
	}
}

// Another program has Homebrew's lock: the start rests like an install does, and goes on later.
func TestHomebrewIsAtWork(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	b := w.homebrew(port, "redis")
	b.comes()
	w.m.File(b.busy, 0o644, "")
	w.start()
	w.soon(func() bool { return b.did("services") > 0 })
	w.looks()
	if n := b.did("services"); n != 1 || w.formula("redis") != isWaiting {
		t.Errorf("%d tries, %s", n, w.memory())
	}
	if err := os.Remove(b.busy); err != nil {
		t.Fatal(err)
	}
	w.d.ready.mu.Lock()
	delete(w.d.ready.rests, "databases") // a minute later
	w.d.ready.mu.Unlock()
	w.d.ready.wake()
	w.soon(func() bool { return w.formula("redis") == isBegun })
	answers(t, port)
	w.until(w.c, both(readyAre(1, 1), told("redis started empty.")))
}

// A project's database in Docker goes first, also while its files or its computer's list are still on their way.
func TestAProjectsPortGoesBeforeHomebrews(t *testing.T) {
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprint("all lists are here: ", listed), func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.project("site", 1, shop(""))
			w.proof("site")
			none := w.list.Databases
			w.composed("shop", 48, port)
			noted := w.list.Databases
			w.projects[1].Here, w.projects[1].Left = 1, 3e9 // its files come
			b := w.homebrew(port, "postgresql@18")
			b.comes()
			if !listed {
				w.list.Databases, w.back.Setup.All = none, 1
				w.tell()
			}
			w.docker.During["up -d"] = func() { answers(t, port) }
			w.start()
			w.soon(func() bool { return b.here("postgresql@18") })
			w.looks()
			if !listed {
				if w.formula("postgresql@18") != isWaiting {
					t.Errorf("before the list: %s", w.memory())
				}
				w.list.Databases = noted
				w.tell()
				w.change(func() { w.back.Setup.Here = 1 })
				w.d.ready.wake()
			}
			w.soon(func() bool { return w.formula("postgresql@18") == isOver })
			w.change(func() { w.projects[1].Here, w.projects[1].Left = 2, 0 })
			w.again(both(readyAre(2, 2), quiet, told("The database of shop started empty.")))
			if n := b.did("services"); n != 0 {
				t.Errorf("%d starts of Homebrew's", n)
			}
		})
	}
}

// back.json is never "done" when a session cannot be read or a part of the setup does not come. A project of later starts
// nothing all the same.
func TestTheDoorShuts(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(w *databaseWorld)
		later func(m *readyMemory)
	}{
		{"a session that cannot be read", func(w *databaseWorld) { w.back.Failed = []restore.Failed{{What: "1 session", Fix: "lunafold logs"}} }, nil},
		{"a setup that never gets whole", func(w *databaseWorld) { w.back.Setup = restore.Count{Here: 2, All: 3, Left: 20} },
			func(m *readyMemory) { m.Began = time.Now().AddDate(0, 0, -contract.ComputerProjectDays-1) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port, other := freePort(t), freePort(t)
			w.composed("shop", 1, port)
			c.set(w)
			w.docker.During["up -d"] = func() { answers(t, port) }
			w.start()
			w.until(w.c, readyAre(1, 1))
			w.looks()
			if c.later != nil {
				w.stop()
				w.remember(c.later)
				w.start()
			}
			if did := w.did(); strings.Contains(w.marker(), backDone) || !slices.Equal(did, []string{"config", "pull", "up"}) {
				t.Fatalf("marker %s, did %q", w.marker(), did)
			}
			w.change(func() { w.composed("late", 0, other) })
			w.again(noted(fmt.Sprintf("late: it needs Postgres on port %d, and nothing answers there.", other)))
			w.looks()
			if did := w.did(); len(did) != 0 || w.states() != "up" {
				t.Errorf("did %q, %s", did, w.states())
			}
		})
	}
}

// remember changes ready.json while no daemon runs.
func (w *databaseWorld) remember(change func(*readyMemory)) {
	w.t.Helper()
	var m readyMemory
	if err := json.Unmarshal([]byte(w.memory()), &m); err != nil {
		w.t.Fatal(err)
	}
	change(&m)
	data, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(w.paths.StateDir, "ready.json"), data, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// Half a .env is none: what the database wants is still on its way, and the hub knows it.
func TestHalfAnEnvironmentFile(t *testing.T) {
	const line = "shop: its Postgres starts by itself once its .env is here."
	for _, c := range []struct {
		name  string
		names []string // of the other computer's file
		on    []contract.ValuesOn
		waits bool
	}{
		{"a name of Postgres", []string{"A", "POSTGRES_DB"}, []contract.ValuesOn{{DeviceID: "dev_01test", Lacks: []string{"POSTGRES_DB"}}}, true},
		{"a name in its Compose file", []string{"A", "DB_WORD"}, []contract.ValuesOn{{DeviceID: "dev_01test", Lacks: []string{"DB_WORD"}}}, true},
		{"this computer told nothing yet", []string{"A", "DB_WORD"}, nil, true},
		{"another name", []string{"A", "DB_WORDS", "KEY"}, []contract.ValuesOn{{DeviceID: "dev_01test", Lacks: []string{"KEY", "DB_WORDS"}}}, false},
		{"nothing", []string{"A", "DB_WORD"}, []contract.ValuesOn{{DeviceID: "dev_01test"}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newDatabaseWorld(t)
			port := freePort(t)
			w.composed("shop", 1, port)
			w.file("shop/compose.yaml", "services: {db: {image: \"postgres:17\", environment: {POSTGRES_PASSWORD: \"${DB_WORD:-postgres}\"}}}\n")
			w.file("shop/.env", "A=1\n")
			w.envFiles = []contract.ValuesFile{{ValuesFileRef: contract.ValuesFileRef{SpaceID: w.spaceID, Root: "shop", Name: ".env"}, By: oldLaptop, At: 1,
				Names: c.names, On: c.on, Copies: []contract.ValuesCopy{}}}
			w.docker.During["up -d"] = func() { answers(t, port) }
			w.start()
			if c.waits {
				w.until(w.c, noted(line))
				w.looks()
				if did := w.did(); len(did) != 0 {
					t.Errorf("did %q", did)
				}
				w.file("shop/.env", "A=1\n"+c.names[1]+"=x\n") // the hub hears it later
				w.d.ready.wake()
			}
			w.until(w.c, readyAre(1, 1))
		})
	}
}

// Without an answer of the hub the .env may be half: the lines go on, and nothing starts.
func TestTheHubIsSilent(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	w.composed("shop", 1, port)
	w.file("shop/.env", "A=1\n")
	w.silent = true
	w.docker.Close()
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	w.until(w.c, noted("shop: its Postgres starts by itself once Docker runs here."))
	w.docker.Open()
	w.again(both(readyAre(0, 1), func(b control.Back) bool { return len(b.Notes) == 0 }))
	w.looks()
	if did := w.did(); slices.Contains(did, "pull") || slices.Contains(did, "up") {
		t.Errorf("did %q", did)
	}
	w.change(func() { w.silent = false })
	w.again(readyAre(1, 1))
}

// "started empty" is said of a Redis too, of a project's and of Homebrew's.
func TestARedisStartedEmpty(t *testing.T) {
	w := newDatabaseWorld(t)
	port, brews := freePort(t), freePort(t)
	w.composed("shop", 1, port)
	w.redis("shop", port)
	w.list.Databases[0].Kind = contract.DatabaseRedis
	w.tell()
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	b := w.until(w.c, both(readyAre(1, 1), quiet, told("The database of shop started empty. Run its migrations, or bring the data from your other computer.")))
	if len(b.Told) != 1 {
		t.Errorf("told %+v", b.Told)
	}

	// He brings Homebrew long after the join, when everything else is back.
	w.stop()
	w = newDatabaseWorld(t)
	w.project("shop", 1, shop(""))
	w.proof("shop")
	brew := w.homebrew(brews, "redis")
	w.start()
	w.until(w.c, both(in(contract.RestoreEverything), noted("Homebrew, which is not here")))
	w.stop()
	brew.comes()
	w.start()
	w.soon(func() bool { return w.formula("redis") == isBegun })
	answers(t, brews)
	if f := w.counts(1, 1); len(f.Notes) != 0 || len(f.Told) != 1 || f.Told[0].Text != "redis started empty. Bring its data from your other computer if you need it." {
		t.Errorf("lines %+v %+v", f.Notes, f.Told)
	}
	w.looks()
	if n := brew.did("services"); n != 1 {
		t.Errorf("%d starts", n)
	}
}

// redis is what Compose says of a project's Redis.
func (w *databaseWorld) redis(name string, port int) {
	w.docker.Change(func() {
		w.docker.Configs[w.folder(name+"/compose.yaml")] = fmt.Sprintf(`{"name":%q,"services":{"db":{"image":"redis:8","ports":[{"mode":"ingress","target":6379,"published":"%d","protocol":"tcp"}]}}}`, name, port)
	})
}

// His own Postgres, closed, has its port also when a project's Redis wants it.
func TestAnotherKindAtHisPort(t *testing.T) {
	w := newDatabaseWorld(t)
	port := freePort(t)
	usual(t, contract.DatabasePostgres, port)
	w.file("../Library/Application Support/Postgres/x", "")
	w.composed("shop", 1, port)
	w.redis("shop", port)
	w.list.Databases[0].Kind = contract.DatabaseRedis
	w.tell()
	w.docker.During["up -d"] = func() { answers(t, port) }
	w.start()
	b := w.until(w.c, noted(fmt.Sprintf("shop: its Redis wants port %d, which another program has here.", port)))
	w.looks()
	if did := w.did(); slices.Contains(did, "pull") || slices.Contains(did, "up") || len(b.Notes) != 1 {
		t.Errorf("did %q, %q", did, lines(b))
	}
}

// A `docker` that hangs holds up neither the end of the daemon nor the looks for long.
func TestADockerThatHangs(t *testing.T) {
	w := newDatabaseWorld(t)
	w.composed("shop", 1, freePort(t))
	w.docker.Close()
	w.start()
	w.until(w.c, noted("once Docker runs here"))
	asked, hangs := filepath.Join(t.TempDir(), "asked"), filepath.Join(t.TempDir(), "docker")
	if err := os.WriteFile(hangs, []byte("#!/bin/sh\necho > '"+asked+"'\nexec /bin/sleep 300\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := w.d.ready
	r.looking.Lock()
	r.watched = dockerSeen{} // as a minute later
	if err := os.Rename(hangs, w.docker.Program); err != nil {
		t.Fatal(err)
	}
	r.looking.Unlock()
	r.wake()
	w.soon(func() bool { return isThere(asked) })
	w.stop() // which has its own limit

	r.watched = dockerSeen{}
	began := time.Now()
	if r.reads(t.Context()); time.Since(began) > 40*time.Second {
		t.Errorf("a question took %s", time.Since(began))
	}
}
