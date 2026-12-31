package projectenv

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// A seed script on a real database can destroy it. So these come before every other test of the part: an address that leads
// anywhere but to the database that Lunafold has just made stops all of it, and one line says why.

const nothingRan = " I ran nothing."

// refuses checks that nothing runs and that the one line says why, although a new database is here and everybody said yes.
func (s *scene) refuses(what, line string) {
	s.t.Helper()
	r, ran := s.ready()
	if len(ran) > 0 {
		s.t.Errorf("%s: %v ran", what, ran)
	}
	if line += nothingRan; r.says != line {
		s.t.Errorf("%s: said %q and not %q", what, r.says, line)
	}
	if r.state != "elsewhere" || r.digest != "" {
		s.t.Errorf("%s: state %q with the digest %q", what, r.state, r.digest)
	}
}

func TestAnAddressOnAnotherHostStopsEveryScript(t *testing.T) {
	holds(t, func(t testing.TB) {
		everywhere(func(on string, computer bool) {
			inEnv := newScene(t, "npm-scripts", computer, map[string]string{".env": "DATABASE_URL=" + elsewhere + "\n"})
			inEnv.refuses(on+", .env", "DATABASE_URL points to db.example.com.")
			inEnv.o.made = nil // as it is when nothing of the project leads here
			inEnv.refuses(on+", .env, without a new database", "DATABASE_URL points to db.example.com.")

			inShell := newScene(t, "npm-scripts", computer, nil)
			inShell.o.shell = []string{"HOME=/nowhere", "DATABASE_URL=" + elsewhere}
			inShell.refuses(on+", the shell", "DATABASE_URL points to db.example.com.")

			schema := strings.Replace(project(t, "prisma")["prisma/schema.prisma"], `env("DATABASE_URL")`, `"`+elsewhere+`"`, 1)
			inFile := newScene(t, "prisma", computer, map[string]string{"prisma/schema.prisma": schema})
			inFile.refuses(on+", a file of the project", "prisma/schema.prisma points to db.example.com.")

			// The same project with its own address: so it was the address that stopped it.
			newScene(t, "npm-scripts", computer, nil).is(on+", an address here", "done", "npm run db:migrate", "npm run db:seed")
		})
	})
}

// It is not enough that the first address is good: each tool has rules of its own about which one it takes.
func TestEveryPlaceOfAnAddressIsLookedAt(t *testing.T) {
	holds(t, func(t testing.TB) {
		const url = "DATABASE_URL points to db.example.com."
		good := "DATABASE_URL=" + here + "\n"
		with := func(name, file, old, new string) map[string]string {
			text := project(t, name)[file]
			if !strings.Contains(text, old) {
				t.Fatalf("%s of %s has no %q", file, name, old)
			}
			return map[string]string{file: strings.Replace(text, old, new, 1)}
		}
		for _, c := range []struct {
			what, project string
			files         map[string]string
			shell         []string
			line          string
		}{
			// Prisma reads .env alone, whatever .env.local says.
			{"beside .env.local, which is good", "prisma", map[string]string{".env": "DATABASE_URL=" + elsewhere + "\n", ".env.local": good}, nil, url},
			{".env.local", "npm-scripts", map[string]string{".env.local": "DATABASE_URL=" + elsewhere + "\n"}, nil, url},
			{".env.development", "npm-scripts", map[string]string{".env.development": "DATABASE_URL=" + elsewhere + "\n"}, nil, url},
			{".env.test", "npm-scripts", map[string]string{".env.test": "TEST_DATABASE_URL=" + elsewhere + "\n"}, nil, "TEST_DATABASE_URL points to db.example.com."},
			{"prisma/.env", "prisma", map[string]string{"prisma/.env": "DATABASE_URL=" + elsewhere + "\n"}, nil, url},
			{"the folder of a package", "workspace", map[string]string{"packages/db/.env": "DATABASE_URL=" + elsewhere + "\n"}, nil, url},
			{"a second name", "prisma", map[string]string{".env": good + "DIRECT_URL=" + elsewhere + "\n"}, nil, "DIRECT_URL points to db.example.com."},
			{"in parts", "django", map[string]string{".env": "DB_HOST=db.example.com\nDB_PORT=5432\nDB_USER=shop\nDB_PASSWORD=" + password + "\nDB_NAME=shop\n"}, nil,
				"DB_HOST points to db.example.com."},
			{"with a driver", "alembic", map[string]string{".env": "DATABASE_URL=" + strings.Replace(elsewhere, "postgres:", "postgresql+asyncpg:", 1) + "\n"}, nil, url},
			{"the host in the query", "npm-scripts", map[string]string{".env": "DATABASE_URL=" + here + "?host=db.example.com\n"}, nil, url},
			{"filled in from another name", "npm-scripts", map[string]string{".env": "SERVER=db.example.com\nDATABASE_URL=postgres://shop@${SERVER}:5432/shop\n"}, nil, url},
			{"a name that nothing fills in", "npm-scripts", map[string]string{".env": "DATABASE_URL=postgres://shop@${SERVER}:5432/shop\n"}, nil, "DATABASE_URL cannot be read."},
			{"a service of Compose", "compose-sql", map[string]string{".env": "DATABASE_URL=postgres://shop@db:5432/shop_dev\n"}, nil, "DATABASE_URL points to db."},
			{"another kind", "npm-scripts", map[string]string{".env": good + "REDIS_URL=redis://cache.example.com:6379\n"}, nil, "REDIS_URL points to cache.example.com."},
			{"one that Lunafold never starts", "npm-scripts", map[string]string{".env": good + "MYSQL_URL=mysql://shop@old.example.com/shop\n"}, nil, "MYSQL_URL points to old.example.com."},
			{"a host that no line can show", "npm-scripts", map[string]string{".env": "DATABASE_URL=postgres://shop@dätabase.example.com/shop\n"}, nil, "DATABASE_URL points to another machine."},
			{"the shell, in parts", "alembic", nil, []string{"PGHOST=db.example.com"}, "PGHOST points to db.example.com."},
			{"the shell, a service of its own file", "alembic", nil, []string{"PGSERVICE=production"}, "PGSERVICE cannot be read."},
			{"Drizzle's settings", "drizzle", with("drizzle", "drizzle.config.ts", "process.env.DATABASE_URL!", `"`+elsewhere+`"`), nil, "drizzle.config.ts points to db.example.com."},
			{"Alembic's settings", "alembic", with("alembic", "alembic.ini", "prepend_sys_path = .", "sqlalchemy.url = "+elsewhere), nil, "alembic.ini points to db.example.com."},
			{"Django's settings", "django", with("django", "shop/settings.py", `os.environ.get("DB_HOST", "127.0.0.1")`, `"db.example.com"`), nil, "shop/settings.py points to db.example.com."},
			{"Rails' settings", "rails", with("rails", "config/database.yml", "  encoding: unicode", "  host: db.example.com"), nil, "config/database.yml points to db.example.com."},
			{"the text of a script", "npm-scripts", with("npm-scripts", "package.json", "node db/seed.mjs", "DATABASE_URL="+elsewhere+" node db/seed.mjs"), nil, "package.json points to db.example.com."},
			{"the file of a script", "npm-scripts", map[string]string{"db/seed.mjs": `connect("` + elsewhere + `");` + "\n"}, nil, "db/seed.mjs points to db.example.com."},
			{"the first setup", "bin-setup", with("bin-setup", "bin/setup", `system! "bin/rails db:prepare"`, `system! "DATABASE_URL=`+elsewhere+` bin/rails db:prepare"`), nil, "bin/setup points to db.example.com."},
		} {
			s := newScene(t, c.project, true, c.files)
			s.o.shell = c.shell
			s.refuses(c.what, c.line)
		}
	})
}

// A port of this machine is no proof: a tunnel to the real database stands there too.
func TestAnAddressHereThatLunafoldDidNotMake(t *testing.T) {
	holds(t, func(t testing.TB) {
		at := func(url string, database needs.Service) *scene {
			s := newScene(t, "npm-scripts", true, map[string]string{".env": "DATABASE_URL=" + url + "\n"})
			s.o.made = []needs.Service{database}
			return s
		}
		tunnel := strings.Replace(here, "55432", "5433", 1)
		at(tunnel, shopDatabase).refuses("a tunnel to another database", "DATABASE_URL points to port 5433 of this machine, and Lunafold did not make that database.")
		at(strings.Replace(here, "shop_dev", "shop_real", 1), shopDatabase).refuses("another database on the new server", "DATABASE_URL points to another database than the new one.")
		at("postgres:///shop_dev?host=/var/run/postgresql", shopDatabase).refuses("a socket", "DATABASE_URL points to a socket of this machine, and Lunafold did not make that database.")
		for _, host := range []string{"localhost", "[::1]", "127.0.0.1"} {
			at(strings.Replace(here, "127.0.0.1", host, 1), shopDatabase).is(host, "done", "npm run db:migrate", "npm run db:seed")
		}

		// One that was here before is not Lunafold's to fill, whoever said yes.
		before := newScene(t, "npm-scripts", true, nil)
		before.o.made = nil
		before.is("a database that was here", "none")
	})
}

// The files can change while a script runs, by a sync or by the script itself.
func TestTheAddressIsLookedAtOnceMoreBeforeEachCommand(t *testing.T) {
	holds(t, func(t testing.TB) {
		s := newScene(t, "npm-scripts", false, nil)
		s.on = func(command string) error {
			s.write(map[string]string{".env": "DATABASE_URL=" + elsewhere + "\n"})
			return nil
		}
		r := s.is("", "elsewhere", "npm run db:migrate")
		if want := "DATABASE_URL points to db.example.com."; !strings.HasPrefix(r.says, want) {
			t.Errorf("said %q and not %q", r.says, want)
		}
		if fmt.Sprint(r.next) != "[npm run db:seed]" {
			t.Errorf("left for the person: %v", r.next)
		}
		// And the good address again brings nothing back by itself.
		s.write(map[string]string{".env": "DATABASE_URL=" + here + "\n"})
		if _, ran := s.ready(); len(ran) > 0 {
			t.Errorf("%v ran after a stop in the middle", ran)
		}
		if _, err := os.Stat(s.root); err != nil {
			t.Error(err)
		}
	})
}
