package runner

import (
	"encoding/json"
	"errors"
	"fmt"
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

// gitAuthor brings git's author on this server in line with the tool lists that the computers sent (agents.md §5). It is
// asked after the first sync of the agent's files and with each health check, so it looks at size and time first.
type gitAuthor struct {
	dir string // runDir; "" does nothing

	mu   sync.Mutex
	last string // the lists that were read last, and how they were
}

// follow takes the author of the newest list that names one: of the lists that each computer has of its own in the folder
// lists, or else of the one list of a hub that keeps one (state.md §13.7). It reports an error once: the lists are read again
// when one of them changes.
func (g *gitAuthor) follow(manifest, lists string) error {
	if g.dir == "" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	files, _ := filepath.Glob(filepath.Join(lists, "*.json"))
	if len(files) == 0 {
		files = []string{manifest}
	}
	now := ""
	for _, f := range files {
		if st, err := os.Lstat(f); err == nil {
			now += fmt.Sprintf("%s %d %d\n", f, st.Size(), st.ModTime().UnixNano())
		}
	}
	if now == g.last && now != "" {
		return nil
	}
	g.last = now
	var m contract.ToolingManifest
	var failed error
	for _, f := range files {
		var one contract.ToolingManifest
		data, err := readManifest(f)
		if err == nil {
			err = json.Unmarshal(data, &one)
		}
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				failed = err
			}
			continue
		}
		if one.Git != nil && one.Git.Valid() && (m.Git == nil || one.GeneratedAt > m.GeneratedAt) {
			m = one
		}
	}
	if m.Git == nil && failed != nil {
		return failed // what is there stays
	}
	at := filepath.Join(g.dir, gitAuthorFile)
	if m.Git == nil {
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
	at := filepath.Join(r.layoutNow().Profile.Home, ".lunafold")
	if err := r.author.follow(filepath.Join(at, "tooling", "manifest.json"), filepath.Join(at, filepath.FromSlash(contract.ToolListsDir))); err != nil {
		r.log.Warn("commits on this server do not get the owner's name", "error", logsafe.Err(err))
	}
}
