//go:build !windows

package firstlook

import (
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The rules of a PC that need no Windows: its variables, its folders of apps and of temporary files, and the one agent that
// runs there.
func TestOnAPC(t *testing.T) {
	w := newWorld(t, "windows")
	w.make("D ~/AppData/Local/Temp", "D ~/AppData/Roaming/app", "D ~/dev/app")
	w.o.Environ = []string{"Temp=" + w.path("~/AppData/Local/Temp"), "SYSTEMROOT=" + w.path("/Windows")}
	w.o.Cwd = w.home
	for p, want := range map[string]contract.FolderRefusal{
		"~/AppData": contract.RefusedLibrary, "~/AppData/Roaming/app": contract.RefusedLibrary,
		"~/AppData/Local/Temp": contract.RefusedTemporary, "~": contract.RefusedHome, "~/dev": "",
	} {
		w.o.Folder = w.path(p)
		var got contract.FolderRefusal
		if r := w.look().Refused; r != nil {
			got = r.Why
		}
		if got != want {
			t.Errorf("%s: %q, want %q", p, got, want)
		}
	}

	for i := range w.o.Profiles {
		p := &w.o.Profiles[i]
		if p.Kind != "claude" {
			p.Shown, p.Level, p.Own = true, contract.AgentLevelBasic, &contract.OwnAgentProfile{}
		}
		w.standIn(*p, "echo "+p.Find.TestedUpTo)
	}
	w.o.Folder, w.o.SignedIn = "", says(true, nil)
	for i, kv := range w.o.Environ {
		if len(kv) > 5 && kv[:5] == "PATH=" {
			w.o.Environ[i] = "Path=" + kv[5:]
		}
	}
	if l := w.look(); len(l.Agents) != 1 || l.Agents[0].Kind != "claude" || l.Agents[0].Command != "claude" {
		t.Errorf("the agents of a PC: %+v", l.Agents)
	}
}
