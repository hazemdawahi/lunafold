package agentstate_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The gate in front of every write of a conversation (state.md §13.4, D-600): an old copy replaces nothing, and the right
// one is never put aside.

const anHour = "AN HOUR OF WORK ON THE SERVER"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// lease gives this device the lease of the session, or takes it away from everybody with epoch 0.
func (d *device) lease(epoch int64, last string) {
	d.w.storage.SetSessionLease(sid, epoch, d.id, last, "")
	d.leases.Grant(sid, epoch)
}

func (d *device) release(epoch int64) {
	d.w.storage.SetSessionLease(sid, epoch, "", d.id, "")
	d.leases.Release(sid)
}

// open makes the session open in a terminal of this device until the returned function closes it.
func (d *device) open(t *testing.T) (closes func()) {
	t.Helper()
	p := filepath.Join(d.cfg, "sessions", fmt.Sprintf("%d.json", os.Getpid()))
	writeFile(t, p, fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q,"entrypoint":"cli"}`, os.Getpid(), sid, d.space))
	return func() { must(t, os.Remove(p)) }
}

// line is a record that an agent writes by itself when it is closed, or when a prompt was refused.
func (d *device) line(t *testing.T, subtype string) string {
	return rec(t, map[string]any{"type": "system", "subtype": subtype, "uuid": "s-" + subtype, "timestamp": ts(9), "cwd": d.space,
		"content": "written by the agent itself"})
}

// exit are the records of an /exit that was typed in a terminal: the command and what it printed, noted as if the user said it.
func (d *device) exit(t *testing.T) []string {
	return []string{prompt(t, "x1", d.space, 9, "<command-name>/exit</command-name>\n<command-message>exit</command-message>"),
		prompt(t, "x2", d.space, 9, "<local-command-stdout>Goodbye!</local-command-stdout>")}
}

// anHourElsewhere is a session that began on the laptop, where its terminal stays open, and went on for an hour at the server.
func anHourElsewhere(t *testing.T) (w *world, lap, srv *device, closes func(), stored contract.FlushResult) {
	t.Helper()
	ctx := context.Background()
	w = newWorld()
	lap = w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	srv = w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	lap.lease(1, "")
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"), reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	closes = lap.open(t)
	res, err := lap.s.FlushSession(ctx, sid, 1)
	must(t, err)
	lap.release(1)
	srv.lease(2, laptopID)
	must(t, srv.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false))
	srv.appendTranscript(t, prompt(t, "u2", srv.space, 3, "now the login"), reply(t, "a2", "msg_2", srv.space, 4, text(anHour)))
	stored, err = srv.s.FlushSession(ctx, sid, 2)
	must(t, err)
	srv.release(2)
	return w, lap, srv, closes, stored
}

// He leaves the terminal open, goes on at the server for an hour, comes back and closes it: the hour is still there, and
// nothing appears anywhere. The laptop's copy meets the stored one on every way that a conversation can go up.
func TestAnOldTerminalThatClosesReplacesNothing(t *testing.T) {
	ctx := context.Background()
	flush := func(t *testing.T, lap *device, stored contract.FlushResult) {
		t.Helper()
		res, err := lap.s.FlushSession(ctx, sid, 3)
		must(t, err)
		if res.Transcript == nil || *res.Transcript != *stored.Transcript {
			t.Errorf("the release names %+v, want the stored conversation %+v", res.Transcript, stored.Transcript)
		}
		lap.release(3)
	}
	for name, step := range map[string]func(t *testing.T, lap *device, stored contract.FlushResult){
		"it never had the session again": func(t *testing.T, lap *device, _ contract.FlushResult) {
			lap.appendTranscript(t, lap.line(t, "away_summary"))
		},
		"a refused prompt, then its lease goes back": func(t *testing.T, lap *device, stored contract.FlushResult) {
			lap.lease(3, machineID)
			lap.appendTranscript(t, lap.line(t, "informational"))
			flush(t, lap, stored)
		},
		"its lease goes back, then the line of the refused prompt": func(t *testing.T, lap *device, stored contract.FlushResult) {
			lap.lease(3, machineID)
			flush(t, lap, stored)
			lap.appendTranscript(t, lap.line(t, "informational"))
		},
		"nothing was written in it": func(t *testing.T, lap *device, stored contract.FlushResult) {
			lap.lease(3, machineID)
			flush(t, lap, stored)
		},
		"the laptop was picked and cannot take it": func(t *testing.T, lap *device, stored contract.FlushResult) {
			lap.appendTranscript(t, lap.line(t, "away_summary"))
			lap.lease(3, machineID)
			err := lap.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{AgentSeq: stored.AgentSeq, Transcript: stored.Transcript}, false)
			if !contract.IsCode(err, contract.CodeOpenInTerminal) {
				t.Fatalf("PrepareSession = %v, want open_in_terminal", err)
			}
			flush(t, lap, stored)
		},
		"the router asks for an upload": func(t *testing.T, lap *device, _ contract.FlushResult) {
			lap.lease(3, machineID)
			lap.appendTranscript(t, lap.line(t, "away_summary"))
			must(t, lap.s.Upload(ctx, sid, contract.UploadFull))
			lap.release(3)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, lap, srv, closes, stored := anHourElsewhere(t)
			result := filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), sid, "tool-results", "old.txt")
			writeFile(t, result, "from the old terminal")
			paths := func() (out []string) {
				for _, p := range append(w.storedUnder(t, "sessions/"), w.storedUnder(t, "conflicts/")...) {
					e, _ := w.storage.Entry(ns, p)
					out = append(out, fmt.Sprintf("%s v%d", p, e.Version))
				}
				return out
			}
			before, sent := paths(), len(w.events.Stored(sid))
			step(t, lap, stored)
			lap.run(t)
			closes()
			lap.appendTranscript(t, lap.line(t, "local_command")) // what the agent writes when it is closed
			lap.appendTranscript(t, lap.exit(t)...)
			w.clock.Advance(3 * time.Second)
			lap.run(t)
			srv.run(t)
			for who, d := range map[string]*device{"the server": srv, "the laptop": lap} {
				if got := d.readTranscript(t); !strings.Contains(got, anHour) {
					t.Errorf("the copy of %s lost the hour: %q", who, got)
				}
			}
			if got, _ := w.stored(t, transcriptLP); !strings.Contains(got, anHour) {
				t.Errorf("the stored conversation lost the hour: %q", got)
			}
			if after := paths(); !slices.Equal(after, before) {
				t.Errorf("an old copy sent something: %v, before %v", after, before)
			}
			if evs := w.events.Stored(sid); len(evs) != sent {
				t.Errorf("events of an old copy: %v", eventKeys(evs[sent:]))
			}
			lap.wantNoBranch(t)
		})
	}
}

// Words that somebody said only in the old copy are kept, byte for byte, once.
func TestWordsOfAnOldCopyGoToABranch(t *testing.T) {
	ctx := context.Background()
	w, lap, srv, closes, _ := anHourElsewhere(t)
	sent := len(w.events.Stored(sid))
	lap.lease(3, machineID)
	lap.appendTranscript(t, prompt(t, "u9", lap.space, 9, "typed in the old terminal"), lap.line(t, "informational"))
	mine := lap.logical(t, lap.readTranscript(t))
	must(t, lap.s.Upload(ctx, sid, contract.UploadFull)) // the router asked for it
	w.clock.Advance(3 * time.Second)                     // a branch is named after its second
	_, err := lap.s.FlushSession(ctx, sid, 3)
	must(t, err)
	lap.release(3)
	lap.run(t)
	closes()
	lap.run(t)
	srv.run(t)
	branches := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	if len(branches) != 1 {
		t.Fatalf("conflict branches %v, want one", branches)
	}
	if got, _ := w.stored(t, branches[0]); got != mine {
		t.Errorf("the branch has %q, want %q", got, mine)
	}
	if ws := lap.s.Warnings(); len(ws) != 1 || ws[0].Code != contract.WarnConflictBranch {
		t.Errorf("warnings %+v, want the one of the branch", ws)
	}
	if evs := w.events.Stored(sid); len(evs) != sent {
		t.Errorf("events of an old copy: %v", eventKeys(evs[sent:]))
	}
	for _, d := range []*device{lap, srv} {
		if got := d.readTranscript(t); !strings.Contains(got, anHour) || strings.Contains(got, "typed in the old") {
			t.Errorf("%s has %q", d.name, got)
		}
	}
}

// So are the words that only a queue or half a compaction had: no conversation takes them.
func TestWordsThatNoConversationTook(t *testing.T) {
	const typed = "and fix the footer too"
	ctx := context.Background()
	waits := func(d *device) string {
		return rec(t, map[string]any{"type": "queue-operation", "operation": "enqueue", "sessionId": sid, "timestamp": ts(9), "content": typed})
	}
	behind := func(d *device) string {
		return halfCompaction(t, d, "cb9") + prompt(t, "u9", d.space, 9, typed)
	}
	for name, c := range map[string]struct {
		words func(d *device) string
		here  bool // the terminal is on the machine that has the session, and goes on there
	}{
		"a message that waited in the old terminal":                  {words: waits},
		"one behind half a compaction, in the old terminal":          {words: behind},
		"one behind half a compaction, and the same machine goes on": {words: behind, here: true},
	} {
		t.Run(name, func(t *testing.T) {
			var w *world
			var lap *device
			closes := func() {}
			if c.here {
				w, lap, _, _ = holder(t)
			} else {
				w, lap, _, closes, _ = anHourElsewhere(t)
			}
			lap.appendTranscript(t, c.words(lap))
			mine := lap.logical(t, lap.readTranscript(t))
			lap.run(t)
			closes()
			lap.run(t)
			if c.here {
				must(t, lap.s.PrepareSession(ctx, sid, 1, contract.ResumeFrom{}, true))
			}
			w.clock.Advance(3 * time.Second)
			lap.run(t)
			if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
				t.Fatalf("conflict branches %v, want one", b)
			} else if got, _ := w.stored(t, b[0]); got != mine {
				t.Errorf("the branch has %q, want %q", got, mine)
			}
			if got := lap.readTranscript(t); strings.Contains(got, typed) || !c.here && !strings.Contains(got, anHour) {
				t.Errorf("the laptop has %q", got)
			}
		})
	}
}

// atCall is a storage that runs step before the next call of name.
type atCall struct {
	contract.Storage
	name string
	step func()
}

func (a *atCall) at(name string) {
	if step := a.step; step != nil && name == a.name {
		a.step = nil
		step()
	}
}

func (a *atCall) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	a.at("GetBlob")
	return a.Storage.GetBlob(ctx, sha, r)
}

func (a *atCall) MissingBlobs(ctx context.Context, h []string) ([]string, error) {
	a.at("MissingBlobs")
	return a.Storage.MissingBlobs(ctx, h)
}

func (a *atCall) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	a.at("Commit")
	return a.Storage.Commit(ctx, ns, req)
}

// The old terminal closes while a pass talks to the router: its last lines are looked at before its file is replaced.
func TestTheLastLinesOfATerminalThatCloses(t *testing.T) {
	ctx := context.Background()
	const typed, last = "typed in the old terminal", "THE LAST THING SAID THERE" // as long as each other
	more := func(t *testing.T, d *device) { d.appendTranscript(t, reply(t, "o2", "msg_o2", d.space, 6, text(last))) }
	for name, c := range map[string]struct {
		call string
		ends func(t *testing.T, d *device)
	}{
		"GetBlob":       {"GetBlob", more},
		"MissingBlobs":  {"MissingBlobs", more},
		"Commit":        {"Commit", more},
		"a preparation": {"", more},
		"a shorter file": {"GetBlob", func(t *testing.T, d *device) {
			d.writeTranscript(t, prompt(t, "o3", d.space, 6, last))
		}},
		"other words, as long": {"GetBlob", func(t *testing.T, d *device) {
			d.writeTranscript(t, strings.Replace(d.readTranscript(t), typed, last, 1))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w, lap, _, closes, stored := anHourElsewhere(t)
			at := &atCall{Storage: lap.deps.Storage, name: c.call}
			lap.deps.Storage = at
			lap.restart(t)
			lap.run(t)
			lap.appendTranscript(t, prompt(t, "o1", lap.space, 5, typed))
			end := func() {
				c.ends(t, lap)
				closes()
			}
			if at.step = end; name == "a preparation" {
				closes()
				at.name, at.step = "GetBlob", func() { c.ends(t, lap) }
				lap.lease(3, machineID)
				must(t, lap.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{AgentSeq: stored.AgentSeq, Transcript: stored.Transcript}, false))
			}
			for range 3 {
				lap.run(t)
				w.clock.Advance(3 * time.Second)
			}
			if at.step != nil {
				t.Fatal("the terminal never closed")
			}
			found := false
			for _, b := range w.storedUnder(t, "conflicts/") {
				got, _ := w.stored(t, b)
				found = found || strings.Contains(got, last)
			}
			if !found {
				t.Errorf("the last lines are in no branch: %v", w.storedUnder(t, "conflicts/"))
			}
			if got := lap.readTranscript(t); !strings.Contains(got, anHour) || strings.Contains(got, last) {
				t.Errorf("the laptop has %q", got)
			}
		})
	}
}

// Two computers: the older terminal is closed on the first one after the session went on at the second.
func TestAnOldTerminalOnASecondComputer(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	a := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	b := w.device(t, contract.DeviceLaptop, "dev_pc", "PC", "code/app")
	a.lease(1, "")
	a.writeTranscript(t, prompt(t, "u1", a.space, 1, "build it"), reply(t, "a1", "msg_1", a.space, 2, text("building")))
	closes := a.open(t)
	a.run(t)
	a.release(1)
	b.lease(2, laptopID)
	must(t, b.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{}, false))
	b.appendTranscript(t, reply(t, "a2", "msg_2", b.space, 4, text(anHour)))
	b.run(t)
	b.release(2)
	// A prompt in the old terminal takes the lease and gives it back: the first computer is the last holder again.
	a.lease(3, "dev_pc")
	a.release(3)
	a.appendTranscript(t, a.line(t, "informational"))
	a.run(t)
	closes()
	a.appendTranscript(t, a.line(t, "local_command"))
	a.run(t)
	b.run(t)
	for _, d := range []*device{a, b} {
		if got := d.readTranscript(t); !strings.Contains(got, anHour) {
			t.Errorf("%s lost the hour: %q", d.name, got)
		}
		d.wantNoBranch(t)
	}
}

// midCommit is a storage that runs a step right before the next commits, after this device looked at what is stored.
type midCommit struct {
	contract.Storage
	before []func()
	lose   int // the answers of so many commits are lost
}

func (m *midCommit) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	if len(m.before) > 0 {
		step := m.before[0]
		m.before = m.before[1:]
		step()
	}
	res, err := m.Storage.Commit(ctx, ns, req)
	if m.lose > 0 && err == nil {
		m.lose--
		return contract.CommitResult{}, contract.NewError(contract.CodeUnavailable, "the answer was lost")
	}
	return res, err
}

// holder is a laptop that holds the session, with one stored turn.
func holder(t *testing.T) (*world, *device, *midCommit, string) {
	t.Helper()
	w := newWorld()
	st := &midCommit{Storage: w.storage.As(laptopID, "MacBook")}
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
	lap.lease(1, "")
	first := prompt(t, "u1", lap.space, 1, "build it") + reply(t, "a1", "msg_1", lap.space, 2, text("building"))
	lap.writeTranscript(t, first)
	lap.run(t)
	return w, lap, st, first
}

// A write between the look and the commit is looked at too: the second try is never made without the gate.
func TestAWriteBetweenTheLookAndTheCommit(t *testing.T) {
	ctx := context.Background()
	t.Run("another machine's", func(t *testing.T) {
		w, lap, st, first := holder(t)
		theirs := first + reply(t, "a2", "msg_2", lap.space, 3, text(anHour))
		mine := first + reply(t, "a3", "msg_3", lap.space, 3, text("the laptop's words"))
		lap.writeTranscript(t, mine)
		st.before = []func(){func() {
			w.storage.SetSessionLease(sid, 2, machineID, "", "")
			w.commitAs(t, machineID, "cloud", 2, lap.logical(t, theirs))
			w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		}}
		res, err := lap.s.FlushSession(ctx, sid, 1)
		must(t, err)
		lap.wantStored(t, "after the flush", theirs)
		if e, _ := w.storage.Entry(ns, transcriptLP); res.Transcript == nil || res.Transcript.Version != e.Version {
			t.Errorf("the release names %+v, stored is v%d", res.Transcript, e.Version)
		}
		if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
			t.Fatalf("branches %v", b)
		} else if got, _ := w.stored(t, b[0]); got != lap.logical(t, mine) {
			t.Errorf("the branch has %q", got)
		}
	})
	t.Run("on the first upload", func(t *testing.T) {
		w := newWorld()
		st := &midCommit{Storage: w.storage.As(laptopID, "MacBook")}
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) { d.Storage = st })
		lap.lease(1, "")
		mine := prompt(t, "u1", lap.space, 1, "build it")
		theirs := prompt(t, "u7", lap.space, 1, "somebody else's")
		lap.writeTranscript(t, mine)
		st.before = []func(){func() {
			w.storage.SetSessionLease(sid, 2, machineID, "", "")
			w.commitAs(t, machineID, "cloud", 2, lap.logical(t, theirs))
			w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		}}
		_, err := lap.s.FlushSession(ctx, sid, 1)
		must(t, err)
		lap.wantStored(t, "after the flush", theirs)
	})
	t.Run("one that the copy grew out of", func(t *testing.T) {
		w, lap, st, first := holder(t)
		second, third := reply(t, "a2", "msg_2", lap.space, 3, text("two")), reply(t, "a3", "msg_3", lap.space, 4, text("three"))
		lap.appendTranscript(t, second, third)
		st.before = []func(){func() { w.commitAs(t, laptopID, "MacBook", 1, lap.logical(t, first+second)) }}
		_, err := lap.s.FlushSession(ctx, sid, 1)
		must(t, err)
		lap.wantStored(t, "after the flush", first+second+third)
		lap.wantNoBranch(t)
	})
}

// The other side of the gate: this device's copy is the conversation, whatever happened to it or to what is known of it.
func TestTheRightCopyIsNeverPutAside(t *testing.T) {
	ctx := context.Background()
	forget := func(t *testing.T, lap *device) {
		must(t, os.Remove(filepath.Join(lap.state, "agentstate", "state.json")))
		lap.restart(t)
	}
	// prepared is what the engine does before each start of an agent (ensureAgent).
	prepared := func(t *testing.T, lap *device) {
		must(t, lap.s.PrepareSession(ctx, sid, 1, contract.ResumeFrom{}, true))
	}
	for name, change := range map[string]func(t *testing.T, w *world, lap *device, st *midCommit, first string) (want string){
		"a rewind": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			lap.appendTranscript(t, prompt(t, "u2", lap.space, 3, "wrong way"), reply(t, "a2", "msg_2", lap.space, 4, text("going")))
			lap.run(t)
			want := first + prompt(t, "u3", lap.space, 5, "the other way")
			lap.writeTranscript(t, want)
			return want
		},
		"a transcript that lost its end": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			lap.appendTranscript(t, reply(t, "a2", "msg_2", lap.space, 4, text("an answer that broke")))
			lap.run(t)
			lap.writeTranscript(t, first)
			return first
		},
		"an answer that got lost, twice, with rewinds in between": func(t *testing.T, w *world, lap *device, st *midCommit, first string) string {
			for i, words := range []string{"one way", "another way"} {
				lap.writeTranscript(t, first, prompt(t, fmt.Sprintf("u%d", i+2), lap.space, 3, words))
				st.lose = 1
				if err := lap.s.RunOnce(ctx); err == nil {
					t.Fatal("no answer was lost")
				}
			}
			want := first + prompt(t, "u9", lap.space, 5, "the right way")
			lap.writeTranscript(t, want)
			return want
		},
		"a state file that is gone": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			forget(t, lap)
			more := reply(t, "a2", "msg_2", lap.space, 4, text("after it"))
			lap.appendTranscript(t, more)
			prepared(t, lap)
			return first + more
		},
		"a state file that is gone, and nothing new": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			forget(t, lap)
			prepared(t, lap)
			more := reply(t, "a2", "msg_2", lap.space, 4, text("later"))
			lap.writeTranscript(t, more) // rewritten, now that both are known to be equal
			return more
		},
		"a state file from yesterday": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			p := filepath.Join(lap.state, "agentstate", "state.json")
			old, err := os.ReadFile(p)
			must(t, err)
			second, third := reply(t, "a2", "msg_2", lap.space, 4, text("two")), reply(t, "a3", "msg_3", lap.space, 5, text("three"))
			lap.appendTranscript(t, second)
			lap.run(t)
			lap.appendTranscript(t, third)
			must(t, os.WriteFile(p, old, 0o600))
			lap.restart(t)
			return first + second + third
		},
		"a daemon that died between the transcript and its record": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			p := filepath.Join(lap.state, "agentstate", "state.json")
			lap.release(1)
			w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
			theirs := first + reply(t, "a2", "msg_2", lap.space, 4, text(anHour))
			w.commitAs(t, machineID, "cloud", 2, lap.logical(t, theirs))
			old, err := os.ReadFile(p)
			must(t, err)
			lap.run(t) // takes the stored conversation
			must(t, os.WriteFile(p, old, 0o600))
			lap.restart(t)
			lap.lease(3, machineID)
			lap.s.OnHead(ns, w.storage.Head(ns))
			must(t, lap.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{}, false))
			more := reply(t, "a3", "msg_3", lap.space, 5, text("and on"))
			lap.appendTranscript(t, more)
			return theirs + more
		},
		"a rewind that the next agent of the same lease starts from": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			want := prompt(t, "u5", lap.space, 1, "begin again")
			lap.writeTranscript(t, want)
			prepared(t, lap)
			if got := lap.readTranscript(t); got != want {
				t.Errorf("the agent starts from %q", got)
			}
			return want
		},
		"an hour without the router": func(t *testing.T, w *world, lap *device, _ *midCommit, first string) string {
			want := first
			for i := range 60 {
				w.storage.FailNext("MissingBlobs", contract.NewError(contract.CodeUnavailable, "offline"))
				more := reply(t, fmt.Sprintf("b%d", i), fmt.Sprintf("msg_b%d", i), lap.space, 5+i, text(fmt.Sprintf("minute %d", i)))
				lap.appendTranscript(t, more)
				want += more
				w.clock.Advance(time.Minute)
				_ = lap.s.RunOnce(ctx)
			}
			return want
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, lap, st, first := holder(t)
			want := change(t, w, lap, st, first)
			lap.run(t)
			lap.run(t)
			lap.wantStored(t, "after two passes", want)
			if got := lap.readTranscript(t); got != want {
				t.Errorf("the laptop's transcript is %q", got)
			}
			lap.wantNoBranch(t)
		})
	}
}

// The power goes: the disk never got the end of the transcript, but the record that all of it is stored.
func TestAPowerCutTakesNothingBack(t *testing.T) {
	const last = "THE LAST ANSWER"
	for name, c := range map[string]struct {
		epoch int64  // the lease after the start
		more  string // what the agent wrote before the first look
	}{
		"nobody has the session":                  {},
		"its lease is still there":                {epoch: 1},
		"it gets a new lease":                     {epoch: 2},
		"the agent went on before the first look": {more: "and on"},
	} {
		t.Run(name, func(t *testing.T) {
			w, lap, _, first := holder(t)
			whole := first + prompt(t, "u2", lap.space, 3, "the last question") + reply(t, "a2", "msg_2", lap.space, 4, text(last))
			lap.writeTranscript(t, whole)
			lap.run(t)
			cut := first
			if c.more != "" {
				cut += reply(t, "a3", "msg_3", lap.space, 5, text(c.more))
			}
			lap.writeTranscript(t, cut)
			if c.epoch != 1 {
				lap.release(1)
			}
			if c.epoch == 2 {
				lap.lease(2, laptopID)
			}
			lap.restart(t)
			lap.run(t)
			if c.more != "" {
				lap.wantStored(t, "after the first look", cut) // it is what the agent goes on with
				if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
					t.Fatalf("branches %v", b)
				} else if got, _ := w.stored(t, b[0]); got != lap.logical(t, whole) {
					t.Errorf("the branch has %q", got)
				}
				return
			}
			lap.wantStored(t, "after the first look", whole)
			if got := lap.readTranscript(t); c.epoch != 0 && got != cut {
				t.Errorf("the look changed the file of a session that is held here, perhaps under its agent: %q", got)
			}
			if c.epoch == 0 {
				c.epoch = 3
				lap.lease(3, laptopID)
			}
			must(t, lap.s.PrepareSession(context.Background(), sid, c.epoch, contract.ResumeFrom{}, true))
			if got := lap.readTranscript(t); got != whole {
				t.Errorf("the next agent starts from %q", got)
			}
			lap.wantNoBranch(t)
		})
	}
}

// The daemon is killed between a commit and its record, and the terminal's agent takes a broken answer back while it is down.
func TestARewriteAfterAKill(t *testing.T) {
	w, lap, _, first := holder(t)
	defer lap.open(t)()
	p := filepath.Join(lap.state, "agentstate", "state.json")
	old, err := os.ReadFile(p)
	must(t, err)
	broken := first + reply(t, "a2", "msg_2", lap.space, 4, text("half an answer"))
	lap.writeTranscript(t, broken)
	lap.run(t)
	must(t, os.WriteFile(p, old, 0o600))
	want := first + reply(t, "a3", "msg_3", lap.space, 5, text("the whole answer"))
	lap.writeTranscript(t, want)
	lap.restart(t)
	for i := range 3 {
		lap.run(t)
		more := reply(t, fmt.Sprintf("b%d", i), fmt.Sprintf("msg_b%d", i), lap.space, 6+i, text("and on"))
		lap.appendTranscript(t, more)
		want += more
		w.clock.Advance(3 * time.Second)
	}
	_, err = lap.s.FlushSession(context.Background(), sid, 1)
	must(t, err)
	lap.wantStored(t, "after the flush", want)
	if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
		t.Errorf("branches %v, want the one of the broken answer", b)
	}
}

// Nobody said what the agent took back while the daemon was away: the new text goes up, without a branch.
func TestARewriteOfLinesThatNobodySaid(t *testing.T) {
	w, lap, _, first := holder(t)
	defer lap.open(t)()
	lap.appendTranscript(t, lap.line(t, "away_summary"))
	lap.run(t)
	want := first + reply(t, "a2", "msg_2", lap.space, 4, text("and on"))
	lap.writeTranscript(t, want)
	lap.restart(t)
	w.clock.Advance(3 * time.Second)
	lap.run(t)
	lap.wantStored(t, "after the start", want)
	if b := w.storedUnder(t, "conflicts/"); len(b) != 0 {
		t.Errorf("branches %v", b)
	}
}

// The daemon's own notes are gone, and a backup set the conversation back to an older copy, where somebody went on. This
// very computer stored the hour that is missing there: the copy did not grow out of it all the same.
func TestAComputerThatWasSetBackReplacesNothing(t *testing.T) {
	w, lap, _, first := holder(t)
	hour := first + reply(t, "a2", "msg_2", lap.space, 4, text(anHour))
	lap.writeTranscript(t, hour)
	lap.run(t)
	lap.release(1)
	must(t, os.RemoveAll(filepath.Join(lap.state, "agentstate")))
	mine := first + reply(t, "a3", "msg_3", lap.space, 5, text("words beside it"))
	lap.writeTranscript(t, mine)
	lap.restart(t)
	for range 2 {
		lap.run(t)
		w.clock.Advance(3 * time.Second)
	}
	lap.wantStored(t, "after the start", hour)
	if got := lap.readTranscript(t); got != hour {
		t.Errorf("the next agent starts from %q", got)
	}
	if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
		t.Errorf("branches %v", b)
	} else if got, _ := w.stored(t, b[0]); got != lap.logical(t, mine) {
		t.Errorf("the branch has %q", got)
	}
}

// The daemon is killed between the two things that it keeps of a conversation: the copy is already the new text, and what is
// written down about it is still the old one's. The new text is as long as the old one.
func TestAKillBetweenTheCopyAndItsRecord(t *testing.T) {
	w, lap, _, first := holder(t)
	defer lap.open(t)()
	lap.writeTranscript(t, first+reply(t, "a2", "msg_2", lap.space, 4, text("the first way")))
	lap.run(t)
	dir := filepath.Join(lap.state, "agentstate")
	p := filepath.Join(dir, "state.json")
	old, err := os.ReadFile(p)
	must(t, err)
	want := first + reply(t, "a3", "msg_3", lap.space, 4, text("the other way"))
	lap.writeTranscript(t, want)
	must(t, os.WriteFile(filepath.Join(dir, "mirror", sid+".jsonl"), []byte(lap.logical(t, want)), 0o600))
	must(t, os.WriteFile(p, old, 0o600))
	lap.restart(t)
	w.clock.Advance(3 * time.Second)
	lap.run(t)
	lap.wantStored(t, "after the kill", want)
}

// A computer of an older release stores its old copy over the hour (it has no gate): the machine that worked keeps the hour.
func TestAnOlderReleaseReplacesTheConversation(t *testing.T) {
	w, lap, srv, closes, _ := anHourElsewhere(t)
	closes()
	hour := srv.logical(t, srv.readTranscript(t))
	w.storage.SetSessionLease(sid, 3, laptopID, machineID, "")
	w.commitAs(t, laptopID, "MacBook", 3, lap.logical(t, lap.readTranscript(t)+lap.line(t, "away_summary")))
	w.storage.SetSessionLease(sid, 3, "", laptopID, "")
	srv.run(t)
	w.clock.Advance(3 * time.Second)
	srv.run(t)
	if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
		t.Fatalf("branches %v", b)
	} else if got, _ := w.stored(t, b[0]); got != hour {
		t.Errorf("the branch has %q", got)
	}
}

// The new holder's first look fails, and what it knew before would do for the grant: it looks again.
func TestTheNewHoldersFirstLookFails(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	my := w.storage.As(machineID, "cloud")
	srv := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(x *contract.AgentDeps) { x.Storage = my })
	lap.lease(1, "")
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"), reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	res, err := lap.s.FlushSession(ctx, sid, 1)
	must(t, err)
	lap.release(1)
	srv.run(t)
	lap.appendTranscript(t, lap.line(t, "away_summary"))
	lap.run(t) // the last holder's closing line: a newer version than the release names
	srv.lease(2, laptopID)
	my.FailNext("Changes", contract.NewError(contract.CodeUnavailable, "away for a moment"))
	must(t, srv.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false))
	if got, want := srv.logical(t, srv.readTranscript(t)), lap.logical(t, lap.readTranscript(t)); got != want {
		t.Errorf("the new holder starts from %q, want %q", got, want)
	}
}

// The opposite of each case above: the same history, but the stored conversation is not where this copy came from.
func TestACopyThatDidNotGrowOutOfTheStoredOne(t *testing.T) {
	for name, gone := range map[string]bool{"the last version is known": false, "the state file is gone": true} {
		t.Run(name, func(t *testing.T) {
			w, lap, _, first := holder(t)
			lap.release(1)
			w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
			theirs := first + reply(t, "a2", "msg_2", lap.space, 4, text(anHour))
			w.commitAs(t, machineID, "cloud", 2, lap.logical(t, theirs))
			mine := prompt(t, "u5", lap.space, 1, "rewritten here")
			lap.writeTranscript(t, mine)
			if gone {
				must(t, os.Remove(filepath.Join(lap.state, "agentstate", "state.json")))
				lap.restart(t)
			}
			lap.lease(3, machineID)
			lap.release(3)
			lap.run(t)
			lap.wantStored(t, "after a pass", theirs)
			if got := lap.readTranscript(t); got != theirs {
				t.Errorf("the laptop has %q", got)
			}
			if b := w.storedUnder(t, "conflicts/"); len(b) != 1 {
				t.Errorf("branches %v", b)
			}
		})
	}
	t.Run("an empty file", func(t *testing.T) {
		_, lap, _, first := holder(t)
		lap.writeTranscript(t, "")
		_, err := lap.s.FlushSession(context.Background(), sid, 1)
		must(t, err)
		lap.wantStored(t, "after the flush", first)
		lap.wantNoBranch(t)
	})
}

// otherTokens writes this device's space in another way than the version before it did.
type otherTokens struct{ contract.Tokenizer }

func (o otherTokens) TokenizeFile(lp string, data []byte) ([]byte, error) {
	out, err := o.Tokenizer.TokenizeFile(lp, data)
	return []byte(strings.ReplaceAll(string(out), `"role":"user"`, `"role":  "user"`)), err
}

// An update writes paths into the stored text in another way: the copy is still the one that the stored text came from.
func TestATokenizerThatChanged(t *testing.T) {
	for _, gone := range []bool{false, true} {
		w, lap, _, first := holder(t)
		if gone {
			must(t, os.Remove(filepath.Join(lap.state, "agentstate", "state.json")))
		}
		lap.deps.Tokenizer = otherTokens{lap.tok}
		lap.restart(t)
		more := reply(t, "a2", "msg_2", lap.space, 4, text("after the update"))
		lap.appendTranscript(t, more)
		must(t, lap.s.PrepareSession(context.Background(), sid, 1, contract.ResumeFrom{}, true))
		if got, _ := w.stored(t, transcriptLP); !strings.Contains(got, "after the update") {
			t.Errorf("state gone %v: stored %q", gone, got)
		}
		if got := lap.readTranscript(t); got != first+more {
			t.Errorf("state gone %v: the laptop has %q", gone, got)
		}
		lap.wantNoBranch(t)
	}
}

// After the server's space folder moved, the session goes on in the new one, and its work goes up.
func TestTheNewFoldersCopyGoesUp(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	tok := &movedTokenizer{}
	srv := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) {
		tok.set(d.Tokenizer.(*agentstate.Tokenizer))
		d.Tokenizer = tok
	})
	srv.lease(1, "")
	srv.writeTranscript(t, prompt(t, "u1", srv.space, 1, "one"))
	srv.run(t)
	srv.release(1)
	moved := filepath.Join(srv.home, "Users", "alice", "app")
	must(t, os.MkdirAll(filepath.Join(moved, ".git"), 0o700))
	next, err := agentstate.NewTokenizer(contract.PathProfile{Home: srv.home, Spaces: map[string]string{spaceID: moved},
		TmpRoot: filepath.Join(srv.home, "tmp", "claude-501"), ClaudeConfigDir: srv.cfg, UID: 501}, ownSecret)
	must(t, err)
	tok.set(next)
	srv.tok, srv.space = next, moved
	srv.lease(2, machineID)
	must(t, srv.s.PrepareSession(ctx, sid, 2, contract.ResumeFrom{}, true))
	srv.appendTranscript(t, reply(t, "a2", "msg_2", srv.space, 4, text("in the new folder")))
	want := srv.readTranscript(t)
	_, err = srv.s.FlushSession(ctx, sid, 2)
	must(t, err)
	srv.wantStored(t, "after the flush", want)
	srv.wantNoBranch(t)
}
