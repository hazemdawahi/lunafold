package sync

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A large film of another project is on its way to this device: do the edits that come after it wait for it?
func TestAtkFilmComing(t *testing.T) {
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	a.write("p1/.git/HEAD", "ref: refs/heads/main\n")
	a.write("p1/a.txt", "one")
	a.write("p2/.git/HEAD", "ref: refs/heads/main\n")
	a.rescan()
	a.flush()
	b.apply()
	eventually(t, 20*time.Second, "the first copy", func() bool { s, _ := b.read("p1/a.txt"); return s == "one" })
	film := strings.Repeat("film ", 5<<20)
	first := digestBytes([]byte(film)).Chunks[0].SHA256
	let, asked := make(chan struct{}), make(chan struct{}, 100)
	b.st.mu.Lock()
	b.st.onGetBlob = func(sha string) error {
		if sha == first {
			asked <- struct{}{}
			<-let
		}
		return nil
	}
	b.st.mu.Unlock()
	a.write("p2/film.mp4", film)
	a.rescan()
	a.flush()
	hint := func() { go func() { _, _ = b.s.Apply(testCtx(t), testNS) }() } // as the word of the router does
	hint()
	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		t.Fatal("nobody asked for the film")
	}
	a.write("p1/a.txt", "two")
	a.rescan()
	seq := a.flush()
	hint()
	at := time.Now()
	came := false
	for time.Since(at) < 15*time.Second && !came {
		s, _ := b.read("p1/a.txt")
		came = s == "two"
		time.Sleep(50 * time.Millisecond)
	}
	ap, holds := b.s.AppliedIn(testNS, "p1")
	st := b.s.Status()[0]
	t.Logf("ATK the edit came while the film is on its way: %v after %v; a start in p1 needs %d, has %d (holds %q); status %s, down %d", came, time.Since(at).Round(time.Millisecond), seq, ap, holds, st.State, st.PendingDownloads)
	close(let)
	at = time.Now()
	hint()
	eventually(t, 30*time.Second, "both", func() bool { s, _ := b.read("p1/a.txt"); f, _ := b.read("p2/film.mp4"); return s == "two" && f == film })
	t.Logf("ATK both came %v after the film", time.Since(at).Round(time.Millisecond))
}
