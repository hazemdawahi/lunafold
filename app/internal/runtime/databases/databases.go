// Package databases finds the databases of projects in Docker, and starts on a computer that joined those that ran on
// another computer of the owner (contracts/environment.md §11.7). It keeps nothing: the daemon remembers what was done. No
// error has a sentence for the owner, a value of the project or words of `docker compose config`: restore says it.
//
//	d := Find(ctx, m, path, home)
//	all, err := d.Containers(ctx, m)
//	note, ok := Note(c, folder, files)          // on the computer where it ran
//	conf, err := d.Read(ctx, m, files)          // on the new one
//	x, err := conf.Take(service)
//	err = d.Free(ctx, m, x, all)
//	err = d.Fetch(ctx, m, x)
//	err = d.Start(ctx, m, x)
package databases

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Where the owner's own Docker and databases are. No test meets them: see Apart.
var (
	// Places are the programs that may be Docker's. The first that is there counts, and a bare name is looked up on the PATH.
	Places = []string{"docker", "/usr/local/bin/docker", "/opt/homebrew/bin/docker", "~/.docker/bin/docker", "~/.orbstack/bin/docker",
		"/Applications/Docker.app/Contents/Resources/bin/docker"}
	// App is Docker Desktop on a Mac: when it is there, `open -a Docker` opens it.
	App = "/Applications/Docker.app"
	// Data are the folders of the databases that Linux installs, and of the installer of Postgres for a Mac.
	Data = map[contract.DatabaseKind][]string{
		contract.DatabasePostgres: {"/var/lib/postgresql", "/var/lib/pgsql", "/Library/PostgreSQL"},
		contract.DatabaseRedis:    {"/var/lib/redis"},
	}
	// Dial is the one way to a port of this computer.
	Dial = dial
)

// usual are the ports where databases usually answer; the last is Supabase's.
var usual = []int{5432, 6379, 3306, 27017, 54322}

// Apart keeps this process away from the owner's own Docker and databases, for tests. docker is the stand-in for Docker's
// program, whose app is at docker+".app", or "": then there is no Docker, whatever the PATH says. At a usual port nobody is
// there, and nobody is asked: a test takes a free one.
func Apart(docker string) {
	Places, App, Data = nil, "", nil
	if docker != "" {
		Places, App = []string{docker}, docker+".app"
	}
	Dial = func(ctx context.Context, port int) (net.Conn, error) {
		if slices.Contains(usual, port) {
			return nil, syscall.ECONNREFUSED
		}
		return dial(ctx, port)
	}
}

func dial(ctx context.Context, port int) (conn net.Conn, err error) {
	d := net.Dialer{Timeout: contract.ProjectServiceAskMs * time.Millisecond}
	var all []error
	for _, host := range []string{"127.0.0.1", "::1"} {
		if conn, err = d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
			return conn, nil
		}
		all = append(all, err)
	}
	return nil, errors.Join(all...)
}

var titles = map[contract.DatabaseKind]string{contract.DatabasePostgres: "Postgres", contract.DatabaseRedis: "Redis", contract.DatabaseMySQL: "MySQL",
	contract.DatabaseMongoDB: "MongoDB", contract.DatabaseSupabase: "Supabase"}

// Title is a kind in words.
func Title(k contract.DatabaseKind) string { return titles[k] }

// Starts reports whether Lunafold starts a database of the kind. The others get a line.
func Starts(k contract.DatabaseKind) bool {
	return k == contract.DatabasePostgres || k == contract.DatabaseRedis
}

// inHome puts the owner's home folder in the place of a "~" in front.
func inHome(place, home string) string {
	if rest, ok := strings.CutPrefix(place, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return place
}
