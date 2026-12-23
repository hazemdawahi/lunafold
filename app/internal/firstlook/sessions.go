package firstlook

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// session is a session file, or the folder that one was started in.
type session struct {
	path string
	at   int64 // its last change, in nanoseconds
}

// sessions finds the projects in which the person used an agent, from the heads of the newest session files. Such a file is
// data that another device or a tool may have written: nothing but the folder that the session was started in is taken from
// it, and usedAt lets only some folders through.
func (f *finder) sessions(ctx context.Context) {
	var dirs []string
	for _, p := range f.o.Profiles {
		// projects/<folder>/<session>.jsonl is how the one shown agent that keeps a file for each session lays them out.
		if settings := f.settingsOf(p); p.Shown && p.Sessions.Store == "file_per_session" && len(settings) > 0 {
			top := filepath.Join(settings[len(settings)-1], "projects")
			if info, err := os.Lstat(top); err != nil || !info.IsDir() {
				continue
			}
			_, entries := f.list(top)
			for _, e := range entries {
				if e.IsDir() {
					dirs = append(dirs, filepath.Join(top, e.Name()))
				}
			}
		}
	}
	var files []session
	each(ctx, dirs, func(dir string) (out []session) {
		_, entries := f.list(dir)
		for _, e := range entries {
			if filepath.Ext(e.Name()) != ".jsonl" {
				continue
			}
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
				out = append(out, session{filepath.Join(dir, e.Name()), info.ModTime().UnixNano()})
			}
		}
		return out
	}, func(out []session) { files = append(files, out...) })
	slices.SortFunc(files, func(a, b session) int { return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(a.path, b.path)) })

	started := map[string]int64{} // the folders, with the newest session of each
	each(ctx, files[:min(len(files), contract.SetupLookSessions)], func(s session) session {
		return session{startedIn(head(s.path, contract.SetupLookHeadBytes)), s.at}
	}, func(s session) { started[s.path] = max(started[s.path], s.at) })

	used := map[string]project{}
	each(ctx, slices.Collect(maps.Keys(started)), func(dir string) project {
		p, _ := f.usedAt(dir)
		p.used = started[dir]
		return p
	}, func(p project) {
		if p.root == "" {
			return
		}
		f.saw(p)
		if old, ok := used[p.root]; ok {
			p.used = max(p.used, old.used)
			if len(old.folder) < len(p.folder) {
				p.folder = old.folder // that of a worktree, which holds the repository too
			}
		}
		used[p.root] = p
	})
	f.used = slices.SortedFunc(maps.Values(used), func(a, b project) int {
		return cmp.Or(cmp.Compare(b.used, a.used), cmp.Compare(a.root, b.root))
	})
}

// startedIn is the folder in the first record that names one, "" for none. The last record of a head may be cut off.
func startedIn(head []byte) string {
	for line := range bytes.Lines(head) {
		d := json.NewDecoder(bytes.NewReader(line))
		if t, err := d.Token(); err != nil || t != json.Delim('{') {
			continue
		}
		for d.More() {
			key, err := d.Token()
			var value any
			if err != nil || d.Decode(&value) != nil {
				break
			}
			if dir, _ := value.(string); key == "cwd" && dir != "" {
				return dir
			}
		}
	}
	return ""
}

// usedAt is the project that a session was started in. It counts only when the folder is there, belongs to this user, lies
// below his home folder on the same disk and may be linked. A path that leads elsewhere by its words is not even looked at.
func (f *finder) usedAt(dir string) (project, bool) {
	if filepath.Clean(dir) != dir || strings.ContainsFunc(dir, unicode.IsControl) || !f.below(f.shown(dir)) {
		return project{}, false
	}
	p := f.shown(real(dir))
	info, err := os.Stat(p)
	if err != nil || disk(info) != disk(f.above[0].info) || !f.below(p) || f.refusal(p, true) != "" {
		return project{}, false
	}
	p = f.spelled(p) // ~/Dev may be ~/dev since then, and a disk that folds names opens both
	if repo, ok := f.repository(p); ok && f.refusal(repo.folder, true) == "" {
		return repo, true
	}
	return project{root: p, folder: p, place: p}, true
}

// head returns the first n bytes of a regular file, and nothing of anything else: no link is followed, and no pipe waited for.
func head(file string, n int64) []byte {
	r, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer r.Close()
	if info, err := r.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(r, n))
	return data
}
