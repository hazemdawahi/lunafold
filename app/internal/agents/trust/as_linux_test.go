package trust

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The list of a server is made as the agent's user, not as root: a file that is closed to him is not there, and a way through
// a folder that is closed to him, or that only root's group may enter, hides nothing. This process stays root.
func TestAsTheAgentsUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("for root")
	}
	const uid = 1000
	l, cwd := folder(t)
	put(t, filepath.Join(l.Space, "s.json"), "the agent's")
	for name, mode := range map[string]os.FileMode{"root": 0o700, "group": 0o750, "all": 0o755} {
		dir := filepath.Join(l.Space, name)
		if err := errors.Join(os.Mkdir(dir, 0o700), os.Chmod(dir, mode)); err != nil {
			t.Fatal(err)
		}
		link(t, "../"+name+"/../s.json", filepath.Join(cwd, name))
	}
	put(t, filepath.Join(cwd, "secret"), "root's")
	for _, p := range []string{filepath.Dir(l.Space), l.Space, cwd, filepath.Join(l.Space, "s.json")} {
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	look := func(l *List) (found []string) {
		for _, name := range []string{"root", "group", "all"} {
			if l.Finds(filepath.Join(cwd, name)) {
				found = append(found, name)
			}
		}
		if data, _ := l.Read(filepath.Join(cwd, "secret")); data != nil {
			found = append(found, "secret")
		}
		return found
	}
	var got []string
	if _, err := As(uid, uid, func() (contract.FolderTrust, error) {
		got = look(begin(t, l.Space, cwd))
		return contract.FolderTrust{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"all"}) {
		t.Errorf("as the agent's user: %q", got)
	}
	if got := look(l); !slices.Equal(got, []string{"root", "group", "all", "secret"}) {
		t.Errorf("as root again: %q", got)
	}
}
