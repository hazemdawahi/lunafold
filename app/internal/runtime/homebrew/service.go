package homebrew

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// Homebrew's databases as services of a Mac (contracts/environment.md §11.7).

var (
	postgresRe = regexp.MustCompile(`^postgresql(?:@[0-9]{1,3})?$`)
	// portRe is the line of a port in the settings of Postgres ("port = 5433  # comment") and of Redis ("port 6380").
	portRe = regexp.MustCompile(`(?m)^[ \t]*port(?:[ \t]*=[ \t]*|[ \t]+)'?([0-9]{1,5})'?[ \t]*(?:#.*)?\r?$`)
)

const servicesLog = "databases" // with what Docker says (environment.md §11.7)

// Database is the kind of a formula that Lunafold may start as a service, "" for every other one.
func Database(formula string) contract.DatabaseKind {
	switch {
	case postgresRe.MatchString(formula):
		return contract.DatabasePostgres
	case formula == "redis" || formula == "valkey":
		return contract.DatabaseRedis
	}
	return ""
}

// Started reports whether Homebrew starts a formula at each sign-in: one of its two files is in Library/LaunchAgents below home.
// No brew runs for it. Changed does not see these files, so it is asked at each pass.
func Started(home, formula string) bool {
	if Database(formula) == "" {
		return false
	}
	for _, maker := range []string{"homebrew.mxcl.", "sh.brew."} {
		if st, err := os.Stat(filepath.Join(home, "Library", "LaunchAgents", maker+formula+".plist")); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// Port is where a formula of Database answers: by the line port of its settings below prefix, else the usual one.
func Port(prefix, formula string) int {
	usual, settings := 6379, filepath.Join(prefix, "etc", formula+".conf")
	if Database(formula) == contract.DatabasePostgres {
		usual, settings = 5432, filepath.Join(prefix, "var", formula, "postgresql.conf")
	}
	f, err := os.Open(settings)
	if err != nil {
		return usual
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, contract.JsonBodyMaxBytes))
	if all := portRe.FindAllStringSubmatch(string(b), -1); all != nil { // the last one counts, for both
		if n, err := strconv.ParseUint(all[len(all)-1][1], 10, 16); err == nil && n > 0 {
			return int(n)
		}
	}
	return usual
}

// Start starts a formula of Database as a service. The caller wrote down that it begun, and waits for the answer. An error is one
// of Install's.
func Start(ctx context.Context, m machine.Machine, formula string) error {
	prefix, ok := Find()
	if !ok {
		return ErrBusy
	}
	if Database(formula) == "" {
		return fmt.Errorf("%w: it is no database of Homebrew's", ErrFailed)
	}
	b := brew{m: m, prefix: prefix, name: formula}
	return b.verdict(ctx, m.Do(ctx, machine.Command{Name: servicesLog, Dir: prefix, Env: quiet, Limit: limit, Idle: idle,
		Args: []string{filepath.Join(prefix, "bin", "brew"), "services", "start", formula}}))
}
