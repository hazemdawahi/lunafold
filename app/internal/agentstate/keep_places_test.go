package agentstate_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// What an agent left behind names a folder as it was called then. The names that a kept folder had, and its worktrees, stay
// kept when nothing on the disk says any more whose they were.

// keptFleet is a computer with a list of kept folders, and what goes up from it.
func keptFleet(t *testing.T) (*fleet, *computer, *watchedStorage, *keephere.Store) {
	t.Helper()
	f := newFleet()
	lap := f.laptop(t, laptopID, "MacBook", nil)
	st := &watchedStorage{Storage: f.storage.As(laptopID, "MacBook"), sent: map[string][]byte{}}
	lap.deps.Storage = struct {
		*watchedStorage
		contract.DeviceLister
	}{st, &fleetHub{lap.hub, f}}
	return f, lap, st, lap.keeps(t)
}

// keepRepo keeps a repository at rel that the hub never had.
func (d *device) keepRepo(t *testing.T, store *keephere.Store, rel string) {
	t.Helper()
	must(t, os.MkdirAll(d.in(rel+"/.git"), 0o700))
	_, err := store.Keep(d.space, keephere.Folder{ID: keptID, SpaceID: spaceID, Path: rel, State: contract.KeepKept})
	must(t, err)
}

// said are those of the words that the hub has heard: in a file, in a name or as a link's target.
func (d *device) said(t *testing.T, st *watchedStorage, words ...string) (out []string) {
	t.Helper()
	page, err := d.w.storage.Index(t.Context(), ns, contract.IndexOptions{Limit: contract.PageMax})
	must(t, err)
	names := ""
	for _, e := range page.Entries {
		names += e.Path + "\n" + e.Target + "\n"
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, word := range words {
		said := strings.Contains(names, word)
		for _, blob := range st.sent {
			said = said || bytes.Contains(blob, []byte(word))
		}
		if said {
			out = append(out, word)
		}
	}
	return out
}

// scans is enough passes for everything to go where it belongs, also memories.
func (f *fleet) scans(t *testing.T, cs ...*computer) {
	t.Helper()
	f.clock.Advance(contract.FullRescanIntervalS*time.Second + time.Second)
	f.meet(t, cs...)
}

func setupOf(c *computer, folders ...string) string {
	var entries []string
	for i, rel := range folders {
		entries = append(entries, fmt.Sprintf(`"%s":{"hasTrustDialogAccepted":true,"mcpServers":{"server-%d":{"command":"node"}}}`, inJSON(c.in(rel)), i))
	}
	return `{"projects":{` + strings.Join(entries, ",") + `}}`
}

func TestTheOldNamesOfAKeptProjectStay(t *testing.T) {
	f, lap, st, store := keptFleet(t)
	names := []string{"firstname", "in/secondname", "thirdname"}
	lap.keepRepo(t, store, names[0])
	lap.session(t, oldSid, 0, prompt(t, "u1", lap.space, 1, "outside"))
	f.scans(t, lap)
	for i, name := range names {
		if i > 0 {
			must(t, os.MkdirAll(filepath.Dir(lap.in(name)), 0o700))
			must(t, os.Rename(lap.in(names[i-1]), lap.in(name)))
			_, err := store.Found(spaceID, lap.space, []string{name}) // a scan sees the mark
			must(t, err)
			f.scans(t, lap)
		}
		// All of it is new when the folder gets its next name: no pass saw it before.
		lap.session(t, numbered(i+1), 0, prompt(t, "u1", lap.in(name), 1, "a prompt in "+name))
		note, _ := lap.memoryOf(name, "note.md")
		writeFile(t, note, "a note of "+name+"\n")
	}
	lap.write(t, "~/.claude.json", setupOf(lap, names...))
	f.scans(t, lap)
	if got := lap.said(t, st, "firstname", "secondname", "thirdname", "server-"); len(got) > 0 {
		t.Errorf("the hub heard of %q", got)
	}
	if !lap.syncs(t, oldSid) {
		t.Error("the session outside does not sync")
	}
	lap.again(t, store)
	f.scans(t, lap)
	for i, name := range names {
		if !lap.syncs(t, numbered(i+1)) {
			t.Errorf("after Sync again the session of %s stays here", name)
		}
	}
	if got := lap.said(t, st, "server-0", "server-1", "server-2"); len(got) != 3 {
		t.Errorf("after Sync again the hub has the settings of %q", got)
	}
}

func TestAWorktreeOfAKeptProjectThatIsGone(t *testing.T) {
	for name, goes := range map[string]func(lap *computer) error{
		"it was removed":    func(lap *computer) error { return os.RemoveAll(lap.in("besidename")) },
		"its drive is away": func(lap *computer) error { return os.Rename(lap.space, lap.space+".away") },
	} {
		t.Run(name, func(t *testing.T) {
			f, lap, st, store := keptFleet(t)
			lap.keepRepo(t, store, "repo")
			admin := lap.in("repo/.git/worktrees/besidename")
			must(t, os.MkdirAll(admin, 0o700))
			writeFile(t, lap.in("besidename/.git"), "gitdir: "+filepath.ToSlash(admin)+"\n")
			lap.session(t, numbered(1), 0, prompt(t, "u1", lap.in("besidename"), 1, "a prompt that a pass sees"))
			f.scans(t, lap)
			lap.session(t, numbered(2), 0, prompt(t, "u1", lap.in("besidename"), 1, "a prompt after the last pass"))
			must(t, goes(lap))
			must(t, os.RemoveAll(admin))
			lap.write(t, "~/.claude.json", setupOf(lap, "besidename"))
			f.scans(t, lap)
			if got := lap.said(t, st, "besidename", "a prompt", "server-0"); len(got) > 0 {
				t.Errorf("the hub heard of %q", got)
			}
			if ids := lap.registered(t); len(ids) > 0 {
				t.Errorf("registered: %q", ids)
			}
		})
	}
}

// A project was kept on another computer. Here a memory of it was deleted while Lunafold was off: that is no delete for the
// others when the project syncs again. One that is there goes on as before.
func TestAMemoryThatWasDeletedWhileTheFolderWasClosed(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	mini, _ := w.watched(t, otherID, "mini")
	for _, d := range []*device{lap, mini} {
		must(t, os.MkdirAll(d.in("secret/.git"), 0o700))
		must(t, os.MkdirAll(d.in("open/.git"), 0o700))
	}
	scan := func(ds ...*device) {
		for _, d := range ds {
			w.clock.Advance(contract.FullRescanIntervalS*time.Second + time.Second)
			d.sync(t)
		}
	}
	store := mini.keeps(t)
	var here, there, stored []string
	for _, name := range []string{"secret gone.md", "secret stays.md", "open gone.md"} {
		rel, file, _ := strings.Cut(name, " ")
		p, lp := lap.memoryOf(rel, file)
		writeFile(t, p, "one\n")
		q, _ := mini.memoryOf(rel, file)
		here, there, stored = append(here, p), append(there, q), append(stored, lp)
	}
	scan(lap, mini)
	mini.keep(t, store, "secret", contract.KeepKept, at(10))
	scan(mini)
	for _, p := range []string{there[0], there[2]} {
		must(t, os.Remove(p))
	}
	writeFile(t, there[1], "two\n")
	mini.restart(t)
	must(t, mini.s.Opens(t.Context(), spaceID, "Secret")) // as the disk may spell it
	mini.restart(t)                                       // it is written down: the program can end here
	mini.again(t, store)
	scan(mini, mini, lap, mini)
	if read(t, there[0]) != "one\n" || read(t, here[0]) != "one\n" {
		t.Error("the memory was deleted for all")
	}
	if got, _ := w.stored(t, stored[1]); got != "two\n" || read(t, here[1]) != "two\n" {
		t.Errorf("the memory that is there is stored as %q", got)
	}
	if slices.Contains(w.storedUnder(t, "memory/"), stored[2]) {
		t.Error("a delete in the project beside it was lost")
	}
}

// A private conversation is deleted, and its plan and its list of tasks stay on the disk. Then nothing but the list of kept
// folders says whose they were, and a session that syncs names them.
func TestThePlanOfAPrivateSessionThatIsGone(t *testing.T) {
	f, lap, st, store := keptFleet(t)
	lap.keepRepo(t, store, "secret")
	lap.write(t, "plans/quiet-fox.md", "the private plan\n")
	lap.write(t, "plans/open-owl.md", "the open plan\n")
	lap.write(t, "tasks/"+numbered(2)+"/1.json", `{"subject":"the private list"}`)
	lap.session(t, numbered(1), 0, prompt(t, "u1", lap.space, 1, "plans/quiet-fox.md plans/open-owl.md tasks/"+numbered(2)+"/1.json"))
	lap.session(t, numbered(2), 0, prompt(t, "u1", lap.in("secret"), 1, "write plans/quiet-fox.md, and never plans/none.md"))
	f.scans(t, lap)
	must(t, os.Remove(lap.pathOf(numbered(2))))
	f.scans(t, lap)
	if got := lap.said(t, st, "the private plan", "the private list", "quiet-fox.md\n", "the open plan"); !slices.Equal(got, []string{"the open plan"}) {
		t.Errorf("the hub has %q", got)
	}
	want := []string{numbered(2), "plans/quiet-fox.md", "tasks/" + numbered(2)}
	if got := slices.Sorted(slices.Values(store.List()[0].Sessions)); !slices.Equal(got, want) {
		t.Errorf("written down: %q, want %q", got, want)
	}
	lap.again(t, store)
	f.scans(t, lap)
	if got := lap.said(t, st, "the private plan", "the private list"); len(got) != 2 {
		t.Errorf("after Sync again the hub has %q", got)
	}
}
