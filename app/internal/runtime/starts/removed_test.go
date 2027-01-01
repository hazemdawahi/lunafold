//go:build !windows

package starts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// removes takes the caller off the list while the start waits for its turn with the files.
type removes struct {
	*played
	once bool
}

func (r *removes) Hold(ctx context.Context, ns, folder string, upTo int64, begin func()) (int64, error) {
	if !r.once {
		r.once = true
		time.Sleep(10 * time.Minute) // a large file of another project is written first
		r.books.Remove(laptop)
	}
	return r.played.Hold(ctx, ns, folder, upTo, begin)
}

func TestACallerThatIsRemovedWhileTheFilesAreKept(t *testing.T) {
	for _, away := range []bool{false, true} { // the hub is away at that moment, and the start waits for it
		inPlay(t, func(p *played) { p.o.Sync = &removes{played: p} }, func(t *testing.T, p *played) {
			id := p.starts()
			after(5 * time.Minute)
			if away {
				set(p.world, &p.newer, func() error { return errors.New("no answer") })
				after(20 * time.Minute)
				if n := p.note(id); n.State != waits {
					t.Errorf("without the newest list it is %s", n.State)
				}
				set(p.world, &p.newer, func() error { return nil })
			}
			after(11 * time.Minute)
			if n := p.note(id); n.State == started || n.State == launching || p.calls.Load() != 0 {
				t.Errorf("the command of a removed computer began: it is %s, %d calls of lunafold-sh", n.State, p.calls.Load())
			} else if !strings.Contains(n.Text, "was removed from your workspace") {
				t.Errorf("it says %q", n.Text)
			}
		})
	}
}

// The values that were secret when the command began stay masked in what it printed (jobs.md §6.2).
func TestAnOutputStaysMaskedAfterANewPassword(t *testing.T) {
	w := newWorld(t)
	defer w.cleanJobs()
	w.begin()
	m := w.msg()
	project := filepath.Join(w.space, filepath.FromSlash(m.Cwd))
	must(t, os.WriteFile(filepath.Join(project, ".env"), []byte("DB_PASSWORD=hunter2-hunter2-old\n"), 0o600))
	m.Command = "echo login with hunter2-hunter2-old failed"
	if r := w.ask(m); r.State != contract.JobStartWaits {
		t.Fatalf("the answer is %+v", r)
	}
	eventually(t, "the end of the job", func() bool { s, _ := w.s.Of(m.JobID); return s.EndSeq == 9 })
	must(t, os.WriteFile(filepath.Join(project, ".env"), []byte("DB_PASSWORD=another-one-since-today\n"), 0o600))
	out, err := w.o.Store.Read(t.Context(), m.JobID, contract.JobRead{})
	if err != nil || !strings.Contains(out.Text, "login with [redacted] failed") {
		t.Errorf("it says %q, %v", out.Text, err)
	}
	b, err := os.ReadFile(filepath.Join(w.jobs, m.JobID, "job.json"))
	if err != nil || !strings.Contains(string(b), `"masked":`) || strings.Contains(strings.ReplaceAll(string(b), m.Command, ""), "hunter2") {
		t.Errorf("its record is %s, %v", b, err)
	}
}
