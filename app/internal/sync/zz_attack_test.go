package sync

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// What a computer says of a project in which a server wrote names that it cannot hold, and a file that waits for a yes.
func TestZNamesThatThisDiskCannotHold(t *testing.T) {
	c := newCluster(t)
	box := c.device("gpu-box", contract.DeviceMachine)
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk())
	pc.write("p/train.py", "print()")
	pc.flush()
	box.apply()
	box.write("p/log/2026-12-31T15:54.txt", "epoch 1")
	box.write("p/aux.pt", "model")
	box.write("p/ok.txt", "ok")
	box.write("p/.vscode/tasks.json", "{}")
	seq := box.flush()
	pc.apply()
	got, holds := pc.s.AppliedIn(testNS, "p")
	p, rule := pc.s.RefusedIn(testNS, "p")
	t.Logf("ATTACK names: endSeq %d, applied %d (holds %q), refused %q %q, in use %v; not here: %q", seq, got, holds, p, rule, pc.s.InUseIn(testNS, "p"), pc.notHere("p"))
	t.Logf("ATTACK names: log here %v, aux.pt here %v, ok.txt here %v, tasks.json here %v", pc.exists("p/log/2026-12-31T15:54.txt"), pc.exists("p/aux.pt"), pc.exists("p/ok.txt"), pc.exists("p/.vscode/tasks.json"))
}

func (d *device) saysOfAFlush(t *testing.T, what, folder string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	seq, err := d.s.Flush(contract.WithFlushFolder(ctx, folder), testNS)
	files, whole := d.s.Unsent(testNS)
	t.Logf("ATTACK %s: flush of %q: seq %d, err %v; whole %v", what, folder, seq, err, whole)
	for _, f := range files {
		t.Logf("ATTACK %s:    %s %d bytes, held %v, why %q", what, f.Path, f.Bytes, f.Held, f.Why)
	}
}

// What the end of a command on a server hears when the hub has no room, by the size and the place of the file, and on a used-up day.
func TestZNoRoomOnAServer(t *testing.T) {
	for name, fn := range map[string]func(t *testing.T, d *device, h *fullHub){
		"small file": func(t *testing.T, d *device, h *fullHub) {
			h.change(func() { h.budget = h.used + 100_000; h.tell() })
			d.write("p1/model.bin", text("m", gb))
			d.write("p1/note.txt", "small")
		},
		"small files, full to the brim": func(t *testing.T, d *device, h *fullHub) {
			h.change(func() { h.budget = h.used; h.tell() })
			d.write("p1/model.bin", text("m", 40_000))
			d.write("p1/note.txt", "small")
		},
		"new repository inside": func(t *testing.T, d *device, h *fullHub) {
			h.change(func() { h.budget = h.used + 100_000; h.tell() })
			d.project("p2", gb, 0)
			d.write("p1/note.txt", "small")
		},
		"used-up day": func(t *testing.T, d *device, h *fullHub) {
			h.change(func() { h.dayNow, h.resetAt = true, h.clk.Now().Add(5*time.Hour) })
			d.write("p1/model.bin", text("m", gb))
			d.write("p1/note.txt", "small")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCluster(t)
			clk := fakes.NewClock(time.Now())
			h := c.full(6*gb, gb/2, clk)
			h.tell()
			d := c.device("gpu-box", contract.DeviceMachine, withClock(clk), withBefore(aProject))
			d.flush()
			fn(t, d, h)
			d.saysOfAFlush(t, name+" 1", "p1")
			for range 20 {
				clk.Advance(10 * time.Second)
				time.Sleep(20 * time.Millisecond)
			}
			d.saysOfAFlush(t, name+" 2", "p1")
			if _, err := os.Stat(d.abs("p2")); err == nil {
				d.saysOfAFlush(t, name+" 3", "p2")
			}
		})
	}
}

// The advice of a refused start: a line in .lunafoldignore for a file whose older version the hub and the server have.
func TestZLineForAFileThatTheHubHas(t *testing.T) {
	c := newCluster(t)
	clk := fakes.NewClock(time.Now())
	h := c.full(6*gb, gb/2, clk)
	h.tell()
	pc := c.device("Mac", contract.DeviceLaptop, withClock(clk))
	box := c.device("gpu-box", contract.DeviceMachine, withClock(clk))
	pc.write("p/train.py", "print()")
	pc.write("p/data.bin", text("old", 5_000))
	pc.flush()
	box.apply()
	h.change(func() { h.budget = h.used + 10_000; h.tell() })
	pc.write("p/data.bin", text("new", gb))
	pc.saysOfAFlush(t, "line 1", "p")
	pc.write("p/.lunafoldignore", "data.bin\n")
	pc.saysOfAFlush(t, "line 2", "p")
	box.apply()
	pc.apply()
	e, ok := c.entry("p/data.bin")
	there, has := box.read("p/data.bin")
	here, still := pc.read("p/data.bin")
	t.Logf("ATTACK line: hub has it %v (%d bytes); server has it %v (%d bytes, begins %.12q); Mac has it %v (%d bytes, begins %.12q)", ok, e.Size, has, len(there), there, still, len(here), here)
	t.Logf("ATTACK line: at home %+v; not here on the server %q", pc.s.AtHome(testNS, "p"), box.notHere("p"))
}
