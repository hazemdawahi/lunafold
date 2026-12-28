package agentstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// ref is what the hub says of the stored conversation, with the device that wrote it.
func (k *talk) ref(t *testing.T) *contract.TranscriptRef {
	t.Helper()
	e, ok := k.storage.Entry(ns, transcriptLP)
	if !ok {
		t.Fatal("nothing is stored")
	}
	return &contract.TranscriptRef{Version: e.Version, Size: e.Size, ContentID: e.ContentID, DeviceID: e.DeviceID}
}

// Before a prompt the hook asks whether the copy here is an old one: only what somebody said counts.
func TestStoredAhead(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	ask := func(d *device, want bool, writer string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		ahead, by, err := d.s.StoredAhead(ctx, sid, k.ref(t))
		if err != nil || ahead != want || by != writer {
			t.Fatalf("%s: ahead %v by %q, %v, want %v by %q", d.name, ahead, by, err, want, writer)
		}
	}
	ask(a, false, laptopID)
	ask(b, false, laptopID)
	if ahead, by, err := a.s.StoredAhead(context.Background(), oldSid, nil); ahead || by != "" || err != nil {
		t.Fatalf("nothing is stored: %v %q %v", ahead, by, err)
	}
	b.appendTranscript(t, k.unsaid(t))
	b.run(t)
	ask(a, false, otherID) // only a line that nobody said
	k.says(t, b, "one b")
	b.run(t)
	ask(a, true, otherID)
	ask(b, false, otherID)
	k.says(t, a, "one a")
	ask(a, true, otherID) // words on both sides
	k.passes(t, 1, a)
	ask(a, false, otherID)
	k.says(t, a, "two a")
	ask(a, false, otherID) // it is the newer one
}

// While a long pass has the lock, the version that the copy goes on from is answered at once. Of another one nobody knows,
// and the answer comes when the caller's time is over, with the computer that wrote last.
func TestStoredAheadWhileAPassRuns(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	old := k.ref(t)
	k.says(t, b, "one b")
	b.run(t)
	release := a.s.HoldWork()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	<-ctx.Done()
	if ahead, by, err := a.s.StoredAhead(ctx, sid, old); ahead || by != laptopID || err != nil {
		t.Errorf("the version here: %v %q %v", ahead, by, err)
	}
	if ahead, by, err := a.s.StoredAhead(ctx, sid, k.ref(t)); ahead || by != otherID || !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("another version: %v %q %v", ahead, by, err)
	}
	for id, writer := range map[string]string{sid: laptopID, oldSid: ""} { // at a start: nothing newer has come here, or nothing is stored
		if ahead, by, err := a.s.StoredAhead(ctx, id, nil); ahead || by != writer || err != nil {
			t.Errorf("a start with %s: %v %q %v", id, ahead, by, err)
		}
	}
	release()
	a.opens(t) // so that the newer words come and are not put in place
	a.run(t)
	release = a.s.HoldWork()
	if _, by, err := a.s.StoredAhead(ctx, sid, nil); by != otherID || !contract.IsCode(err, contract.CodeUnavailable) {
		t.Errorf("a start with newer words here: %q %v", by, err)
	}
	release()
	a.closes(t)
	a.run(t)
	if ahead, by, err := a.s.StoredAhead(ctx, sid, nil); ahead || by != otherID || err != nil { // they are in place: a window can be older
		t.Errorf("the newer words are here: %v %q %v", ahead, by, err)
	}
	k.says(t, a, "one a")
	a.run(t)
	if ahead, by, err := a.s.StoredAhead(ctx, sid, nil); ahead || by != laptopID || err != nil {
		t.Errorf("this computer went on: %v %q %v", ahead, by, err)
	}
	a.restart(t)
	release = a.s.HoldWork()
	defer release()
	if _, _, err := a.s.StoredAhead(ctx, sid, k.ref(t)); err != nil {
		t.Errorf("after a start: %v", err)
	}
}

// After a reply the conversation goes up with what belongs to it. Pictures and the other sessions wait for a pass.
func TestFlushConversationSendsNothingElse(t *testing.T) {
	k := newTalk()
	a, _ := k.pair(t)
	dir := strings.TrimSuffix(a.transcriptPath(), ".jsonl")
	writeFile(t, filepath.Join(dir, "tool-results", "t1.txt"), "a long result")
	writeFile(t, filepath.Join(dir, "subagents", "agent-1.jsonl"), prompt(t, "s1", a.space, 5, "helps"))
	writeFile(t, a.pathOf(oldSid), strings.ReplaceAll(prompt(t, "o1", a.space, 5, "another"), sid, oldSid))
	k.says(t, a, "one")
	res, err := a.s.FlushConversation(context.Background(), sid, 0)
	must(t, err)
	stored, _ := k.stored(t, transcriptLP)
	said(t, "the hub", stored, "begin", "one")
	if ref := k.ref(t); res.Transcript == nil || res.Transcript.Version != ref.Version {
		t.Errorf("it says %+v, stored is %+v", res.Transcript, ref)
	}
	paths := strings.Join(k.storedUnder(t, "sessions/"), "\n")
	if !strings.Contains(paths, "t1.txt") || strings.Contains(paths, "agent-1.jsonl") || strings.Contains(paths, oldSid) {
		t.Errorf("stored are\n%s", paths)
	}
	a.restart(t) // the first pass looks at all files
	a.run(t)
	if paths = strings.Join(k.storedUnder(t, "sessions/"), "\n"); !strings.Contains(paths, "agent-1.jsonl") || !strings.Contains(paths, oldSid) {
		t.Errorf("after a pass\n%s", paths)
	}
}

// linked is line behind the line parent, as Claude Code links what it writes to the last line that its window showed.
func linked(parent, line string) string {
	return strings.Replace(line, "{", `{"parentUuid":"`+parent+`",`, 1)
}

// saysAfter is a prompt and its reply in a window on d that showed the lines up to parent. It returns the last line's name.
func (k *talk) saysAfter(t *testing.T, d *device, parent, word string) (last string) {
	t.Helper()
	lines := strings.SplitAfter(k.turn(t, d, word), "\n")
	d.appendTranscript(t, linked(parent, lines[0]), linked(fmt.Sprintf("u%d", k.turns), lines[1]))
	return fmt.Sprintf("a%d", k.turns)
}

// shown is what Claude Code shows of a session: from the last line up, each time the one that it is linked to.
func shown(t *testing.T, text string) (out string) {
	t.Helper()
	type line struct{ UUID, ParentUUID, text string }
	by, last := map[string]line{}, ""
	for l := range strings.Lines(text) {
		at := line{text: l}
		must(t, json.Unmarshal([]byte(l), &at))
		if at.UUID != "" {
			by[at.UUID], last = at, at.UUID
		}
	}
	for ; last != ""; last = by[last].ParentUUID {
		out = by[last].text + out
	}
	return out
}

// A window began right before the newer words came to this disk, so it has not read them, and its person goes on in it all the
// same. In that file his words would hide the newer ones from everybody: they are a session of their own once the window is
// closed. The daemon can start anew before that.
func TestAWindowThatHasNotReadTheNewerWords(t *testing.T) {
	for name, again := range map[string]bool{"the daemon runs on": false, "the daemon starts anew": true} {
		t.Run(name, func(t *testing.T) {
			k := newTalk()
			a, b := k.pair(t)
			if at := a.s.PlacedAt(sid); !at.IsZero() {
				t.Fatalf("the conversation of this computer came to it at %v", at)
			}
			k.saysAfter(t, b, "a1", "one b")
			b.run(t)
			k.clock.Advance(time.Minute)
			a.run(t)
			if at := a.s.PlacedAt(sid); !at.Equal(k.clock.Now()) {
				t.Fatalf("the newer words came at %v, it is %v", at, k.clock.Now())
			}
			a.opens(t)
			a.s.GoesOwnWay(sid)
			k.passes(t, 1, a)
			if again {
				a.restart(t)
			}
			last := k.saysAfter(t, a, "a1", "one a")
			if ahead, by, err := a.s.StoredAhead(t.Context(), sid, k.ref(t)); !ahead || by != otherID || err != nil {
				t.Errorf("another window here lacks the newer words: %v by %q, %v", ahead, by, err)
			}
			have := a.readTranscript(t)
			k.passes(t, 2, a, b)
			if stored, _ := k.stored(t, transcriptLP); strings.Contains(stored, "one a") || a.readTranscript(t) != have {
				t.Fatal("its words went up behind words that nobody there saw, or its file was replaced")
			}
			k.saysAfter(t, a, last, "two a")
			a.closes(t)
			k.passes(t, 3, a, b)
			for _, p := range k.storedUnder(t, "conflicts/") { // its words while it was open
				must(t, k.forget(t, p))
			}
			k.wantBoth(t, []*device{a, b}, []string{"begin", "one b"}, []string{"begin", "one b", "one a", "two a"})
			for _, d := range []*device{a, b} {
				for id, text := range d.texts(t) {
					if id == sid {
						said(t, "shown on "+d.name, shown(t, text), "one b")
					} else {
						said(t, "shown on "+d.name, shown(t, text), "one a", "two a")
					}
				}
			}
			k.saysAfter(t, a, "a2", "three a") // a new window read them all
			k.passes(t, 2, a, b)
			for _, d := range []*device{a, b} {
				if all := d.texts(t); len(all) != 2 {
					t.Fatalf("%s has %d sessions", d.name, len(all))
				} else {
					said(t, d.name, all[sid], "begin", "one b", "three a")
				}
			}
		})
	}
}

// seenClock calls seen after each look at the time.
type seenClock struct {
	contract.Clock
	seen func()
}

func (c *seenClock) Now() time.Time {
	at := c.Clock.Now()
	c.seen()
	return at
}

// A window that opens once the newer words can be read shows them all, also when a busy disk takes a second longer until it
// has them safe: they came before that second.
func TestTheNewerWordsCameWhenTheyCouldBeRead(t *testing.T) {
	k, clock := newTalk(), &seenClock{seen: func() {}}
	a, b := k.pair(t, func(d *contract.AgentDeps) { clock.Clock, d.Clock = d.Clock, clock })
	said := k.clock.Now().Add(-time.Hour)
	k.says(t, a, "one a")
	must(t, os.Chtimes(a.transcriptPath(), said, said))
	a.run(t)
	var came fs.FileInfo
	clock.seen = func() {
		info, err := os.Stat(b.transcriptPath())
		if must(t, err); came == nil && strings.Contains(b.readTranscript(t), "one a.") {
			came = info
			k.clock.Advance(time.Second)
		}
	}
	b.run(t)
	if came == nil || came.ModTime().Equal(said) {
		t.Fatal("the time was looked at once the file was finished, not once it had the words")
	}
	if at := b.s.PlacedAt(sid); !at.Equal(k.clock.Now().Add(-time.Second)) {
		t.Fatalf("the newer words came at %v, it is %v", at, k.clock.Now())
	}
}

// Such a window closes and nobody said anything in it: the copy is like every other one.
func TestAWindowThatSaidNothing(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	k.says(t, b, "one b")
	k.passes(t, 1, b, a)
	a.opens(t)
	a.s.GoesOwnWay(sid)
	a.appendTranscript(t, k.unsaid(t))
	k.passes(t, 2, a, b)
	a.closes(t)
	k.passes(t, 1, a)
	k.says(t, a, "one a")
	k.passes(t, 2, a, b)
	k.wantOne(t, []*device{a, b}, "begin", "one b", "one a")
}
