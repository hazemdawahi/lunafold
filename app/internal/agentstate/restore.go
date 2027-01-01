package agentstate

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// Back is what of an agent's state is back on this computer (state.md §13.8). Who runs a session elsewhere and what it is
// called is the router's to say, so the caller fills in Title and Elsewhere, and counts then.
type Back struct {
	Listed bool // the index of the namespace was read; until then the rest is empty
	Setup  restore.Count
	// Sessions are all that are stored and that this computer takes by itself. Project is "<spaceId>/<folder>" of the
	// session's cwd.
	Sessions []restore.Session
	Stored   map[string]bool // the ids of all that are stored
	Cannot   []restore.Cannot
	Failed   []restore.Failed
}

// Restore says what is back. It takes no lock that a pass holds, so a screen may ask every second.
func (s *Sync) Restore() Back {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.older.back
}

// tellBack counts for Restore, at most once a second but with now. The caller holds work.
func (s *Sync) tellBack(ctx context.Context, now bool) {
	if s.deps.Role != contract.DeviceLaptop {
		return
	}
	if !s.indexed || s.readyFiles() != nil {
		s.setComing(0) // nothing comes to a computer without the agent
		return
	}
	at := s.clock.Now()
	s.mu.Lock()
	fresh := !s.older.told.IsZero() && at.Sub(s.older.told) < time.Second && !now
	if !fresh {
		s.older.told = at
	}
	s.mu.Unlock()
	if fresh {
		return
	}
	b := Back{Listed: true, Stored: map[string]bool{}, Cannot: slices.Clone(s.older.cannot)}
	alone, waits, apart, coming := 0, 0, 0, int64(0)
	for _, x := range s.comes(ctx) {
		if !x.Here && s.older.apart[x.ID] {
			apart++
			continue
		}
		if (!x.Here || x.LeftRest > 0) && s.placeIsHere(x) {
			coming++
		}
		if !x.Here {
			waits++
			if s.leftAlone(x.ID) {
				alone++
			}
		}
		b.Sessions = append(b.Sessions, x)
	}
	slices.SortFunc(b.Sessions, func(a, b restore.Session) int { return b.Active.Compare(a.Active) })
	if apart == 1 {
		b.Cannot = append(b.Cannot, restore.Cannot{What: "1 session", Why: "it is here already, for a folder outside the linked one"})
	} else if apart > 1 {
		b.Cannot = append(b.Cannot, restore.Cannot{What: fmt.Sprintf("%d sessions", apart), Why: "they are here already, for a folder outside the linked one"})
	}
	n, fix := alone, "lunafold doctor"
	if s.older.full {
		n, fix = waits, "make room on this disk"
	}
	if n == 1 {
		b.Failed = append(b.Failed, restore.Failed{What: "1 session", Fix: fix})
	} else if n > 1 {
		b.Failed = append(b.Failed, restore.Failed{What: fmt.Sprintf("%d sessions", n), Fix: fix})
	}
	for lp, e := range s.remote {
		if sid, file, _ := strings.Cut(strings.TrimPrefix(lp, "sessions/"), "/"); file != "" && lp == transcriptLP(sid) {
			b.Stored[sid] = true
			continue
		}
		if !configPath(lp) || !isContent(e) || strings.HasPrefix(lp, "tooling/") || strings.HasPrefix(lp, "config/devices/") ||
			lp == "config/skipped.json" || lp == "config/redactions.json" || s.st.Skipped[lp] != nil || s.staysAway(lp) {
			continue
		}
		b.Setup.All++
		if rec := s.st.Files[lp]; rec != nil && (rec.ContentID == e.ContentID || rec.Version >= e.Version) {
			b.Setup.Here++
		} else {
			b.Setup.Left += e.Size
		}
	}
	s.mu.Lock()
	s.older.back = b
	s.mu.Unlock()
	s.setComing(coming)
}

// setComing notes how many stored sessions still come, for the status.
func (s *Sync) setComing(n int64) {
	s.mu.Lock()
	s.older.down = n
	s.mu.Unlock()
	s.tell()
}

// placeIsHere reports whether x comes to this computer: its folder is linked here. Of one whose folder nobody knows, the
// first try says it.
func (s *Sync) placeIsHere(x restore.Session) bool {
	if _, ok := s.adapter.(Placer); !ok {
		return false
	}
	id, _, _ := strings.Cut(x.Project, "/")
	if id == "" {
		return !s.leftAlone(x.ID)
	}
	_, linked := s.tok.Profile().Spaces[id]
	return linked
}

// namedKept is how many keys, and how many files, of one computer are named; more are counted.
const namedKept = 2

// keptElsewhere are the parts of the setup that the other computers keep for themselves, by the list that each of them
// writes (state.md §13.8). What this computer has at the same place is missed by nobody.
func (s *Sync) keptElsewhere(ctx context.Context) ([]restore.Cannot, error) {
	var lists []string
	for lp, e := range s.remote {
		if strings.HasPrefix(lp, deviceLists) && !strings.HasPrefix(lp, deviceLists+s.id+"/") && isContent(e) {
			lists = append(lists, lp)
		}
	}
	// What two of them keep is told of the one that wrote its list last.
	slices.SortFunc(lists, func(a, b string) int {
		return cmp.Or(cmp.Compare(s.remote[b].MtimeMs, s.remote[a].MtimeMs), cmp.Compare(a, b))
	})
	told := map[string]bool{}
	for _, mine := range s.st.Redact {
		for _, r := range mine {
			told[r.File+r.KeyPath] = true
		}
	}
	var out []restore.Cannot
	for _, lp := range lists {
		id, list, _ := strings.Cut(strings.TrimPrefix(lp, deviceLists), "/")
		on := cmp.Or(s.merge.names[id], "another computer")
		add := func(things []string, many, one, more string) {
			if len(things) > namedKept {
				out = append(out, restore.Cannot{What: fmt.Sprintf("%d %s of the setup", len(things), many), Why: "they " + more + " on " + on})
				return
			}
			for _, t := range things {
				out = append(out, restore.Cannot{What: t, Why: "it " + one + " on " + on})
			}
		}
		switch path.Base(list) {
		case path.Base(redactionsLP):
			var l contract.Redactions
			if err := s.readList(ctx, lp, &l); err != nil {
				return nil, err
			}
			var keys []string
			for _, r := range l.Items {
				if name := s.setupMerger().SetupNamed(r); name != "" && !told[r.File+r.KeyPath] && !slices.Contains(keys, name) {
					keys = append(keys, name)
				}
				told[r.File+r.KeyPath] = true
			}
			add(keys, "keys", "stays", "stay")
		case path.Base(skippedLP):
			var l contract.SkippedFiles
			if err := s.readList(ctx, lp, &l); err != nil {
				return nil, err
			}
			files := map[contract.SkipReason][]string{}
			for _, f := range l.Items {
				if e, stored := s.remote[f.Path]; told[f.Path] || stored && isContent(e) || !configPath(f.Path) || s.setupFileHere(f.Path) {
					continue
				}
				told[f.Path] = true
				files[f.Reason] = append(files[f.Reason], strings.TrimPrefix(f.Path, "config/"))
			}
			add(files[contract.SkipHasKey], "files", "has a key in it, and stays", "have a key in them, and stay")
			add(files[contract.SkipTooLarge], "files", "is too large, and stays", "are too large, and stay")
			add(files[contract.SkipMacBinary], "files", "is a program for a Mac, and stays", "are programs for a Mac, and stay")
		}
	}
	return out, nil
}

// readList reads a generated list of another computer.
func (s *Sync) readList(ctx context.Context, lp string, list any) error {
	text, err := s.storedText(ctx, s.remote[lp])
	if err == nil {
		err = json.Unmarshal(text, list)
	}
	return err
}

func (s *Sync) setupFileHere(lp string) bool {
	dp := s.placeShared(lp)
	if dp == "" {
		return false
	}
	_, err := s.devLstat(dp)
	return err == nil
}
