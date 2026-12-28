package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// whereAsked is what the folder of Codex's locks was when a program was last asked for its version.
type whereAsked struct{ locks time.Time }

// Here reports whether the sessions of this computer's Codex can sync: whether it locks those that it has open (agents.md
// §8.5). program is the codex that a terminal finds. Without one ("") the folder of the locks says that an app or an editor
// brought one. old: program is too old, and nothing else counts then. After an error nobody knows, and the next look asks
// again. Only one goroutine may call it.
func (a *Adapter) Here(ctx context.Context, program string) (on, old bool, err error) {
	st, err := os.Stat(filepath.Join(a.o.CodexHome, lockFolder))
	locks := err == nil && st.IsDir()
	if strings.EqualFold(filepath.Ext(program), ".cmd") {
		v := npmVersion(program)
		if v != "" && tooOld(v) {
			return false, true, nil
		}
		if v == "" { // not npm's: as without one
			program = ""
		}
	} else if program != "" {
		var at time.Time
		if locks {
			at = st.ModTime()
		}
		if old, err = a.old(ctx, program, at); err != nil || old {
			return false, old, err
		}
	}
	return (program != "" || locks) && a.homeHere(), false, nil
}

// old asks program for its version, once while its file stays the same. One that was too old is asked again when a Codex
// took a lock since then, at locks: a version manager's file stays the same when it brings a newer Codex.
func (a *Adapter) old(ctx context.Context, program string, locks time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, contract.AgentProbeTimeoutMs*time.Millisecond)
	defer cancel()
	a.cli.mu.Lock()
	if tooOld(a.cli.text) && !locks.Equal(a.where.locks) {
		a.cli.of = nil
	}
	a.cli.mu.Unlock()
	a.where.locks = locks
	v, err := a.version(ctx, program)
	return err == nil && tooOld(v), err
}

// npmVersion is the version of the Codex behind npm's codex.cmd on a PC, "" when npm's package is not beside it. Nobody starts the
// .cmd to ask it (D-866).
func npmVersion(cmd string) string {
	var p struct{ Version string }
	b, err := os.ReadFile(filepath.Join(filepath.Dir(cmd), "node_modules", "@openai", "codex", "package.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Version
}

// tooOld reports whether a version of Codex takes no lock; one that is no version counts as such.
func tooOld(version string) bool {
	return semver.Compare("v"+version, "v"+contract.CodexMinVersion) < 0
}

// homeHere reports whether this device has the Codex home. A computer never gets one from Lunafold.
func (a *Adapter) homeHere() bool {
	st, err := os.Stat(a.o.CodexHome)
	return err == nil && st.IsDir()
}
