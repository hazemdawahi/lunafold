package yes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// newsFile holds the words of News that nobody has seen yet (trust.md §10.1).
const newsFile = "news.json"

// KeepNews keeps what another computer changed in the list, for the person at this one, and gives the new words for a notice.
// The daemon calls it after each list that it took; what this computer signed itself is no news.
func KeepNews(dir, me string, before, after contract.MachineList, by string) ([]string, error) {
	if by == me || before.N == 0 {
		return nil, nil
	}
	all := unseen(dir)
	fresh := slices.DeleteFunc(News(before, after, by), func(line string) bool { return slices.Contains(all, line) })
	if len(fresh) == 0 {
		return nil, nil
	}
	all = slices.DeleteFunc(all, func(line string) bool { // of one machine only the last thing is true
		who := cameOrWent(line)
		return who != "" && slices.ContainsFunc(fresh, func(l string) bool { return cameOrWent(l) == who })
	})
	raw, err := json.Marshal(append(all, fresh...))
	if err != nil {
		return nil, err
	}
	return fresh, config.WriteFileAtomic(filepath.Join(dir, newsFile), append(raw, '\n'), 0o600)
}

// cameOrWent is the machine that a line of News says came to the list or left it, "" for any other line.
func cameOrWent(line string) string {
	for _, did := range []string{" joined.", " joined with the recovery code.", " was added on ", " was removed on "} {
		if who, _, ok := strings.Cut(line, did); ok {
			return who
		}
	}
	return ""
}

// Unseen are the words that nobody has seen yet, the oldest first: for `lunafold status` and the icon. A machine that l does not
// name any more needs no way to remove it.
func Unseen(dir string, l contract.MachineList) []string {
	out := unseen(dir)
	for i, line := range out {
		said, whom, ok := strings.Cut(line, notYou)
		if ok && !slices.ContainsFunc(l.Machines, func(m contract.Machine) bool { return typed(m.Name) == whom }) {
			out[i] = said
		}
	}
	return out
}

// NewsAt is when the newest of them came, 0 without any.
func NewsAt(dir string) int64 {
	st, err := os.Stat(filepath.Join(dir, newsFile))
	if err != nil {
		return 0
	}
	return st.ModTime().UnixMilli()
}

func unseen(dir string) (out []string) {
	raw, err := ownfile.Read(filepath.Join(dir, newsFile))
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// TellNews says them to the person at this terminal or on the page that he opened, with more before them, and forgets them once he
// answered. told: there were some, and he did.
func (a *Asker) TellNews(ctx context.Context, more ...string) (told bool) {
	list, _ := a.known()
	shown := unseen(a.cfg.Dir)
	lines := slices.Concat(more, Unseen(a.cfg.Dir, list))
	if len(lines) == 0 {
		return false
	}
	if _, err := a.Show(ctx, Screen{Title: "What changed on your machines", Lines: lines, Buttons: []string{"OK"}}); err != nil {
		return false
	}
	forget(a.cfg.Dir, shown)
	return true
}

// forget drops the lines that a person saw. One that came meanwhile stays.
func forget(dir string, shown []string) {
	left := slices.DeleteFunc(unseen(dir), func(line string) bool { return slices.Contains(shown, line) })
	if raw, err := json.Marshal(left); len(left) > 0 && err == nil {
		_ = config.WriteFileAtomic(filepath.Join(dir, newsFile), append(raw, '\n'), 0o600)
		return
	}
	_ = os.Remove(filepath.Join(dir, newsFile)) // else they come once more
}
