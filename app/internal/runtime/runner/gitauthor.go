package runner

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// gitAuthorFile is what /etc/gitconfig of the image includes, in runDir (agents.md §5).
const gitAuthorFile = "gitconfig"

// gitAuthor brings git's author on this server in line with the tool manifest that a computer sent (agents.md §5). It is
// asked after the first sync of the agent's files and with each health check, so it looks at size and time first.
type gitAuthor struct {
	dir string // runDir; "" does nothing

	mu   sync.Mutex
	of   string // the manifest that was read last, and how it was
	last stamp
}

// follow reports an error once for a manifest: it is tried again when another one comes.
func (g *gitAuthor) follow(manifest string) error {
	if g.dir == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var now stamp
	if st, err := os.Lstat(manifest); err == nil {
		now = stamp{st.Size(), st.ModTime()}
	}
	if g.of == manifest && now == g.last {
		return nil
	}
	g.of, g.last = manifest, now
	data, err := readManifest(manifest)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var m contract.ToolingManifest
	if err == nil {
		if err := json.Unmarshal(data, &m); err != nil {
			return err // what is there stays
		}
	}
	at := filepath.Join(g.dir, gitAuthorFile)
	if m.Git == nil || !m.Git.Valid() {
		if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := makeRunDir(g.dir); err != nil {
		return err
	}
	return config.WriteFileAtomic(at, []byte("[user]\n\tname = "+gitQuote(m.Git.Name)+"\n\temail = "+gitQuote(m.Git.Email)+"\n"), 0o644)
}

// readManifest reads a file that lies in the agents' home: no link of theirs leads out of its folder and no pipe is waited for.
func readManifest(path string) ([]byte, error) {
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return needs.ReadFile(dir, filepath.Base(path))
}

// gitQuote writes a value for a file of git's settings: in quotes, where only these two mean something else. There are no
// control characters in it (contract.GitAuthor.Valid).
func gitQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func (r *runner) writeGitAuthor() {
	if err := r.author.follow(filepath.Join(r.layoutNow().Profile.Home, ".lunafold", "tooling", "manifest.json")); err != nil {
		r.log.Warn("commits on this server do not get the owner's name", "error", logsafe.Err(err))
	}
}
