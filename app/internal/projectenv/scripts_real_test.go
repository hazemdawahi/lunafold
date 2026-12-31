//go:build !windows

package projectenv

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine/machinetest"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/services"
)

// The same with programs that really start: a script/setup of the project for a shell, a text of a dev container, and a
// stand-in for npm. On a server as the agents' user, on a computer as the person.
func TestRealProgramsRun(t *testing.T) {
	holds(t, func(t testing.TB) {
		t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "a-credential")
		everywhere(func(on string, computer bool) {
			w := machinetest.New(t, filepath.Join(t.TempDir(), on))
			w.Program("npm", `env > "$W/env"; pwd -P > "$W/dir"`)
			logs := filepath.Join(w.Data, "logs", "project")
			env := []string{"PATH=" + w.Bin + ":/usr/bin:/bin", "HOME=" + filepath.Join(w.Dir, "home")}
			start := machine.Exec(os.Getuid(), os.Getgid(), env, logs)
			if computer {
				start = machine.ExecHere(env, logs, false)
			}
			with := func(name string) *scene {
				s := newScene(t, name, computer, nil)
				s.m.Data, s.m.Run = w.Data, start
				return s
			}

			s := with("script-setup")
			r, err := part(context.Background(), s.m, s.root, s.get, s.o)
			if err != nil || r.state != "done" {
				t.Errorf("%s: state %q, not \"done\" (%q, %v)", on, r.state, r.says, err)
			}
			if _, err := os.Stat(filepath.Join(s.root, "config.json")); err != nil {
				t.Errorf("%s: script/setup of the project did not run: %v", on, err)
			}
			if got := w.Calls(); !slices.Equal(got, []string{"npm run db:migrate"}) {
				t.Errorf("%s: calls %q", on, got)
			}
			if real, _ := filepath.EvalSymlinks(s.root); w.Read("dir") != real {
				t.Errorf("%s: it ran in %q", on, w.Read("dir"))
			}
			if got := w.Read("env"); !strings.Contains(got, "DATABASE_URL="+here) || strings.Contains(got, "a-credential") {
				t.Errorf("%s: the environment\n%s", on, got)
			}
			if b, err := os.ReadFile(filepath.Join(logs, "scripts.log")); err != nil || strings.Contains(string(b), password) {
				t.Errorf("%s: the log: %v\n%s", on, err, b)
			}

			s = with("devcontainer")
			if r, err = part(context.Background(), s.m, s.root, s.get, s.o); err != nil || r.state != "done" {
				t.Errorf("%s: a dev container: %q %v", on, r.says, err)
			}
			if got := w.Calls(); !slices.Equal(got, []string{"npm ci", "npm run db:migrate", "npm run db:seed"}) {
				t.Errorf("%s: calls of a dev container %q", on, got)
			}

			// It hangs, and its machine is told to stop: nothing of it lives on, and nothing comes after it.
			w.Program("npm", `sleep 300 & echo $! > "$W/child"; touch "$W/hangs"; wait`)
			s = with("npm-scripts")
			ctx, stop := context.WithCancel(context.Background())
			go func() {
				defer stop()
				for end := time.Now().Add(20 * time.Second); !w.Has("hangs") && time.Now().Before(end); {
					time.Sleep(20 * time.Millisecond)
				}
			}()
			_, _ = part(ctx, s.m, s.root, s.get, s.o)
			stop()
			if got := w.Calls(); !slices.Equal(got, []string{"npm run db:migrate"}) {
				t.Errorf("%s: calls around a stop %q", on, got)
			}
			if child := w.Read("child"); child == "" || exec.Command("/bin/kill", "-0", child).Run() == nil {
				t.Errorf("%s: what the script started, %q, lives on", on, child)
			}
		})
	})
}

// On a server with its real Postgres: the tables and the rows are there once, whatever happens after it. It runs in a
// container of its own, like the tests of the package services (LUNAFOLD_TEST_SERVICES=1).
func TestScriptsFillARealPostgres(t *testing.T) {
	holds(t, func(t testing.TB) {
		if os.Getenv("LUNAFOLD_TEST_SERVICES") != "1" {
			t.Skip("needs the container with Postgres")
		}
		dir, err := os.MkdirTemp("/tmp", "s") // a socket's path is short
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		uid := os.Getuid()
		if uid == 0 {
			uid = 1000
		}
		m := Machine{Data: filepath.Join(dir, "data"), User: uid, Now: time.Now, HTTP: http.DefaultClient,
			Run:  machine.Exec(uid, uid, []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp"}, filepath.Join(dir, "data", "logs")),
			Free: func(string) (int64, int64, error) { return 90e9, 100e9, nil }}
		if err := os.MkdirAll(m.Data, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = services.Stop(context.Background(), m) })
		ask := func(database, sql string) (string, error) {
			return m.Ask(context.Background(), Command{Name: "ask", Dir: "/tmp", Args: []string{"psql", "-XAt", "-c", sql},
				Env: []string{"PGHOST=127.0.0.1", "PGPORT=55432", "PGUSER=shop", "PGDATABASE=" + database}})
		}
		// fresh is a project with a database of its own on that server, which was started just now or by the one before it.
		fresh := func(database string) *scene {
			s := newScene(t, "compose-sql", false, map[string]string{".env": "DATABASE_URL=" + strings.Replace(here, "shop_dev", database, 1) + "\n"})
			d := shopDatabase
			d.Database = database
			up, err := services.Start(context.Background(), m, s.root, d)
			if err != nil || up.State != machine.Made {
				t.Fatalf("the database %s: %+v %v", database, up, err)
			}
			for p := s.dir; p != filepath.Dir(p); p = filepath.Dir(p) { // the agents' user may read the project
				_ = os.Chmod(p, 0o755)
			}
			s.m, s.o.made = m, []needs.Service{d}
			s.o.empty = func(context.Context, needs.Service) (bool, error) {
				n, err := ask(database, "SELECT count(*) FROM pg_stat_user_tables")
				return n == "0", err
			}
			return s
		}
		does := func(s *scene, what, state string) {
			t.Helper()
			if r, err := part(context.Background(), s.m, s.root, s.get, s.o); err != nil || r.state != state {
				t.Errorf("%s: state %q, not %q (%q, %v)", what, r.state, state, r.says, err)
			}
		}
		rows := func(database, want string) {
			t.Helper()
			if got, err := ask(database, "SELECT string_agg(name, ',') FROM products"); err != nil || got != want {
				t.Errorf("the rows of %s: %q, not %q (%v)", database, got, want, err)
			}
		}

		s := fresh("shop_dev")
		does(s, "the first time", "done")
		rows("shop_dev", "Lamp")
		s.o.made = nil
		does(s, "after a restart", "there")
		rows("shop_dev", "Lamp")

		// Before the yes an agent made the tables itself and wrote a row.
		s = fresh("shop_his")
		yes := s.o.yes
		s.o.yes = nil
		does(s, "without a yes", "waits")
		if _, err := ask("shop_his", "CREATE TABLE products (id serial PRIMARY KEY, name text NOT NULL); INSERT INTO products (name) VALUES ('His own')"); err != nil {
			t.Fatal(err)
		}
		s.o.yes, s.o.made = yes, nil
		does(s, "with somebody's rows", "filled")
		rows("shop_his", "His own")

		// The second file is broken: the first one's tables stay, and the words of Postgres stand in the line.
		s = fresh("shop_bad")
		s.write(map[string]string{"db/init/02-products.sql": "INSERT INTO product (name) VALUES ('Lamp');\n"})
		r, err := part(context.Background(), s.m, s.root, s.get, s.o)
		if err != nil || r.state != "failed" || !strings.Contains(r.says, `relation 'product' does not exist`) {
			t.Errorf("a broken file: %q %q %v", r.state, r.says, err)
		}
		rows("shop_bad", "")
	})
}
