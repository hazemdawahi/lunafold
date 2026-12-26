package agentstate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// The config class with several laptops (state.md §13.7, D-390 to D-397). The tests run side by side: nearly all of their
// time is the wait for the disk, which a pass flushes its state to.

const (
	laptop2ID = "dev_laptop2"
	laptop3ID = "dev_laptop3"
	debounce  = contract.FileSyncDebounceMs * time.Millisecond
	goneWait  = contract.ConfigDeleteWaitMs * time.Millisecond
)

// hubLog is a device's storage client that keeps the commits it sends and counts its requests to the hub's Durable
// Object and the rows of its blobs, as router/test/files.test.ts measures them.
type hubLog struct {
	contract.Storage
	mu                 sync.Mutex
	requests, blobRows int
	met                []string // the stored blobs it asked about: a row for each, the first time in days (state.md §2.2)
	commits            []contract.CommitRequest
	// onCommit runs before every commit; an error refuses it.
	onCommit func(req contract.CommitRequest) error
	// committed runs after every commit that the hub took.
	committed func()
}

func (h *hubLog) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	h.requests++
	return h.Storage.Index(ctx, ns, o)
}

func (h *hubLog) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	h.requests++
	return h.Storage.Changes(ctx, ns, since, o)
}

func (h *hubLog) MissingBlobs(ctx context.Context, hashes []string) ([]string, error) {
	missing, err := h.Storage.MissingBlobs(ctx, hashes)
	h.requests++
	if len(missing) < len(hashes) {
		h.requests++ // the Worker reports the blobs that are there
	}
	for _, sha := range hashes {
		if err == nil && !slices.Contains(missing, sha) {
			h.met = append(h.met, sha)
		}
	}
	return missing, err
}

func (h *hubLog) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	batches := (len(blobs) + contract.BlobBatchMaxCount - 1) / contract.BlobBatchMaxCount // small files only
	h.requests, h.blobRows = h.requests+2*batches, h.blobRows+batches
	return h.Storage.PutBlobs(ctx, blobs)
}

func (h *hubLog) BatchGet(ctx context.Context, hashes []string, fn func(sha string, data []byte) error) ([]string, error) {
	h.mu.Lock() // the groups of a setup that comes are read side by side
	h.requests++
	h.mu.Unlock()
	return fakes.NewBatchStorage(h.Storage.(*fakes.Storage)).BatchGet(ctx, hashes, fn)
}

func (h *hubLog) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	h.requests++
	h.commits = append(h.commits, req)
	if h.onCommit != nil {
		if err := h.onCommit(req); err != nil {
			return contract.CommitResult{}, err
		}
	}
	res, err := h.Storage.Commit(ctx, ns, req)
	if err == nil && h.committed != nil {
		h.committed()
	}
	return res, err
}

// take returns the changes of the commits sent since the last take.
func (h *hubLog) take() []contract.Change {
	var out []contract.Change
	for _, c := range h.commits {
		out = append(out, c.Changes...)
	}
	h.commits = nil
	return out
}

// toolsAdapter is the Claude adapter with a list of npm tools, stamped with the time it was made: at every pass, where
// the real one makes it anew at a restart.
type toolsAdapter struct {
	*claude.Adapter
	tools *string
	clock *fakes.Clock
}

func (a toolsAdapter) Generate(_ context.Context, lp string) ([]byte, bool, error) {
	return fmt.Appendf(nil, `{"generatedAt":%d,"npmGlobals":[%s]}`, a.clock.Now().UnixMilli(), *a.tools), lp == claude.ManifestPath, nil
}

// computer is a laptop with a Claude folder and a tool list, what it asks of the hub, and its log at info and above.
type computer struct {
	*device
	hub   *hubLog
	tools string
	log   bytes.Buffer
}

func (w *world) computer(t *testing.T, id, name string, files map[string]string) *computer {
	t.Helper()
	c := &computer{hub: &hubLog{Storage: w.storage.As(id, name)}, tools: `{"name":"typescript","version":"5.6.3"}`}
	c.device = w.device(t, contract.DeviceLaptop, id, name, "dev/app", func(deps *contract.AgentDeps) {
		deps.Storage, deps.Adapter = c.hub, toolsAdapter{deps.Adapter.(*claude.Adapter), &c.tools, w.clock}
		deps.Logger = slog.New(slog.NewTextHandler(&c.log, nil))
	})
	c.writeConfig(t, files)
	return c
}

// reinstall gives the computer a new state and a new id at the hub, as after an uninstall with --purge.
func (c *computer) reinstall(t *testing.T, id string) {
	t.Helper()
	if err := os.RemoveAll(c.state); err != nil {
		t.Fatal(err)
	}
	c.hub.Storage = c.w.storage.As(id, c.name)
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: id, DeviceName: c.name, Kind: contract.DeviceLaptop})
	c.deps.Router = router
	c.restart(t)
}

func (d *device) remove(t *testing.T, rel string) {
	t.Helper()
	later(t)
	if err := os.RemoveAll(filepath.Join(d.cfg, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// touch gives a file another modification time and the content it has.
func (d *device) touch(t *testing.T, rel string) {
	t.Helper()
	at := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(d.cfg, filepath.FromSlash(rel)), at, at); err != nil {
		t.Fatal(err)
	}
}

// passes runs n background passes of every device, step apart.
func (w *world) passes(t *testing.T, n int, step time.Duration, devices ...*device) {
	t.Helper()
	for range n {
		w.clock.Advance(step)
		for _, dev := range devices {
			dev.run(t)
		}
	}
}

// round is two passes of every device: one to send, one to see what the others sent.
func (w *world) round(t *testing.T, devices ...*device) {
	t.Helper()
	w.passes(t, 2, debounce, devices...)
}

// settle is a round, and one more when a file that was gone in the first has been gone for configDeleteWaitMs.
func (w *world) settle(t *testing.T, devices ...*device) {
	t.Helper()
	w.round(t, devices...)
	w.passes(t, 2, goneWait, devices...)
}

// checkStored compares the stored config files, by path below config/, with want (a missing one is "").
func (w *world) checkStored(t *testing.T, want map[string]string) {
	t.Helper()
	for rel, content := range want {
		if got, _ := w.stored(t, "config/"+rel); got != content {
			t.Errorf("stored config/%s = %q, want %q", rel, got, content)
		}
	}
}

// quiet fails when a day of passes commits anything: five in a row, then one every two hours (a loop commits at every
// pass).
func (w *world) quiet(t *testing.T, devices ...*device) {
	t.Helper()
	head := w.storage.Head(ns)
	w.passes(t, 5, debounce, devices...)
	w.passes(t, 12, 2*time.Hour, devices...)
	if n := w.storage.Head(ns) - head; n != 0 {
		t.Errorf("%d commits in an idle day, want none", n)
	}
}

// model is a settings.json as the sanitizer writes it.
func model(name string) string { return "{\n  \"model\": \"" + name + "\"\n}\n" }

func TestTwoComputersStopCommitting(t *testing.T) {
	t.Parallel()
	first := map[string]string{"CLAUDE.md": "be brief\n", "settings.json": model("opus"), "skills/pdf/SKILL.md": "# pdf\n"}
	for name, c := range map[string]struct{ second, stored map[string]string }{
		"equal setups": {first, map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n"}},
		"different setups": {map[string]string{"CLAUDE.md": "be kind\n", "settings.json": model("sonnet"), "skills/web/SKILL.md": "# web\n"},
			map[string]string{"CLAUDE.md": "be brief\n", "settings.json": model("opus"), "skills/pdf/SKILL.md": "# pdf\n", "skills/web/SKILL.md": "# web\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			mac := w.computer(t, laptopID, "MacBook", first)
			pc := w.computer(t, laptop2ID, "PC", c.second)
			w.round(t, mac.device, pc.device)
			w.quiet(t, mac.device, pc.device)
			w.checkStored(t, c.stored)
			pc.checkConfig(t, c.second)
			for _, ch := range slices.Concat(mac.hub.take(), pc.hub.take()) {
				if ch.Base.Any {
					t.Fatalf("%s was committed with base any", ch.Path)
				}
			}
		})
	}
}

func TestAnEditIsCommittedOnceWithItsVersion(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n"})
	pc := w.computer(t, laptop2ID, "PC", map[string]string{"CLAUDE.md": "be kind\n", "skills/pdf/SKILL.md": "# pdf\n"})
	w.round(t, mac.device, pc.device)
	edit := func(c *computer, rel, content string) {
		t.Helper()
		before, _ := w.storage.Entry(ns, "config/"+rel)
		mac.hub.take()
		pc.hub.take()
		writeFile(t, filepath.Join(c.cfg, filepath.FromSlash(rel)), content)
		w.round(t, mac.device, pc.device)
		sent := slices.Concat(mac.hub.take(), pc.hub.take())
		if len(sent) != 1 || sent[0].Base.Version == nil || *sent[0].Base.Version != before.Version {
			t.Fatalf("%s edited %s: sent %+v, want one put over version %d", c.name, rel, sent, before.Version)
		}
		w.checkStored(t, map[string]string{rel: content})
	}
	edit(mac, "CLAUDE.md", "be brief, please\n")
	edit(pc, "skills/pdf/SKILL.md", "# pdf, better\n") // the file of both: whoever edits it sends it
	edit(pc, "skills/pdf/SKILL.md", "# pdf, best\n")

	// the same content with another time is no change, in a file and in a tool list
	mac.touch(t, "CLAUDE.md")
	pc.touch(t, "CLAUDE.md")
	mac.restart(t)
	w.quiet(t, mac.device, pc.device)
	pc.tools = `{"name":"eslint","version":"9.0.0"}`
	w.round(t, mac.device, pc.device)
	if sent := slices.Concat(mac.hub.take(), pc.hub.take()); len(sent) != 1 || sent[0].Path != claude.ManifestPath {
		t.Fatalf("a new tool: sent %+v, want the tool list once", sent)
	}
	w.quiet(t, mac.device, pc.device)
}

func TestTheSameFileEditedOnBothComputers(t *testing.T) {
	t.Parallel()
	w := newWorld()
	base := map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n"}
	mac, pc := w.computer(t, laptopID, "MacBook", base), w.computer(t, laptop2ID, "PC", base)
	w.round(t, mac.device, pc.device)

	// Both edit it at the same time: the PC reads the feed just before the Mac commits, so the hub refuses it.
	writeFile(t, filepath.Join(mac.cfg, "CLAUDE.md"), "the Mac's line\n")
	pc.writeConfig(t, map[string]string{"CLAUDE.md": "the PC's line\n", "skills/web/SKILL.md": "# web\n"})
	pc.hub.onCommit = func(contract.CommitRequest) error {
		pc.hub.onCommit = nil
		mac.run(t)
		return nil
	}
	w.clock.Advance(debounce)
	pc.hub.take()
	pc.run(t)
	w.checkStored(t, map[string]string{"CLAUDE.md": "the Mac's line\n", "skills/web/SKILL.md": "# web\n"})
	pc.checkConfig(t, map[string]string{"CLAUDE.md": "the PC's line\n"})
	if n := len(pc.hub.commits); n != 2 {
		t.Errorf("%d commits, want the refused one and one with the rest", n)
	}
	w.quiet(t, mac.device, pc.device)
	for _, want := range []string{"refused a commit of the setup", "code=conflict", "setup files stay on this laptop", "count=1"} {
		if strings.Count(pc.log.String(), want) != 1 {
			t.Errorf("the log does not say %q once:\n%s", want, pc.log.String())
		}
	}
	if strings.Contains(pc.log.String(), "CLAUDE.md") {
		t.Errorf("the log names a file above debug (machine.md §1.8):\n%s", pc.log.String())
	}

	// The PC goes on editing its copy: it stays there, and the hub is not asked.
	pc.hub.take()
	writeFile(t, filepath.Join(pc.cfg, "CLAUDE.md"), "the PC's line\nand another\n")
	w.round(t, mac.device, pc.device)
	if sent := pc.hub.take(); len(sent) != 0 {
		t.Errorf("sent %+v over the Mac's version", sent)
	}
	w.checkStored(t, map[string]string{"CLAUDE.md": "the Mac's line\n"})

	// The PC takes over the Mac's text by hand: from now on it is the file of both.
	writeFile(t, filepath.Join(pc.cfg, "CLAUDE.md"), "the Mac's line\n")
	w.round(t, mac.device, pc.device)
	writeFile(t, filepath.Join(pc.cfg, "CLAUDE.md"), "the Mac's line\nthe PC's line\n")
	w.round(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"CLAUDE.md": "the Mac's line\nthe PC's line\n"})
	mac.checkConfig(t, map[string]string{"CLAUDE.md": "the Mac's line\n"})

	// The Mac deletes the file, which is not its version any more: it stays stored.
	mac.remove(t, "CLAUDE.md")
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"CLAUDE.md": "the Mac's line\nthe PC's line\n"})
	w.quiet(t, mac.device, pc.device)
}

// An edit that loses against another computer's delete of the same file goes up as a new file: nothing is stored there.
func TestAnEditThatRacesADelete(t *testing.T) {
	t.Parallel()
	w := newWorld()
	base := map[string]string{"CLAUDE.md": "be brief\n", "commands/ship.md": "ship it\n"}
	mac, pc := w.computer(t, laptopID, "MacBook", base), w.computer(t, laptop2ID, "PC", base)
	w.round(t, mac.device, pc.device)
	mac.remove(t, "commands/ship.md")
	w.round(t, mac.device, pc.device)
	pc.writeConfig(t, map[string]string{"commands/ship.md": "ship it, after the tests\n"})
	pc.hub.onCommit = func(contract.CommitRequest) error {
		pc.hub.onCommit = nil
		mac.run(t)
		return nil
	}
	w.clock.Advance(goneWait)
	pc.run(t)
	w.checkStored(t, map[string]string{"commands/ship.md": ""})
	w.round(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"commands/ship.md": "ship it, after the tests\n"})
	w.quiet(t, mac.device, pc.device)
}

func TestADeletedFileIsDeletedAtTheHub(t *testing.T) {
	t.Parallel()
	w := newWorld()
	base := map[string]string{"CLAUDE.md": "be brief\n", "commands/ship.md": "ship it\n", "skills/PDF/SKILL.md": "# pdf\n", "skills/PDF/run.sh": "echo\n"}
	mac, pc := w.computer(t, laptopID, "MacBook", base), w.computer(t, laptop2ID, "PC", base)
	mac.writeConfig(t, map[string]string{"commands/draft.md": "the Mac's\n", "commands/note.md": "the Mac's\n"})
	pc.writeConfig(t, map[string]string{"commands/draft.md": "the PC's\n", "commands/note.md": "the PC's\n"})
	w.round(t, mac.device, pc.device)

	pc.remove(t, "commands/ship.md") // the Mac sent it, the PC had the same file
	before, _ := w.storage.Entry(ns, "config/commands/ship.md")
	pc.hub.take()
	w.round(t, mac.device, pc.device)
	if sent := pc.hub.take(); len(sent) != 0 {
		t.Fatalf("sent %+v for a file that has just gone", sent)
	}
	w.passes(t, 1, goneWait, mac.device, pc.device)
	if sent := pc.hub.take(); len(sent) != 1 || sent[0].Op != contract.OpDelete || sent[0].Base.Version == nil || *sent[0].Base.Version != before.Version {
		t.Fatalf("sent %+v, want one delete of version %d", sent, before.Version)
	}
	mac.touch(t, "commands/ship.md") // no computer receives the setup: the Mac has the file, and does not send it again
	w.round(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"commands/ship.md": ""})
	mac.checkConfig(t, map[string]string{"commands/ship.md": "ship it\n"})

	// a folder that only changes the case of its name is not there twice
	if err := os.Rename(filepath.Join(mac.cfg, "skills", "PDF"), filepath.Join(mac.cfg, "skills", "pdf")); err != nil {
		t.Fatal(err)
	}
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"skills/PDF/SKILL.md": "", "skills/PDF/run.sh": "", "skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/run.sh": "echo\n"})

	// The Mac deletes its own note, the stored one: the PC's is taken now.
	mac.remove(t, "commands/note.md")
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"commands/note.md": "the PC's\n"})

	// The same file comes back with a folder that was wiped here: it is new now.
	pc.remove(t, "")
	w.round(t, mac.device, pc.device)
	mac.remove(t, "CLAUDE.md")
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"CLAUDE.md": ""})
	pc.writeConfig(t, map[string]string{"CLAUDE.md": "be brief\n", "commands/draft.md": "the PC's\n"})
	w.round(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n"})

	// The PC's own draft was never stored: deleting it leaves the Mac's.
	pc.remove(t, "commands/draft.md")
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"commands/draft.md": "the Mac's\n"})
	w.quiet(t, mac.device, pc.device)
}

// editState changes the saved state of a computer whose daemon is stopped, and starts it.
func (d *device) editState(t *testing.T, edit func(st map[string]any)) {
	t.Helper()
	p := filepath.Join(d.state, "agentstate", "state.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // times in nanoseconds
	if err := dec.Decode(&st); err != nil {
		t.Fatal(err)
	}
	edit(st)
	if raw, err = json.Marshal(st); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p, string(raw))
	d.restart(t)
}

// A computer deletes only what it had itself, in the folder it had it in.
func TestAComputerWithoutTheSetupDeletesNothing(t *testing.T) {
	t.Parallel()
	files := skillFiles(5)
	files["settings.json"] = model("opus")
	fresh := map[string]string{"settings.json": model("sonnet"), "plugins/known_marketplaces.json": "{}"} // what a first start of Claude writes
	wipe := func(t *testing.T, c *computer) {                                                             // a new folder, into which only CLAUDE.md is moved back
		t.Helper()
		old, md := c.cfg+".old", "CLAUDE.md"
		if err := errors.Join(os.Rename(c.cfg, old), os.Mkdir(c.cfg, 0o700), os.Rename(filepath.Join(old, md), filepath.Join(c.cfg, md))); err != nil {
			t.Fatal(err)
		}
	}
	empty := func(t *testing.T, c *computer) {
		t.Helper()
		for rel := range files {
			c.remove(t, strings.Split(rel, "/")[0])
		}
	}
	for name, lose := range map[string]func(t *testing.T, w *world, mac *computer) *computer{
		"a new computer": func(t *testing.T, w *world, _ *computer) *computer {
			return w.computer(t, laptop2ID, "New Mac", nil)
		},
		"a reinstalled computer": func(t *testing.T, _ *world, mac *computer) *computer {
			wipe(t, mac)
			mac.reinstall(t, laptop2ID)
			return mac
		},
		"a computer that lost its state": func(t *testing.T, _ *world, mac *computer) *computer {
			wipe(t, mac)
			if err := os.WriteFile(filepath.Join(mac.state, "agentstate", "state.json"), []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
			mac.restart(t)
			return mac
		},
		"the folder is gone": func(t *testing.T, _ *world, mac *computer) *computer {
			mac.remove(t, "")
			return mac
		},
		"the folder holds nothing of the setup": func(t *testing.T, _ *world, mac *computer) *computer {
			empty(t, mac)
			mac.writeConfig(t, map[string]string{"todos/list.json": "[]"})
			return mac
		},
		"everything in the folder is removed, and Claude writes its settings before the next pass": func(t *testing.T, _ *world, mac *computer) *computer {
			empty(t, mac)
			mac.writeConfig(t, fresh)
			return mac
		},
		"the folder is replaced while the daemon is stopped for the update to this version": func(t *testing.T, _ *world, mac *computer) *computer {
			wipe(t, mac)
			mac.writeConfig(t, fresh)
			mac.editState(t, func(st map[string]any) { delete(st, "configDir") })
			return mac
		},
		"the folder is another one, filled again before the next pass": func(t *testing.T, _ *world, mac *computer) *computer {
			wipe(t, mac)
			mac.writeConfig(t, fresh)
			return mac
		},
		"the folder cannot be read": func(t *testing.T, _ *world, mac *computer) *computer {
			unreadable(t, mac.cfg)
			return mac
		},
		"a folder in it cannot be read": func(t *testing.T, _ *world, mac *computer) *computer {
			unreadable(t, filepath.Join(mac.cfg, "skills"))
			return mac
		},
		"a folder in it moves behind a link": func(t *testing.T, _ *world, mac *computer) *computer {
			skills, moved := filepath.Join(mac.cfg, "skills"), filepath.Join(mac.home, "dotfiles")
			must(t, os.Rename(skills, moved))
			agentstate.MakeSymlink(t, moved, skills)
			return mac
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			mac := w.computer(t, laptopID, "MacBook", files)
			writeFile(t, filepath.Join(mac.home, ".claude.json"), `{"mcpServers":{"github":{"command":"npx"}}}`) // not in the folder
			w.round(t, mac.device)
			server := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
			server.run(t)
			c := lose(t, w, mac)
			c.hub.take()
			for range 3 {
				w.clock.Advance(goneWait)
				_ = c.s.RunOnce(context.Background()) // a folder that cannot be read is an error of the pass
				server.run(t)
			}
			_ = os.Chmod(c.cfg, 0o700)
			c.writeConfig(t, fresh)
			w.settle(t, c.device, server)
			for _, ch := range c.hub.take() {
				if ch.Op == contract.OpDelete {
					t.Fatalf("deleted %s", ch.Path)
				}
			}
			if ws := c.s.Warnings(); len(ws) != 0 {
				t.Errorf("warnings %+v: they would name another file at every pass", ws)
			}
			for rel, want := range files {
				if rel == "settings.json" {
					continue // the server merges it; a computer that wrote it itself may replace it
				}
				if got, _ := w.stored(t, "config/"+rel); got != want {
					t.Fatalf("stored config/%s = %q, want %q", rel, got, want)
				}
				server.checkConfig(t, map[string]string{rel: want})
			}
		})
	}
}

// unreadable takes every right from a folder until the test ends.
func unreadable(t *testing.T, dir string) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

// A new computer's own files never replace what is stored: the stored setup may be the only copy left. The one that
// takes a hub over gets the device id of the computer before it (auth.md §6).
func TestANewComputerReplacesNothing(t *testing.T) {
	t.Parallel()
	for name, id := range map[string]string{"another device": laptop2ID, "the old computer's id": laptopID} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			stored := map[string]string{"CLAUDE.md": "be brief\n", "settings.json": model("opus")}
			w.computer(t, laptopID, "MacBook", stored).run(t)
			pc := w.computer(t, id, "PC", map[string]string{"CLAUDE.md": "be kind\n", "settings.json": model("sonnet"), "agents/tester.md": "test it\n"})
			w.round(t, pc.device)
			pc.writeConfig(t, map[string]string{"settings.json": model("haiku")}) // Claude writes its settings again
			w.round(t, pc.device)
			stored["agents/tester.md"] = "test it\n" // only the PC has it
			w.checkStored(t, stored)
			pc.checkConfig(t, map[string]string{"CLAUDE.md": "be kind\n", "settings.json": model("haiku")})

			// The Mac's own file goes: the PC's is taken now.
			e, _ := w.storage.Entry(ns, "config/CLAUDE.md")
			commitShared(t, w, laptopID, "MacBook", []contract.Change{contract.Delete("config/CLAUDE.md", contract.BaseVersion(e.Version), false)})
			w.round(t, pc.device)
			w.checkStored(t, map[string]string{"CLAUDE.md": "be kind\n"})
			w.quiet(t, pc.device)
		})
	}
}

// A removal of the whole folder takes the skills first, is then busy with Claude's other files for a while, and takes
// CLAUDE.md last. Nothing is deleted meanwhile, nor after it. In a folder that stays, the same are deletes.
func TestAFolderBeingRemovedDeletesNothing(t *testing.T) {
	t.Parallel()
	for name, stays := range map[string]bool{"the folder goes": false, "the folder stays": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			mac := w.computer(t, laptopID, "MacBook", skillFiles(20))
			w.round(t, mac.device)
			skills, away := filepath.Join(mac.cfg, "skills"), filepath.Join(mac.home, "away")
			for _, mv := range [][2]string{{skills, away}, {away, skills}} { // that they were gone before does not count
				if err := os.Rename(mv[0], mv[1]); err != nil {
					t.Fatal(err)
				}
				w.passes(t, 1, goneWait-time.Second, mac.device)
			}
			mac.hub.take()
			mac.remove(t, "skills")
			w.passes(t, 5, goneWait/5-time.Second, mac.device)
			if sent := mac.hub.take(); len(sent) != 0 {
				t.Fatalf("%d changes sent while the folder may be on its way out", len(sent))
			}
			want := 20
			if !stays {
				mac.remove(t, "")
				want = 0
			}
			w.settle(t, mac.device)
			if n := len(mac.hub.take()); n != want {
				t.Fatalf("%d deletes sent, want %d", n, want)
			}
			if exists(mac.cfg) != stays {
				t.Error("a pass made the folder again")
			}
			w.quiet(t, mac.device)
		})
	}
}

// What the hub refuses holds nothing else back and is not sent again.
func TestARefusedChangeIsNotSentAgain(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n"})
	writeFile(t, filepath.Join(mac.home, "skills", "pdf", "SKILL.md"), "# linked\n")
	if err := os.MkdirAll(filepath.Join(mac.cfg, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	agentstate.MakeSymlink(t, "../../skills/pdf", filepath.Join(mac.cfg, "skills", "pdf"))
	mac.run(t)
	// the PC has the skill as a folder, where the Mac's link is stored, and one name that no path may have
	files := skillFiles(20)
	delete(files, "CLAUDE.md")
	pc := w.computer(t, laptop2ID, "PC", files)
	refused := map[string]string{"skills/pdf/SKILL.md": "# a folder\n"}
	if runtime.GOOS != "windows" { // there it is a file in a folder
		refused[`skills/s001/a\b.md`] = "no\n"
	}
	pc.writeConfig(t, refused)
	w.round(t, mac.device, pc.device)
	w.checkStored(t, files)
	if _, ok := w.stored(t, "config/skills/pdf/SKILL.md"); ok {
		t.Error("a file is stored below a link")
	}
	pc.hub.take()
	for name := range refused {
		pc.touch(t, name)
	}
	w.quiet(t, mac.device, pc.device)
	if n := len(pc.hub.commits); n != 0 {
		t.Errorf("%d commits after the refusal", n)
	}
	// the link goes: the folder's file is sent
	mac.remove(t, "skills/pdf")
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"skills/pdf/SKILL.md": "# a folder\n"})
}

// Settings that are not JSON for a moment, because a program is writing them, cost nothing: their redactions stay listed.
func TestSettingsCutOffForAMomentCostNothing(t *testing.T) {
	t.Parallel()
	w := newWorld()
	const settings = `{"model":"opus","env":{"GITHUB_TOKEN":"ghp_x"}}`
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "settings.json": settings})
	w.round(t, mac.device)
	mac.hub.take()
	mac.writeConfig(t, map[string]string{"settings.json": settings[:20]})
	w.clock.Advance(debounce)
	if err := mac.s.RunOnce(context.Background()); err == nil {
		t.Fatal("cut off settings were accepted")
	}
	mac.writeConfig(t, map[string]string{"settings.json": settings})
	w.round(t, mac.device)
	if sent := mac.hub.take(); len(sent) != 0 {
		t.Errorf("sent %+v for settings that are as they were", sent)
	}
}

// A commit that fails as a whole is tried again with growing waits, not at every pass.
func TestAFailingCommitWaits(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n"})
	full := contract.NewError(contract.CodeInsufficientStorage, "the router's database is full")
	mac.hub.onCommit = func(contract.CommitRequest) error { return full }
	for range 120 { // an hour, a pass every 30 s
		w.clock.Advance(30 * time.Second)
		if err := mac.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeInsufficientStorage) {
			t.Fatalf("RunOnce = %v, want the failure", err)
		}
	}
	if n := len(mac.hub.commits); n < 5 || n > 12 {
		t.Errorf("%d commits in an hour of a full database", n)
	}
	mac.hub.onCommit = nil
	w.clock.Advance(contract.FullRescanIntervalS * time.Second) // the longest wait
	mac.run(t)
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n"})

	// Without a network nothing reaches the hub, so nothing has to wait after it.
	mac.writeConfig(t, map[string]string{"CLAUDE.md": "written on a plane\n"})
	mac.hub.onCommit = func(contract.CommitRequest) error {
		return contract.NewError(contract.CodeUnavailable, "no route to host")
	}
	for range 100 {
		w.clock.Advance(debounce)
		_ = mac.s.RunOnce(context.Background())
	}
	mac.hub.onCommit = nil
	w.clock.Advance(debounce)
	mac.run(t)
	w.checkStored(t, map[string]string{"CLAUDE.md": "written on a plane\n"})
}

// A skill that writes a file at every pass costs configCommitsPerHourMax passes an hour, and an edit beside it waits a
// few minutes at most.
func TestABusyFileIsSentNowAndThen(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n"})
	w.round(t, mac.device)
	busy := func(d time.Duration) {
		for range d / (15 * debounce) {
			mac.writeConfig(t, map[string]string{"skills/log/log.txt": w.clock.Now().String()})
			w.passes(t, 1, 15*debounce, mac.device)
		}
	}
	mac.hub.take()
	busy(time.Hour)
	if n, most := len(mac.hub.take()), 2*contract.ConfigCommitsPerHourMax+1; n < most/2 || n > most {
		t.Errorf("%d commits in an hour after a quiet one, want at most %d", n, most)
	}
	mac.writeConfig(t, map[string]string{"CLAUDE.md": "be brief, please\n"})
	busy(time.Hour / contract.ConfigCommitsPerHourMax)
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief, please\n"})
	w.passes(t, 1, time.Hour, mac.device)
	w.quiet(t, mac.device)
}

// Nothing is sent before the computer knows what is stored and which device it is.
func TestNothingIsSentBeforeTheHubIsKnown(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n"})
	router := fakes.NewRouter() // no welcome yet
	mac.deps.Router = router
	mac.restart(t)
	mac.hub.Storage.(*fakes.Storage).FailNext("Index", contract.NewError(contract.CodeUnavailable, "offline"))
	for range 3 {
		w.clock.Advance(debounce)
		_ = mac.s.RunOnce(context.Background()) // the first index read fails
	}
	if n := len(mac.hub.commits); n != 0 {
		t.Fatalf("%d commits before the welcome", n)
	}
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: laptopID, DeviceName: "MacBook", Kind: contract.DeviceLaptop})
	mac.hub.Storage.(*fakes.Storage).FailNext("Index", contract.NewError(contract.CodeUnavailable, "offline"))
	mac.restart(t)
	w.clock.Advance(debounce)
	_ = mac.s.RunOnce(context.Background())
	if n := len(mac.hub.commits); n != 0 {
		t.Fatalf("%d commits before the stored index was read", n)
	}
	w.round(t, mac.device)
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n"})
}

// Nor is anything taken for deleted then: Claude's memory stays on a computer, and the setup on a server.
func TestAnIndexThatCannotBeReadRemovesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld()
	files := map[string]string{"CLAUDE.md": "be brief\n", "agent-memory/notes.md": "remember\n"}
	mac := w.computer(t, laptopID, "MacBook", files)
	server := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	w.round(t, mac.device, server)
	refused := contract.NewError(contract.CodeUnauthorized, "the token was revoked")
	mac.hub.Storage.(*fakes.Storage).FailNext("Index", refused)
	server.blobs.Storage.(*fakes.Storage).FailNext("Index", refused)
	for _, d := range []*device{mac.device, server} {
		d.restart(t)
		w.clock.Advance(debounce)
		if err := d.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeUnauthorized) {
			t.Fatalf("%s: RunOnce = %v, want the refusal", d.name, err)
		}
		d.checkConfig(t, files)
	}
}

// shortFeed answers the change feed one commit at a time, and refuses after left of them.
type shortFeed struct {
	contract.Storage
	left int
}

func (f *shortFeed) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	if f.left--; f.left < 0 {
		return contract.ChangesPage{}, contract.NewError(contract.CodeForbidden, "no more")
	}
	o.Limit = 1
	return f.Storage.Changes(ctx, ns, since, o)
}

// A computer that starts reads the feed from where it stopped, after the index. What the index has is not undone by older
// commits, also when the feed breaks off among them.
func TestTheFeedDoesNotUndoTheIndex(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"agent-memory/notes.md": "one\n"})
	pc := w.computer(t, laptop2ID, "PC", map[string]string{"CLAUDE.md": "be kind\n"})
	w.round(t, mac.device, pc.device)
	for _, text := range []string{"two\n", "three\n"} { // the PC is off
		mac.writeConfig(t, map[string]string{"agent-memory/notes.md": text})
		w.round(t, mac.device)
	}
	pc.deps.Storage = &shortFeed{Storage: pc.hub, left: 1}
	pc.restart(t)
	w.clock.Advance(debounce)
	if err := pc.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeForbidden) {
		t.Fatalf("RunOnce = %v, want the refusal", err)
	}
	pc.checkConfig(t, map[string]string{"agent-memory/notes.md": "three\n"})
}

// A commit the computer never heard back from is its own all the same: the next edit goes over it.
func TestACommitWithoutAnAnswerIsStillItsOwn(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.computer(t, laptop2ID, "PC", map[string]string{"agents/tester.md": "test it\n"}).run(t)
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "one\n"})
	mac.run(t)
	saved, err := os.ReadFile(filepath.Join(mac.state, "agentstate", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(mac.cfg, "CLAUDE.md"), "one, two\n")
	w.round(t, mac.device)
	if err := os.WriteFile(filepath.Join(mac.state, "agentstate", "state.json"), saved, 0o600); err != nil { // the power went before the save
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(mac.cfg, "CLAUDE.md"), "one, two, three\n")
	mac.restart(t)
	w.round(t, mac.device)
	w.checkStored(t, map[string]string{"CLAUDE.md": "one, two, three\n"})
}

// A hub that was set up again gets the whole setup, and Claude's memory stays on the computer.
func TestAHubSetUpAgainGetsTheSetup(t *testing.T) {
	t.Parallel()
	files := map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n", "agent-memory/notes.md": "remember\n"}
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", files)
	w.round(t, mac.device)
	w.storage = fakes.NewStorage(laptopID, "MacBook", w.clock.Now)
	mac.hub.Storage = w.storage.As(laptopID, "MacBook")
	mac.restart(t)
	w.round(t, mac.device)
	mac.checkConfig(t, files)
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n"})
	if _, ok := w.stored(t, "agent-memory/notes.md"); !ok {
		t.Error("the memory is not stored at the new hub")
	}
	if _, ok := w.stored(t, claude.ManifestPath); !ok {
		t.Error("the tool list is not stored at the new hub")
	}
}

// oldPass is the config pass of a laptop from before D-390: it puts every file that is not the stored one and deletes
// every stored file it does not have, with base any.
func (c *computer) oldPass(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	files, err := c.a.SharedAndConfigMap(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var changes []contract.Change
	listed := map[string]bool{"config/redactions.json": true, "config/skipped.json": true, claude.ManifestPath: true}
	put := func(lp string, data []byte) {
		listed[lp] = true
		ch := contract.PutFile(lp, contract.BaseAny(), []contract.Chunk{{SHA256: c.w.storage.AddBlob(data), Size: int64(len(data))}},
			contract.CRC32Hex(crc(string(data))), 1, false)
		if e, ok := c.w.storage.Entry(ns, lp); !ok || e.ContentID != ch.ContentID {
			changes = append(changes, ch)
		}
	}
	for _, f := range files {
		if f.DevicePath == "" {
			continue
		}
		data, err := os.ReadFile(f.DevicePath)
		if err == nil {
			data, _, err = c.a.Sanitize(f.LogicalPath, data)
		}
		if err != nil {
			t.Fatal(err)
		}
		put(f.LogicalPath, data)
	}
	put(claude.ManifestPath, []byte(`{"generatedAt":1,"npmGlobals":[]}`)) // the same bytes until its daemon restarts
	for _, lp := range slices.Concat(c.w.storedUnder(t, "config/"), c.w.storedUnder(t, "tooling/")) {
		if !listed[lp] {
			changes = append(changes, contract.Delete(lp, contract.BaseAny(), false))
		}
	}
	if len(changes) > 0 {
		auto := true
		if _, err := c.hub.Commit(ctx, ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(c.w.clock.Now()), Changes: changes,
			Options: &contract.CommitOptions{AutoParents: &auto}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnOldComputerBesideANewOne(t *testing.T) {
	t.Parallel()
	w := newWorld()
	old := w.computer(t, laptopID, "Old Mac", map[string]string{"CLAUDE.md": "old\n", "skills/pdf/SKILL.md": "# pdf\n"})
	mac := w.computer(t, laptop2ID, "MacBook", map[string]string{"CLAUDE.md": "new\n", "skills/pdf/SKILL.md": "# pdf\n"})
	commits := func(passes int, step time.Duration) int64 {
		head := w.storage.Head(ns)
		for range passes {
			w.clock.Advance(step)
			old.oldPass(t)
			mac.run(t)
		}
		return w.storage.Head(ns) - head
	}
	commits(3, debounce)
	if n := commits(10, debounce) + commits(24, time.Hour); n != 0 {
		t.Errorf("%d commits in an idle day", n)
	}
	// The old computer undoes every change of the new one at the hub: two commits, and the new one's disk keeps it. A file
	// that only the new one has is sent a second time.
	for _, c := range []struct {
		rel, text string
		want      int64
	}{{"skills/pdf/SKILL.md", "# pdf, better\n", 2}, {"skills/web/SKILL.md", "# web\n", 4}, {"skills/web/SKILL.md", "# web, better\n", 2}} {
		edit := map[string]string{c.rel: c.text}
		mac.writeConfig(t, edit)
		if n := commits(5, debounce); n != c.want {
			t.Errorf("%v: %d commits, want %d", edit, n, c.want)
		}
		mac.checkConfig(t, edit)
	}
	w.checkStored(t, map[string]string{"CLAUDE.md": "old\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/web/SKILL.md": ""})
	// From then on the stored version of that file is the old computer's, and the new one's edits of it stay there.
	mac.writeConfig(t, map[string]string{"skills/pdf/SKILL.md": "# pdf, best\n"})
	if n := commits(10, debounce); n != 0 {
		t.Errorf("%d commits for a file of the old computer", n)
	}
	// What only the new one has is sent again once a day, and deleted again. The first commit of the old one after its
	// update shows that it can stay now.
	if n := commits(3*24, time.Hour) + commits(1, debounce); n != 6 {
		t.Errorf("%d commits in three days beside an old computer, want two a day", n)
	}
	w.checkStored(t, map[string]string{"skills/web/SKILL.md": ""})
	w.round(t, old.device, mac.device)
	w.checkStored(t, map[string]string{"skills/web/SKILL.md": "# web, better\n"})
	w.quiet(t, old.device, mac.device)
}

// A file that this computer has is gone from storage. Deleted by hand on another computer, it is not sent again; deleted
// by a computer from before D-390, which does not have it, it is. The feed tells them apart, also after a restart; when
// it no longer reaches back, the owner deleted the file.
func TestWhoDeletedTheStoredFile(t *testing.T) {
	t.Parallel()
	for _, byHand := range []bool{true, false} {
		for _, then := range []string{"at once", "after a restart", "after a month"} {
			if then == "after a month" && !byHand {
				continue
			}
			t.Run(fmt.Sprintf("by hand %v, seen %s", byHand, then), func(t *testing.T) {
				w := newWorld()
				base := map[string]string{"CLAUDE.md": "be brief\n", "commands/ship.md": "ship it\n", "agent-memory/notes.md": "remember\n"}
				mac, pc := w.computer(t, laptopID, "MacBook", base), w.computer(t, laptop2ID, "PC", base)
				server := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
				w.round(t, mac.device, pc.device, server)
				mac.remove(t, "commands/ship.md")
				mac.remove(t, "agent-memory/notes.md")
				want := "ship it\n"
				if byHand {
					want = ""
					w.settle(t, mac.device)
				} else {
					commitShared(t, w, laptopID, "MacBook", []contract.Change{contract.Delete("config/commands/ship.md", contract.BaseAny(), false)})
				}
				w.checkStored(t, map[string]string{"commands/ship.md": ""})
				if w.passes(t, 1, time.Hour, server); exists(filepath.Join(server.cfg, "commands", "ship.md")) {
					t.Error("the server still has the file")
				}
				if then != "at once" {
					pc.restart(t)
				}
				if then == "after a month" {
					pc.hub.Storage.(*fakes.Storage).FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "expired"))
				}
				w.passes(t, 2, time.Hour, mac.device, pc.device)
				w.checkStored(t, map[string]string{"commands/ship.md": want})
				if exists(filepath.Join(pc.cfg, "agent-memory", "notes.md")) {
					t.Error("a memory file that was deleted elsewhere is still here (state.md §13.1)")
				}
				w.quiet(t, mac.device, pc.device)
			})
		}
	}
}

// pluginList is a plugin list with one plugin, as two computers have it: with a time of their own.
func pluginList(version, at string) string {
	return fmt.Sprintf(`{"version":2,"plugins":{"tool@acme":[{"installPath":"~/.claude/plugins/cache/acme/tool/%s","installedAt":"%s"}]}}`, version, at)
}

// A delete never leaves half of something: a skill that another computer changed stays whole, and a plugin's files stay
// while the stored plugin list, another computer's, names them.
func TestADeleteLeavesNoHalf(t *testing.T) {
	t.Parallel()
	w := newWorld()
	const cache, market = "plugins/cache/acme/tool/", "plugins/marketplaces/acme/tool.json"
	base := map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/pdf/run.sh": "echo\n",
		"skills/web/SKILL.md": "# web\n", "skills/web/run.sh": "echo\n", cache + "1.0/plugin.json": `{"v":1.0}`, market: "{}"}
	mac, pc := w.computer(t, laptopID, "MacBook", base), w.computer(t, laptop2ID, "PC", base)
	mac.writeConfig(t, map[string]string{"plugins/installed_plugins.json": pluginList("1.0", "Monday")})
	pc.writeConfig(t, map[string]string{"plugins/installed_plugins.json": pluginList("1.0", "Tuesday"),
		"plugins/known_marketplaces.json": `{"acme":{"lastUpdated":"Tuesday"}}`})
	w.round(t, mac.device, pc.device) // the plugins' stored list is the Mac's, the marketplaces' the PC's

	mac.writeConfig(t, map[string]string{"skills/pdf/SKILL.md": "# pdf, better\n"})
	w.round(t, mac.device, pc.device)
	pc.remove(t, "skills")
	// also when the edit comes between this computer's look at the feed and its delete
	base = map[string]string{"skills/csv/SKILL.md": "# csv\n", "skills/csv/run.sh": "echo\n"}
	mac.writeConfig(t, base)
	pc.writeConfig(t, base)
	w.round(t, mac.device, pc.device)
	pc.remove(t, "skills/csv")
	w.round(t, mac.device, pc.device)
	mac.writeConfig(t, map[string]string{"skills/csv/SKILL.md": "# csv, better\n"})
	pc.hub.onCommit = func(contract.CommitRequest) error {
		pc.hub.onCommit = nil
		mac.run(t)
		return nil
	}
	w.clock.Advance(goneWait)
	pc.run(t)
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{"skills/csv/SKILL.md": "# csv, better\n", "skills/csv/run.sh": "echo\n"})

	update := func(c *computer) {
		c.writeConfig(t, map[string]string{cache + "1.1/plugin.json": `{"v":1.1}`, "plugins/installed_plugins.json": pluginList("1.1", c.name)})
		c.remove(t, cache+"1.0")
		c.remove(t, market)
		w.settle(t, mac.device, pc.device)
	}
	update(pc)
	w.checkStored(t, map[string]string{"skills/pdf/SKILL.md": "# pdf, better\n", "skills/pdf/run.sh": "echo\n", "skills/web/SKILL.md": "",
		"skills/web/run.sh": "", cache + "1.0/plugin.json": `{"v":1.0}`, cache + "1.1/plugin.json": `{"v":1.1}`, market: ""})
	update(mac)
	w.checkStored(t, map[string]string{cache + "1.0/plugin.json": "", cache + "1.1/plugin.json": `{"v":1.1}`})
	mac.remove(t, "plugins")                                                      // with the list, which stays stored and names the files
	pc.writeConfig(t, map[string]string{"plugins/known_marketplaces.json": "{}"}) // the last one was removed
	w.settle(t, mac.device, pc.device)
	w.checkStored(t, map[string]string{cache + "1.1/plugin.json": `{"v":1.1}`})
	if got, _ := w.stored(t, "config/plugins/known_marketplaces.json"); strings.TrimSpace(got) != "{}" {
		t.Errorf("the stored marketplaces are %q", got)
	}
	w.quiet(t, mac.device, pc.device)
}

// Claude makes some files again by itself. A missing one is no delete, and an empty one no change: the stored settings
// stay, and a server keeps what Claude keeps there. A fresh computer that comes first leaves the place to the real setup.
func TestClaudesOwnFilesComeAndGo(t *testing.T) {
	t.Parallel()
	w := newWorld()
	const fresh, freshHooks = `{"numStartups":1}`, `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/x/bin/lunafold","args":["hook"]}]}]}}`
	pc := w.computer(t, laptop2ID, "PC", map[string]string{"settings.json": freshHooks})
	writeFile(t, filepath.Join(pc.home, ".claude.json"), fresh)
	w.round(t, pc.device)
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "settings.json": model("opus")})
	global := filepath.Join(mac.home, ".claude.json")
	writeFile(t, global, `{"mcpServers":{"github":{"command":"npx"}}}`)
	server := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	serverGlobal, serverSettings := filepath.Join(server.home, ".claude.json"), filepath.Join(server.cfg, "settings.json")
	writeFile(t, serverGlobal, `{"userID":"the server's"}`)
	all := []*device{mac.device, pc.device, server}
	w.settle(t, all...) // what the server allows after its first set-up is its own (state.md §14.6)
	writeFile(t, serverSettings, `{"permissions":{"allow":["Bash(make:*)"]}}`)
	mac.writeConfig(t, map[string]string{"settings.json": `{"model":"opus","theme":"dark"}`})
	check := func(when string) {
		t.Helper()
		for lp, want := range map[string]string{"config/settings.json": "opus", "config/claude.json": "github"} {
			if got, _ := w.stored(t, lp); !strings.Contains(got, want) {
				t.Errorf("%s: stored %s = %q, want one with %q", when, lp, got, want)
			}
		}
		for p, want := range map[string]string{serverGlobal: "the server's", serverSettings: "Bash(make:*)"} {
			if got, err := os.ReadFile(p); !strings.Contains(string(got), want) {
				t.Errorf("%s: the server's %s = %q (%v), want one with %q", when, filepath.Base(p), got, err, want)
			}
		}
	}
	w.settle(t, all...)
	check("after the first round")
	mac.remove(t, "settings.json")
	if err := os.Remove(global); err != nil {
		t.Fatal(err)
	}
	w.settle(t, all...)
	check("without the files")
	mac.writeConfig(t, map[string]string{"settings.json": freshHooks})
	writeFile(t, global, fresh)
	w.settle(t, all...)
	check("with fresh ones")
	w.quiet(t, all...)
}

// olderTools is a computer of a build from before a key was dropped from settings.json (olderRules).
type olderTools struct{ toolsAdapter }

func (olderTools) Sanitize(lp string, data []byte) ([]byte, []contract.Redaction, error) {
	return olderRules{}.Sanitize(lp, data)
}

// older gives the computer such a build, and update this one.
func (c *computer) older(t *testing.T) {
	t.Helper()
	c.deps.Adapter = olderTools{c.deps.Adapter.(toolsAdapter)}
	c.restart(t)
}

func (c *computer) update(t *testing.T) {
	t.Helper()
	c.deps.Adapter = c.deps.Adapter.(olderTools).toolsAdapter
	c.restart(t)
}

// Once after a start a computer makes the shared form of its settings again, though the file did not change, since a newer
// build may drop more from it (state.md §14). That cleans its own stored copy, also when nothing is left of it. It is no
// other change: §13.7 holds for whatever is stored, and for the rest of the folder.
func TestASettingsFileIsLookedAtAgainAfterAStart(t *testing.T) {
	t.Parallel()
	const gateway = `"env":{"ANTHROPIC_BASE_URL":"https://gateway.example"}`
	settings := func(model string) map[string]string {
		return map[string]string{"settings.json": `{"model":"` + model + `",` + gateway + `}`}
	}
	check := func(t *testing.T, w *world, with, without string) {
		t.Helper()
		if got, ok := w.stored(t, "config/settings.json"); !ok || !strings.Contains(got, with) || without != "" && strings.Contains(got, without) {
			t.Fatalf("stored settings %q, want some with %q and without %q", got, with, without)
		}
	}
	t.Run("nothing is left", func(t *testing.T) {
		w := newWorld()
		mac := w.computer(t, laptopID, "MacBook", map[string]string{"settings.json": "{" + gateway + "}"})
		server := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
		mac.older(t)
		w.round(t, mac.device, server)
		check(t, w, "gateway.example", "")
		mac.update(t)
		w.round(t, mac.device, server)
		check(t, w, "env", "gateway")
		if got, err := os.ReadFile(filepath.Join(server.cfg, "settings.json")); err != nil || strings.Contains(string(got), "gateway") {
			t.Fatalf("the server's settings: %s %v", got, err)
		}
		w.quiet(t, mac.device, server)
	})
	t.Run("the settings are all that is left in the folder", func(t *testing.T) {
		w := newWorld()
		mac := w.computer(t, laptopID, "MacBook", map[string]string{"settings.json": model("opus"), "skills/pdf/SKILL.md": "# pdf\n"})
		w.round(t, mac.device)
		mac.remove(t, "skills/pdf") // while the daemon is stopped
		mac.restart(t)
		w.settle(t, mac.device)
		w.checkStored(t, map[string]string{"skills/pdf/SKILL.md": "", "settings.json": model("opus")}) // no wiped folder
		w.quiet(t, mac.device)
	})
	t.Run("two computers have the same", func(t *testing.T) {
		w := newWorld()
		mac, pc := w.computer(t, laptopID, "MacBook", settings("opus")), w.computer(t, laptop2ID, "PC", settings("opus"))
		mac.older(t)
		pc.older(t)
		w.round(t, mac.device, pc.device)
		check(t, w, "gateway.example", "")
		mac.update(t)
		w.round(t, mac.device, pc.device)
		check(t, w, "opus", "gateway")
		pc.update(t)
		pc.hub.take()
		w.round(t, mac.device, pc.device)
		if sent := pc.hub.take(); slices.ContainsFunc(sent, func(ch contract.Change) bool { return ch.Path == "config/settings.json" }) {
			t.Fatalf("sent %+v for what is stored", sent)
		}
		pc.writeConfig(t, settings("sonnet")) // still the file of both: whoever edits it sends it
		w.round(t, mac.device, pc.device)
		check(t, w, "sonnet", "gateway")
		w.quiet(t, mac.device, pc.device)
	})
	t.Run("another computer's are stored", func(t *testing.T) {
		w := newWorld()
		mac, pc := w.computer(t, laptopID, "MacBook", map[string]string{"settings.json": model("opus")}), w.computer(t, laptop2ID, "PC", settings("sonnet"))
		pc.older(t)
		w.round(t, mac.device, pc.device)
		pc.update(t)
		w.round(t, mac.device, pc.device)
		w.checkStored(t, map[string]string{"settings.json": model("opus")})
		if n := strings.Count(pc.log.String(), "setup files stay on this laptop"); n != 1 {
			t.Errorf("the log says %d times that a file stays here, want once:\n%s", n, pc.log.String())
		}
		w.quiet(t, mac.device, pc.device)
	})
	t.Run("the owner deleted them on another computer", func(t *testing.T) {
		w := newWorld()
		mac := w.computer(t, laptopID, "MacBook", settings("opus"))
		mac.older(t)
		w.round(t, mac.device)
		setup := "setup"
		if _, err := w.storage.As(laptop2ID, "PC").Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(w.clock.Now()),
			Message: &setup, Changes: []contract.Change{contract.Delete("config/settings.json", contract.BaseAny(), false)}}); err != nil {
			t.Fatal(err)
		}
		w.round(t, mac.device)
		mac.update(t)
		w.round(t, mac.device)
		w.checkStored(t, map[string]string{"settings.json": ""})
		w.quiet(t, mac.device)
	})
}

// The servers take what is stored, whichever computer sent it, and write nothing.
func TestServersGetTheSetupOfBothComputers(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "settings.json": model("opus"), "skills/pdf/SKILL.md": "# pdf\n"})
	pc := w.computer(t, laptop2ID, "PC", map[string]string{"CLAUDE.md": "be kind\n", "skills/web/SKILL.md": "# web\n"})
	server := w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app")
	all := []*device{mac.device, pc.device, server}
	w.round(t, all...)
	server.checkConfig(t, map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n", "skills/web/SKILL.md": "# web\n"})
	var settings map[string]any
	raw, err := os.ReadFile(filepath.Join(server.cfg, "settings.json"))
	if err != nil || json.Unmarshal(raw, &settings) != nil || settings["model"] != "opus" {
		t.Fatalf("the server's settings = %s, %v", raw, err)
	}
	pc.writeConfig(t, map[string]string{"skills/web/SKILL.md": "# web, better\n"})
	mac.remove(t, "skills/pdf")
	w.settle(t, mac.device, pc.device)
	w.passes(t, 1, time.Hour, server) // it was away
	server.checkConfig(t, map[string]string{"skills/web/SKILL.md": "# web, better\n"})
	if exists(filepath.Join(server.cfg, "skills", "pdf", "SKILL.md")) {
		t.Error("the server still has the deleted skill")
	}
	writeFile(t, filepath.Join(server.cfg, "CLAUDE.md"), "edited on the server\n")
	w.quiet(t, all...)
	server.checkConfig(t, map[string]string{"CLAUDE.md": "edited on the server\n"})
}

// A pass checks the pieces of the setup once, before it uploads them. A second check at the commit would meet every one
// and touch it: a row for each file of a new setup, and a piece that stays a week after history let it go (state.md §2.2,
// §7.4). Only a piece that an earlier commit of the pass names is checked again: history may have released it.
func TestTheSetupIsCheckedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld()
	files := map[string]string{"CLAUDE.md": "be brief\n"}
	for i := range contract.CommitMaxChanges { // two commits
		files[fmt.Sprintf("skills/s%04d/SKILL.md", i)] = fmt.Sprintf("# skill %d\n", i)
	}
	files["skills/s9999/SKILL.md"] = "# skill 0\n"
	mac := w.computer(t, laptopID, "MacBook", files)
	w.clock.Advance(debounce)
	mac.run(t)
	// "# skill 0", and the empty list of skipped files, which here has the bytes of the empty list of redactions
	if n := len(mac.hub.met); n != 2 {
		t.Errorf("%d pieces were checked again after their upload, want the two that an earlier commit names", n)
	}
	w.round(t, mac.device)
	before := mac.hub.requests
	mac.writeConfig(t, map[string]string{"CLAUDE.md": "be brief, please\n"})
	w.passes(t, 1, debounce, mac.device)
	if n := mac.hub.requests - before; n != 4 { // the check, the upload and the Worker's report of it, the commit
		t.Errorf("an edit costs %d requests, want 4", n)
	}
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief, please\n", "skills/s0999/SKILL.md": "# skill 999\n", "skills/s9999/SKILL.md": "# skill 0\n"})
}

// The router's cleanup takes a piece of the setup after its upload and before its commit, with the lid closed for a week
// or without: the same pass uploads it again, and nothing counts as refused.
func TestTheCleanupTakesAPieceOfTheSetup(t *testing.T) {
	t.Parallel()
	for name, sleep := range map[string]time.Duration{"at once": 0, "a week asleep": (contract.GcGraceDays + 1) * 24 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			files := map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n"}
			mac := w.computer(t, laptopID, "MacBook", files)
			st, taken := &cleanedStorage{Storage: w.storage.As(laptopID, "MacBook")}, false
			mac.hub.Storage = st
			st.after = func(request string, hashes []string) {
				if request == "put" && !taken && slices.Contains(hashes, hashOf("# pdf\n")) {
					taken = true
					w.clock.Advance(sleep)
					w.storage.DropBlob(hashOf("# pdf\n"))
				}
			}
			w.clock.Advance(debounce)
			mac.run(t)
			if !taken {
				t.Fatal("no upload of the skill")
			}
			w.checkStored(t, files) // fails on a piece that is gone
			if strings.Contains(mac.log.String(), "stay on this laptop") {
				t.Errorf("a piece that is gone counts as a refusal:\n%s", mac.log.String())
			}
			w.quiet(t, mac.device)
		})
	}
}

// refusedFor is the router's answer to a commit that names a piece its cleanup took.
func refusedFor(sha string) error {
	return contract.NewError(contract.CodeBlobMissing, "a chunk of this commit is not stored any more").WithDetails(map[string]any{"sha256": sha})
}

// A router that refuses every commit for a missing piece holds the setup back like any other failure of a whole commit:
// three tries a pass, then longer and longer waits. Nothing counts as sent or as staying here, and all of it goes up once
// the router takes it.
func TestARouterThatMissesAPieceEveryTime(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n"})
	w.round(t, mac.device)
	mac.hub.take()
	mac.writeConfig(t, map[string]string{"CLAUDE.md": "be brief, please\n", "skills/web/SKILL.md": "# web\n"})
	mac.hub.onCommit = func(contract.CommitRequest) error { return refusedFor(hashOf("# web\n")) }
	w.clock.Advance(debounce)
	if err := mac.s.RunOnce(context.Background()); !contract.IsCode(err, contract.CodeBlobMissing) {
		t.Fatalf("RunOnce = %v, want blob_missing", err)
	}
	if n := len(mac.hub.commits); n != 3 {
		t.Errorf("%d commits in the pass, want 3 tries", n)
	}
	for range 60 {
		w.clock.Advance(debounce)
		_ = mac.s.RunOnce(context.Background())
	}
	if n := len(mac.hub.commits); n > 3*8 {
		t.Errorf("%d commits in two minutes of refusals", n)
	}
	mac.hub.onCommit = nil
	w.clock.Advance(contract.FullRescanIntervalS * time.Second)
	mac.run(t)
	w.checkStored(t, map[string]string{"CLAUDE.md": "be brief, please\n", "skills/web/SKILL.md": "# web\n"})
	if strings.Contains(mac.log.String(), "stay on this laptop") {
		t.Errorf("a piece that is gone counts as a file that stays:\n%s", mac.log.String())
	}
	w.quiet(t, mac.device)
}

// One pass meets both: another computer was first with one file, and the cleanup takes the piece of the other before the
// rest goes again.
func TestAConflictAndTheCleanupInOnePass(t *testing.T) {
	t.Parallel()
	w := newWorld()
	base := map[string]string{"CLAUDE.md": "be brief\n", "skills/pdf/SKILL.md": "# pdf\n"}
	mac, pc := w.computer(t, laptopID, "MacBook", base), w.computer(t, laptop2ID, "PC", base)
	w.round(t, mac.device, pc.device)
	writeFile(t, mac.cfg+"/CLAUDE.md", "the Mac's line\n")
	pc.writeConfig(t, map[string]string{"CLAUDE.md": "the PC's line\n", "skills/web/SKILL.md": "# web\n"})
	web, n := hashOf("# web\n"), 0
	pc.hub.onCommit = func(contract.CommitRequest) error {
		switch n++; n {
		case 1:
			mac.run(t) // a moment earlier: a conflict
			w.storage.DropBlob(web)
		case 2:
			w.storage.DropBlob(web)
			return refusedFor(web)
		}
		return nil
	}
	w.clock.Advance(debounce)
	pc.run(t)
	w.checkStored(t, map[string]string{"CLAUDE.md": "the Mac's line\n", "skills/web/SKILL.md": "# web\n"})
	pc.checkConfig(t, map[string]string{"CLAUDE.md": "the PC's line\n"})
	if n != 3 {
		t.Errorf("%d commits, want the conflict, the missing piece and the rest", n)
	}
	w.quiet(t, mac.device, pc.device)
}

// slowTools is an adapter whose npm does not answer before the test lets it.
type slowTools struct {
	toolsAdapter
	asked, answer chan struct{}
}

func (a slowTools) Generate(ctx context.Context, lp string) ([]byte, bool, error) {
	a.asked <- struct{}{}
	<-a.answer
	return a.toolsAdapter.Generate(ctx, lp)
}

// A read that failed is in the log at once and not when the pass ends: the pass goes on to the owner's npm, which takes
// seconds on a busy computer and may never answer. (The daemon's own log test does not get that far: a pass that never
// read the stored index skips the setup.)
func TestAFailedReadIsLoggedBeforeNpmAnswers(t *testing.T) {
	t.Parallel()
	w := newWorld()
	mac := w.computer(t, laptopID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n"})
	w.round(t, mac.device)
	slow := slowTools{mac.deps.Adapter.(toolsAdapter), make(chan struct{}), make(chan struct{})}
	mac.deps.Adapter = slow
	mac.restart(t)
	mac.hub.Storage.(*fakes.Storage).FailNext("Changes", contract.NewError(contract.CodeForbidden, "refused"))
	w.clock.Advance(debounce)
	done := make(chan error, 1)
	go func() { done <- mac.s.RunOnce(context.Background()) }()
	<-slow.asked
	if got := mac.log.String(); !strings.Contains(got, "agent state sync failed") || !strings.Contains(got, "code=forbidden") {
		t.Errorf("the log says nothing of the failed read while npm runs:\n%s", got)
	}
	close(slow.answer)
	if err := <-done; !contract.IsCode(err, contract.CodeForbidden) {
		t.Errorf("RunOnce = %v, want the refusal", err)
	}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// A day with three computers and a server costs under 1% of the Free plan's requests and rows; an idle day costs the
// hourly pulls.
func TestADayWithThreeComputers(t *testing.T) {
	t.Parallel()
	w := newWorld()
	setup := skillFiles(40)
	var pcs []*computer
	var all []*device
	for i, id := range []string{laptopID, laptop2ID, laptop3ID} {
		c := w.computer(t, id, "PC "+id[len(id)-1:], setup)
		c.writeConfig(t, map[string]string{fmt.Sprintf("skills/own%d/SKILL.md", i): "# mine\n"})
		pcs, all = append(pcs, c), append(all, c.device)
	}
	serverHub := &hubLog{Storage: w.storage.As(machineID, "cloud")}
	all = append(all, w.device(t, contract.DeviceMachine, machineID, "cloud", "work/app", func(d *contract.AgentDeps) { d.Storage = serverHub }))
	w.round(t, all...)

	// day runs a day of evenly spread passes, each with fn before it, and returns its cost.
	day := func(passes int, fn func(pass int)) (requests, rows int) {
		hubs := []*hubLog{pcs[0].hub, pcs[1].hub, pcs[2].hub, serverHub}
		for _, h := range hubs {
			h.requests, h.blobRows, h.met = 0, 0, nil
		}
		head := w.storage.Head(ns)
		for n := range passes {
			fn(n)
			w.passes(t, 1, 24*time.Hour/time.Duration(passes), all...)
		}
		met := map[string]bool{}
		for _, h := range hubs {
			requests, rows = requests+h.requests, rows+h.blobRows
			for _, sha := range h.met {
				met[sha] = true
			}
		}
		rows += len(met)
		page, err := w.storage.Changes(context.Background(), ns, head, contract.ChangesOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, rec := range page.Changes { // a commit writes 3 rows and one for every folder whose entries it changes
			dirs := map[string]bool{}
			for _, it := range rec.Items {
				dirs[path.Dir(it.Path)] = true
			}
			rows += 3 + len(dirs)
		}
		return requests, rows
	}

	idle, rows := day(24, func(int) {})
	t.Logf("an idle day: %d requests, %d rows", idle, rows)
	if idle > 24*len(all) || rows != 0 {
		t.Errorf("an idle day costs %d requests and %d rows", idle, rows)
	}
	requests, rows := day(36, func(n int) {
		c := pcs[n%3]
		switch {
		case n < 30: // 30 edits, ten on each computer
			c.writeConfig(t, map[string]string{fmt.Sprintf("skills/own%d/SKILL.md", n%3): fmt.Sprintf("# mine, edit %d\n", n)})
		case n < 33: // each computer updates the same plugin: 50 files and the two lists
			for i := range 50 {
				c.writeConfig(t, map[string]string{fmt.Sprintf("plugins/cache/acme/tool/1.1/f%02d.md", i): fmt.Sprintf("file %d\n", i)})
			}
			for _, list := range []string{"installed_plugins", "known_marketplaces"} {
				c.writeConfig(t, map[string]string{"plugins/" + list + ".json": fmt.Sprintf(`{"lastUpdated":%d}`, n)})
			}
		case n == 33: // a new npm tool
			c.tools = `{"name":"eslint","version":"9.0.0"}`
		case n < 36: // two edits of the file of all three
			c.writeConfig(t, map[string]string{"CLAUDE.md": fmt.Sprintf("be brief, edit %d\n", n)})
		}
	})
	requests += idle // here an hourly pull and the pull of a change are one request
	t.Logf("an active day: at most %d requests, %d rows", requests, rows)
	if limit := contract.FreeDoRequestsPerDay / 100; requests > limit || rows > limit {
		t.Errorf("an active day costs %d requests and %d rows, want at most %d of each", requests, rows, limit)
	}
}
