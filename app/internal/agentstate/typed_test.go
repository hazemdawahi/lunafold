package agentstate_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Computers of one person whose sessions are typed in a terminal, over one hub: nobody holds a lease, and which copy counts
// says the text itself (state.md §13.4, D-1096).

// talk is a hub whose own sessions are off.
type talk struct {
	*world
	turns int
}

func newTalk() *talk {
	k := &talk{world: newWorld()}
	k.storage.SetSessionsOff()
	return k
}

// computer is a device with the background service only.
func (k *talk) computer(t *testing.T, id, name, rel string, edit ...func(*contract.AgentDeps)) *device {
	t.Helper()
	return k.device(t, contract.DeviceLaptop, id, name, rel, append([]func(*contract.AgentDeps){typedOnly}, edit...)...)
}

func typedOnly(d *contract.AgentDeps) { d.BackgroundOnly = true }

// pair is two computers that both have the conversation with the word "begin".
func (k *talk) pair(t *testing.T, edit ...func(*contract.AgentDeps)) (a, b *device) {
	t.Helper()
	a = k.computer(t, laptopID, "MacBook", "dev/app")
	b = k.computer(t, otherID, "mini", "work/app", edit...)
	k.begin(t, a, b)
	return a, b
}

func (k *talk) begin(t *testing.T, a *device, others ...*device) {
	t.Helper()
	writeFile(t, a.transcriptPath(), "")
	k.says(t, a, "begin")
	a.run(t)
	for _, d := range others {
		d.run(t)
		if got := d.readTranscript(t); got != onDevice(a.readTranscript(t), a, d) {
			t.Fatalf("%s began with %q", d.name, got)
		}
	}
}

// turn is what a prompt with its reply adds to the session's file on d. A word stands once in it.
func (k *talk) turn(t *testing.T, d *device, word string) string {
	t.Helper()
	k.turns++
	n := strconv.Itoa(k.turns)
	return prompt(t, "u"+n, d.space, 2*k.turns, word+".") + reply(t, "a"+n, "m"+n, d.space, 2*k.turns+1, text("reply "+n))
}

func (k *talk) says(t *testing.T, d *device, words ...string) {
	t.Helper()
	for _, w := range words {
		d.appendTranscript(t, k.turn(t, d, w))
	}
}

// unsaid is a line that the agent writes and nobody said.
func (k *talk) unsaid(t *testing.T) string {
	k.turns++
	return rec(t, map[string]any{"type": "mode", "mode": "normal", "sessionId": sid, "n": k.turns})
}

// opens has a terminal on d with the session in it; closes ends it.
func (d *device) opens(t *testing.T) {
	t.Helper()
	pid := strconv.Itoa(os.Getpid())
	writeFile(t, filepath.Join(d.cfg, "sessions", pid+".json"), `{"pid":`+pid+`,"sessionId":"`+sid+`","cwd":"`+inJSON(d.space)+
		`","kind":"interactive","entrypoint":"cli","status":"idle"}`)
}

func (d *device) closes(t *testing.T) {
	t.Helper()
	must(t, os.RemoveAll(filepath.Join(d.cfg, "sessions")))
}

// texts are the sessions on d, by id.
func (d *device) texts(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	must(t, filepath.WalkDir(filepath.Join(d.cfg, "projects"), func(p string, e fs.DirEntry, err error) error {
		if m := sessionFile.FindStringSubmatch(p); err == nil && m != nil {
			if out[m[1]] != "" {
				t.Errorf("%s: two files of the session %s", d.name, m[1])
			}
			out[m[1]] = read(t, p)
		}
		return err
	}))
	return out
}

// said fails unless text has each of the words once, in this order.
func said(t *testing.T, where, text string, words ...string) {
	t.Helper()
	last := -1
	for _, w := range words {
		at := strings.Index(text, `"`+w+`."`)
		if n := strings.Count(text, `"`+w+`."`); n != 1 || at < last {
			t.Fatalf("%s: %q stands there %d times, at %d after %d", where, w, n, at, last)
		}
		last = at
	}
}

// wantOne: all of them have the one session with these words, and nothing was put aside.
func (k *talk) wantOne(t *testing.T, devices []*device, words ...string) {
	t.Helper()
	stored, _ := k.stored(t, transcriptLP)
	said(t, "the hub", stored, words...)
	for _, d := range devices {
		all := d.texts(t)
		if len(all) != 1 {
			t.Fatalf("%s has %d sessions", d.name, len(all))
		}
		said(t, d.name, all[sid], words...)
		here, err := d.tok.DetokenizeFile(transcriptLP, []byte(stored))
		must(t, err)
		if all[sid] != string(here) {
			t.Fatalf("%s has another text than the hub", d.name)
		}
		d.wantNoBranch(t)
	}
}

// wantBoth: every one of them has the session with first, and one more for each of seconds, whose title is of the computer
// where it went its own way; nothing is in conflicts/.
func (k *talk) wantBoth(t *testing.T, devices []*device, first []string, seconds ...[]string) {
	t.Helper()
	if b := k.storedUnder(t, "conflicts/"); len(b) != 0 {
		t.Fatalf("conflict branches %v", b)
	}
	for _, d := range devices {
		all := d.texts(t)
		if len(all) != 1+len(seconds) {
			t.Fatalf("%s has %d sessions, want %d", d.name, len(all), 1+len(seconds))
		}
		said(t, d.name, all[sid], first...)
		delete(all, sid)
		for _, words := range seconds {
			n := 0
			for id, text := range all {
				if strings.Contains(text, `"`+words[len(words)-1]+`."`) {
					n++
					said(t, d.name+" "+id, text, words...)
				}
			}
			if n != 1 {
				t.Fatalf("%s has %d sessions with %v", d.name, n, words)
			}
		}
		if ws := d.s.Warnings(); len(ws) != 0 {
			t.Fatalf("%s warns %+v", d.name, ws)
		}
	}
}

func (k *talk) passes(t *testing.T, times int, devices ...*device) {
	t.Helper()
	for range times {
		for _, d := range devices {
			d.run(t)
			k.clock.Advance(time.Second)
		}
	}
}

// One person goes back and forth 200 times. Some rounds only open the session and close it, which leaves a line that nobody
// said, also in a copy that is old. It stays one session, with every word once and in order.
func TestOnePersonGoesBackAndForth(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	rng := rand.New(rand.NewSource(7))
	devices, words := []*device{a, b}, []string{"begin"}
	for round := range 200 {
		here, there := devices[0], devices[1]
		if rng.Intn(3) > 0 {
			here, there = there, here
		}
		here.opens(t)
		if rng.Intn(2) == 0 {
			here.appendTranscript(t, k.unsaid(t))
		}
		if rng.Intn(4) > 0 {
			for i := range 1 + rng.Intn(3) {
				word := fmt.Sprintf("word %d-%d", round, i)
				k.says(t, here, word)
				words = append(words, word)
				if rng.Intn(2) == 0 {
					here.run(t)
				}
				if rng.Intn(3) == 0 {
					there.run(t)
				}
			}
		}
		if rng.Intn(4) == 0 { // the other one is opened and closed while the words are on their way
			there.opens(t)
			there.appendTranscript(t, k.unsaid(t))
			there.run(t)
			there.closes(t)
		}
		if rng.Intn(8) == 0 {
			here.restart(t)
		}
		here.closes(t)
		k.passes(t, 1, here, there)
		if n := len(k.storedUnder(t, "conflicts/")); n != 0 {
			t.Fatalf("round %d: %d conflict branches", round, n)
		}
		said(t, fmt.Sprintf("round %d on %s", round, there.name), there.readTranscript(t), words...)
	}
	k.passes(t, 2, a, b)
	k.wantOne(t, devices, words...)
}

// Two computers and three go on from the same place without a word of each other: each copy stays whole, the later ones as
// sessions of their own, and nothing goes to conflicts/.
func TestAllOfThemWentOn(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	c := k.computer(t, "dev_third", "tower", "src/app")
	c.run(t)
	k.says(t, a, "one a", "two a")
	k.says(t, b, "one b")
	k.passes(t, 3, a, b)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one a", "two a"}, []string{"begin", "one b"})
	k.says(t, c, "one c")
	k.passes(t, 3, c, a, b)
	k.wantBoth(t, []*device{a, b, c}, []string{"begin", "one a", "two a"}, []string{"begin", "one b"}, []string{"begin", "one c"})
}

// The same words on both computers are two prompts still: the agent answered each.
func TestTheSameWordsOnBoth(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	k.says(t, a, "go on")
	k.says(t, b, "go on")
	k.passes(t, 3, a, b)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "go on"}, []string{"begin", "go on"})
}

// One computer is off for a week while the other goes on, and comes back with nothing new, or with a word of its own.
func TestAWeekWithoutTheNetwork(t *testing.T) {
	for _, own := range []bool{false, true} {
		k := newTalk()
		a, b := k.pair(t)
		if own {
			k.says(t, a, "on the train")
		}
		words := []string{"begin"}
		for i := range 40 {
			word := fmt.Sprintf("day %d", i)
			words = append(words, word)
			k.says(t, b, word)
			b.run(t)
			k.clock.Advance(4 * time.Hour)
		}
		a.restart(t)
		k.passes(t, 3, a, b)
		if own {
			k.wantBoth(t, []*device{a, b}, words, []string{"begin", "on the train"})
		} else {
			k.wantOne(t, []*device{a, b}, words...)
		}
	}
}

// lossy loses answers of the hub: the commit is done, and the device does not hear of it.
type lossy struct {
	contract.Storage
	lose int
}

func (l *lossy) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	res, err := l.Storage.Commit(ctx, ns, req)
	if err == nil && l.lose > 0 {
		l.lose--
		return contract.CommitResult{}, contract.NewError(contract.CodeUnavailable, "the answer got lost")
	}
	return res, err
}

func TestTheAnswerToACommitGotLost(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for _, first := range []string{"here", "there"} {
			k, l := newTalk(), &lossy{}
			a, b := k.pair(t, func(d *contract.AgentDeps) { l.Storage = d.Storage; d.Storage = l })
			k.says(t, b, "one")
			l.lose = 1
			b.s.OnHead(ns, k.storage.Head(ns))
			_ = b.s.RunOnce(context.Background())
			if l.lose != 0 {
				t.Fatal("nothing went up")
			}
			if restart {
				b.restart(t)
			}
			if first == "here" {
				k.says(t, b, "two")
				k.passes(t, 2, b, a)
			} else {
				a.run(t)
				k.says(t, a, "two")
				k.passes(t, 2, a, b)
			}
			k.wantOne(t, []*device{a, b}, "begin", "one", "two")
		}
	}
}

// What nobody said is sent as well: a new title, or a /compact, as the last thing on one computer reaches the other.
func TestATitleAndACompactionReachTheOther(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	a.appendTranscript(t, rec(t, map[string]any{"type": "custom-title", "customTitle": "Fix the login", "sessionId": sid}))
	k.passes(t, 1, a, b)
	if !strings.Contains(b.readTranscript(t), "Fix the login") {
		t.Fatal("the title did not come")
	}
	b.appendTranscript(t, compactBoundary(t, "c1", b.space, 500)+compactSummary(t, "c2", b.space, 501))
	k.passes(t, 1, b, a)
	if !strings.Contains(a.readTranscript(t), "Summary of the conversation") {
		t.Fatal("the compaction did not come")
	}
	k.says(t, a, "after it")
	k.passes(t, 2, a, b)
	k.wantOne(t, []*device{a, b}, "begin", "after it")
}

// One side was compacted. The other gave nothing: the words win, whichever side has them. Both said something: two sessions.
func TestACompactionOnOneSide(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	compacts := func(d *device, n int) {
		id := strconv.Itoa(n)
		d.appendTranscript(t, compactBoundary(t, "cb"+id, d.space, 1000+n)+compactSummary(t, "cs"+id, d.space, 1001+n))
	}
	compacts(b, 1)
	k.says(t, a, "one")
	k.passes(t, 2, a, b)
	k.wantOne(t, []*device{a, b}, "begin", "one")
	compacts(b, 2)
	k.says(t, a, "two")
	k.passes(t, 2, b, a) // the compaction is there first, and the words count
	k.wantOne(t, []*device{a, b}, "begin", "one", "two")
	compacts(a, 3)
	k.says(t, a, "three")
	k.says(t, b, "four")
	k.passes(t, 3, a, b)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one", "two", "three"}, []string{"begin", "one", "two", "four"})
}

// What was said behind a compaction that did not end is in no mirror, and it goes to conflicts/ before the stored text takes
// the copy's place. It is looked through like every other line first: the value of a new project stays here.
func TestTheLinesBehindAHalfCompactionAreLookedThrough(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	b.learns(t)
	writeFile(t, filepath.Join(b.space, "fresh", ".env"), "API_KEY="+namedValue+"\n")
	k.says(t, a, "one a")
	a.run(t)
	b.appendTranscript(t, compactBoundary(t, "cb", b.space, 900), prompt(t, "u-cut", b.space, 901, "fresh/.env has API_KEY="+namedValue))
	k.passes(t, 2, b)
	aside := k.storedUnder(t, "conflicts/")
	if len(aside) != 1 {
		t.Fatalf("conflicts/ has %v", aside)
	}
	if kept, _ := k.stored(t, aside[0]); !strings.Contains(kept, "u-cut") || strings.Contains(kept, namedValue) {
		t.Errorf("conflicts/ has %s", kept)
	}
	said(t, "mini", b.readTranscript(t), "begin", "one a")
}

// An agent takes back what it wrote: it cuts a reply whose stream broke, and a rewind in the editor writes the file anew. The
// others had those lines already. Nobody typed there, so they are nobody's own: no second session, and none goes up again.
func TestWhatTheAgentTookBack(t *testing.T) {
	three := func(t *testing.T) (k *talk, all []*device) {
		k = newTalk()
		a, b := k.pair(t)
		c := k.computer(t, "dev_third", "tower", "src/app")
		c.run(t)
		return k, []*device{a, b, c}
	}
	gone := func(t *testing.T, k *talk, word string) {
		t.Helper()
		if stored, _ := k.stored(t, transcriptLP); strings.Contains(stored, word) {
			t.Fatalf("the hub has %q", word)
		}
	}
	t.Run("a broken stream", func(t *testing.T) {
		k, all := three(t)
		a := all[0]
		a.opens(t)
		a.appendTranscript(t, prompt(t, "u-s", a.space, 100, "one."))
		size := len(a.readTranscript(t))
		a.appendTranscript(t, reply(t, "a-cut", "m-cut", a.space, 101, text("half of the ans")))
		k.passes(t, 1, all...)
		must(t, os.Truncate(a.transcriptPath(), int64(size)))
		a.appendTranscript(t, reply(t, "a-whole", "m-whole", a.space, 102, text("the whole answer")))
		k.passes(t, 3, all...)
		a.closes(t)
		k.passes(t, 2, all...)
		gone(t, k, "half of the ans")
		k.wantOne(t, all, "begin", "one")
	})
	for _, c := range []struct {
		name  string
		by    int  // the computer where the words were said
		waits bool // everybody looks before the person goes on
	}{{"a rewind", 0, false}, {"a rewind that waits", 0, true}, {"a rewind of what another one said", 1, false}} {
		t.Run(c.name, func(t *testing.T) {
			k, all := three(t)
			a := all[0]
			upTo := a.readTranscript(t)
			k.says(t, all[c.by], "wrong way")
			k.passes(t, 1, all[c.by])
			k.passes(t, 1, all...)
			writeFile(t, a.transcriptPath(), upTo)
			if c.waits {
				a.opens(t)
				k.passes(t, 2, all...)
				gone(t, k, "wrong way")
			}
			k.says(t, a, "right way")
			k.passes(t, 3, all...)
			a.closes(t)
			k.passes(t, 2, all...)
			gone(t, k, "wrong way")
			k.wantOne(t, all, "begin", "right way")
		})
	}
}

// Somebody went on behind such lines, on a computer without the network. His words need them: they stand in his session, and
// that is a second one when the first went on too.
func TestAWordBehindWhatTheAgentTookBack(t *testing.T) {
	for name, wentOn := range map[string]bool{"the first went on": true, "the first did not": false} {
		t.Run(name, func(t *testing.T) {
			k := newTalk()
			a, b := k.pair(t)
			upTo := a.readTranscript(t)
			k.says(t, a, "wrong way")
			k.passes(t, 1, a, b)
			k.says(t, b, "go on")
			writeFile(t, a.transcriptPath(), upTo)
			if wentOn {
				k.says(t, a, "right way")
			}
			k.passes(t, 3, a, b)
			if wentOn {
				k.wantBoth(t, []*device{a, b}, []string{"begin", "right way"}, []string{"begin", "wrong way", "go on"})
			} else {
				k.wantOne(t, []*device{a, b}, "begin", "wrong way", "go on")
			}
		})
	}
}

// The disk lost the end of the file, as in a power cut, and the person went on before the first pass. Nobody took the lost
// words back, and the stored text is the last that has them: each of the two is a session.
func TestTheDiskLostTheEndAndThePersonWentOn(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	upTo := a.readTranscript(t)
	k.says(t, a, "one")
	a.run(t)
	writeFile(t, a.transcriptPath(), upTo)
	a.restart(t)
	k.says(t, a, "two")
	k.passes(t, 3, a, b)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one"}, []string{"begin", "two"})
}

// Claude Code gives a stopped reply an answer that no model gave when somebody opens the session. He only looked, and the
// window where it was stopped goes on: one session.
func TestALookAtAStoppedReply(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	a.opens(t)
	a.appendTranscript(t, prompt(t, "u-one", a.space, 100, "one."),
		rec(t, map[string]any{"type": "user", "uuid": "u-esc", "timestamp": ts(101), "cwd": a.space, "interruptedByCancel": true,
			"message": map[string]any{"role": "user", "content": []map[string]any{text("[Request interrupted by user]")}}}))
	k.passes(t, 1, a, b)
	b.appendTranscript(t,
		rec(t, map[string]any{"type": "user", "uuid": "u-look", "isMeta": true, "timestamp": ts(700), "cwd": b.space,
			"message": map[string]any{"role": "user", "content": []map[string]any{text("Continue from where you left off.")}}}),
		rec(t, map[string]any{"type": "assistant", "uuid": "a-look", "timestamp": ts(701), "cwd": b.space,
			"message": map[string]any{"id": "m-look", "role": "assistant", "model": "<synthetic>", "stop_reason": "stop_sequence",
				"content": []map[string]any{text("No response requested.")}}}))
	k.passes(t, 2, b, a)
	k.says(t, a, "two")
	k.passes(t, 1, a, b)
	a.closes(t)
	k.passes(t, 3, a, b)
	for _, d := range []*device{a, b} {
		all := d.texts(t)
		if len(all) != 1 {
			t.Errorf("%s has %d sessions", d.name, len(all))
		}
		said(t, d.name, all[sid], "begin", "one", "two")
	}
}

// duringSplit is the real adapter; do runs once while the second session is made.
type duringSplit struct {
	*claude.Adapter
	do func()
}

func (o *duringSplit) Split(sid string, text []byte, seed [16]byte, suffix string) (string, []byte, error) {
	if do := o.do; do != nil {
		o.do = nil
		do()
	}
	return o.Adapter.Split(sid, text, seed, suffix)
}

// The second session takes its time, and a claude opens the first one meanwhile: that one's file stays until it is closed.
func TestAClaudeOpensWhileTheSecondSessionIsMade(t *testing.T) {
	k, on := newTalk(), &duringSplit{}
	a, b := k.pair(t, func(d *contract.AgentDeps) {
		on.Adapter = d.Adapter.(*claude.Adapter)
		d.Adapter = on
	})
	k.says(t, a, "one a")
	a.run(t)
	k.says(t, b, "one b")
	have := b.readTranscript(t)
	on.do = func() { b.opens(t) }
	k.passes(t, 2, b)
	if on.do != nil {
		t.Fatal("no second session was made")
	}
	if b.readTranscript(t) != have {
		t.Fatal("the file of an open claude was replaced")
	}
	k.says(t, b, "two b")
	b.closes(t)
	k.passes(t, 3, b, a)
	for _, p := range k.storedUnder(t, "conflicts/") { // its words while it was open
		must(t, k.forget(t, p))
	}
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one a"}, []string{"begin", "one b", "two b"})
}

// An open copy that went its own way writes for ten minutes. It is never replaced, its words are in one place of conflicts/,
// and once it is closed it is a session of its own.
func TestAnOpenCopyWentItsOwnWay(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	b.opens(t)
	k.says(t, a, "one a")
	a.run(t)
	own := []string{"begin"}
	for i := range 40 {
		word := fmt.Sprintf("own %d", i)
		own = append(own, word)
		k.says(t, b, word)
		have := b.readTranscript(t)
		k.passes(t, 2, b, a)
		if b.readTranscript(t) != have {
			t.Fatal("an open copy was replaced")
		}
		if i == 20 {
			b.restart(t)
		}
		k.clock.Advance(13 * time.Second)
	}
	aside := k.storedUnder(t, "conflicts/")
	if len(aside) != 1 {
		t.Fatalf("%d places in conflicts/: %v", len(aside), aside)
	}
	kept, _ := k.stored(t, aside[0])
	said(t, "conflicts/", kept, own...)
	if n := len(b.s.Warnings()); n != 1 {
		t.Fatalf("%d warnings while it is open", n)
	}
	b.closes(t)
	k.passes(t, 3, b, a)
	if again := k.storedUnder(t, "conflicts/"); !slices.Equal(again, aside) {
		t.Fatalf("conflicts/ after it closed: %v", again)
	}
	must(t, k.forget(t, aside[0]))
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one a"}, own)
}

// forget takes one stored path out, as a person does who looked at it.
func (k *talk) forget(t *testing.T, p string) error {
	t.Helper()
	_, err := k.storage.As("dev_web", "web").Commit(context.Background(), ns, contract.CommitRequest{
		IdempotencyKey: contract.NewULID(k.clock.Now()), Changes: []contract.Change{{Op: contract.OpDelete, Path: p, Base: contract.BaseAny()}}})
	return err
}

// Nothing is put aside in the middle of a reply: half of it is no copy.
func TestAReplyIsNotPutAsideHalf(t *testing.T) {
	k := newTalk()
	a, b := k.pair(t)
	b.opens(t)
	k.says(t, a, "one a")
	a.run(t)
	b.appendTranscript(t, prompt(t, "u-half", b.space, 900, "half."), rec(t, map[string]any{"type": "assistant", "uuid": "a-half",
		"timestamp": ts(901), "cwd": b.space, "message": map[string]any{"id": "m-half", "role": "assistant", "model": "claude",
			"stop_reason": "tool_use", "content": []map[string]any{toolUse("t1", "Bash", map[string]any{"command": "make"})}}}))
	k.passes(t, 2, b)
	if n := len(k.storedUnder(t, "conflicts/")); n != 0 {
		t.Fatalf("%d put aside while the reply runs", n)
	}
	b.appendTranscript(t, toolResult(t, "r-half", "t1", b.space, "ok", 902)+reply(t, "a-end", "m-end", b.space, 903, text("made")))
	k.passes(t, 2, b)
	if n := len(k.storedUnder(t, "conflicts/")); n != 1 {
		t.Fatalf("%d put aside after the reply", n)
	}
}

// A computer wakes with a word that did not go up, while the other one went on. Until a pass looked at the session its
// registration says behind, so that the hub asks before the next prompt there; afterwards it says so no more.
func TestARegistrationAfterAWakeSaysBehind(t *testing.T) {
	k, router := newTalk(), fakes.NewRouter()
	welcome := func(at int64) {
		router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: laptopID, DeviceName: "MacBook", Kind: contract.DeviceLaptop, ServerTime: at})
	}
	welcome(1)
	a := k.computer(t, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Router = router })
	b := k.computer(t, otherID, "mini", "work/app")
	k.begin(t, a, b)
	behind := func() bool {
		t.Helper()
		regs, err := a.s.Registrations(context.Background())
		i := slices.IndexFunc(regs, func(r contract.SessionRegistration) bool { return r.SessionID == sid })
		if err != nil || i < 0 {
			t.Fatalf("%d registrations, %v", len(regs), err)
		}
		return regs[i].Behind
	}
	if behind() {
		t.Fatal("behind with nothing new")
	}
	welcome(2)
	if behind() {
		t.Fatal("behind after a welcome with nothing new")
	}
	k.says(t, a, "one a") // while it is without the network
	welcome(3)
	for range 2 {
		if !behind() {
			t.Fatal("not behind after the wake")
		}
		a.restart(t) // and after a start of the daemon
	}
	k.says(t, b, "one b")
	b.run(t)
	if !behind() {
		t.Fatal("not behind before the first pass")
	}
	k.passes(t, 1, a)
	if behind() {
		t.Fatal("still behind after a pass looked")
	}
	k.passes(t, 2, b, a)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one b"}, []string{"begin", "one a"})
}

// The lock of an agent keeps its programs out while a copy becomes a second session and is replaced. The agent's answer whether
// one of them has the session open can need the same lock (Codex), so nobody asks for it then.
func TestNobodyAsksUnderTheAgentsLock(t *testing.T) {
	k, g := newTalk(), &guarded{}
	a, b := k.pair(t, func(d *contract.AgentDeps) {
		g.Adapter = d.Adapter.(*claude.Adapter)
		d.Adapter = g
	})
	k.says(t, a, "one a")
	a.run(t)
	k.says(t, b, "one b")
	k.passes(t, 2, b, a)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one a"}, []string{"begin", "one b"})
	if g.asked != 0 {
		t.Errorf("asked %d times while the lock was held", g.asked)
	}
}

// The copy grows between the look at it and the moment it is replaced: it is not, and the next pass takes the new lines.
func TestTheCopyGrowsBeforeItIsReplaced(t *testing.T) {
	k, g := newTalk(), &guarded{}
	a, b := k.pair(t, func(d *contract.AgentDeps) {
		g.Adapter = d.Adapter.(*claude.Adapter)
		d.Adapter = g
	})
	k.says(t, a, "one a")
	a.run(t)
	line := k.turn(t, b, "one b")
	g.before = func() { b.appendTranscript(t, line) }
	b.run(t)
	said(t, "the copy", b.readTranscript(t), "begin", "one b")
	k.passes(t, 3, b, a)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one a"}, []string{"begin", "one b"})
}

// While a reply of the hub's own runs, a typed copy waits: nothing is put aside, and it goes up when the lease is free.
func TestATypedCopyWaitsForAReplyElsewhere(t *testing.T) {
	k := newTalk()
	a, _ := k.pair(t)
	k.storage.SetSessionLease(sid, 3, machineID, machineID, "")
	k.says(t, a, "one")
	k.passes(t, 3, a)
	a.wantNoBranch(t)
	stored, _ := k.stored(t, transcriptLP)
	said(t, "the hub", stored, "begin")
	if strings.Contains(stored, "one.") {
		t.Fatal("written over a held session")
	}
	k.storage.SetSessionLease(sid, 3, "", machineID, "")
	k.clock.Advance(contract.TerminalRestMs*time.Millisecond + time.Second)
	k.passes(t, 1, a)
	k.wantOne(t, []*device{a}, "begin", "one")
}

// whole is an adapter that cannot make a second session.
type whole struct{ *claude.Adapter }

func (whole) Split(string, []byte, [16]byte, string) (string, []byte, error) {
	return "", nil, contract.NewError(contract.CodeNotSupported, "one session")
}

// An agent without a second session: the copy goes to conflicts/ first, and the stored text comes only once it is there.
func TestWithoutASecondSessionTheCopyIsPutAsideFirst(t *testing.T) {
	k, st := newTalk(), &watchedStorage{sent: map[string][]byte{}}
	a, b := k.pair(t, func(d *contract.AgentDeps) {
		d.Adapter = whole{d.Adapter.(*claude.Adapter)}
		st.Storage = k.storage.As(otherID, "mini")
		d.Storage = st
	})
	k.says(t, a, "one a")
	k.says(t, b, "one b")
	a.run(t)
	have, full := b.readTranscript(t), errors.New("no room")
	st.before = func(_ context.Context, request string) error {
		if request == "commit" {
			return full
		}
		return nil
	}
	for range 2 {
		b.s.OnHead(ns, k.storage.Head(ns))
		_ = b.s.RunOnce(context.Background())
		if b.readTranscript(t) != have {
			t.Fatal("replaced before its words were safe")
		}
	}
	st.before = nil
	k.passes(t, 3, b, a)
	aside := k.storedUnder(t, "conflicts/")
	if len(aside) != 1 {
		t.Fatalf("conflicts/ has %v", aside)
	}
	kept, _ := k.stored(t, aside[0])
	said(t, "conflicts/", kept, "begin", "one b")
	said(t, "mini", b.readTranscript(t), "begin", "one a")
	if n := len(b.texts(t)); n != 1 {
		t.Fatalf("%d sessions", n)
	}
}

// A hub without room takes nothing. The words of both are here all the same, each in its session.
func TestAFullHubStopsNoSecondSession(t *testing.T) {
	k, st := newTalk(), &watchedStorage{sent: map[string][]byte{}}
	a, b := k.pair(t, func(d *contract.AgentDeps) { st.Storage = k.storage.As(otherID, "mini"); d.Storage = st })
	k.says(t, a, "one a")
	k.says(t, b, "one b")
	a.run(t)
	none := int64(0)
	k.storage.SetRoom(&none, &none)
	st.before = func(_ context.Context, request string) error {
		if request == "put" || request == "commit" {
			return contract.NewError(contract.CodeInsufficientStorage, "the hub is full").WithDetails(map[string]any{"limitName": "doStorage"})
		}
		return nil
	}
	for range 3 {
		b.s.OnHead(ns, k.storage.Head(ns))
		_ = b.s.RunOnce(context.Background())
		k.clock.Advance(time.Second)
	}
	k.wantBoth(t, []*device{b}, []string{"begin", "one a"}, []string{"begin", "one b"})
	k.storage.SetRoom(nil, nil)
	st.before = nil
	k.clock.Advance(time.Hour)
	k.passes(t, 3, b, a)
	k.wantBoth(t, []*device{a, b}, []string{"begin", "one a"}, []string{"begin", "one b"})
}

// An older session went up without its keys. The other computer goes on with it, and then the first one: it stays one
// session, and no key goes up later.
func TestAnOlderSessionWithoutItsKeysGoesOn(t *testing.T) {
	k := newTalk()
	a, sentA := k.watched(t, laptopID, "MacBook")
	b, sentB := k.watched(t, otherID, "mini")
	for _, d := range []*device{a, b} {
		typedOnly(&d.deps)
		d.restart(t)
	}
	a.session(t, sid, 60, k.turn(t, a, "begin"), prompt(t, "uk", a.space, 50, "use "+plantedKey),
		toolResult(t, "rk", "t1", a.space, "TOKEN="+plantedKey, 51), reply(t, "ak", "mk", a.space, 52, text("done")))
	a.sync(t)
	b.sync(t)
	k.says(t, b, "one")
	k.passes(t, 1, b, a)
	k.says(t, a, "two")
	k.passes(t, 2, a, b)
	for _, d := range []*device{a, b} {
		all := d.texts(t)
		if len(all) != 1 {
			t.Fatalf("%s has %d sessions", d.name, len(all))
		}
		said(t, d.name, all[sid], "begin", "one", "two")
		d.wantNoBranch(t)
	}
	sentA.noKey(t, plantedKey)
	sentB.noKey(t, plantedKey)
}

// What looks like a key goes out of an older session of Codex too, in a prompt, a command and its output, and every line stays
// one that Codex reads.
func TestAnOlderCodexSessionGoesUpWithoutItsKeys(t *testing.T) {
	agentstate.ShowDisk(t, 80<<30, 100<<30)
	r := codexRig(t)
	typedOnly(&r.deps)
	st := &watchedStorage{Storage: r.deps.Storage.(*fakes.Storage), sent: map[string][]byte{}}
	r.deps.Storage = st
	r.restart(t)
	item := func(payload map[string]any) string {
		return rec(t, map[string]any{"timestamp": "2025-12-01T10:00:02.000Z", "type": "response_item", "payload": payload})
	}
	have := r.shared + r.say("my token is "+plantedKey) +
		item(map[string]any{"type": "function_call", "name": "exec_command", "call_id": "c1",
			"arguments": `{"cmd":"curl -H 'Authorization: Bearer ` + plantedKey + `' https://example.com"}`}) +
		item(map[string]any{"type": "function_call_output", "call_id": "c1", "output": "GITHUB_TOKEN=" + plantedKey + "\nB=2"})
	writeFile(t, r.path, have)
	clock := r.deps.Clock.(*fakes.Clock)
	at := clock.Now().Add(-60 * day)
	must(t, os.Chtimes(r.path, at, at))
	r.deps.Leases.(*fakes.Leases).SetRegistrar(r.sid, true)
	codexNS := contract.AgentNamespace("codex")
	auto := true // another computer uses Codex: without any news of it a pass asks the hub for nothing
	_, err := st.As(otherID, "mini").Commit(context.Background(), codexNS, contract.CommitRequest{IdempotencyKey: contract.NewULID(clock.Now()),
		Changes: []contract.Change{{Op: contract.OpMkdir, Path: "sessions", Base: contract.BaseAny()}}, Options: &contract.CommitOptions{AutoParents: &auto}})
	must(t, err)
	r.s.OnHead(codexNS, st.Head(codexNS))
	must(t, r.s.RunOnce(context.Background()))
	for more := true; more; {
		clock.Advance(contract.SessionBackfillIdleMs*time.Millisecond + time.Second)
		var err error
		more, err = r.s.Older(context.Background())
		must(t, err)
	}
	st.noKey(t, plantedKey)
	e, ok := st.Entry(codexNS, transcriptOf(r.sid))
	if !ok {
		t.Fatal("it did not go up")
	}
	var stored strings.Builder
	for _, c := range e.Chunks {
		b, _ := st.Blob(c.SHA256)
		stored.Write(b)
	}
	lines := strings.Split(strings.TrimSuffix(stored.String(), "\n"), "\n")
	if len(lines) != strings.Count(have, "\n") || strings.Count(stored.String(), agentstate.SecretToken(plantedKey)) != strings.Count(have, plantedKey) {
		t.Errorf("stored\n%s", stored.String())
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Errorf("no JSON: %s", line)
		}
	}
	if read(t, r.path) != have {
		t.Error("the file here changed")
	}
}

// The daemon is killed at each place of the pass that replaces a copy with words of its own: what is on the disk at that
// moment is all that the next one gets. No word is lost, and it ends as if nothing happened.
func TestAKillWhileACopyIsReplaced(t *testing.T) {
	killed := 0
	for place := 1; ; place++ {
		k, st := newTalk(), &watchedStorage{sent: map[string][]byte{}}
		a, b := k.pair(t, func(d *contract.AgentDeps) { st.Storage = k.storage.As(otherID, "mini"); d.Storage = st })
		k.says(t, a, "one a")
		k.says(t, b, "one b")
		a.run(t)
		n, dead, snap, projects := 0, false, t.TempDir(), filepath.Join(b.cfg, "projects")
		at := func() bool {
			if n++; n == place && !dead {
				dead = true
				must(t, os.CopyFS(filepath.Join(snap, "state"), os.DirFS(b.state)))
				must(t, os.CopyFS(filepath.Join(snap, "projects"), os.DirFS(projects)))
			}
			return dead
		}
		see := func(context.Context, string) error {
			if at() {
				return errors.New("the daemon is gone")
			}
			return nil
		}
		st.before, st.after = see, see
		agentstate.TraceDisk(t, func(string, string) { at() })
		b.s.OnHead(ns, k.storage.Head(ns))
		_ = b.s.RunOnce(context.Background())
		agentstate.TraceDisk(t, nil)
		st.before, st.after = nil, nil
		if !dead {
			break
		}
		killed++
		for name, dir := range map[string]string{"state": b.state, "projects": projects} {
			must(t, os.RemoveAll(dir))
			must(t, os.CopyFS(dir, os.DirFS(filepath.Join(snap, name))))
		}
		b.restart(t)
		var all strings.Builder
		for _, text := range b.texts(t) {
			all.WriteString(text)
		}
		if !strings.Contains(all.String(), `"one b."`) {
			t.Fatalf("place %d: the word is on no disk", place)
		}
		k.passes(t, 3, b, a)
		k.wantBoth(t, []*device{a, b}, []string{"begin", "one a"}, []string{"begin", "one b"})
	}
	if killed < 5 {
		t.Errorf("%d kills", killed)
	}
}

// A computer that was killed in the middle of a write leaves half a file beside the conversation. The next start takes it
// away before it writes there again, and what it writes itself stays.
func TestHalfAConversationOfAKilledComputerGoes(t *testing.T) {
	t.Parallel()
	k := newTalk()
	a := k.computer(t, laptopID, "MacBook", "dev/app")
	b := k.computer(t, otherID, "mini", "work/app")
	left := filepath.Join(filepath.Dir(b.transcriptPath()), ".lunafold-tmp-0123456789abcdef")
	writeFile(t, left, "half a conv")
	k.begin(t, a, b)
	if _, err := os.Lstat(left); !os.IsNotExist(err) {
		t.Fatalf("half a file is still there after the conversation came: %v", err)
	}
	// Only what an earlier process left: nothing is looked for a second time.
	writeFile(t, left, "being written")
	k.says(t, a, "and on")
	a.run(t)
	b.run(t)
	if _, err := os.Lstat(left); err != nil {
		t.Fatalf("a later write took a file away: %v", err)
	}
	b.restart(t)
	k.says(t, a, "once more")
	a.run(t)
	b.run(t)
	if got, want := b.readTranscript(t), onDevice(a.readTranscript(t), a, b); got != want {
		t.Fatalf("the second computer has %q, want %q", got, want)
	}
}
