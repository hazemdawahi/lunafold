package agentstate_test

import (
	"context"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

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
