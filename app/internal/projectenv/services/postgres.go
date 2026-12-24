package services

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

// startPostgres goes on after head. $3 is the newest version that is installed, $4 the server's options. The data folder
// gets its name when initdb is through with it and all of it is on the disk: one sync of the disk, since one for each of
// its thousand files takes a busy server many seconds. The files with process ids go, since nobody lives here: with the
// number of a stranger in them Postgres would not start.
const startPostgres = head + `[ -n "$3" ] || { echo "it is not installed on this machine" >&2; exit 1; }
for p in /proc/[0-9]*; do
	[ "$p/cwd" -ef data ] && [ "$(cat "$p/comm")" = postgres ] && exit 75
done
if [ ! -e data ]; then
	rm -rf data.new
	"/usr/lib/postgresql/$3/bin/initdb" -D data.new -U postgres -E UTF8 --locale=C.UTF-8 -T english --auth=trust --no-sync >&2 || exit 1
	sync -f data.new && mv data.new data || exit 1
	echo new
fi
version=$(cat data/PG_VERSION) || exit 1
bin=/usr/lib/postgresql/$version/bin
[ -x "$bin/postgres" ] || {
	echo "the data in $1 is of version $version, and this machine has $3. It stays as it is. Move that folder away to begin with an empty database" >&2
	exit 1
}
rm -rf data/postmaster.pid run && mkdir run || exit 1
[ ! -e log ] || mv -f log log.1
exec "$bin/pg_ctl" start -W -s -D "$1/data" -l "$1/log" -o "$4"
`

// options win over the server's own files. The parallel workers would share memory in /dev/shm, which has 64 MB in a
// container. After a hard stop one sync of the disk comes before the recovery, not one for each file, which can take longer
// than ProjectServiceStartMs on a busy disk.
func options(port int) string {
	return fmt.Sprintf("-c listen_addresses=127.0.0.1,::1 -c port=%d -c unix_socket_directories=../run -c shared_buffers=%s"+
		" -c max_parallel_workers_per_gather=0 -c max_parallel_maintenance_workers=0 -c recovery_init_sync_method=syncfs"+
		" -c log_min_messages=fatal", port, machine.PostgresSharedBuffers)
}

// newestPostgres is the highest version that is installed, as Debian lays them out; "" is none.
func newestPostgres() string {
	found, _ := filepath.Glob("/usr/lib/postgresql/*/bin/postgres")
	newest := 0
	for _, f := range found {
		if n, err := strconv.Atoi(filepath.Base(filepath.Dir(filepath.Dir(f)))); err == nil {
			newest = max(newest, n)
		}
	}
	if newest == 0 {
		return ""
	}
	return strconv.Itoa(newest)
}

// passing are the failures that a second try does not meet: the server comes up or goes down, somebody works in the template
// of a new database, or somebody makes the same role or database now, such as the psql of a Lunafold that was killed.
var passing = regexp.MustCompile(`the database system is|is being accessed by other users|already exists|duplicate key value|concurrently updated`)

// postgres brings the server up and makes the project's role and database when they are missing.
func (p place) postgres(ctx context.Context, s needs.Service) (made bool, version string, notes []string, err error) {
	for _, name := range []string{s.User, s.Database} {
		// Postgres cuts a longer name of an address to 63 bytes, also in the middle of a character, and no role can have that name.
		if !utf8.ValidString(name) || strings.ContainsRune(name, 0) || !utf8.ValidString(name[:min(len(name), 63)]) {
			return false, "", nil, fmt.Errorf("Postgres does not take the user or the database of the address (%s)", s.From)
		}
	}
	newest := newestPostgres()
	var project string
	ask := func() (answer, string, error) {
		// The server of this folder is the one behind the socket in it. It lets everybody in, so one that does not is
		// another one.
		out, code, err := p.psql(ctx, newest, filepath.Join(p.dir, "run"), "postgres", "postgres", "", makeSQL(s))
		if code < 0 {
			return nobody, "", err
		}
		made = made || strings.Contains(out, "CREATE DATABASE")
		ours := lines(out, "start")
		switch {
		case code != 0 && passing.MatchString(out):
			return waiting, "", nil
		case strings.Contains(out, "too many clients") || strings.Contains(out, "remaining connection slots"):
			return refused, fmt.Sprintf("every connection of Postgres on port %d is in use", p.port), nil
		case code != 0 && code != 2: // 2 is no connection
			return refused, fmt.Sprintf("Postgres on port %d does not take the user or the database of the address (%s)", p.port, s.From), nil
		case code == 2 && !held(ctx, p.port):
			return nobody, "", nil
		}
		project, code, err = p.psql(ctx, newest, "127.0.0.1", s.User, s.Database, string(s.Password), lookSQL(s))
		switch {
		case code < 0:
			return nobody, "", err
		case code != 0 && passing.MatchString(project):
			return waiting, "", nil
		case code == 0 && (ours == nil || slices.Equal(ours, lines(project, "start"))):
			return up, "", nil
		case ours != nil:
			return refused, fmt.Sprintf("Postgres on port %d does not let the project in with its address (%s)", p.port, s.From), nil
		}
		return stranger, fmt.Sprintf("port %d is in use by a program that does not let the project in with its address (%s). End it, or make it take that address",
			p.port, s.From), nil
	}
	err = p.bring(ctx, ask, func(mode string) error {
		new, err := p.run(ctx, startPostgres, machine.Command{Env: []string{"LC_ALL=C"}}, mode, newest, options(p.port))
		made = made || s.Database == "postgres" && new
		return err
	})
	if err != nil {
		return false, "", nil, err
	}
	if v := lines(project, "version"); len(v) == 1 {
		version = v[0]
	}
	for _, e := range s.Extensions {
		if plainRe.MatchString(e) && !slices.Contains(lines(project, "has"), e) {
			notes = append(notes, fmt.Sprintf("The project's Postgres image has the extension %s, and the Postgres on port %d does not.", e, p.port))
		}
	}
	return made, version, notes, nil
}

// quote makes a string of SQL.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// makeSQL makes the role, with all rights as in Docker's image, and the database, only when they are missing. Postgres
// cuts a longer name to 63 bytes, here as in an address.
func makeSQL(s needs.Service) string {
	user, database := quote(s.User)+"::name", quote(s.Database)+"::name"
	return "SET standard_conforming_strings = on;\n" +
		"SELECT format('CREATE ROLE %I SUPERUSER LOGIN', " + user + ") WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = " + user + ") \\gexec\n" +
		"SELECT format('CREATE DATABASE %I OWNER %I', " + database + ", " + user + ") WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = " + database + ") \\gexec\n" +
		"SELECT 'start=' || extract(epoch FROM pg_postmaster_start_time());\n"
}

// lookSQL changes nothing: when this server started, its version, and which of the asked extensions it has.
func lookSQL(s needs.Service) string {
	names := []string{"''"}
	for _, e := range s.Extensions {
		names = append(names, quote(e))
	}
	return "SELECT 'start=' || extract(epoch FROM pg_postmaster_start_time());\n" +
		"SELECT 'version=' || current_setting('server_version');\n" +
		"SELECT 'has=' || name FROM pg_available_extensions WHERE name IN (" + strings.Join(names, ", ") + ");\n"
}

// psql runs sql and returns what psql says and its exit code, or -1 with an error when it did not run to its end. The
// output is in no log, since the messages of Postgres name the user and the database.
func (p place) psql(ctx context.Context, version, host, user, database, password, sql string) (string, int, error) {
	if version == "" {
		return "", -1, fmt.Errorf("Postgres is not installed on this machine")
	}
	if strings.ContainsAny(password, "\n\x00") {
		password = "" // no client can send it; the server of this package asks for none
	}
	out, err := p.m.Ask(ctx, machine.Command{Name: p.name + "-ask", Dir: p.all, Args: []string{"sh", "-c", `IFS= read -r PGPASSWORD
[ -z "$PGPASSWORD" ] || export PGPASSWORD
exec "$1" -X -A -t -v ON_ERROR_STOP=1 2>&1`, "sh", "/usr/lib/postgresql/" + version + "/bin/psql"},
		Env: []string{"LC_ALL=C", "PGCLIENTENCODING=UTF8", "PGCONNECT_TIMEOUT=" + strconv.Itoa(machine.ProjectServiceAskMs/1000),
			"PGHOST=" + host, "PGPORT=" + strconv.Itoa(p.port), "PGUSER=" + user, "PGDATABASE=" + database},
		Stdin: []byte(password + "\n" + sql)})
	return out, exitCode(err), err
}
