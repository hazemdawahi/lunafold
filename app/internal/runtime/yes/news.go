package yes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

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
	all := Unseen(dir)
	fresh := slices.DeleteFunc(News(before, after, by), func(line string) bool { return slices.Contains(all, line) })
	if len(fresh) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(append(all, fresh...))
	if err != nil {
		return nil, err
	}
	return fresh, config.WriteFileAtomic(filepath.Join(dir, newsFile), append(raw, '\n'), 0o600)
}

// Unseen are the words that nobody has seen yet, the oldest first: for `lunafold status` and the icon.
func Unseen(dir string) (out []string) {
	raw, err := ownfile.Read(filepath.Join(dir, newsFile))
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// TellNews says them to the person at this terminal, and forgets them then. told: there were some.
func (a *Asker) TellNews() (told bool) {
	if a.tty == nil {
		return false // nobody would see them
	}
	for _, line := range Unseen(a.cfg.Dir) {
		a.Tell(line)
		told = true
	}
	if told {
		_ = os.Remove(filepath.Join(a.cfg.Dir, newsFile)) // else they come once more
	}
	return told
}
