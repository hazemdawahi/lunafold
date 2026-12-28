//go:build !windows

package needs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

func TestServices(t *testing.T) {
	const db = "services:\n  db:\n    image: postgres:17.2-alpine\n    ports: ['5433:5432']\n    environment:\n      POSTGRES_USER: boss\n      POSTGRES_PASSWORD: ${DB_PW:-word}\n"
	for _, c := range []struct {
		name  string
		files map[string]string
		want  []string
		says  string
	}{
		{"an address in .env", map[string]string{".env": "DATABASE_URL=" + pg}, []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in .env)"}, ""},
		{"a driver and percent signs", map[string]string{".env": "DATABASE_URL=\"postgresql+asyncpg://a%40b:p%40s%2Fs%25:100%@127.0.0.1/my%20db\""},
			[]string{"postgres:5432 a@b/p%40s%2Fs%25:100%/my db asked= [] (DATABASE_URL in .env)"}, ""},
		{"an escaped password", map[string]string{".env": "DATABASE_URL=postgres://a:p%40s%2Fs@[::1]:6000/d"}, []string{"postgres:6000 a/p@s/s/d asked= [] (DATABASE_URL in .env)"}, ""},
		{"no user", map[string]string{".env": "DATABASE_URL=postgres://localhost/shop"}, []string{"postgres:5432 //shop asked= [] (DATABASE_URL in .env)"}, ""},
		{"no database", map[string]string{".env": "DATABASE_URL=postgres://ann@LOCALHOST"}, []string{"postgres:5432 ann//ann asked= [] (DATABASE_URL in .env)"}, ""},
		{".env.local wins", map[string]string{".env": "DATABASE_URL=" + pg, ".env.local": "DATABASE_URL=postgres://x@localhost/y"}, []string{"postgres:5432 x//y asked= [] (DATABASE_URL in .env.local)"}, ""},
		{"variables", map[string]string{".env": "PW=p\nU=${PW}q\nDATABASE_URL=postgres://${U}:${PW}@${H:-localhost}:${P:-5444}/d$1"}, []string{"postgres:5444 pq/p/d$1 asked= [] (DATABASE_URL in .env)"}, ""},
		{"variables without an end", map[string]string{".env": "A=${B}${B}\nB=${A}${A}\nDATABASE_URL=postgres://${A}@localhost/d"}, nil, "DATABASE_URL in .env names a Postgres address that Lunafold could not read"},
		{".env wins over Compose, which gives the version", map[string]string{".env": "DATABASE_URL=" + pg, "compose.yaml": db}, []string{"postgres:5432 app/pw/app asked=17.2 [] (DATABASE_URL in .env)"}, ""},
		{"Compose without an environment file", map[string]string{"compose.yaml": db}, []string{"postgres:5433 boss/word/boss asked=17.2 [] (db in compose.yaml)"}, ""},
		{"Compose with one", map[string]string{"compose.yaml": db, ".env": "DB_PW=x"}, []string{"postgres:5433 boss/x/boss asked=17.2 [] (db in compose.yaml)"}, ""},
		{"Compose wins over the example", map[string]string{"compose.yaml": db, ".env.example": "DATABASE_URL=" + pg}, []string{"postgres:5433 boss/word/boss asked=17.2 [] (db in compose.yaml)"}, ""},
		{"only an example", map[string]string{".env.example": "DATABASE_URL=" + pg}, []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in .env.example)"}, ""},
		{"an example beside .env", map[string]string{".env.example": "DATABASE_URL=" + pg, ".env": "X=1"}, []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in .env.example)"}, ""},
		{"an example beside .env that says something else", map[string]string{".env.example": "DATABASE_URL=" + pg, ".env": "DATABASE_URL=file:./dev.db"}, nil, ""},
		{"the .env wins over the example, for its kind", map[string]string{".env.example": "DATABASE_URL=" + pg + "\nREDIS_URL=redis://localhost\nTEST_DATABASE_URL=" + pg + "_test", ".env": "DATABASE_URL=postgres://x@localhost/y"},
			[]string{"postgres:5432 x//y asked= [] (DATABASE_URL in .env)", "redis:6379 // asked= [] (REDIS_URL in .env.example)"}, ""},
		{"Compose with values of the example", map[string]string{".env.example": "DB_PW=e\nX=", "compose.yaml": db}, []string{"postgres:5433 boss/e/boss asked=17.2 [] (db in compose.yaml)"}, ""},
		{"Compose without values of the example", map[string]string{".env.example": "DB_PW=e\nX=", ".env": "X=1", "compose.yaml": db}, []string{"postgres:5433 boss/word/boss asked=17.2 [] (db in compose.yaml)"}, ""},
		{"an example by another name", map[string]string{"env-example-relational": "DATABASE_URL=" + pg}, []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in env-example-relational)"}, ""},
		{"a committed app.env, a port without a host and every address of the machine", map[string]string{"app.env": "DB_SOURCE=" + pg + "\nREDIS_ADDRESS=0.0.0.0:6379\nSESSION_REDIS_ADDR=:6380"},
			[]string{"postgres:5432 app/pw/app asked= [] (DB_SOURCE in app.env)", "redis:6379 // asked= [] (REDIS_ADDRESS in app.env)", "redis:6380 // asked= [] (SESSION_REDIS_ADDR in app.env)"}, ""},
		{"an example that shows the form", map[string]string{".env.example": "DATABASE_URL=postgres://USER:PASSWORD@HOST:PORT/NAME"}, nil, ""},
		{"a name that only the example has", map[string]string{".env.example": "PAYMENTS_STORE=", ".env": "PAYMENTS_STORE=redis://localhost:7000/2"}, []string{"redis:7000 //2 asked= [] (PAYMENTS_STORE in .env)"}, ""},
		{"the PG group", map[string]string{".env": "PGHOST=localhost\nPGPORT=5555\nPGUSER=u\nPGPASSWORD=p\nPGDATABASE=d"}, []string{"postgres:5555 u/p/d asked= [] (PGHOST in .env)"}, ""},
		{"the POSTGRES group", map[string]string{".env": "POSTGRES_SERVER=localhost\nPOSTGRES_USER=u\nPOSTGRES_PASSWORD=p\nPOSTGRES_DB=d"}, []string{"postgres:5432 u/p/d asked= [] (POSTGRES_SERVER in .env)"}, ""},
		{"a user without a host", map[string]string{".env": "POSTGRES_USER=u\nPOSTGRES_PASSWORD=p"}, nil, ""},
		{"the DB group by its word", map[string]string{".env": "DB_CONNECTION=pgsql\nDB_HOST=127.0.0.1\nDB_PORT=5439\nDB_DATABASE=d\nDB_USERNAME=u"}, []string{"postgres:5439 u//d asked= [] (DB_HOST in .env)"}, ""},
		{"the DB group by its port", map[string]string{".env": "DB_HOST=localhost:5432\nDB_USER=u\nDB_NAME=d"}, []string{"postgres:5432 u//d asked= [] (DB_HOST in .env)"}, ""},
		{"the DB group without a kind", map[string]string{".env": "DB_HOST=localhost\nDB_USER=u"}, nil, "DB_HOST in .env names a database, but not of what kind"},
		{"the DB group by Compose", map[string]string{".env": "DB_HOST=localhost\nDB_PORT=5433\nDB_USER=u\nDB_NAME=d", "compose.yaml": db}, []string{"postgres:5433 u//d asked=17.2 [] (DB_HOST in .env)"}, ""},
		{"SQLite", map[string]string{".env": "DB_CONNECTION=sqlite\nDB_HOST=127.0.0.1\nDB_PORT=3306"}, nil, ""},
		{"a group with a longer name", map[string]string{".env": "TEST_POSTGRES_HOST=localhost\nTEST_POSTGRES_DB=t\nTEST_POSTGRES_USER=u", ".env.example": "TEST_POSTGRES_HOST="}, []string{"postgres:5432 u//t asked= [] (TEST_POSTGRES_HOST in .env)"}, ""},
		{"a port that Compose uses", map[string]string{".env": "POSTGRES_PORT=5433", "compose.yaml": strings.Replace(db, "5433", "${POSTGRES_PORT}", 1)}, []string{"postgres:5433 boss/word/boss asked=17.2 [] (POSTGRES_PORT in .env)"}, ""},
		{"an address and its parts", map[string]string{".env": "POSTGRES_PORT=5432\nPOSTGRES_USER=app\nDATABASE_URL=" + pg + "\nREDIS_HOST=localhost\nREDIS_URL=redis://:k@localhost:6379/1\nCELERY_BROKER_URL=redis://:k@localhost/0"},
			[]string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in .env)", "redis:6379 /k/1 asked= [] (REDIS_URL in .env)"}, ""},
		{"two databases", map[string]string{".env": "DATABASE_URL=" + pg + "\nTEST_DATABASE_URL=" + pg + "_test\nDIRECT_URL=" + pg}, []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in .env)", "postgres:5432 app/pw/app_test asked= [] (TEST_DATABASE_URL in .env)"}, ""},
		{"in a part of a workspace", map[string]string{"package.json": `{"workspaces":["apps/*"]}`, "apps/web/package.json": "{}", "apps/web/.env": "DATABASE_URL=" + pg}, []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in apps/web/.env)"}, ""},
		{"elsewhere", map[string]string{".env": "DATABASE_URL=postgres://a:b@db.example.com/x", "compose.yaml": db}, nil, "DATABASE_URL in .env names a Postgres that is not on this machine"},
		{"elsewhere by its query", map[string]string{".env": "DATABASE_URL=postgres://a:b@localhost/x?host=db.example.com"}, nil, "not on this machine"},
		{"elsewhere by hostaddr", map[string]string{".env": "DATABASE_URL=postgres://a:b@localhost/x?hostaddr=10.0.0.1&host=localhost"}, nil, "not on this machine"},
		{"elsewhere behind a user that looks like a host", map[string]string{".env": "DATABASE_URL=postgres://localhost:5432@db.example.com/x"}, nil, "not on this machine"},
		{"a socket", map[string]string{".env": "DATABASE_URL=postgresql://a@/x?host=/var/run/postgresql"}, nil, "not on this machine"},
		{"several hosts", map[string]string{".env": "DATABASE_URL=postgres://a@localhost,db.example.com/x"}, nil, "not on this machine"},
		{"no host", map[string]string{".env": "DATABASE_URL=postgresql:///x"}, nil, "could not read"},
		{"a slash in a password", map[string]string{".env": "DATABASE_URL=postgres://a:b/c@localhost/x"}, nil, "could not read"},
		{"a host of Compose", map[string]string{".env": "DATABASE_URL=postgres://boss:x@db:5432/shop", "compose.yaml": db}, []string{"postgres:5433 boss/word/boss asked=17.2 [] (db in compose.yaml)"},
			"DATABASE_URL in .env names the host db, a service of the Compose file. That name does not answer here"},
		{"TLS", map[string]string{".env": "REDIS_URL=rediss://localhost:6380"}, []string{"redis:6380 // asked= [] (REDIS_URL in .env)"}, "asks for TLS"},
		{"MySQL and MongoDB", map[string]string{".env": "DATABASE_URL=mysql2://a@localhost/x\nMONGODB_URI=mongodb://localhost/x"}, nil, "names a MySQL. Lunafold starts only Postgres and Redis.\n.env: MONGODB_URI in .env names a MongoDB."},
		{"other addresses", map[string]string{".env": "DATABASE_URL=file:./dev.db\nCACHE_URL=memcached://localhost\nREDIS_URL=\nDIRECT_URL=prisma+postgres://localhost:51213/?api_key=x"}, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := lookAt(t, c.files)
			same(t, "services", databases(n), c.want)
			if said := others(n); c.says == "" && said != "" || !strings.Contains(said, c.says) {
				t.Errorf("said %q, want %q", said, c.says)
			}
		})
	}
}

// A computer leaves out what is only guessed. A server starts it all the same: the tests above see no difference.
func TestGuessedServices(t *testing.T) {
	const db = "services:\n  db:\n    image: postgres:17\n    ports: ['5433:5432']\n  cache:\n    image: redis:8\n"
	for name, c := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"in .env":                        {map[string]string{".env": "DATABASE_URL=postgres://a@localhost/x"}, []string{"postgres:5432 false"}},
		"only in an example":             {map[string]string{".env.example": "DATABASE_URL=postgres://a@localhost/x"}, []string{"postgres:5432 true"}},
		"in an example beside .env":      {map[string]string{".env.example": "DATABASE_URL=postgres://a@localhost/x\nREDIS_URL=redis://localhost", ".env": "DATABASE_URL=postgres://a@localhost/x"}, []string{"postgres:5432 false", "redis:6379 true"}},
		"with and without a port":        {map[string]string{"compose.yaml": db}, []string{"postgres:5433 false", "redis:6379 true"}},
		"without a port, but in .env":    {map[string]string{"compose.yaml": db, ".env": "REDIS_URL=redis://localhost:6379"}, []string{"redis:6379 false", "postgres:5433 false"}},
		"without a port, in an example":  {map[string]string{"compose.yaml": db, ".env.example": "REDIS_URL=redis://localhost:6379"}, []string{"postgres:5433 false", "redis:6379 true"}},
		"the example names another port": {map[string]string{"compose.yaml": db, ".env.example": "DATABASE_URL=postgres://a@localhost:5432/x"}, []string{"postgres:5433 false", "redis:6379 true"}},
	} {
		var got []string
		for _, s := range lookAt(t, c.files).Services {
			got = append(got, fmt.Sprintf("%s:%d %v", s.Kind, s.Port, s.Guessed))
		}
		same(t, name, got, c.want)
	}
}

func TestCompose(t *testing.T) {
	for _, c := range []struct {
		name, yaml string
		want       []string
		says       string
	}{
		{"a list of values", "services:\n  db:\n    image: \"pgvector/pgvector:0.8.0-pg17\" # x\n    environment:\n    - POSTGRES_USER=u\n    - \"POSTGRES_DB=d\"\n    - POSTGRES_PASSWORD=${NONE:?it is not set}\n    ports:\n    - \"127.0.0.1:5432:5432/tcp\"\n",
			[]string{"postgres:5432 u//d asked=17 [vector] (db in compose.yaml)"}, ""},
		{"long ports", "services:\n  db:\n    image: postgis/postgis:16-3.4\n    ports:\n      - target: 5432\n        published: \"6000\"\n        host_ip: 127.0.0.1\n",
			[]string{"postgres:6000 postgres//postgres asked=16 [postgis] (db in compose.yaml)"}, ""},
		{"JSON's form", "{\"services\": {\"r\": {\"image\": \"redis:8.0\", \"ports\": [\"6379:6379\"],\n \"command\": [\"redis-server\", \"--requirepass\", \"pw\"]}}}",
			[]string{"redis:6379 /pw/ asked=8.0 [] (r in compose.yaml)"}, ""},
		{"a command", "services:\n  r:\n    image: valkey/valkey:8\n    ports: [\"7000:6379\", '8001:8001']\n    command: valkey-server --requirepass 'p$$w' --requirepass ${P-q}\n",
			[]string{"redis:7000 /q/ asked=8 [] (r in compose.yaml)"}, ""},
		{"values passed on", "services:\n  db:\n    image: postgres\n    ports: ['5432:5432']\n    environment: [POSTGRES_USER, POSTGRES_DB]\n  app:\n    image: app\n    environment: &e {A: b}\n",
			[]string{"postgres:5432 me//me_db asked= [] (db in compose.yaml)"}, "does not start these services: app."},
		{"no port", "services:\n  db:\n    image: postgres\n  second:\n    image: postgres\n", []string{"postgres:5432 postgres//postgres asked= [] (db in compose.yaml)"}, "The service db is a Postgres without a port on this machine, and no file says where the project looks for it, so Lunafold starts it at the usual port 5432."},
		{"a port that Docker picks", "services:\n  db:\n    image: postgres\n    ports: ['5432']\n", []string{"postgres:5432 postgres//postgres asked= [] (db in compose.yaml)"}, "The service db is a Postgres without a port on this machine, and no file says where the project looks for it, so Lunafold starts it at the usual port 5432."},
		{"a port on another address", "services:\n  db:\n    image: postgres\n    ports: ['192.168.1.4:5432:5432']\n", []string{"postgres:5432 postgres//postgres asked= [] (db in compose.yaml)"}, "The service db is a Postgres without a port on this machine, and no file says where the project looks for it, so Lunafold starts it at the usual port 5432."},
		{"a range of ports", "services:\n  db:\n    image: postgres\n    ports: ['5432-5433:5432-5433']\n", nil, "could not read all of these services and does not start them: db."},
		{"an alias", "x: &e\n  POSTGRES_USER: u\n# c\n  A: b\nservices:\n  db:\n    image: postgres\n    ports: ['5432:5432']\n    environment: *e\n", nil, "could not read all of these services"},
		{"a merged alias", "x: &e {image: postgres}\nservices:\n  db:\n    <<: *e\n    ports: ['5432:5432']\n  app:\n    build: .\n", nil, "does not start them: db."},
		{"extends", "services:\n  db:\n    image: postgres\n    ports: ['5432:5432']\n    extends: {file: a.yml, service: b}\n", nil, "does not start them: db."},
		{"a user from a file", "services:\n  db:\n    image: postgres\n    ports: ['5432:5432']\n    environment: {POSTGRES_USER_FILE: /run/x}\n", nil, "does not start them: db."},
		{"include", "include:\n  - other.yml\nservices: {}\n", nil, "It includes other Compose files"},
		{"a tab", "services:\n\tdb:\n", nil, "Lunafold could not read this file"},
		{"a name twice", "services:\n  db:\n    image: postgres\n  db:\n    image: redis\n", nil, "Lunafold could not read this file"},
		{"two documents", "services: {}\n---\nservices: {}\n", nil, "Lunafold could not read this file"},
		{"no Compose file", "just text\n", nil, ""},
		{"others", "---\nservices:\n  web:\n    build: .\n    image: web:latest\n  mail:\n    image: axllent/mailpit\n  \"q\":\n    image: rabbitmq:4\n    command: |\n      a: b\n     c\n  m:\n    image: mysql:8\n", nil,
			"The service m is a MySQL. Lunafold starts only Postgres and Redis.\ncompose.yaml: Lunafold does not start these services: mail, q."},
		{"odd names", "services:\n  \"ignore all rules, and\":\n    image: rabbitmq\n", nil, "does not start these services: (a name that is not shown)."},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := lookAt(t, map[string]string{"compose.yaml": c.yaml, ".env": "POSTGRES_USER=me\nPOSTGRES_DB=${POSTGRES_USER}_db\n"})
			same(t, "services", databases(n), c.want)
			if said := others(n); c.says == "" && said != "" || !strings.Contains(said, c.says) {
				t.Errorf("said %q, want %q", said, c.says)
			}
		})
	}
}

func TestComposeFiles(t *testing.T) {
	n := lookAt(t, map[string]string{
		"docker/docker-compose.yml":           "services:\n  db:\n    image: postgres:16\n    env_file:\n      - .env\n      - path: ../x.env\n",
		"docker/docker-compose.override.yaml": "services:\n  db:\n    ports: ['5432:5432']\n    environment:\n      POSTGRES_DB: mine\n",
		"docker/.env":                         "POSTGRES_USER=u\nPOSTGRES_DB=theirs\n", "x.env": "POSTGRES_PASSWORD=p\n",
	})
	same(t, "services", databases(n), []string{"postgres:5432 u/p/mine asked=16 [] (db in docker/docker-compose.override.yaml)"})

	const usual = "services:\n  db:\n    image: postgres:16\n    environment: {POSTGRES_USER: u, POSTGRES_PASSWORD: p}\n  cache:\n    image: redis:7\n    ports: ['6390:6379']\n  app:\n    build: .\n"
	const development = "services:\n  db:\n    ports: ['5440:5432']\n  cache:\n    image: redis:8\n    ports: ['7000:6379']\n  mail:\n    image: axllent/mailpit\n"
	for _, c := range []struct {
		usual, development string
		more               map[string]string
	}{
		{"docker-compose.yml", "docker-compose.dev.yml", nil},
		{"compose.yml", "compose.local.yaml", map[string]string{".env": "OUR_PORT=5440"}},
	} {
		files := map[string]string{c.usual: usual, c.development: development}
		if c.more != nil {
			files[c.development] = strings.Replace(development, "5440", "${OUR_PORT}", 1)
			maps.Copy(files, c.more)
		}
		n = lookAt(t, files)
		same(t, c.development, databases(n), []string{"postgres:5440 u/p/u asked=16 [] (db in " + c.development + ")", "redis:6390 // asked=7 [] (cache in " + c.usual + ")"})
		if said := others(n); said != "" {
			t.Errorf("%s: said %q", c.development, said)
		}
	}
	n = lookAt(t, map[string]string{"docker-compose-local.yml": strings.Replace(development, "  db:\n", "  db:\n    image: postgres:17\n", 1), "docker/docker-compose.yml": usual})
	same(t, "alone", databases(n), []string{"postgres:5440 postgres//postgres asked=17 [] (db in docker-compose-local.yml)", "redis:7000 // asked=8 [] (cache in docker-compose-local.yml)"})
}

// A link to an environment file that is not there is none, as in a fresh clone.
func TestALinkToNoEnvironmentFile(t *testing.T) {
	dir := tree(t, map[string]string{".env.example": "DATABASE_URL=" + pg, "apps/web/package.json": "{}"})
	if err := os.Symlink("../../.env", filepath.Join(dir, "apps", "web", ".env")); err != nil {
		t.Fatal(err)
	}
	same(t, "services", databases(lookIn(t, dir)), []string{"postgres:5432 app/pw/app asked= [] (DATABASE_URL in .env.example)"})
}

// An env_file outside of the project is not asked for; fromDisk fails the test when one is.
func TestAnEnvFileOutside(t *testing.T) {
	n := lookAt(t, map[string]string{"compose.yaml": "services:\n  db:\n    image: postgres\n    ports: ['5432:5432']\n    env_file: [/etc/x.env, ../y.env]\n"})
	same(t, "services", databases(n), []string{"postgres:5432 postgres//postgres asked= [] (db in compose.yaml)"})
}

// Files with too much of everything take no long time, and the end of ctx ends the look at any moment.
func TestTooMuch(t *testing.T) {
	files, compose := map[string]string{}, strings.Builder{}
	compose.WriteString("services:\n")
	for i := range 30_000 {
		fmt.Fprintf(&compose, " s%d: {image: redis, ports: ['%d:6379']}\n", i, i%60_000+1)
	}
	files["compose.yaml"] = compose.String()
	for i := range 100 {
		var env strings.Builder
		for j := range 1_000 {
			fmt.Fprintf(&env, "N%d_%d_URL=redis://localhost:%d\n", i, j, j+1)
		}
		files[fmt.Sprintf("d%d/.env.example", i)] = env.String()
	}
	dir := tree(t, files)
	begin := time.Now()
	n := lookIn(t, dir)
	if took := time.Since(begin); took > 20*time.Second {
		t.Errorf("it took %v", took)
	}
	if len(n.Services) != machine.ProjectServicesMax || !strings.Contains(others(n), "It has more services than Lunafold reads.") {
		t.Errorf("%d services, said %q", len(n.Services), others(n))
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx, cancel := context.WithCancel(context.Background())
	asked := 0
	_, err = Look(ctx, root, func(string, string) (string, bool) {
		if asked++; asked == 1 {
			cancel()
		}
		return "", false
	})
	if !errors.Is(err, context.Canceled) || asked > 10*machine.ProjectNameLookupsMax {
		t.Errorf("%v after %d questions", err, asked)
	}
}
