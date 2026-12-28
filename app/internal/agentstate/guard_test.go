package agentstate_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// guarded is an adapter whose agent has a lock of its own per session (contract.SessionGuard).
type guarded struct {
	*claude.Adapter
	open   bool   // somebody opens the session after SessionOpen was asked
	before func() // what a program of the agent does before the lock is free, once
	writes int
	under  bool // the lock is held
	asked  int  // how often SessionOpen was asked then: Codex's answer waits for that lock
}

func (g *guarded) SessionOpen(sid string) (bool, []int) {
	if g.under {
		g.asked++
	}
	return g.Adapter.SessionOpen(sid)
}

func (g *guarded) WhileClosed(sid string, write func() error) error {
	if g.open {
		return contract.Errorf(contract.CodeOpenInTerminal, "session %s is open", sid)
	}
	if b := g.before; b != nil {
		g.before = nil
		b()
	}
	g.writes++
	g.under = true
	defer func() { g.under = false }()
	return write()
}

// follower builds a laptop that holds the session and a machine with the adapter g that follows it.
func follower(t *testing.T, w *world, g *guarded) (lap, mac *device) {
	t.Helper()
	lap = w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac = w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) {
		g.Adapter = d.Adapter.(*claude.Adapter)
		d.Adapter = g
	})
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "one"))
	lap.run(t)
	return lap, mac
}

// A session file is written only under its agent's lock, and never while the session is open (state.md §13.2).
func TestSessionFilesAreWrittenUnderTheAgentsLock(t *testing.T) {
	w, g := newWorld(), &guarded{open: true}
	lap, mac := follower(t, w, g)
	mac.run(t)
	if _, err := os.Stat(mac.transcriptPath()); !os.IsNotExist(err) || g.writes != 0 {
		t.Fatalf("written while the session was open (%v, %d writes)", err, g.writes)
	}
	g.open = false
	mac.run(t)
	if got := mac.readTranscript(t); got != onDevice(lap.readTranscript(t), lap, mac) || g.writes != 1 {
		t.Fatalf("after it closed: %q, %d writes", got, g.writes)
	}

	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("ok")))
	lap.run(t)
	before := mac.readTranscript(t)
	g.open = true
	mac.run(t)
	if mac.readTranscript(t) != before {
		t.Fatal("appended to while the session was open")
	}
	g.open = false
	mac.run(t)
	if mac.readTranscript(t) != onDevice(lap.readTranscript(t), lap, mac) || g.writes != 2 {
		t.Fatalf("not appended after it closed (%d writes)", g.writes)
	}
}

// What a terminal writes after the device looked at its file, while the newer copy comes down, is not written over: it goes
// to a conflict branch, whether the device only follows the session or gets it.
func TestWordsTypedWhileTheSessionComesDownAreKept(t *testing.T) {
	for _, moves := range []bool{false, true} {
		w, g := newWorld(), &guarded{}
		lap, mac := follower(t, w, g)
		mac.run(t)
		lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("ok")))
		lap.run(t)
		own := prompt(t, "u2", mac.space, 3, "typed meanwhile")
		g.before = func() { mac.appendTranscript(t, own) }
		if moves {
			w.storage.SetSessionLease(sid, 2, machineID, "", "")
			mac.leases.Grant(sid, 2)
			must(t, mac.s.PrepareSession(context.Background(), sid, 2, contract.ResumeFrom{}, false))
		} else {
			mac.run(t)
			if n := strings.Count(mac.readTranscript(t), "typed meanwhile"); n != 1 {
				t.Fatalf("written over: %d", n)
			}
			mac.run(t)
		}
		if got, want := mac.readTranscript(t), onDevice(lap.readTranscript(t), lap, mac); got != want {
			t.Fatalf("moves=%v: the session here is %q, want %q", moves, got, want)
		}
		kept := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
		if len(kept) != 1 {
			t.Fatalf("moves=%v: conflict branches %v", moves, kept)
		}
		if branch, _ := w.stored(t, kept[0]); strings.Count(branch, "typed meanwhile") != 1 {
			t.Fatalf("moves=%v: the branch is %q", moves, branch)
		}
	}
}

// A file that cannot be read now is not replaced: nobody knows what is in it.
func TestAFileThatCannotBeReadIsNotReplaced(t *testing.T) {
	serverRunsHere(t)
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	w, g := newWorld(), &guarded{}
	lap, mac := follower(t, w, g)
	mac.run(t)
	before := mac.readTranscript(t)
	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("ok")))
	lap.run(t)
	g.before = func() { must(t, os.Chmod(mac.transcriptPath(), 0)) }
	mac.s.OnHead(ns, w.storage.Head(ns))
	_ = mac.s.RunOnce(context.Background())
	must(t, os.Chmod(mac.transcriptPath(), 0o600))
	if got := mac.readTranscript(t); got != before {
		t.Fatalf("replaced: %q", got)
	}
	mac.run(t)
	if mac.readTranscript(t) != onDevice(lap.readTranscript(t), lap, mac) {
		t.Fatal("not brought up to date once it can be read")
	}
}

// checked is an adapter whose agent takes more from a session's file than the conversation (contract.TranscriptChecker).
type checked struct {
	*claude.Adapter
	refuse  bool
	servers []bool // fromServer of every question
}

func (c *checked) CheckTranscript(sid string, _ []byte, fromServer bool) error {
	c.servers = append(c.servers, fromServer)
	if c.refuse {
		return contract.Errorf(contract.CodeInvalidState, "session %s does not come here", sid)
	}
	return nil
}

// What the agent refuses is put nowhere, and it is not downloaded again in every pass: only a move asks once more. While
// sessions are typed no server writes one, so none counts as a server's.
func TestAStoredSessionIsAskedAboutBeforeItIsWritten(t *testing.T) {
	for _, typed := range []bool{false, true} {
		w, c := newWorld(), &checked{refuse: true}
		lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
		other := w.device(t, contract.DeviceLaptop, otherID, "mini", "work/app", func(d *contract.AgentDeps) {
			c.Adapter = d.Adapter.(*claude.Adapter)
			d.Adapter, d.BackgroundOnly = c, typed
		})
		w.storage.SetSessionLease(sid, 1, laptopID, "", "")
		lap.leases.Grant(sid, 1)
		lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "one"))
		lap.run(t)
		other.run(t)
		if _, err := os.Stat(other.transcriptPath()); !os.IsNotExist(err) || len(c.servers) != 1 || c.servers[0] == typed {
			t.Fatalf("typed=%v: %v, asked %v", typed, err, c.servers)
		}
		other.blobs.take()
		other.run(t)
		if read := other.blobs.take(); len(read) != 0 || len(c.servers) != 1 {
			t.Fatalf("typed=%v: the next pass read %d blobs and asked %v", typed, len(read), c.servers)
		}
		c.refuse = false
		lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("ok")))
		lap.run(t)
		other.run(t)
		if got := other.readTranscript(t); got != onDevice(lap.readTranscript(t), lap, other) {
			t.Fatalf("typed=%v: a newer text that is taken is not here: %q", typed, got)
		}
	}
}
