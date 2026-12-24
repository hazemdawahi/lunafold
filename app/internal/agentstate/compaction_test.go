package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Half a compaction (state.md §15.4, D-409). The agent writes the boundary of a compaction first and its summary later.
// One that starts from a transcript ending between the two has an empty conversation and does not say so. A release's
// flush always stopped before such an end; the background pass a second later did not.

// flushPoll is how often a flush looks whether the compaction ended.
const flushPoll = 250 * time.Millisecond

// waitClock is the world's clock for a device whose waits for the end of a compaction the test sees: the time then moves only
// while it waits, and not for a timer that something else starts meanwhile.
type waitClock struct {
	*fakes.Clock
	waits chan struct{}
}

func (c waitClock) NewTimer(d time.Duration) contract.Timer {
	timer := c.Clock.NewTimer(d)
	if d == flushPoll {
		c.waits <- struct{}{}
	}
	return timer
}

// compacting is a laptop that holds the session and whose agent is in the middle of a compaction.
type compacting struct {
	*device
	waits  chan struct{}
	before string // the conversation so far, stored
	half   string // what the agent has written of the compaction
}

func midCompaction(t *testing.T) *compacting {
	t.Helper()
	w := newWorld()
	lap := &compacting{waits: make(chan struct{}, 64)}
	lap.device = w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app", func(d *contract.AgentDeps) {
		d.Clock = waitClock{w.clock, lap.waits}
	})
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.before = prompt(t, "u1", lap.space, 1, "long task") + reply(t, "a1", "msg_1", lap.space, 2, text("an hour of work"))
	lap.writeTranscript(t, lap.before)
	lap.run(t)
	lap.half = halfCompaction(t, lap.device, "cb1")
	lap.appendTranscript(t, lap.half)
	return lap
}

// halfCompaction is a compaction before its summary: the boundary and, as in most transcripts (docs/research/
// claude-state.md §3.3), an attachment with context that the agent adds again.
func halfCompaction(t *testing.T, d *device, uuid string) string {
	return compactBoundary(t, uuid, d.space, 3) + attachment(t, d, uuid+"-context")
}

func attachment(t *testing.T, d *device, uuid string) string {
	return rec(t, map[string]any{"type": "attachment", "uuid": uuid, "timestamp": ts(3), "cwd": d.space,
		"attachment": map[string]any{"type": "skill_listing"}})
}

// flush is the flush of a release. onWait runs when it waits for the first time.
func (d *compacting) flush(t *testing.T, onWait func()) contract.FlushResult {
	t.Helper()
	var res contract.FlushResult
	done := make(chan error, 1)
	go func() {
		var err error
		res, err = d.s.FlushSession(context.Background(), sid, 1)
		done <- err
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return res
		case <-d.waits:
			if onWait != nil {
				onWait()
				onWait = nil
			}
			d.w.clock.Advance(flushPoll)
		}
	}
}

// wantStored checks the stored conversation, given as this device's lines.
func (d *device) wantStored(t *testing.T, what, lines string) {
	t.Helper()
	if got, _ := d.w.stored(t, transcriptLP); got != d.logical(t, lines) {
		t.Fatalf("%s: stored %q\nwant %q", what, got, d.logical(t, lines))
	}
}

// wantNoBranch checks that nothing was set aside and nobody was told anything.
func (d *device) wantNoBranch(t *testing.T) {
	t.Helper()
	if b, ws := d.w.storedUnder(t, "conflicts/"), d.s.Warnings(); len(b) != 0 || len(ws) != 0 {
		t.Fatalf("conflict branches %v, warnings %+v", b, ws)
	}
}

// Whatever takes the conversation in the middle of a compaction takes it as it was before; the pass after the summary
// takes the whole compaction.
func TestNothingTakesHalfACompaction(t *testing.T) {
	for name, take := range map[string]func(t *testing.T, lap *compacting){
		"a background pass":                func(t *testing.T, lap *compacting) { lap.run(t) },
		"the pass after a release's flush": func(t *testing.T, lap *compacting) { lap.flush(t, nil); lap.run(t) },
		"an upload that the router asks for": func(t *testing.T, lap *compacting) {
			if err := lap.s.Upload(context.Background(), sid, contract.UploadResume); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			lap := midCompaction(t)
			sent := len(lap.w.events.Stored(sid))
			take(t, lap)
			lap.wantStored(t, "in the middle", lap.before)
			if evs := lap.w.events.Stored(sid); len(evs) != sent {
				t.Fatalf("sent in the middle: %v", eventKeys(evs[sent:]))
			}

			summary := compactSummary(t, "cs1", lap.space, 4)
			lap.appendTranscript(t, summary)
			lap.run(t)
			lap.wantStored(t, "after the summary", lap.before+lap.half+summary)
			keys := eventKeys(lap.w.events.Stored(sid)[sent:])
			if !slices.Equal(keys, []string{"compact:cb1", "compact:cb1:summary"}) {
				t.Fatalf("sent after the summary: %v", keys)
			}
		})
	}
}

// A release that comes just before the summary waits for it (handoff.md §2.1 R4), and no longer than it takes.
func TestAFlushWaitsForTheEndOfACompaction(t *testing.T) {
	lap := midCompaction(t)
	start := lap.w.clock.Now()
	summary := compactSummary(t, "cs1", lap.space, 4)
	lap.flush(t, func() { lap.appendTranscript(t, summary) })
	lap.wantStored(t, "the flush", lap.before+lap.half+summary)
	if waited := lap.w.clock.Now().Sub(start); waited != flushPoll {
		t.Fatalf("the flush waited %v", waited)
	}
}

// Which end of a transcript is an open compaction, for lines added to a known transcript and for one read whole.
func TestATranscriptIsTakenUpToAnOpenCompaction(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, d *device) (taken, left string){
		"more records after the boundary than the 256 once looked at": func(t *testing.T, d *device) (string, string) {
			left := halfCompaction(t, d, "cb1")
			for i := range 300 {
				left += attachment(t, d, "more-"+strconv.Itoa(i))
			}
			return "", left
		},
		"a line still being written, and one that is no record": func(t *testing.T, d *device) (string, string) {
			return "", halfCompaction(t, d, "cb1") + "no record\n" + `{"type":"assistant"`
		},
		"a prompt that nobody answered": func(t *testing.T, d *device) (string, string) {
			return "", halfCompaction(t, d, "cb1") + prompt(t, "u5", d.space, 5, "are you there?")
		},
		"a second one before the first ended": func(t *testing.T, d *device) (string, string) {
			return "", halfCompaction(t, d, "cb1") + halfCompaction(t, d, "cb2")
		},
		"a second one after the first": func(t *testing.T, d *device) (string, string) {
			return halfCompaction(t, d, "cb1") + compactSummary(t, "cs1", d.space, 4), halfCompaction(t, d, "cb2")
		},
		// A form of the summary that Lunafold does not know must not hold the conversation back for ever.
		"the agent went on after a summary we do not know": func(t *testing.T, d *device) (string, string) {
			return halfCompaction(t, d, "cb1") + rec(t, map[string]any{"type": "summary", "uuid": "cs1", "cwd": d.space}) +
				reply(t, "a5", "msg_5", d.space, 5, text("next step")), ""
		},
		"a record that only holds one": func(t *testing.T, d *device) (string, string) {
			return rec(t, map[string]any{"type": "user", "uuid": "u5", "timestamp": ts(5), "cwd": d.space,
				"toolUseResult": map[string]any{"type": "system", "subtype": "compact_boundary"},
				"message":       map[string]any{"role": "user", "content": "found this record"}}), ""
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
			w.storage.SetSessionLease(sid, 1, laptopID, "", "")
			lap.leases.Grant(sid, 1)
			taken, left := end(t, lap)

			known := prompt(t, "u1", lap.space, 1, "long task") + reply(t, "a1", "msg_1", lap.space, 2, text("an hour of work"))
			lap.writeTranscript(t, known)
			lap.run(t)
			lap.appendTranscript(t, taken, left)
			lap.run(t)
			lap.wantStored(t, "added", known+taken)

			whole := prompt(t, "u0", lap.space, 1, "another beginning")
			lap.writeTranscript(t, whole, taken, left)
			lap.run(t)
			lap.wantStored(t, "read whole", whole+taken)
		})
	}
}

// The computer dies in the middle of a compaction, with no release: the next machine's agent starts from the
// conversation before it.
func TestTheNextMachineStartsBeforeHalfACompaction(t *testing.T) {
	lap := midCompaction(t)
	lap.run(t)
	mac := lap.w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	lap.w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	mac.leases.Grant(sid, 2)
	if err := mac.s.PrepareSession(context.Background(), sid, 2, contract.ResumeFrom{}, false); err != nil {
		t.Fatal(err)
	}
	if got := mac.readTranscript(t); got != strings.ReplaceAll(lap.before, lap.space, mac.space) {
		t.Fatalf("the machine's agent starts from %q", got)
	}
}

// The computer slept in the middle of a compaction and gets the session back itself: its own copy ends in the half, and
// its next agent starts from before it. Only the transcript goes back, and never while a process has it open.
func TestTheSameComputerGoesOnBeforeHalfACompaction(t *testing.T) {
	ctx := context.Background()
	lap := midCompaction(t)
	project := filepath.Join(lap.cfg, "projects", lap.a.ProjectDirName(lap.space), sid)
	subagent := filepath.Join(project, "subagents", "agent-1.jsonl")
	writeFile(t, subagent, "{\"step\":1}\n")
	res := lap.flush(t, nil)
	writeFile(t, subagent, "{\"step\":1}\n{\"step\":2}\n") // its last line came after the flush
	lap.leases.Release(sid)
	lap.w.storage.SetSessionLease(sid, 2, laptopID, laptopID, "")
	lap.leases.Grant(sid, 2)
	from := contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}

	live := filepath.Join(lap.cfg, "sessions", strconv.Itoa(os.Getpid())+".json")
	writeFile(t, live, `{"pid":`+strconv.Itoa(os.Getpid())+`,"sessionId":"`+sid+`","cwd":"`+lap.space+`"}`)
	if err := lap.s.PrepareSession(ctx, sid, 2, from, true); !contract.IsCode(err, contract.CodeOpenInTerminal) {
		t.Fatalf("with a process that has the session open: %v", err)
	}
	if got := lap.readTranscript(t); got != lap.before+lap.half {
		t.Fatalf("changed under the process that has it open: %q", got)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}

	if err := lap.s.PrepareSession(ctx, sid, 2, from, true); err != nil {
		t.Fatal(err)
	}
	if got := lap.readTranscript(t); got != lap.before {
		t.Fatalf("the next agent starts from %q", got)
	}
	if got, err := os.ReadFile(subagent); err != nil || string(got) != "{\"step\":1}\n{\"step\":2}\n" {
		t.Fatalf("the subagent's file went back too: %q, %v", got, err)
	}
	next := reply(t, "a2", "msg_2", lap.space, 5, text("went on"))
	lap.appendTranscript(t, next)
	lap.run(t)
	lap.wantStored(t, "after the next reply", lap.before+next)
	lap.wantNoBranch(t)
}

// The agent dies in the middle of a compaction and the same computer starts it again under the lease it has. Prepared
// once more, the new agent starts from before the half, with the last lines that had not gone up yet.
func TestAnAgentStartsAgainBeforeHalfACompaction(t *testing.T) {
	lap := midCompaction(t)
	last := reply(t, "a2", "msg_2", lap.space, 3, text("the last step before the compaction"))
	lap.writeTranscript(t, lap.before, last, lap.half)
	if err := lap.s.PrepareSession(context.Background(), sid, 1, contract.ResumeFrom{}, true); err != nil {
		t.Fatal(err)
	}
	if got := lap.readTranscript(t); got != lap.before+last {
		t.Fatalf("the agent starts again from %q", got)
	}
	lap.wantStored(t, "prepared again", lap.before+last)
	lap.wantNoBranch(t)
}

// A move cut the compaction off and another machine went on: the computer's background pass puts the newer conversation
// in place of its copy. The half has no lines worth a wait, a conflict branch or a warning.
func TestACompactionCutByAMoveGivesWay(t *testing.T) {
	lap := midCompaction(t)
	lap.flush(t, nil)
	lap.leases.Release(sid)
	newer := lap.before + reply(t, "a9", "msg_9", lap.space, 9, text("done on the server"))
	lap.w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	lap.w.commitAs(t, machineID, "cloud", 2, lap.logical(t, newer))
	lap.run(t)
	if got := lap.readTranscript(t); got != newer {
		t.Fatalf("the computer's copy: %q", got)
	}
	lap.wantNoBranch(t)
}

// Lines that never went up are kept in a conflict branch (state.md §13.4), without the half after them.
func TestAConflictBranchEndsBeforeHalfACompaction(t *testing.T) {
	lap := midCompaction(t)
	mine := reply(t, "a2", "msg_2", lap.space, 3, text("written without a network"))
	theirs := reply(t, "a9", "msg_9", lap.space, 9, text("done on the server"))
	lap.writeTranscript(t, lap.before, mine, lap.half)
	lap.leases.Lose(sid)
	lap.w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	lap.w.commitAs(t, machineID, "cloud", 2, lap.logical(t, lap.before+theirs))
	if err := lap.s.OnStaleEpoch(context.Background(), sid, 2); err != nil {
		t.Fatal(err)
	}
	branches := lap.w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	if len(branches) != 1 {
		t.Fatalf("conflict branches = %v", branches)
	}
	if got, _ := lap.w.stored(t, branches[0]); got != lap.logical(t, lap.before+mine) {
		t.Fatalf("branch = %q", got)
	}
}

// A version from before D-409 can have stored half a compaction, on another device or on this one before its update. The
// agent that starts here next does not get it, and the next upload replaces what is stored.
func TestHalfACompactionStoredByAnOlderVersion(t *testing.T) {
	for name, here := range map[string]bool{"on another device": false, "on this one": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
			before := prompt(t, "u1", lap.space, 1, "long task") + reply(t, "a1", "msg_1", lap.space, 2, text("an hour of work"))
			half := halfCompaction(t, lap, "cb1")
			w.storage.SetSessionLease(sid, 1, machineID, "", "")
			w.commitAs(t, machineID, "cloud", 1, lap.logical(t, before+half))
			if here {
				lap.run(t) // it does not hold the session and takes what is stored as it is: copy and mirror have the half
				if got := lap.readTranscript(t); got != before+half {
					t.Fatalf("the copy to start from: %q", got)
				}
			}
			w.storage.SetSessionLease(sid, 2, laptopID, machineID, "")
			lap.leases.Grant(sid, 2)
			if err := lap.s.PrepareSession(context.Background(), sid, 2, contract.ResumeFrom{}, here); err != nil {
				t.Fatal(err)
			}
			if got := lap.readTranscript(t); got != before {
				t.Fatalf("the next agent starts from %q", got)
			}
			next := reply(t, "a2", "msg_2", lap.space, 5, text("went on"))
			lap.appendTranscript(t, next)
			lap.run(t)
			lap.wantStored(t, "after the next reply", before+next)
			lap.wantNoBranch(t)
		})
	}
}
