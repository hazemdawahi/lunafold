//go:build unix

package homebrew

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestDatabaseFormulae(t *testing.T) {
	for formula, want := range map[string]contract.DatabaseKind{"postgresql": "postgres", "postgresql@18": "postgres", "redis": "redis", "valkey": "redis", "postgresql@18x": "", "postgresql-hll": "", "libpq": "",
		"redis@6.2": "", "mysql": "", "mongodb-community": "", "": "", "postgresql@18\nx": ""} {
		if got := Database(formula); got != want {
			t.Errorf("%q: %q, want %q", formula, got, want)
		}
	}
}

func TestStartedIsReadFromItsFileAlone(t *testing.T) {
	home := t.TempDir()
	agents := filepath.Join(home, "Library", "LaunchAgents")
	if Started(home, "redis") {
		t.Error("without a folder")
	}
	write(t, filepath.Join(agents, "homebrew.mxcl.postgresql@18.plist"), "x", 0o644)
	write(t, filepath.Join(agents, "sh.brew.valkey.plist"), "x", 0o644)
	write(t, filepath.Join(agents, "homebrew.mxcl.nginx.plist"), "x", 0o644)
	for formula, want := range map[string]bool{"postgresql@18": true, "valkey": true, "postgresql@17": false, "postgresql": false, "redis": false, "nginx": false, "../LaunchAgents/x": false} {
		if got := Started(home, formula); got != want {
			t.Errorf("%s: %v", formula, got)
		}
	}
}

func TestPortOfSettings(t *testing.T) {
	prefix := t.TempDir()
	for formula, usual := range map[string]int{"postgresql@17": 5432, "redis": 6379, "valkey": 6379} {
		same(t, formula+" without settings", Port(prefix, formula), usual)
	}
	at := map[string]string{"postgresql@17": "var/postgresql@17/postgresql.conf", "redis": "etc/redis.conf", "valkey": "etc/valkey.conf"}
	for _, c := range []struct {
		formula, text string
		want          int
	}{
		{"postgresql@17", "#port = 5433\t\t\t# (change requires restart)\n", 5432}, {"postgresql@17", "listen_addresses = '*'\nport = 5433\t# (change requires restart)\n", 5433}, {"postgresql@17", "port=5434", 5434},
		{"postgresql@17", "port = '5435'\n", 5435}, {"postgresql@17", "port 5436\r\n", 5436}, {"postgresql@17", "port = 5433\nport = 5437\n", 5437}, {"postgresql@17", "port = 99999\n", 5432}, {"postgresql@17", "support = 1\n", 5432},
		{"redis", "# port 1\ntls-port 6390\nport 6380\n", 6380}, {"valkey", "port 6381", 6381}, {"redis", "port 0\n", 6379},
	} {
		write(t, filepath.Join(prefix, filepath.FromSlash(at[c.formula])), c.text, 0o644)
		if got := Port(prefix, c.formula); got != c.want {
			t.Errorf("%s with %q: %d, want %d", c.formula, c.text, got, c.want)
		}
	}
}

func TestStartAService(t *testing.T) {
	w := newMac(t)
	if err := Start(context.Background(), w.Machine, "postgresql@17"); err != nil {
		t.Fatal(err)
	}
	same(t, "calls", w.Calls(), "[brew services start postgresql@17]")
	env, _ := os.ReadFile(filepath.Join(w.Dir, "env"))
	for _, kv := range quiet {
		if !strings.Contains(string(env), kv+"\n") {
			t.Errorf("without %s", kv)
		}
	}
	w.answer("redis.install", "echo 'Error: Failure while executing; launchctl bootstrap exited with 5.' >&2; exit 1")
	err := Start(context.Background(), w.Machine, "redis")
	if !errors.Is(err, ErrFailed) || !strings.Contains(w.Read("data/logs/project/databases.log"), "launchctl bootstrap exited with 5") {
		t.Errorf("%v", err)
	}
	w.Calls()
	for _, formula := range []string{"nginx", "", "--all", "mysql"} {
		if err := Start(context.Background(), w.Machine, formula); !errors.Is(err, ErrFailed) {
			t.Errorf("%q: %v", formula, err)
		}
	}
	if calls := w.Calls(); calls != nil {
		t.Errorf("brew was called: %q", calls)
	}
}
