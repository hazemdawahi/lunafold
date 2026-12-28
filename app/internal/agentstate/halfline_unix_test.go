//go:build darwin || linux

package agentstate_test

import (
	"context"
	"os/signal"
	"strings"
	"syscall"
	"testing"
)

// noFileOver has this process write no file longer than size until the returned function is called: a write stops there, as on
// a full disk.
func noFileOver(t *testing.T, size int) (again func()) {
	t.Helper()
	var was syscall.Rlimit
	must(t, syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was))
	signal.Ignore(syscall.SIGXFSZ) // the write says it, and nothing ends
	now := was
	now.Cur = uint64(size)
	must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &now))
	return func() {
		must(t, syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was))
		signal.Reset(syscall.SIGXFSZ)
	}
}

// The disk is full in the middle of the newer words. The copy is as it was: an agent would read half a line, and write its
// next one behind that, where nobody could read it any more.
func TestTheNewerWordsDoNotFit(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	long := strings.Repeat("a long conversation ", 10_000) // longer than everything else that a pass writes
	k.says(t, a, long)
	k.passes(t, 1, a, b)
	k.says(t, a, "one a")
	a.run(t)
	have := b.readTranscript(t)
	func() {
		defer noFileOver(t, len(have)+100)()
		b.s.OnHead(ns, k.storage.Head(ns))
		if err := b.s.RunOnce(context.Background()); err == nil {
			t.Error("they fit")
		}
	}()
	if got := b.readTranscript(t); got != have {
		t.Fatalf("the copy has %d bytes, it had %d", len(got), len(have))
	}
	k.says(t, b, "one b")
	k.passes(t, 3, b, a)
	k.wantBoth(t, []*device{a, b}, []string{"begin", long, "one a"}, []string{"begin", long, "one b"})
}

// The same for a second session that is to get a longer copy.
func TestALongerCopyDoesNotFitInTheSecondSession(t *testing.T) {
	eachAgent(t, func(t *testing.T, r *splitRig) {
		first, long := r.say("First words"), strings.Repeat("a", 200_000)
		r.mustSplit(t, first)
		id, path, was := r.only(t)
		own := first + r.say(long)
		writeFile(t, r.path, r.shared+own)
		func() {
			defer noFileOver(t, len(was)+100)()
			if _, err := r.s.SplitOff(t.Context(), r.sid, r.path, []byte(r.shared+own), []byte(own)); err == nil {
				t.Error("it fits")
			}
		}()
		if again, _, text := r.only(t); again != id || text != was {
			t.Fatalf("the second session %s has %d bytes, %s had %d", again, len(text), id, len(was))
		}
		r.mustSplit(t, own)
		id, path, _ = r.only(t)
		r.whole(t, id, path, "First words", long)
	})
}
