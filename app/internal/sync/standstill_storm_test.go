package sync

import (
	"context"
	"path"
	"slices"
	"testing"
	"time"
)

// TestStormHolds is the storm while commands that keep their files run on all devices, begin and end at any moment, also while the
// program is off, killed or offline. Besides all that a storm asks for, nothing of the sync may touch a project while a command keeps it
// (HELD). LUNAFOLD_SYNC_STORM_FROM, _SEEDS and _STEPS are for this one too.
func TestStormHolds(t *testing.T) { runStorm(t, false, true, false) }

func (d *stormDevice) commandsIn() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.held)
}

func (d *stormDevice) setHeld(folders []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.held = folders
}

// hold ends a command on a random device, or begins one.
func (w *storm) hold() {
	d := w.ds[w.holds.Intn(len(w.ds))]
	if in := d.commandsIn(); len(in) > 0 && w.holds.Intn(2) == 0 {
		i := w.holds.Intn(len(in))
		w.say(d, "a command in %q ends", in[i])
		if d.up() && d.s.WaitsIn(d.ns, in[i]) != "" {
			w.mu.Lock()
			w.counts["changes waited for the end"]++
			w.mu.Unlock()
		}
		d.setHeld(slices.Delete(in, i, i+1))
		return
	}
	if !d.up() {
		return
	}
	folder := []string{"a", "a/b", "c", "c/d", "c/d/e", ""}[w.holds.Intn(6)]
	err := d.run(200*time.Millisecond, func(ctx context.Context) error {
		_, err := d.s.Hold(ctx, d.ns, folder, 0, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if ctx.Err() == nil {
				d.held = append(d.held, folder)
			}
		})
		return err
	})
	w.say(d, "a command in %q: %v", folder, err)
	w.mu.Lock()
	defer w.mu.Unlock()
	if err == nil {
		w.counts["commands began"]++
	} else {
		w.counts["commands were refused"]++
	}
}

// keepsStill notes a change that the sync makes to the entries names of the folder h while a command keeps them.
func (sky *stormSky) keepsStill(h dirHandle, names []string) {
	sky.mu.Lock()
	var with []*stormDevice
	for _, d := range sky.by {
		if len(d.commandsIn()) > 0 {
			with = append(with, d)
		}
	}
	sky.mu.Unlock()
	for _, d := range with {
		held := d.commandsIn()
		for _, dir := range stormDirs {
			if !d.isFolder(h, dir) {
				continue
			}
			for _, n := range names {
				for _, folder := range held {
					if p := path.Join(dir, n); isUnder(p, projectAt(d.root, folder)) {
						d.w.mu.Lock()
						d.w.bad("HELD", "%s changes %s under the command in %q", d.name, p, folder)
						d.w.mu.Unlock()
					}
				}
			}
		}
	}
}
