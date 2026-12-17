package agentstate_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestMaterializeReusesUnchangedChunks: after an append to a multi-chunk transcript the other
// device downloads only the chunks that changed (state.md §15.4 append fast path), also when it
// checks its own local lines for divergence; a mirror that no longer matches its chunks is not
// trusted.
func TestMaterializeReusesUnchangedChunks(t *testing.T) {
	w := newWorld()
	lap := w.device(t, contract.DeviceLaptop, laptopID, "MacBook", "dev/app")
	mac := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.storage.SetSessionLease(sid, 1, laptopID, "", "")
	lap.leases.Grant(sid, 1)
	big := strings.Repeat("x", 64<<10)
	var lines []string
	for i := range 72 { // ≈ 4.6 MiB logical: a full first chunk and a partial second one
		lines = append(lines, prompt(t, fmt.Sprintf("u%d", i), lap.space, i, big))
	}
	lap.writeTranscript(t, lines...)
	lap.run(t)
	lp := "sessions/" + sid + "/transcript.jsonl"
	e1, ok := w.storage.Entry(ns, lp)
	if !ok || len(e1.Chunks) != 2 || e1.Chunks[0].Size != contract.WorkerChunkBytes {
		t.Fatalf("stored chunks = %+v", e1.Chunks)
	}
	mac.run(t)
	if got := mac.blobs.take(); !slices.Contains(got, e1.Chunks[0].SHA256) {
		t.Fatalf("first materialization read %v", got)
	}
	onMac := func(lines ...string) string {
		return strings.ReplaceAll(strings.Join(lines, ""), lap.space, mac.space)
	}

	// an append: only the changed last chunk is read
	lines = append(lines, reply(t, "a1", "msg_1", lap.space, 100, text("ok")))
	lap.appendTranscript(t, lines[len(lines)-1])
	lap.run(t)
	e2, _ := w.storage.Entry(ns, lp)
	if e2.Chunks[0] != e1.Chunks[0] || e2.Chunks[1] == e1.Chunks[1] {
		t.Fatalf("chunks after the append = %+v", e2.Chunks)
	}
	mac.run(t)
	if got := mac.blobs.take(); !slices.Equal(got, []string{e2.Chunks[1].SHA256}) {
		t.Fatalf("second materialization read %v, want only the changed chunk", got)
	}
	if mac.readTranscript(t) != onMac(lines...) {
		t.Fatal("materialized transcript differs after the append")
	}

	// a mirror changed behind the syncer's back (same size) is read from the store instead
	mirror := filepath.Join(mac.state, "agentstate", "mirror", sid+".jsonl")
	f, err := os.OpenFile(mirror, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt([]byte("#"), 10); err != nil {
		t.Fatal(err)
	}
	f.Close()
	lines = append(lines, reply(t, "a2", "msg_2", lap.space, 101, text("again")))
	lap.appendTranscript(t, lines[len(lines)-1])
	lap.run(t)
	mac.run(t)
	e3, _ := w.storage.Entry(ns, lp)
	if got := mac.blobs.take(); !slices.Contains(got, e3.Chunks[0].SHA256) {
		t.Fatalf("read with a damaged mirror = %v", got)
	}
	if mac.readTranscript(t) != onMac(lines...) {
		t.Fatal("materialized transcript differs after a damaged mirror")
	}

	// a local line on the device without the lease is compared chunk-wise, branched and replaced
	stale := reply(t, "m1", "msg_m", mac.space, 200, text("stale"))
	mac.appendTranscript(t, stale)
	lines = append(lines, reply(t, "a3", "msg_3", lap.space, 201, text("a longer reply from the lease holder")))
	lap.appendTranscript(t, lines[len(lines)-1])
	lap.run(t)
	mac.run(t)
	e4, _ := w.storage.Entry(ns, lp)
	for _, h := range mac.blobs.take() {
		if h != e4.Chunks[1].SHA256 {
			t.Fatalf("read %s, want only the changed chunk %s", h, e4.Chunks[1].SHA256)
		}
	}
	branched := w.storedUnder(t, "conflicts/sessions/"+sid+"/")
	if len(branched) != 1 {
		t.Fatalf("conflict branch = %v", branched)
	}
	if got, _ := w.stored(t, branched[0]); !strings.HasSuffix(got, mac.logical(t, stale)) {
		t.Fatal("the conflict branch lacks the local line")
	}
	if mac.readTranscript(t) != onMac(lines...) {
		t.Fatal("materialized transcript differs after the branch")
	}
}
