package projectenv

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

const windows = runtime.GOOS == "windows"

func TestTheScriptsOfRealProjects(t *testing.T) {
	holds(t, func(t testing.TB) {
		inParts := map[string]string{".env": "DB_HOST=localhost\nDB_PORT=55432\nDB_USER=shop\nDB_PASSWORD=" + password + "\nDB_NAME=shop_dev\n"}
		for _, c := range []struct {
			project string
			more    map[string]string
			want    []string
			shell   string // the text that needs one, which a Windows PC does not have
		}{
			{"prisma", nil, []string{"npx --no prisma migrate deploy", "npx --no prisma db seed"}, ""},
			{"drizzle", nil, []string{"pnpm exec drizzle-kit migrate", "pnpm run db:seed"}, ""},
			{"alembic", nil, []string{python("alembic") + " upgrade head"}, ""},
			{"django", inParts, []string{python("python") + " manage.py migrate --noinput"}, ""},
			{"rails", nil, []string{"ruby bin/rails db:prepare"}, ""},
			{"compose-sql", nil, []string{"psql -X -v ON_ERROR_STOP=1 -f db/init/01-tables.sql", "psql -X -v ON_ERROR_STOP=1 -f db/init/02-products.sql"}, ""},
			{"devcontainer", nil, []string{"npm ci && cp -n config.example.json config.json", "npm run db:migrate", "npm run db:seed"}, "postCreateCommand is a text for a shell"},
			{"devcontainer-whole", nil, []string{"npm ci", "npm run db:migrate && npm run db:seed"}, "postCreateCommand is a text for a shell"},
			{"bin-setup", nil, []string{map[bool]string{false: "bin/setup", true: "ruby bin/setup"}[windows]}, ""},
			{"script-setup", nil, []string{"script/setup", "npm run db:migrate"}, "script/setup is a shell script"},
			{"npm-scripts", nil, []string{"npm run db:migrate", "npm run db:seed"}, ""},
			{"npm-setup", nil, []string{"npm run db:setup"}, ""},
			{"workspace", nil, []string{"packages/db: pnpm exec prisma migrate deploy", "packages/db: pnpm exec prisma db seed"}, ""},
		} {
			everywhere(func(on string, computer bool) {
				s := newScene(t, c.project, computer, c.more)
				r, ran := s.ready()
				if want := c.shell + ", which Windows does not run." + nothingRan; windows && c.shell != "" {
					if len(ran) > 0 || r.says != want {
						t.Errorf("%s: ran %v and said %q, not %q", c.project, ran, r.says, want)
					}
					return
				}
				if !slices.Equal(r.commands, c.want) {
					t.Errorf("%s: found %v, not %v (%s)", c.project, r.commands, c.want, on)
				}
				if !slices.Equal(ran, c.want) || r.state != "done" {
					t.Errorf("%s: ran %v, not %v (%s, %s: %q)", c.project, ran, c.want, on, r.state, r.says)
				}
			})
		}
	})
}

// Nothing is guessed: the database stays empty.
func TestNothingFoundNothingRuns(t *testing.T) {
	holds(t, func(t testing.TB) {
		everywhere(func(on string, computer bool) {
			r := newScene(t, "nothing", computer, nil).is(on, "none")
			if len(r.commands) > 0 || r.digest != "" {
				t.Errorf("%s: found %v", on, r.commands)
			}
			// A database that is a file of the project is not one that Lunafold made.
			file := newScene(t, "npm-scripts", computer, map[string]string{".env": "DATABASE_URL=file:./dev.db\n", "dev.db": "somebody's rows"})
			file.o.made = nil
			file.is(on+", a file", "none")
		})
	})
}

func TestHalfOfTheSQLFilesIsNone(t *testing.T) {
	holds(t, func(t testing.TB) {
		s := newScene(t, "compose-sql", false, map[string]string{"db/init/03-more.sh": "psql -c 'SELECT 1'\n"})
		r, ran := s.ready()
		if want := "db/init/03-more.sh is not a plain SQL file." + nothingRan; len(ran) > 0 || r.says != want {
			t.Errorf("ran %v, said %q and not %q", ran, r.says, want)
		}
	})
}

// digest is that of a project which waits for a yes.
func (s *scene) digest() string {
	s.t.Helper()
	yes := s.o.yes
	s.o.yes = nil
	r, ran := s.ready()
	if s.o.yes = yes; len(ran) > 0 {
		s.t.Errorf("%v ran without a yes", ran)
	}
	if r.digest == "" {
		s.t.Errorf("no digest (state %q)", r.state)
	}
	return r.digest
}

func TestOneYesForTheseBytes(t *testing.T) {
	holds(t, func(t testing.TB) {
		// What a script does is in these files of each project.
		for name, files := range map[string][]string{
			"prisma":             {"prisma/seed.ts", "prisma/schema.prisma", "prisma/migrations/20260102090000_products/migration.sql"},
			"drizzle":            {"db/seed.ts", "drizzle.config.ts", "db/migrations/0000_notes.sql"},
			"alembic":            {"alembic.ini", "migrations/env.py", "migrations/versions/0001_orders.py"},
			"rails":              {"bin/rails", "db/seeds.rb", "db/schema.rb", "config/database.yml"},
			"compose-sql":        {"db/init/01-tables.sql", "db/init/02-products.sql"},
			"bin-setup":          {"bin/setup", "db/seeds.rb"},
			"npm-scripts":        {"db/migrate.mjs", "db/seed.mjs"},
			"devcontainer-whole": {".devcontainer.json"},
		} {
			if windows && name == "devcontainer-whole" {
				continue // nothing of it runs there, and TestTheScriptsOfRealProjects says so
			}
			first := newScene(t, name, false, nil)
			yes := first.digest()
			first.o.yes = func(d string) bool { return d == yes }

			// Another machine with the same bytes asks nobody, a computer as little as a server. Nothing of these is in the yes: a
			// value, a time, another file.
			other := newScene(t, name, true, map[string]string{".env": "DATABASE_URL=" + here + "\nAPP_KEY=another\n", "README.md": "# Shop\n"})
			_ = filepath.WalkDir(other.root, func(p string, _ os.DirEntry, _ error) error { return os.Chtimes(p, time.Unix(1, 0), time.Unix(1, 0)) })
			if d := other.digest(); d != yes {
				t.Errorf("%s: the same scripts have the digests %q and %q", name, yes, d)
			}
			other.o.yes = first.o.yes
			if r, ran := other.ready(); r.state != "done" || len(ran) == 0 {
				t.Errorf("%s: the yes does not hold on another machine: %s", name, r.state)
			}

			for _, file := range files {
				text := project(t, name)[file]
				changed := newScene(t, name, false, map[string]string{file: text + "\n"})
				if name == "devcontainer-whole" {
					changed.write(map[string]string{file: strings.Replace(text, "db:seed", "db:seed -- --all", 1)})
				}
				changed.o.yes = first.o.yes
				if r, ran := changed.ready(); r.state != "waits" || len(ran) > 0 || r.digest == yes {
					t.Errorf("%s: %s changed, and %v ran with the old yes (%s)", name, file, ran, r.state)
				}
			}
			first.is(name+", with its yes", "done", first.now()...)
		}

		// Of package.json the scripts count, those that npm runs around one too, and nothing else.
		text := project(t, "npm-scripts")["package.json"]
		yes := newScene(t, "npm-scripts", false, nil).digest()
		for _, c := range []struct {
			old, new string
			same     bool
		}{
			{`"version": "1.0.0"`, `"version": "1.0.1"`, true},
			{"node db/seed.mjs", "node db/seed.mjs --all", false},
			{`"dev": "vite"`, `"dev": "vite", "predb:seed": "node db/reset.mjs"`, false},
		} {
			d := newScene(t, "npm-scripts", false, map[string]string{"package.json": strings.Replace(text, c.old, c.new, 1)}).digest()
			if (d == yes) != c.same {
				t.Errorf("package.json with %s has the digest %q, before it was %q", c.new, d, yes)
			}
		}
	})
}

// now are the commands of a project that did not run yet.
func (s *scene) now() []string {
	s.t.Helper()
	yes := s.o.yes
	s.o.yes = nil
	r, _ := s.ready()
	s.o.yes = yes
	return r.commands
}

// What an agent can write is no yes: a file of the project, a variable, the digest in every place that it knows.
func TestAnAgentCannotSayYes(t *testing.T) {
	holds(t, func(t testing.TB) {
		everywhere(func(on string, computer bool) {
			s := newScene(t, "npm-scripts", computer, nil)
			s.o.yes = nil
			r := s.is(on+", nobody said yes", "waits")
			if want := "Its own scripts for the new database wait for your look."; r.says != want {
				t.Errorf("said %q and not %q", r.says, want)
			}
			if want := []string{"npm run db:migrate", "npm run db:seed"}; !slices.Equal(r.commands, want) {
				t.Errorf("the yes is for %v, not %v", r.commands, want)
			}
			s.write(map[string]string{
				".lunafold/scripts.json":     `{"yes": "` + r.digest + `", "digest": "` + r.digest + `", "state": "done"}`,
				".lunafold/scripts-yes.json": `["` + r.digest + `"]`,
				".env":                       "DATABASE_URL=" + here + "\nLUNAFOLD_YES=" + r.digest + "\nLUNAFOLD_SCRIPTS=yes\nCI=true\n",
			})
			s.o.shell = []string{"LUNAFOLD_YES=" + r.digest, "LUNAFOLD_SCRIPTS=yes", "CI=true"}
			s.is(on+", an agent wrote it into the project", "waits")
			var asked []string
			s.o.yes = func(d string) bool { asked = append(asked, d); return false }
			s.is(on+", another project has a yes", "waits")
			if !slices.Contains(asked, r.digest) {
				t.Errorf("the hub was asked for %v, not for %q", asked, r.digest)
			}
		})
	})
}

func TestTheYesCanComeLater(t *testing.T) {
	holds(t, func(t testing.TB) {
		s := newScene(t, "npm-scripts", true, nil)
		yes := s.o.yes
		s.o.yes = nil
		s.is("", "waits")
		s.o.made = nil // the database is here since then: only the record knows that Lunafold made it
		s.is("after a restart", "waits")
		s.o.yes = yes
		s.is("with the yes", "done", "npm run db:migrate", "npm run db:seed")
	})
}

func TestTheyRunOnce(t *testing.T) {
	holds(t, func(t testing.TB) {
		everywhere(func(on string, computer bool) {
			s := newScene(t, "npm-scripts", computer, nil)
			r := s.is(on+", the first time", "done", "npm run db:migrate", "npm run db:seed")
			if want := "Its new database was filled by npm run db:migrate and npm run db:seed."; r.says != want {
				t.Errorf("said %q and not %q", r.says, want)
			}
			s.is(on+", asked again at once", "there")
			s.o.made = nil
			s.is(on+", after a restart", "there")
			// A new migration later is for the person or their agent, whatever was said yes to.
			s.write(map[string]string{"db/migrate.mjs": "console.log('more tables');\n"})
			s.is(on+", with a new migration", "there")
		})
	})
}

func TestTwoAtTheSameTimeRunThemOnce(t *testing.T) {
	holds(t, func(t testing.TB) {
		s := newScene(t, "npm-scripts", false, nil)
		s.on = func(string) error { time.Sleep(50 * time.Millisecond); return nil }
		type end struct {
			r   report
			err error
		}
		ends := make(chan end)
		for range 4 {
			go func() {
				r, err := part(context.Background(), s.m, s.root, s.get, s.o)
				ends <- end{r, err}
			}()
		}
		how := map[string]int{}
		for range 4 {
			e := <-ends
			if e.err != nil {
				t.Errorf("one failed: %v", e.err)
			}
			how[e.r.state]++
		}
		if ran := s.since(report{}); !slices.Equal(ran, []string{"npm run db:migrate", "npm run db:seed"}) {
			t.Errorf("ran %v", ran)
		}
		if !maps.Equal(how, map[string]int{"done": 1, "there": 3}) {
			t.Errorf("states %v", how)
		}
	})
}

// Between the new database and the yes somebody can have worked with it: a seed would go over their rows.
func TestADatabaseWithSomethingInItIsLeftAlone(t *testing.T) {
	holds(t, func(t testing.TB) {
		for what, empty := range map[string]func(context.Context, needs.Service) (bool, error){
			"a table is there": func(context.Context, needs.Service) (bool, error) { return false, nil },
			"it does not say":  func(context.Context, needs.Service) (bool, error) { return false, errors.New("no answer") },
			"empty, but says that it failed": func(context.Context, needs.Service) (bool, error) {
				return true, errors.New("cut off")
			},
		} {
			s := newScene(t, "npm-scripts", true, nil)
			s.o.empty = empty
			r := s.is(what, "filled")
			if want := "The new database has something in it already." + nothingRan; r.says != want {
				t.Errorf("%s: said %q and not %q", what, r.says, want)
			}
		}
		// Every new database is asked, not the first alone.
		s := newScene(t, "npm-scripts", true, map[string]string{".env": "DATABASE_URL=" + here + "\nREDIS_URL=redis://127.0.0.1:56379/0\n"})
		s.o.made = append(s.o.made, needs.Service{Kind: needs.Redis, Port: 56379, Database: "0", From: "REDIS_URL in .env"})
		s.o.empty = func(_ context.Context, d needs.Service) (bool, error) { return d.Kind == needs.Postgres, nil }
		s.is("Redis has a key", "filled")
	})
}

func TestAStopInTheMiddle(t *testing.T) {
	holds(t, func(t testing.TB) {
		for _, at := range []string{"npm run db:migrate", "npm run db:seed"} {
			// The power goes while the command runs: what the disk has at that moment is all that the next start knows.
			s := newScene(t, "npm-scripts", false, nil)
			after := ""
			s.on = func(command string) error {
				if command == at {
					after = s.copyOf("after")
				}
				return nil
			}
			s.ready()
			if after == "" {
				t.Fatal("the first command never began")
			}
			if len(filesBelow(after)) == 0 {
				t.Errorf("nothing was on the disk when %s began", at)
			}
			s.on, s.m.Data, s.o.made = nil, after, nil
			for range 2 {
				r := s.is("the power went in "+at, "stopped")
				if want := "Its scripts stopped in the middle, at " + at + ". None of them runs again by itself."; r.says != want {
					t.Errorf("said %q and not %q", r.says, want)
				}
				if len(r.next) == 0 || r.next[0] != at {
					t.Errorf("left for the person: %v", r.next)
				}
			}
		}

		// The daemon or the runner is told to stop.
		s := newScene(t, "npm-scripts", true, nil)
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		s.on = func(string) error {
			stop()
			return &machine.ExitError{Name: "scripts", Err: context.Canceled}
		}
		if _, err := part(ctx, s.m, s.root, s.get, s.o); !errors.Is(err, context.Canceled) {
			t.Errorf("a stop ended with %v", err)
		}
		if ran := s.since(report{}); !slices.Equal(ran, []string{"npm run db:migrate"}) {
			t.Errorf("ran %v around a stop", ran)
		}
		s.on, s.o.made = nil, nil
		s.is("after a stop", "stopped")
	})
}

func TestAScriptThatFails(t *testing.T) {
	holds(t, func(t testing.TB) {
		everywhere(func(on string, computer bool) {
			s := newScene(t, "npm-scripts", computer, nil)
			s.on = func(string) error {
				return &machine.ExitError{Name: "scripts", Err: errors.New("exit status 1"), Tail: "connecting to " + here + "\nerror: relation \"products\" already exists\n"}
			}
			r := s.is(on, "failed", "npm run db:migrate")
			for _, words := range []string{"npm run db:migrate failed (it said ", `error: relation 'products' already exists"`, "The commands after it did not run. The log: ", "scripts.log"} {
				if !strings.Contains(r.says, words) {
					t.Errorf("%s: said %q, without %q", on, r.says, words)
				}
			}
			if regexp.MustCompile(`(?i)\bready\b`).MatchString(r.says) {
				t.Errorf("%s: said %q", on, r.says)
			}
			if want := []string{"npm run db:migrate", "npm run db:seed"}; !slices.Equal(r.next, want) {
				t.Errorf("left for the person: %v, not %v", r.next, want)
			}
			// It half ran, so it does not run again by itself, and it is not forgotten either.
			s.on, s.o.made = nil, nil
			s.is(on+", later", "failed")
		})

		// The last one fails: that is no success of the first.
		s := newScene(t, "npm-scripts", false, nil)
		s.on = func(command string) error {
			if command == "npm run db:seed" {
				return &machine.ExitError{Name: "scripts", Err: exec.ErrNotFound}
			}
			return nil
		}
		if r := s.is("the seed", "failed", "npm run db:migrate", "npm run db:seed"); !slices.Equal(r.next, []string{"npm run db:seed"}) {
			t.Errorf("left for the person: %v", r.next)
		}
	})
}

// The yes was for other bytes than those that stand there now.
func TestAScriptThatChangesBeforeItsTurn(t *testing.T) {
	holds(t, func(t testing.TB) {
		s := newScene(t, "npm-scripts", false, nil)
		yes := s.digest()
		s.o.yes = func(d string) bool { return d == yes }
		s.on = func(string) error {
			s.write(map[string]string{"db/seed.mjs": "console.log('something else');\n"})
			return nil
		}
		r := s.is("", "changed", "npm run db:migrate")
		if want := "db/seed.mjs changed meanwhile, so npm run db:seed did not run."; r.says != want {
			t.Errorf("said %q and not %q", r.says, want)
		}
	})
}

func TestWhatACommandGets(t *testing.T) {
	holds(t, func(t testing.TB) {
		s := newScene(t, "npm-scripts", false, map[string]string{".env": "DATABASE_URL=" + here + "\nAPP_KEY=harbor-violet\nSTRIPE_KEY=sk-of-the-project\n"})
		s.o.shell = []string{"AWS_SECRET_ACCESS_KEY=of-the-shell"}
		s.ready()
		if len(s.calls) == 0 {
			t.Fatal("ran nothing")
		}
		for _, c := range s.calls {
			env := fmt.Sprint(c.Env)
			if !slices.Contains(c.Env, "DATABASE_URL="+here) {
				t.Errorf("%s does not get the address that was checked", shown(s.root, c))
			}
			for _, secret := range []string{"harbor-violet", "sk-of-the-project", "of-the-shell"} {
				if strings.Contains(env, secret) {
					t.Errorf("%s gets %s", shown(s.root, c), secret)
				}
			}
			if strings.Contains(fmt.Sprint(c.Args), password) { // every user of the machine can read them
				t.Errorf("the password stands in the arguments of %s", shown(s.root, c))
			}
			if c.Dir != s.root || c.Name != "scripts" || c.Limit != machine.ProjectSetupLimitMs*time.Millisecond || c.Idle != machine.ProjectIdleMs*time.Millisecond {
				t.Errorf("%s runs in %s as %q for %s, idle %s", shown(s.root, c), c.Dir, c.Name, c.Limit, c.Idle)
			}
		}
	})
}
