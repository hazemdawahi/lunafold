package cli

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/hubtest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// Nothing is skipped in silence: a file that does not sync has its name, the reason and a way out in `lunafold status` on the machine
// where it lies (docs/guide/what-syncs.md, state.md §8.1).
//
// Real here: the files on this system's disk, the file sync, the daemon, the signatures and the command `lunafold status`. Played: the hub (a
// storage in memory), the other machines (a commit that they signed), and the time of the file sync, which runs a hundred times as fast, so that a wait
// of ten minutes takes six seconds. Not shown here: a hub that is really full, a used-up day at Cloudflare, a full disk, and a delete
// that waits for its yes: the last two are in e2e/test/reasons.test.ts with a real hub.
//
// The list of reasons is written by hand: a new reason in the product turns no row red. The lists by rule are in internal/sync (TestIgnoreRules,
// TestNotHereIn...), and the sentence of each rule is in internal/runtime/statustext.

const reasonSpeed = 100

// quickClock is the time of the file sync.
type quickClock struct{ from time.Time }

func (c quickClock) Now() time.Time { return c.from.Add(time.Since(c.from) * reasonSpeed) }
func (c quickClock) NewTimer(d time.Duration) contract.Timer {
	return contract.SystemClock.NewTimer(d / reasonSpeed)
}
func (c quickClock) NewTicker(d time.Duration) contract.Ticker {
	return contract.SystemClock.NewTicker(max(d/reasonSpeed, time.Millisecond))
}

// reasonHub is the played hub. It can be full, have no day left, and refuse one path.
type reasonHub struct {
	*fakes.Storage
	devices       []contract.Device
	full, dayOver atomic.Bool
	refuses       atomic.Value // string
}

func (h *reasonHub) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	if h.dayOver.Load() {
		end := time.Now().Add(3 * time.Hour)
		err := contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up").
			WithDetails(map[string]any{"quota": "doRowsWrittenPerDay", "resetAt": float64(end.UnixMilli())})
		err.RetryAfterMs = time.Until(end).Milliseconds()
		return err
	}
	if h.full.Load() {
		return contract.NewError(contract.CodeInsufficientStorage, "no room").WithDetails(map[string]any{"limitName": "storageBudgetBytes"})
	}
	return h.Storage.PutBlobs(ctx, blobs)
}

func (h *reasonHub) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	if p, _ := h.refuses.Load().(string); p != "" {
		for _, c := range req.Changes {
			if c.Path == p {
				return contract.CommitResult{}, contract.NewError(contract.CodeNeverSyncedPath, p).WithDetails(map[string]any{"path": p})
			}
		}
	}
	return h.Storage.Commit(ctx, ns, req)
}

func (h *reasonHub) Devices(context.Context) ([]contract.Device, error) {
	return h.devices, nil
}

func (h *reasonHub) room(full bool) {
	h.full.Store(full)
	if none := int64(0); full {
		h.SetRoom(&none, &none)
	} else {
		h.SetRoom(nil, nil)
	}
}

// reasonWorld is one computer with its folder, for one case.
type reasonWorld struct {
	t    *testing.T
	r    *rig
	hub  *reasonHub
	work string
	list *signtest.World
	// The machines of the list beside this computer.
	pc, server *signtest.Machine
	wrote      []string // what put has written
	clock      quickClock
}

// newReasonWorld starts the computer. In a folder that was first linked on Linux (linux), two names may differ in case only.
func newReasonWorld(t *testing.T, linux bool) *reasonWorld {
	t.Helper()
	r, list := valuesRig(t, contract.KindComputer, contract.KindComputer, contract.KindServer)
	me := list.M[0]
	w := &reasonWorld{t: t, r: r, list: list, work: filepath.Join(r.home, "work"), pc: list.M[1], server: list.M[2], clock: quickClock{time.Now()},
		hub: &reasonHub{Storage: fakes.NewStorage(me.ID, "Mac", nil)}}
	w.hub.SetSigned(&fakes.SignedHub{List: me.List, Checks: func(ns string, e contract.Entry, s contract.ChangeSigned) bool {
		_, err := me.CheckChange(ns, e, s)
		return err == nil
	}})
	for _, m := range me.List().Machines {
		w.hub.devices = append(w.hub.devices, contract.Device{DeviceID: m.ID, Name: m.Name,
			Kind: map[contract.MachineKind]contract.DeviceKind{contract.KindComputer: contract.DeviceLaptop, contract.KindServer: contract.DeviceMachine}[m.Kind]})
	}
	w.hub.SetCaseInsensitive(r.spaceID, !linux)
	r.router.SetWelcome(func(m *contract.DeviceWelcomeMsg) {
		m.Spaces = []contract.Space{{SpaceID: r.spaceID, Name: "work", CaseInsensitive: !linux}}
	})
	answer := func(v any) http.HandlerFunc {
		return func(rw http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(rw).Encode(v) }
	}
	r.router.Handle("GET /v1/projects", answer(contract.ProjectsResponse{}))
	r.router.Handle("GET /v1/values", answer(contract.ValuesView{}))                        // so that the .env files of a repository are looked at (values.md §4.5)
	r.router.Handle("PUT /v1/values/files", func(rw http.ResponseWriter, q *http.Request) { // and go
		var req contract.PutValuesFileRequest
		if err := json.NewDecoder(q.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		res := contract.PutValuesFileResponse{Copies: []contract.CopyResult{}}
		for _, c := range req.Copies {
			text := signedText(t, list.M[1], c)
			res.Copies = append(res.Copies, contract.CopyResult{To: text.To, Status: contract.CopyStored, Version: text.Version})
		}
		answer(res)(rw, q)
	})
	r.realSync = func(d contract.SyncDeps) (contract.Syncer, error) {
		d.Storage, d.Clock = w.hub, w.clock
		return lfsync.New(d)
	}
	e, _, errOut := w.env("daemon")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- Run(ctx, e) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("the daemon did not stop")
		}
	})
	c := control.NewClient(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	within(t, synced, "the daemon is ready", func() bool {
		st, err := c.Status(context.Background())
		if err != nil && len(errOut.String()) > 0 {
			t.Logf("daemon: %s", errOut)
		}
		return err == nil && st.Router.Connected
	})
	return w
}

func (w *reasonWorld) at(rel string) string { return filepath.Join(w.work, filepath.FromSlash(rel)) }

func (w *reasonWorld) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *reasonWorld) put(rel, text string) {
	w.t.Helper()
	w.must(os.MkdirAll(filepath.Dir(w.at(rel)), 0o755))
	w.must(os.WriteFile(w.at(rel), []byte(text), 0o644))
	w.wrote = append(w.wrote, rel)
}

func (w *reasonWorld) mode(rel string, mode os.FileMode) {
	w.t.Helper()
	w.must(os.Chmod(w.at(rel), mode))
	w.t.Cleanup(func() { os.Chmod(w.at(rel), 0o755) }) // the folder of the test can be deleted
}

func (w *reasonWorld) remove(rel string) { w.t.Helper(); w.must(os.RemoveAll(w.at(rel))) }

// repo is a repository with one commit on a branch, as git leaves it on the disk, and the ID of that commit.
func (w *reasonWorld) repo(name string) (commit string) {
	w.t.Helper()
	object := func(kind, text string) string {
		whole := fmt.Sprintf("%s %d\x00%s", kind, len(text), text)
		id := fmt.Sprintf("%x", sha1.Sum([]byte(whole)))
		var b bytes.Buffer
		z := zlib.NewWriter(&b)
		_, err := z.Write([]byte(whole))
		w.must(errors.Join(err, z.Close()))
		w.put(name+"/.git/objects/"+id[:2]+"/"+id[2:], b.String())
		return id
	}
	commit = object("commit", "tree "+object("tree", "")+"\nauthor A <a@example.com> 1700000000 +0000\ncommitter A <a@example.com> 1700000000 +0000\n\nfirst\n")
	w.put(name+"/.git/HEAD", "ref: refs/heads/main\n")
	w.put(name+"/.git/refs/heads/main", commit+"\n")
	w.put(name+"/readme.md", "# "+name+"\n")
	return commit
}

// movedIn has a folder come into the linked one as a whole, as from another disk: make fills it before, so the daemon never sees a half of it.
func (w *reasonWorld) movedIn(name string, make func(dir string)) {
	w.t.Helper()
	dir := filepath.Join(w.r.home, "made-"+name)
	w.must(os.MkdirAll(dir, 0o755))
	make(dir)
	w.must(os.Rename(dir, w.at(name)))
}

// tooBig puts a file there that is a byte bigger than one may be. It is made beside the folder, so that no smaller version goes up.
func (w *reasonWorld) tooBig(rel string) {
	w.t.Helper()
	made := filepath.Join(w.r.home, "made")
	w.must(os.WriteFile(made, nil, 0o644))
	w.must(os.Truncate(made, contract.MaxFileBytes+1))
	w.must(os.MkdirAll(filepath.Dir(w.at(rel)), 0o755))
	w.must(os.Rename(made, w.at(rel)))
}

// theirs has another machine write (or with text "" delete) a file, and this computer look for it at once.
func (w *reasonWorld) theirs(m *signtest.Machine, rel, text string) {
	w.t.Helper()
	w.commit(m, rel, text)
	w.rescan()
}

// commit is what m signs and sends: the folders that are not there, and the file.
func (w *reasonWorld) commit(m *signtest.Machine, rel, text string) {
	w.t.Helper()
	now := w.clock.Now().UnixMilli()
	change := contract.Change{Op: contract.OpDelete, Path: rel}
	if text != "" {
		sum := contract.CRC32Hex(crc32.ChecksumIEEE([]byte(text)))
		change = contract.PutFile(rel, nil, []contract.Chunk{{SHA256: w.hub.AddBlob([]byte(text)), Size: int64(len(text))}}, sum, now, false)
	}
	changes := []contract.Change{change}
	for dir := path.Dir(rel); dir != "." && !w.hubHas(dir); dir = path.Dir(dir) {
		changes = slices.Insert(changes, 0, contract.Mkdir(dir, nil, now))
	}
	for i := range changes {
		c, before := &changes[i], int64(0)
		c.Base = contract.BaseAbsent()
		if e, ok := w.hub.Entry(w.r.spaceID, c.Path); ok {
			c.Base, before = contract.BaseVersion(e.Version), e.Signed.Stamp
		} else if g, ok := w.hub.Gone(w.r.spaceID, c.Path); ok {
			before = g.Signed.Stamp
		}
		signed, err := m.SignChangeAt(w.r.spaceID, hubtest.EntryOf(*c), before, max(now, before+1))
		w.must(err)
		c.Signed = &signed
	}
	_, err := w.hub.As(m.ID, "").Commit(context.Background(), w.r.spaceID, contract.CommitRequest{IdempotencyKey: contract.NewULID(time.Now()), Changes: changes})
	w.must(err)
}

// env is a command as people get it: nothing that sleeps in this version is awake (contracts/launch.md).
func (w *reasonWorld) env(args ...string) (Env, *bytes.Buffer, *bytes.Buffer) {
	e, out, errOut := w.r.env("", args...)
	e.Environ = []string{"LUNAFOLD_TEST_HOOKS=1"}
	return e, out, errOut
}

func (w *reasonWorld) run(args ...string) (int, string, string) {
	e, out, errOut := w.env(args...)
	code := Run(context.Background(), e)
	return code, out.String(), errOut.String()
}

func (w *reasonWorld) rescan() {
	w.t.Helper()
	if code, _, errOut := w.run("sync", "rescan"); code != exitOK {
		w.t.Logf("sync rescan: exit %d %s", code, errOut)
	}
}

// keepOne waits for the second version of the file name, without its ending, that lies beside it, wants both texts whole, and deletes the second.
func (w *reasonWorld) keepOne(name string) {
	w.t.Helper()
	var copies []string
	var one, two []byte
	within(w.t, reasonLimit, "the second version of "+name, func() (both bool) {
		copies, _ = filepath.Glob(filepath.Join(w.work, filepath.FromSlash(name)+" (conflict*"))
		if len(copies) != 1 {
			return false
		}
		var err, other error // the one with the plain name comes a moment later
		one, err = os.ReadFile(copies[0])
		two, other = os.ReadFile(strings.Split(copies[0], " (conflict")[0] + filepath.Ext(copies[0]))
		return errors.Join(err, other) == nil
	})
	if len(one) == 0 || len(two) == 0 || bytes.Equal(one, two) {
		w.t.Fatalf("the two versions are %q and %q", one, two)
	}
	w.must(os.Remove(copies[0]))
}

func (w *reasonWorld) hubHas(rel string) bool {
	_, ok := w.hub.Entry(w.r.spaceID, rel)
	return ok
}

func (w *reasonWorld) here(rel string) bool {
	_, err := os.Lstat(w.at(rel))
	return err == nil
}

// status is what `lunafold status` prints: its first line, and the lines about what is not level.
func (w *reasonWorld) status() (first, rest string) {
	w.t.Helper()
	code, out, errOut := w.run("status")
	if code != exitOK {
		w.t.Fatalf("lunafold status: exit %d %s", code, errOut)
	}
	first, rest, _ = strings.Cut(filepath.ToSlash(out), "\n")
	return first, strings.ReplaceAll(rest, "Looking for your projects.\n", "") // the played hub never answers that question
}

// says waits until cond holds for the status, and gives its last text.
func (w *reasonWorld) says(limit time.Duration, cond func(first, rest string) bool) (text string, ok bool) {
	w.t.Helper()
	for end := time.Now().Add(limit); ; time.Sleep(100 * time.Millisecond) {
		first, rest := w.status()
		if cond(first, rest) {
			return first + "\n" + rest, true
		}
		if time.Now().After(end) {
			return first + "\n" + rest, false
		}
	}
}

func (w *reasonWorld) inSync(what string, limit time.Duration) {
	w.t.Helper()
	if text, ok := w.says(limit, func(first, rest string) bool { return strings.Contains(first, "~/work is in sync.") && rest == "" }); !ok {
		w.t.Fatalf("%s: the folder is not in sync:\n%s", what, text)
	}
}

const reasonLimit = 45 * time.Second

// wayOut is a sentence that tells the person what to do, whatever its words are: it begins with what to do, or has a command in it.
var wayOut = regexp.MustCompile(`(?m)(?:^\s*|[.:;,] |, then )(?:Rename|Give|Put|Take|Move|Delete|Remove|Close|Make room|Free|Add|add a line|Run|run|Turn on|Replace|Save|Correct|Repair|Export|Change|Update|Answer|Connect|Dump|Copy|Let|Compare|delete)\b|` + "`?lunafold (?:review|sync|doctor|projects|values|status)|npx lunafold")

// codeWord is a word of the code or of the wire, which no person has to read.
var codeWord = regexp.MustCompile(`\b[a-z]+_[a-z_]+\b|maxFileBytes|\brouter\b|\bnamespace\b|materializ`)

// reasonRow is one reason. make lets it happen in a folder that is in sync, and solve ends it, as the way out says. Two go another way than the
// sentence: the folder of the database server goes (no server makes a dump here), and the other machine takes the .git of the worktree away.
type reasonRow struct {
	name string
	on   string // the systems where it can happen, "" for all: "unix" is every one but Windows, "folds" those that take a.md for A.md
	// before runs while the folder is still level.
	before, make func(w *reasonWorld)
	file         string         // what has to stand there by its name
	why          *regexp.Regexp // the reason, in the words that a person would use; several are right
	way          *regexp.Regexp // nil: wayOut
	solve        func(w *reasonWorld)
	after        func(w *reasonWorld) bool // what is true once it is solved
	alone        bool                      // nothing else goes on meanwhile, so no file beside it is tried
	level        bool                      // it stays here for good, or it is on every machine: the folder is in sync all the same
	mixed        bool                      // the linked folder is one that a Mac or a PC has too, so a.md and A.md are one name
	limit        time.Duration             // for what looks at the disk every 15 s of real time; 0: reasonLimit
}

func (r reasonRow) here() bool {
	switch r.on {
	case "unix":
		return runtime.GOOS != "windows"
	case "folds":
		return runtime.GOOS != "linux"
	}
	return r.on == "" || r.on == runtime.GOOS
}

func words(s string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + s) }

func reasonRows() []reasonRow {
	goesUp := func(rel string) func(*reasonWorld) bool {
		return func(w *reasonWorld) bool { return w.hubHas(rel) }
	}
	comes := func(rel string) func(*reasonWorld) bool {
		return func(w *reasonWorld) bool { return w.here(rel) }
	}
	fakeKey := `{"env":{"SHOP_API_TOKEN":"FAKE-made-up-for-this-test-0123456789"}}`
	return []reasonRow{
		// What does not go up from this computer.
		{name: "a file that is too big", file: "film/raw.mov", why: words(`too big`),
			make:  func(w *reasonWorld) { w.tooBig("film/raw.mov") },
			solve: func(w *reasonWorld) { w.put(".lunafoldignore", "film/raw.mov\n") }, after: goesUp(".lunafoldignore")},
		{name: "a file of git that is too big", file: "shop", why: words(`too big`),
			before: func(w *reasonWorld) { w.repo("shop") },
			make:   func(w *reasonWorld) { w.tooBig("shop/.git/objects/pack/pack-1.pack") },
			solve:  func(w *reasonWorld) { w.remove("shop/.git/objects/pack/pack-1.pack") }},
		{name: "a file that nobody may read", on: "unix", file: "data/of-root.bin", why: words(`may not read|cannot be read|not allowed to read`),
			make:  func(w *reasonWorld) { w.put("data/of-root.bin", "closed"); w.mode("data/of-root.bin", 0) },
			solve: func(w *reasonWorld) { w.mode("data/of-root.bin", 0o644) }, after: goesUp("data/of-root.bin")},
		{name: "an ignore file that nobody may read", on: "unix", file: "new/.gitignore", why: words(`may not read|cannot be read|not allowed to read`),
			make: func(w *reasonWorld) {
				w.movedIn("new", func(dir string) {
					w.must(os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644))
					w.must(os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("x\n"), 0))
				})
			},
			solve: func(w *reasonWorld) { w.mode("new/.gitignore", 0o644) }, after: goesUp("new/a.txt")},
		{name: "a .env that nobody may read", on: "unix", file: "shop/.env", why: words(`cannot read|may not read`), level: true, limit: 2 * reasonLimit,
			before: func(w *reasonWorld) { w.repo("shop") },
			make:   func(w *reasonWorld) { w.must(os.WriteFile(w.at("shop/.env"), []byte("A=made-up\n"), 0)) },
			solve:  func(w *reasonWorld) { w.mode("shop/.env", 0o600) }},
		{name: "a .env that is no text", file: "shop/.env", why: words(`no plain text`), level: true, limit: 2 * reasonLimit,
			before: func(w *reasonWorld) { w.repo("shop") },
			make:   func(w *reasonWorld) { w.must(os.WriteFile(w.at("shop/.env"), []byte("A\x00=\x00b\x00"), 0o600)) },
			solve:  func(w *reasonWorld) { w.must(os.WriteFile(w.at("shop/.env"), []byte("A=made-up\n"), 0o600)) }},
		{name: "two names that are one on a Mac, where nobody may rename", on: "linux", file: "new/docs/read.md", why: words(`take its name for that of`), mixed: true,
			make: func(w *reasonWorld) {
				w.movedIn("new", func(dir string) {
					w.must(os.Mkdir(filepath.Join(dir, "docs"), 0o755))
					w.must(os.WriteFile(filepath.Join(dir, "docs", "Read.md"), []byte("one"), 0o644))
					w.must(os.WriteFile(filepath.Join(dir, "docs", "read.md"), []byte("two"), 0o644))
					w.must(os.Chmod(filepath.Join(dir, "docs"), 0o555))
				})
				w.t.Cleanup(func() { os.Chmod(w.at("new/docs"), 0o755) })
			},
			solve: func(w *reasonWorld) { // outside, so that the daemon does not rename it first
				away := filepath.Join(w.r.home, "away")
				w.must(os.Rename(w.at("new"), away))
				w.must(os.Chmod(filepath.Join(away, "docs"), 0o755))
				w.must(os.Rename(filepath.Join(away, "docs", "read.md"), filepath.Join(away, "docs", "other.md")))
				w.must(os.Rename(away, w.at("new")))
			}, after: goesUp("new/docs/other.md")},
		{name: "a changed file that a program holds", on: "windows", file: "shop/report.txt", why: words(`program`),
			before: func(w *reasonWorld) { w.put("shop/report.txt", "old") },
			make:   func(w *reasonWorld) { holdFile(w.t, w.at("shop/report.txt")); writeHeld(w.t, "newer and longer") },
			solve:  func(w *reasonWorld) { letGo(w.t) },
			after: func(w *reasonWorld) bool {
				e, ok := w.hub.Entry(w.r.spaceID, "shop/report.txt")
				return ok && e.Size == int64(len("newer and longer"))
			}},
		{name: "a folder that nobody may read", on: "unix", file: "data/closed", why: words(`may not read|cannot be read|not allowed to read`),
			make:  func(w *reasonWorld) { w.put("data/closed/a.txt", "closed"); w.mode("data/closed", 0) },
			solve: func(w *reasonWorld) { w.mode("data/closed", 0o755) }, after: goesUp("data/closed/a.txt")},
		{name: "a name that no other system can hold", on: "unix", file: `back\slash.txt`, why: words(`\bname\b`),
			make: func(w *reasonWorld) { w.put(`back\slash.txt`, "text") },
			solve: func(w *reasonWorld) {
				w.must(os.Rename(w.at(`back\slash.txt`), w.at("back-slash.txt")))
			}, after: goesUp("back-slash.txt")},
		// Linux takes no name of more than 255 bytes itself.
		{name: "a name that is too long", on: "folds", file: strings.Repeat("字", 80), why: words(`\bname\b`),
			make: func(w *reasonWorld) { w.put(strings.Repeat("字", 100)+".txt", "text") },
			solve: func(w *reasonWorld) {
				w.must(os.Rename(w.at(strings.Repeat("字", 100)+".txt"), w.at("short.txt")))
			}, after: goesUp("short.txt")},
		{name: "a name that the hub refuses", file: "keys/new-kind.txt", why: words(`\bname\b`),
			make: func(w *reasonWorld) {
				w.hub.refuses.Store("keys/new-kind.txt")
				w.put("keys/new-kind.txt", "text")
			},
			solve: func(w *reasonWorld) { w.must(os.Rename(w.at("keys/new-kind.txt"), w.at("keys/notes.txt"))) }, after: goesUp("keys/notes.txt")},
		{name: "a link that leads out of the folder", on: "unix", file: "shop/models", why: words(`link leads|leads out|outside|does not go along`), level: true,
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make: func(w *reasonWorld) {
				out := filepath.Join(w.r.home, "elsewhere")
				w.must(os.MkdirAll(out, 0o755))
				w.must(os.WriteFile(filepath.Join(out, "weights.bin"), []byte("weights"), 0o644))
				w.must(os.Symlink(out, w.at("shop/models")))
			},
			solve: func(w *reasonWorld) { w.remove("shop/models"); w.put("shop/models/weights.bin", "weights") }, after: goesUp("shop/models/weights.bin")},
		{name: "a folder that stands for another place", on: "windows", file: "shop/assets", why: words(`another place|another disk|ordinary (?:file|folder)|OneDrive`),
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make: func(w *reasonWorld) {
				out := filepath.Join(w.r.home, "elsewhere")
				w.must(os.MkdirAll(out, 0o755))
				if text, err := exec.Command("cmd", "/c", "mklink", "/J", w.at("shop/assets"), out).CombinedOutput(); err != nil {
					w.t.Fatalf("mklink: %v %s", err, text)
				}
			},
			solve: func(w *reasonWorld) { w.must(os.Remove(w.at("shop/assets"))); w.put("shop/assets/logo.svg", "logo") }, after: goesUp("shop/assets/logo.svg")},
		// The program is played by what it leaves on the disk while it changes the database: a -journal that is not finished.
		{name: "a database that is in use", file: "shop/app.db", why: words(`in use|open`), way: words(`clos`),
			make: func(w *reasonWorld) {
				w.put("shop/app.db-journal", "\xd9\xd5\x05\xf9\x20\xa1\x63\xd7how it was")
				w.put("shop/app.db", "SQLite format 3\x00"+strings.Repeat("rows", 1020))
			},
			solve: func(w *reasonWorld) { w.remove("shop/app.db-journal") }, after: goesUp("shop/app.db")},
		{name: "the folder of a database server", file: "shop/pgdata", why: words(`database server`), way: words(`dump`), level: true,
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make: func(w *reasonWorld) {
				w.put("shop/pgdata/base/1/1259", "rows")
				w.put("shop/pgdata/global/pg_control", "state")
				w.put("shop/pgdata/PG_VERSION", "18\n")
			},
			solve: func(w *reasonWorld) { w.remove("shop/pgdata") }},
		{name: "a lock that git left", file: "shop", why: words(`git`),
			before: func(w *reasonWorld) { w.repo("shop") },
			make: func(w *reasonWorld) {
				w.put("shop/.git/index.lock", "")
				w.put("shop/.git/refs/heads/new", w.repo("shop")+"\n")
			},
			solve: func(w *reasonWorld) { w.remove("shop/.git/index.lock") }, after: goesUp("shop/.git/refs/heads/new")},
		{name: "settings with a password in them", file: "shop/.claude/settings.json", why: words(`password|key|secret|token`),
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make:   func(w *reasonWorld) { w.put("shop/.claude/settings.json", fakeKey) },
			solve:  func(w *reasonWorld) { w.put("shop/.claude/settings.json", `{"model":"opus"}`) }, after: goesUp("shop/.claude/settings.json")},
		{name: "settings that nobody can read as such", file: "shop/.claude/settings.json", why: words(`not valid|JSON`),
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make:   func(w *reasonWorld) { w.put("shop/.claude/settings.json", `{"model":`) },
			solve:  func(w *reasonWorld) { w.put("shop/.claude/settings.json", `{"model":"opus"}`) }, after: goesUp("shop/.claude/settings.json")},
		{name: "a new project without room at the hub", file: "movie", why: words(`hub (?:is full|has no room)`), alone: true,
			make:  func(w *reasonWorld) { w.hub.room(true); w.put("movie/scene.txt", strings.Repeat("scene ", 1000)) },
			solve: func(w *reasonWorld) { w.hub.room(false); w.rescan() }, after: goesUp("movie/scene.txt")},
		{name: "a change without room at the hub", file: "shop/big.txt", why: words(`hub (?:is full|has no room)`), alone: true,
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make:   func(w *reasonWorld) { w.hub.room(true); w.put("shop/big.txt", strings.Repeat("row ", 1000)) },
			solve:  func(w *reasonWorld) { w.hub.room(false); w.rescan() }, after: goesUp("shop/big.txt")},
		{name: "a new project on a used-up day", file: "movie", why: words(`free (?:day|limit)`), way: words(`goes (?:up|on)|tries again`), alone: true,
			make:  func(w *reasonWorld) { w.hub.dayOver.Store(true); w.put("movie/scene.txt", "scene") },
			solve: func(w *reasonWorld) { w.hub.dayOver.Store(false); w.rescan() }, after: goesUp("movie/scene.txt")},
		{name: "a change on a used-up day", file: "shop/b.txt", why: words(`free (?:day|limit)`), way: words(`goes (?:up|on)|tries again`), alone: true,
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make:   func(w *reasonWorld) { w.hub.dayOver.Store(true); w.put("shop/b.txt", "b") },
			solve:  func(w *reasonWorld) { w.hub.dayOver.Store(false); w.rescan() }, after: goesUp("shop/b.txt")},
		{name: "the whole folder is missing", file: "~/work", why: words(`missing`), alone: true,
			make:  func(w *reasonWorld) { w.must(os.Rename(w.work, w.work+"-away")) },
			solve: func(w *reasonWorld) { w.must(os.Rename(w.work+"-away", w.work)) }},

		{name: "a file with the name of a key", file: "shop/key.pem", why: words(`its name says`), way: words(`\.env\b.*lunafold spaces allow-secret`), level: true,
			before: func(w *reasonWorld) { aPassword(w.t, w.list, "four words are good"); w.put("shop/a.txt", "a") },
			make:   func(w *reasonWorld) { w.put("shop/key.pem", "FAKE key") },
			solve: func(w *reasonWorld) { // the person's yes to `lunafold spaces allow-secret`
				ask := contract.HereAsk{Kind: contract.HereSecret, SpaceID: w.r.spaceID, Pattern: "shop/key.pem"}
				if said, err := hereYes(w.t, w.r, w.list, ask, "1", "four words are good"); err != nil {
					w.t.Fatalf("%v: %s", err, said)
				}
			}, after: goesUp("shop/key.pem")},

		// Both versions are on every machine, and the person has to know of the second one.
		{name: "a file that two computers changed", file: "shop/plan.md", why: words(`two versions`), level: true,
			before: func(w *reasonWorld) { w.put("shop/plan.md", "first") },
			make: func(w *reasonWorld) {
				w.hub.dayOver.Store(true) // what is written here does not go up before the other one is there
				w.put("shop/plan.md", "mine, and longer")
				w.commit(w.pc, "shop/plan.md", "theirs")
				w.hub.dayOver.Store(false)
				w.rescan()
			},
			solve: func(w *reasonWorld) { w.keepOne("shop/plan") }},

		// What another machine has and this one does not.
		{name: "a protected file of a server", file: "shop/.vscode/tasks.json", why: words(`protected`),
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make:   func(w *reasonWorld) { w.theirs(w.server, "shop/.vscode/tasks.json", `{"tasks":[]}`) },
			// A computer may write such a file. The way with `lunafold review` needs the person's yes: e2e/test/removed-permission.test.ts.
			solve: func(w *reasonWorld) { w.theirs(w.pc, "shop/.vscode/tasks.json", `{"tasks":[],"version":"2.0.0"}`) }, after: comes("shop/.vscode/tasks.json")},
		{name: "a folder that this user may not write", on: "unix", file: "shared/new.txt", why: words(`may not write|not allowed`),
			before: func(w *reasonWorld) { w.put("shared/a.txt", "a") },
			make:   func(w *reasonWorld) { w.mode("shared", 0o555); w.theirs(w.pc, "shared/new.txt", "new") },
			solve:  func(w *reasonWorld) { w.mode("shared", 0o755); w.rescan() }, after: comes("shared/new.txt")},
		{name: "two names that this disk takes for one", on: "folds", file: "notes.md", why: words(`same name|for that of another`),
			before: func(w *reasonWorld) { w.put("Notes.md", "mine") },
			make:   func(w *reasonWorld) { w.theirs(w.pc, "notes.md", "theirs") },
			solve: func(w *reasonWorld) {
				w.theirs(w.pc, "notes.md", "")
				w.theirs(w.pc, "other-notes.md", "theirs")
			}, after: comes("other-notes.md")},
		{name: "a name that Windows cannot hold", on: "windows", file: "src/aux.c", why: words(`windows`),
			before: func(w *reasonWorld) { w.put("src/main.c", "main") },
			make:   func(w *reasonWorld) { w.theirs(w.pc, "src/aux.c", "int x;") },
			solve: func(w *reasonWorld) {
				w.theirs(w.pc, "src/aux.c", "")
				w.theirs(w.pc, "src/auxiliary.c", "int x;")
			}, after: comes("src/auxiliary.c")},
		{name: "a file that a program holds", on: "windows", file: "shop/report.txt", why: words(`program|in use`),
			before: func(w *reasonWorld) { w.put("shop/report.txt", "old") },
			make: func(w *reasonWorld) {
				holdFile(w.t, w.at("shop/report.txt"))
				w.theirs(w.pc, "shop/report.txt", "newer")
			},
			solve: func(w *reasonWorld) { letGo(w.t); w.rescan() },
			after: func(w *reasonWorld) bool {
				text, _ := os.ReadFile(w.at("shop/report.txt"))
				return string(text) == "newer"
			}},
		{name: "a file whose contents the hub lost", file: "shop/lost.txt", why: words(`contents`),
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make: func(w *reasonWorld) {
				w.commit(w.pc, "shop/lost.txt", "gone")
				w.hub.DropBlob(w.hub.AddBlob([]byte("gone")))
				w.rescan()
			},
			solve: func(w *reasonWorld) { w.theirs(w.pc, "shop/lost.txt", "saved again") }, after: comes("shop/lost.txt")},
		{name: "a worktree whose repository lies elsewhere", file: "shop-fix", why: words(`repository`),
			before: func(w *reasonWorld) { w.put("shop/a.txt", "a") },
			make: func(w *reasonWorld) {
				w.theirs(w.pc, "shop-fix/.git", "gitdir: "+filepath.ToSlash(filepath.Join(w.r.home, "elsewhere", ".git", "worktrees", "fix"))+"\n")
			},
			solve: func(w *reasonWorld) { w.theirs(w.pc, "shop-fix/.git", "") }},
		{name: "a pipe in the place of a file", on: "unix", file: "shop/out.txt", why: words(`ordinary file|does not sync|no file`),
			before: func(w *reasonWorld) { w.put("shop/out.txt", "text") },
			make:   func(w *reasonWorld) { w.remove("shop/out.txt"); makePipe(w.t, w.at("shop/out.txt")) },
			// The text from before the pipe stays at the hub, so another one in its place makes two versions, and the person picks one (state.md §8.1).
			solve: func(w *reasonWorld) {
				w.remove("shop/out.txt")
				w.put("shop/out.txt", "text again")
				w.keepOne("shop/out")
			}, after: goesUp("shop/out.txt")},
	}
}

// oneComputer sets once what all daemons of this process share, since the rows start theirs at the same time.
func oneComputer(t *testing.T) {
	setApart(nil, "")
	was := setApart
	setApart = func([]string, string) {}
	t.Cleanup(func() { setApart = was })
}

func TestStatusNamesWhatDoesNotSync(t *testing.T) {
	oneComputer(t)
	for _, row := range reasonRows() {
		t.Run(row.name, func(t *testing.T) {
			if !row.here() {
				t.Skipf("only on %s: this system has no such case", row.on)
			}
			if row.on == "unix" && os.Getuid() == 0 {
				t.Skip("root may read and write everything, so run this as another user")
			}
			t.Parallel()
			w := newReasonWorld(t, runtime.GOOS == "linux" && !row.mixed || row.on == "folds")
			w.put("beside/first.txt", "first")
			if row.before != nil {
				row.before(w)
			}
			for _, rel := range w.wrote { // a status from before the first look says "in sync" too
				within(t, reasonLimit, rel+" goes up", func() bool { return w.hubHas(rel) })
			}
			w.inSync("before", reasonLimit)
			row.make(w)

			way := row.way
			if way == nil {
				way = wayOut
			}
			limit := max(row.limit, reasonLimit)
			missing := func(first, rest string) (out []string) {
				if !row.level && strings.Contains(first, "~/work is in sync.") && !strings.Contains(first, "Everything else in ~/work") {
					out = append(out, "it says that all is in sync")
				}
				if !strings.Contains(rest, row.file) {
					out = append(out, "no name ("+row.file+")")
				}
				if !row.why.MatchString(rest) {
					out = append(out, "no reason")
				}
				if !way.MatchString(rest) {
					out = append(out, "no way out")
				}
				if word := codeWord.FindString(strings.ReplaceAll(rest, row.file, "")); word != "" {
					out = append(out, "a word of the code: "+word)
				}
				return out
			}
			if text, ok := w.says(limit, func(first, rest string) bool { return len(missing(first, rest)) == 0 }); !ok {
				first, rest, _ := strings.Cut(text, "\n")
				t.Errorf("%s in the status:\n%s", strings.Join(missing(first, rest), ", "), text)
			} else {
				t.Logf("the status:\n%s", text)
			}

			// It holds nothing else up.
			if !row.alone {
				w.put("beside/second.txt", "second")
				within(t, reasonLimit, "the file beside it goes up", func() bool { return w.hubHas("beside/second.txt") })
			}

			// What is solved is not named any more.
			row.solve(w)
			w.inSync("solved", limit)
			if row.after != nil {
				within(t, reasonLimit, "the file syncs", func() bool { return row.after(w) })
			}
		})
	}
}

// A file that never stops changing is no reason to stay behind: it goes up again and again while a program writes it (state.md §12, busyFileSyncMs).
func TestAFileThatNeverStopsChangingGoesUp(t *testing.T) {
	w := newReasonWorld(t, runtime.GOOS == "linux")
	w.put("logs/run.log", "0\n")
	w.inSync("before", reasonLimit)
	stop, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for n := 1; ; n++ {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				os.WriteFile(w.at("logs/run.log"), bytes.Repeat([]byte("line\n"), n), 0o644)
			}
		}
	}()
	version := func() int64 { e, _ := w.hub.Entry(w.r.spaceID, "logs/run.log"); return e.Version }
	for i := range 3 {
		was := version()
		within(t, reasonLimit, "version "+string(rune('2'+i))+" of the file is at the hub", func() bool { return version() > was })
	}
	close(stop)
	<-ended
	text, err := os.ReadFile(w.at("logs/run.log"))
	w.must(err)
	within(t, reasonLimit, "the last text is at the hub", func() bool {
		e, _ := w.hub.Entry(w.r.spaceID, "logs/run.log")
		return e.Size == int64(len(text))
	})
	w.inSync("the program ended", reasonLimit)
}

// What a rule leaves out needs no line in the status, since nothing is wrong. But the guide has to say the rule (docs/guide/what-syncs.md).
func TestTheGuideNamesTheRulesThatLeaveAFileOut(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "guide", "what-syncs.md"))
	if err != nil {
		t.Fatal(err)
	}
	guide := strings.Join(strings.Fields(string(page)), " ")
	w := newReasonWorld(t, runtime.GOOS == "linux")
	w.put("shop/.gitignore", "exports/\n")
	w.put("shop/.lunafoldignore", "drafts/\n")
	w.repo("shop")
	w.put("shop/a.txt", "a")
	w.inSync("before", reasonLimit)
	for _, rule := range []struct {
		file string
		says *regexp.Regexp
	}{
		{"shop/exports/list.csv", words("`\\.gitignore`")},
		{"shop/drafts/one.md", words("`\\.lunafoldignore`")},
		{"shop/node_modules/x/index.js", words("`node_modules/`")},
		{"shop/.venv/bin/python", words("`\\.venv/`")},
		{"shop/__pycache__/a.pyc", words("`__pycache__/`")},
		{"shop/server.pem", words("`\\*\\.pem`")},
		{"shop/talk.key", words("`\\*\\.key`")},
		{"shop/credentials.json", words("`credentials\\.json`")},
		{"shop/main.tfstate", words("`\\*\\.tfstate`")},
		{"shop/.env", words("`\\.env` files")},
		{"shop/.git/hooks/pre-commit", words("git hooks")},
	} {
		w.put(rule.file, "text")
		if !rule.says.MatchString(guide) {
			t.Errorf("the guide does not say why %s stays (%s)", rule.file, rule.says)
		}
		defer func() {
			if w.hubHas(rule.file) {
				t.Errorf("%s went up", rule.file)
			}
		}()
	}
	if runtime.GOOS != "windows" { // a pipe and a socket have no contents that another machine could use
		makePipe(t, w.at("shop/jobs.pipe"))
		if !words(`sockets?\b.*\bpipes?|pipes?\b.*\bsockets?`).MatchString(guide) {
			t.Error("the guide does not say that a socket and a pipe stay")
		}
		defer func() {
			if w.hubHas("shop/jobs.pipe") {
				t.Error("the pipe went up")
			}
		}()
	}
	if !words("`?lunafold projects --keep-here").MatchString(guide) {
		t.Error("the guide does not say how a project stays on one computer")
	}
	w.put("shop/b.txt", "b")
	within(t, reasonLimit, "the file beside them goes up", func() bool { return w.hubHas("shop/b.txt") })
	// A later version may list some of them. All the same the folder is in sync.
	if text, ok := w.says(reasonLimit, func(first, _ string) bool { return strings.Contains(first, "~/work is in sync.") }); !ok {
		t.Errorf("what a rule leaves out keeps the folder from being in sync:\n%s", text)
	}
}
