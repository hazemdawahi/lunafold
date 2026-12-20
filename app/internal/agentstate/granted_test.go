package agentstate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A device that takes the lease again right after its own drives the session from its copy at
// once (handoff.md §2.2, D-146). A terminal opened on the session this laptop's agent ran, and a
// terminal's next prompt after a sleep, take the lease with lease.request, so nothing prepares the
// session. Epochs count every grant: with the epoch before its own too, no other device held the
// session between them, and its copy is still the stored transcript's basis. Waiting here, the
// terminal's messages reached the phone only when the terminal closed.
func TestALeaseRightAfterTheDevicesOwnNeedsNoPreparation(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 2, laptopID, "", "")
	lap.leases.Grant(sid, 2)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"), reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	lap.run(t) // nothing is stored yet: this pass uploads the copy, which is the basis under epoch 2
	lap.leases.Release(sid)

	// the terminal opens the session: lease.request gives epoch 3, and no PrepareSession follows
	w.storage.SetSessionLease(sid, 3, laptopID, laptopID, "")
	lap.leases.Grant(sid, 3)
	stored, _ := w.storage.Entry(ns, transcriptLP)
	before := len(w.events.Stored(sid))
	lap.appendTranscript(t, reply(t, "a2", "msg_2", lap.space, 3, text("shipped")))
	lap.run(t)
	if e, _ := w.storage.Entry(ns, transcriptLP); e.Version <= stored.Version {
		t.Fatalf("the terminal's lines were not committed while it holds the lease: still v%d", e.Version)
	}
	evs := w.events.Stored(sid)
	if len(evs) <= before || evs[len(evs)-1].Epoch != 3 {
		t.Fatalf("no event of the terminal's message under epoch 3: %v", eventKeys(evs[before:]))
	}
	if r := retracts(t, evs); len(r) != 0 {
		t.Fatalf("retracts = %+v", r)
	}

	// Two epochs later (another device, or a grant that was withdrawn, took the one between) the
	// copy may lag: the session waits for its preparation as before.
	lap.leases.Release(sid)
	w.storage.SetSessionLease(sid, 5, laptopID, laptopID, "")
	lap.leases.Grant(sid, 5)
	stored, _ = w.storage.Entry(ns, transcriptLP)
	lap.appendTranscript(t, reply(t, "a3", "msg_3", lap.space, 4, text("later")))
	lap.run(t)
	if e, _ := w.storage.Entry(ns, transcriptLP); e.Version != stored.Version {
		t.Fatalf("committed before the preparation: v%d → v%d", stored.Version, e.Version)
	}
}

// The same holds for the first lease ever of a session this device registered and uploaded before
// any lease (a terminal session whose first prompt got no lease in time, or one found on disk):
// only the registering device writes at epoch 0 (modes.md §5.3 rule c), so under epoch 1 its copy
// is still the basis.
func TestTheFirstLeaseOfARegisteredSessionNeedsNoPreparation(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	w.storage.SetSessionLease(sid, 0, "", "", laptopID)
	lap.leases.SetRegistrar(sid, true)
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "build it"), reply(t, "a1", "msg_1", lap.space, 2, text("building")))
	lap.run(t)
	stored, ok := w.storage.Entry(ns, transcriptLP)
	if !ok {
		t.Fatal("the registering device did not upload the transcript")
	}

	// the terminal's next prompt takes the first lease of the session
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	lap.leases.SetRegistrar(sid, false)
	lap.appendTranscript(t, reply(t, "a2", "msg_2", lap.space, 3, text("shipped")))
	lap.run(t)
	if e, _ := w.storage.Entry(ns, transcriptLP); e.Version <= stored.Version {
		t.Fatalf("the terminal's lines were not committed while it holds the lease: still v%d", e.Version)
	}
	if evs := w.events.Stored(sid); len(evs) == 0 || evs[len(evs)-1].Epoch != 1 {
		t.Fatalf("no event under epoch 1: %v", eventKeys(evs))
	}
	if r := retracts(t, w.events.Stored(sid)); len(r) != 0 {
		t.Fatalf("retracts = %+v", r)
	}
}

// A device granted a session does not drive it from its local transcript before PrepareSession made
// that transcript current (handoff.md §2.2 A2–A3). A background pass between the grant and the
// preparation would take the copy it materialized earlier for the whole transcript and retract the
// previous holder's last events as never stored; their re-sends would lose their prompt ids.
func TestAGrantedSessionWaitsForItsPreparation(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 2, machineID, laptopID, "")
	mac.leases.Grant(sid, 2)
	m1 := prompt(t, "u1", mac.space, 1, "build it")
	m2 := reply(t, "a1", "msg_1", mac.space, 2, text("building"))
	mac.writeTranscript(t, m1, m2)
	mac.run(t)
	lap.run(t) // the laptop, not holding the session, materializes the stored transcript
	if got := lap.readTranscript(t); got != strings.ReplaceAll(m1+m2, mac.space, lap.space) {
		t.Fatalf("laptop copy = %q", got)
	}

	// the machine runs one more turn and releases; the router grants the laptop
	m3 := prompt(t, "u2", mac.space, 3, "test it")
	m4 := reply(t, "a2", "msg_2", mac.space, 4, text("tested"))
	mac.appendTranscript(t, m3, m4)
	res, err := mac.s.FlushSession(ctx, sid, 2)
	if err != nil {
		t.Fatal(err)
	}
	w.storage.SetSessionLease(sid, 3, laptopID, machineID, "")
	mac.leases.Release(sid)
	lap.leases.Grant(sid, 3)
	stored, _ := w.storage.Entry(ns, transcriptLP)
	before := len(w.events.Stored(sid))

	lap.run(t) // a background pass before the engine's PrepareSession
	if evs := w.events.Stored(sid); len(evs) != before {
		t.Fatalf("events sent before the preparation: %v", eventKeys(evs[before:]))
	}
	if e, _ := w.storage.Entry(ns, transcriptLP); e.Version != stored.Version {
		t.Fatalf("transcript committed before the preparation: v%d → v%d", stored.Version, e.Version)
	}

	if err := lap.s.PrepareSession(ctx, sid, 3, contract.ResumeFrom{AgentSeq: res.AgentSeq, Transcript: res.Transcript}, false); err != nil {
		t.Fatal(err)
	}
	if got := lap.readTranscript(t); got != strings.ReplaceAll(m1+m2+m3+m4, mac.space, lap.space) {
		t.Fatalf("laptop transcript after the preparation = %q", got)
	}
	if r := retracts(t, w.events.Stored(sid)); len(r) != 0 {
		t.Fatalf("retracts = %+v", r)
	}
	// prepared: the laptop's appends are uploaded and sent under its epoch
	lap.appendTranscript(t, reply(t, "a3", "msg_3", lap.space, 5, text("shipped")))
	lap.run(t)
	if e, _ := w.storage.Entry(ns, transcriptLP); e.DeviceID != laptopID || e.Version <= stored.Version {
		t.Fatalf("laptop upload: %+v", e)
	}
	if evs := w.events.Stored(sid); evs[len(evs)-1].Epoch != 3 {
		t.Fatalf("last event under epoch %d", evs[len(evs)-1].Epoch)
	}
}

// Reliability audit U1: a plain `claude` in a terminal gets every lease through a hook's
// lease.request. The router answers with the lease alone, no lease.granted and no resumeFrom
// (modes.md §6), so the engine records the grant (Engine.RequestLease) and no A2–A3 prepares the
// session. From the terminal's second lease on, after its first sleep, the stored transcript is
// one this device wrote under an earlier epoch. The turns of the new lease still reach the router
// while it is held, not only with its release flush, which a laptop that loses power never sends
// (handoff.md §2.2, D-146).
func TestAHookLeaseOnAStoredTranscriptStillUploads(t *testing.T) {
	ctx := context.Background()
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	// The first prompt: the hook asks, the router grants epoch 1, the transcript uploads (nothing
	// of the session is stored yet).
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	m1 := prompt(t, "u1", lap.space, 1, "build it")
	m2 := reply(t, "a1", "msg_1", lap.space, 2, text("built"))
	lap.writeTranscript(t, m1, m2)
	lap.run(t)
	first, ok := w.storage.Entry(ns, transcriptLP)
	if !ok || first.DeviceID != laptopID {
		t.Fatalf("the first turn was not uploaded: %+v", first)
	}
	// The lid closes with the session idle: the release flush, then the lease is given back.
	if _, err := lap.s.FlushSession(ctx, sid, 1); err != nil {
		t.Fatal(err)
	}
	w.storage.SetSessionLease(sid, 1, "", laptopID, "")
	lap.leases.Release(sid)
	first, _ = w.storage.Entry(ns, transcriptLP)
	events := len(w.events.Stored(sid))

	// The lid opens. The next prompt in the same terminal gets epoch 2 through the hook.
	w.storage.SetSessionLease(sid, 2, laptopID, laptopID, "")
	lap.leases.Grant(sid, 2)
	m3 := prompt(t, "u2", lap.space, 3, "test it")
	m4 := reply(t, "a2", "msg_2", lap.space, 4, text("tested"))
	lap.appendTranscript(t, m3, m4)
	lap.run(t)
	e, _ := w.storage.Entry(ns, transcriptLP)
	if e.Version <= first.Version {
		t.Fatalf("the second turn was not uploaded while the lease is held: the stored transcript is still v%d of epoch 1, and %d events were sent",
			e.Version, len(w.events.Stored(sid))-events)
	}
	if got, _ := w.stored(t, transcriptLP); got != lap.logical(t, m1+m2+m3+m4) {
		t.Fatalf("stored transcript = %q", got)
	}
	evs := w.events.Stored(sid)
	if len(evs) <= events || evs[len(evs)-1].Epoch != 2 {
		t.Fatalf("events of the second turn: %d new, the last under epoch %d", len(evs)-events, evs[len(evs)-1].Epoch)
	}
	if r := retracts(t, evs); len(r) != 0 {
		t.Fatalf("retracts = %+v", r)
	}
	// A third turn under the same lease goes up with the next pass.
	lap.appendTranscript(t, prompt(t, "u3", lap.space, 5, "ship it"), reply(t, "a3", "msg_3", lap.space, 6, text("shipped")))
	lap.run(t)
	if e3, _ := w.storage.Entry(ns, transcriptLP); e3.Version <= e.Version {
		t.Fatalf("the third turn was not uploaded: still v%d", e3.Version)
	}
}
