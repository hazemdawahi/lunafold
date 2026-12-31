//go:build !windows

package starts

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (w *world) says(id string) string {
	said, _ := w.s.Said(context.Background(), id, 0)
	return said
}

func (w *world) told(id string) *contract.JobRef {
	w.t.Helper()
	for _, r := range w.s.List() {
		if r.JobID == id {
			return &r
		}
	}
	w.t.Fatal("the list does not have the start")
	return nil
}

// Newer files of the project wait for the first command, so the second one does not start: it would read the older ones.
func TestTheSecondCommandDoesNotTakeOlderFiles(t *testing.T) {
	const says = "python train.py runs on gpu-box and keeps the files that it started with, so your newest "
	for name, c := range map[string]struct {
		waits map[string]string
		text  string
	}{
		"one file":   {map[string]string{conf: "2"}, says + "edits wait there: config.yaml."},
		"more files": {map[string]string{"search-model/a": "2", "search-model/b": "2", "search-model/c": "2", "search-model/d": "2", conf: "2"}, says + "edits wait there: a, b, c and 2 more."},
		"a commit":   {map[string]string{"search-model/.git/refs/heads/main": "2"}, says + "commits wait there."},
		"git's files are not named": {map[string]string{"search-model/.git/index": "2", conf: "2"},
			says + "edits wait there: config.yaml."},
	} {
		for _, live := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", live"}[live], func(t *testing.T) {
				inPlay(t, nil, func(t *testing.T, p *played) {
					p.elsewhere(map[string]string{conf: "1"})
					a := p.typed("python train.py")
					p.lists(contract.JobRunning, a)
					after(5 * time.Second)
					p.elsewhere(c.waits)
					p.aRound()
					b := p.startsAs(func(m *contract.JobStartMsg) { m.Command, m.Live = "npm test", live })
					after(10 * time.Second)
					if n, said := p.note(b), p.says(b); n.State != ended || n.Why != files || n.Command != "" || said != c.text {
						t.Fatalf("it is %s %s: %q; want %q", n.State, n.Why, said, c.text)
					}
					p.ran(1)
					if r := p.told(b); !r.OlderFiles || r.NotStarted != files {
						t.Fatalf("the list says %+v", r)
					}
					p.heldAre("search-model")
					p.began(a)

					// In another project nothing waits.
					must(t, os.MkdirAll(filepath.Join(p.space, "demo"), 0o755))
					other := p.startsAs(func(m *contract.JobStartMsg) { m.Command, m.Cwd = "npm test", "demo" })
					after(10 * time.Second)
					p.began(other)
				})
			})
		}
	}
}

// The first command ended a moment before the second one came, and nobody looked at the jobs since: that one is not refused.
func TestTheSecondCommandAfterAnEndThatNobodySaw(t *testing.T) {
	inPlay(t, nil, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		a := p.typed("python train.py")
		p.lists(contract.JobRunning, a)
		after(5 * time.Second)
		p.elsewhere(map[string]string{conf: "2"})
		p.aRound()
		p.lists(contract.JobEnded, a)
		b := p.typed("npm test")
		p.oneRuns(b, a)
		after(looks + 15*time.Second)
		p.began(b)
		if p.has(conf) != "2" || *p.first != "" {
			t.Fatalf("it has %q and begins with %q", p.has(conf), *p.first)
		}
	})
}

// A command deleted many files here, and all others still have them until the person says yes (state.md §18.7): the next command would run
// without them. Bringing them back is a command too, so a start that takes what is here goes on, with the same words in front.
func TestAStartWhereManyFilesAreGoneAlone(t *testing.T) {
	const says = "gpu-box deleted many/1, many/2, many/3 and 57 more. Your other machines still have them, and a command there runs without them."
	inPlay(t, func(p *played) {
		for i := range 60 {
			p.gone = append(p.gone, "search-model/many/"+strconv.Itoa(i+1))
		}
	}, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		a := p.typed("npm test")
		after(5 * time.Second)
		if n, said, r := p.note(a), p.says(a), p.told(a); n.State != ended || n.Why != files || said != says || !r.OlderFiles || r.NotStarted != files {
			t.Fatalf("it is %s %s: %q, and the list says %+v; want %q", n.State, n.Why, said, r, says)
		}
		p.ran(0)
		b := p.takesOlder("lunafold sync reject")
		p.lists(contract.JobRunning, b)
		after(5 * time.Second)
		if p.began(b); *p.first != "[Lunafold: "+says+"]" {
			t.Fatalf("it begins with %q", *p.first)
		}

		// At its end they are still gone here alone, and then they are back.
		p.lists(contract.JobEnded, b)
		after(looks + time.Second)
		p.notesAre(b, "deletes")
		p.again()
		p.notesAre(b, "deletes")
		set(p.world, &p.gone, nil)
		c := p.typed("npm test")
		p.lists(contract.JobRunning, c)
		after(5 * time.Second)
		if p.began(c); *p.first != "" {
			t.Fatalf("with all files it begins with %q", *p.first)
		}
		p.lists(contract.JobEnded, c)
		after(looks + time.Second)
		p.notesAre(c)
	})
}

// Whatever the command does not find here for good stands in its first lines, with the reason and the way out.
func TestTheFirstLinesNameWhatIsNotHere(t *testing.T) {
	inPlay(t, func(p *played) {
		p.never = []contract.NotHere{
			{Path: "search-model/link/x", Rule: "", Link: "search-model/link"},
			{Path: "search-model/src/aux.c", Rule: "windows_reserved"},
			{Path: "search-model/src/con.py", Rule: "windows_reserved"},
		}
	}, func(t *testing.T, p *played) {
		id := p.startsAs(func(m *contract.JobStartMsg) {
			m.Stays = []contract.HomeFiles{{Why: "a word of later", Count: 1, Files: []string{"search-model/a"}}, {Why: contract.HomeLink, Count: 1, Files: []string{"../b", "/etc/c"}},
				{Why: contract.HomePrivate, Count: 1, Files: []string{"search-model/server.pem"}}}
		})
		p.lists(contract.JobRunning, id)
		after(5 * time.Second)
		p.began(id)
		const want = "[Lunafold: link/x is not on gpu-box, since link is a link and no folder. Put a folder there.]\n" +
			"[Lunafold: src/aux.c and src/con.py are not on gpu-box, since Windows cannot hold these names. Rename them on a machine that has them.]\n" +
			"[Lunafold: server.pem stays on MacBook Air, since its name says that it can hold a key or a password.]"
		if *p.first != want {
			t.Fatalf("it begins with\n%s\nwant\n%s", *p.first, want)
		}
		if n := p.note(id); n.Stays != nil {
			t.Fatalf("the note keeps %v, which went with its command", n.Stays)
		}

		// The folder itself has such a name.
		set(p.world, &p.never, []contract.NotHere{{Path: "search-model/aux", Rule: "windows_reserved"}})
		id = p.startsAs(func(m *contract.JobStartMsg) { m.Cwd = "search-model/aux/deep" })
		after(5 * time.Second)
		if said := p.says(id); said != "search-model/aux is not on gpu-box, since Windows cannot hold this name. Rename it on a machine that has it." {
			t.Fatalf("a missing folder says %q", said)
		}
	})
}
