package agentstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/keephere"
)

// A project that is kept on one computer: nothing that an agent leaves behind in it goes up or comes down
// (contracts/keep-here.md).

const keptID = "kep_1"

// at is t0 and sec seconds in ms, as ts is in a line.
func at(sec int) int64 { return t0.Add(time.Duration(sec) * time.Second).UnixMilli() }

// keeps gives d the store of the kept folders, with none in it.
func (d *device) keeps(t *testing.T) *keephere.Store {
	t.Helper()
	store, err := keephere.Open(t.TempDir())
	must(t, err)
	p := d.tok.Profile()
	p.Kept = store
	d.tok, err = agentstate.NewTokenizer(p, ownSecret)
	must(t, err)
	d.deps.Tokenizer = d.tok
	d.restart(t)
	return store
}

// keep closes the folder rel, or takes its entry one step further.
func (d *device) keep(t *testing.T, store *keephere.Store, rel string, state contract.KeepState, since int64) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Join(d.space, rel), 0o700))
	if len(store.List()) > 0 {
		d.again(t, store)
	}
	_, err := store.Keep(d.space, keephere.Folder{ID: keptID, SpaceID: spaceID, Path: rel, HubPath: rel, Since: since, State: state})
	must(t, err)
}

func (d *device) again(t *testing.T, store *keephere.Store) {
	t.Helper()
	must(t, store.Drop(keptID, d.space))
}

// in is a folder of the space.
func (d *device) in(rel string) string { return filepath.Join(d.space, filepath.FromSlash(rel)) }

// saysNothing fails when a request of d named the session id, or a text that went up did.
func (d *device) saysNothing(t *testing.T, st *watchedStorage, id string) {
	t.Helper()
	st.noKey(t, id)
	for _, lp := range d.w.storedUnder(t, "") {
		if strings.Contains(lp, id) {
			t.Errorf("%s is stored", lp)
		}
	}
	if n := len(d.w.events.Stored(id)); n > 0 {
		t.Errorf("%d events of the session went up", n)
	}
	if slices.Contains(d.registered(t), id) {
		t.Error("the session is registered")
	}
	for _, w := range d.s.Warnings() {
		if w.Details["sessionId"] == id {
			t.Errorf("the status names the session: %v", w)
		}
	}
}

func (d *device) registered(t *testing.T) (ids []string) {
	t.Helper()
	regs, err := d.s.Registrations(context.Background())
	must(t, err)
	for _, r := range regs {
		ids = append(ids, r.SessionID)
	}
	return ids
}

func (d *device) syncs(t *testing.T, id string) bool {
	t.Helper()
	_, stored := d.w.stored(t, transcriptOf(id))
	return stored && slices.Contains(d.registered(t), id)
}

// add writes lines at the end of a session of the space.
func (d *device) add(t *testing.T, id string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(d.pathOf(id), os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	_, err = f.WriteString(strings.ReplaceAll(strings.Join(lines, ""), sid, id))
	must(t, err)
	must(t, f.Close())
}

// Whatever ties a session to a kept folder: it stays, today's and an older one, also under a lease.
func TestASessionOfAKeptFolderStays(t *testing.T) {
	out := func(d *device, n int) string { return prompt(t, fmt.Sprint("u", n), d.space, n, "outside") }
	kept := func(d *device, n int) string { return prompt(t, fmt.Sprint("u", n), d.in("secret/api"), n, "inside") }
	for name, write := range map[string]func(d *device, id string, days int){
		"started in it":     func(d *device, id string, days int) { d.session(t, id, days, kept(d, 1), out(d, 2)) },
		"in it now":         func(d *device, id string, days int) { d.session(t, id, days, out(d, 1), kept(d, 2)) },
		"was in it between": func(d *device, id string, days int) { d.session(t, id, days, out(d, 1), kept(d, 2), out(d, 3)) },
		"only its helper": func(d *device, id string, days int) {
			writeFile(t, filepath.Join(strings.TrimSuffix(d.pathOf(id), ".jsonl"), "subagents", "agent-1.jsonl"), kept(d, 1))
			d.session(t, id, days, out(d, 1))
		},
	} {
		for _, days := range []int{0, 40} {
			for _, state := range []contract.KeepState{contract.KeepStopping, contract.KeepKept} {
				t.Run(fmt.Sprint(name, " ", days, " days ago ", state), func(t *testing.T) {
					w := newWorld()
					lap, st := w.watched(t, laptopID, "MacBook")
					store := lap.keeps(t)
					lap.keep(t, store, "secret", state, 0)
					write(lap, oldSid, days)
					if days == 0 {
						w.storage.SetSessionLease(oldSid, 1, lap.id, "", "")
						lap.leases.Grant(oldSid, 1)
					}
					text := read(t, lap.pathOf(oldSid))
					lap.session(t, numbered(1), days, out(lap, 1))
					lap.sync(t)
					must(t, lap.s.FlushAll(context.Background()))
					lap.saysNothing(t, st, oldSid)
					if !lap.syncs(t, numbered(1)) {
						t.Error("the session beside it does not sync")
					}
					if read(t, lap.pathOf(oldSid)) != text {
						t.Error("the conversation changed")
					}
				})
			}
		}
	}
}

// Lines in the folder from before the click are no reason, one after it is. The session has gone in and come back between
// two passes, so no pass ever sees it in there; and it stays private whatever it does next, and after a restart.
func TestOnlyALineSinceTheClickCounts(t *testing.T) {
	for _, since := range []int64{at(10), 0} {
		t.Run(fmt.Sprint("since ", since), func(t *testing.T) {
			w := newWorld()
			lap, st := w.watched(t, laptopID, "MacBook")
			store := lap.keeps(t)
			lap.keep(t, store, "secret", contract.KeepKept, since)
			first := lap.session(t, oldSid, 0, prompt(t, "u1", lap.space, 1, "outside"), prompt(t, "u2", lap.in("secret"), 2, "inside"),
				prompt(t, "u3", lap.space, 3, "outside again"))
			lap.sync(t)
			if since == 0 {
				lap.saysNothing(t, st, oldSid)
				return
			}
			if !lap.syncs(t, oldSid) {
				t.Fatal("a line from before the click made the session private")
			}
			was, _ := w.stored(t, transcriptOf(oldSid))
			lap.add(t, oldSid, prompt(t, "u4", lap.in("secret"), 20, "inside since"), prompt(t, "u5", lap.space, 21, "and out"))
			for range 2 {
				lap.sync(t)
				lap.add(t, oldSid, prompt(t, "u6", lap.space, 30, "more"))
				lap.restart(t)
			}
			if now, _ := w.stored(t, transcriptOf(oldSid)); now != was || !strings.Contains(first, "outside again") {
				t.Error("more of the session went up")
			}
			if slices.Contains(lap.registered(t), oldSid) {
				t.Error("the session is still registered")
			}
			if !slices.Contains(store.List()[0].Sessions, oldSid) {
				t.Error("the entry does not have the session")
			}
		})
	}
}

// While the folder is stopping any line counts, for now: what is not private once it is kept goes on, and what the folder
// got since the click never does. "Sync again" ends it.
func TestAStoppingFolderAndSyncAgain(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	store := lap.keeps(t)
	lap.keep(t, store, "secret", contract.KeepStopping, at(10))
	lap.session(t, numbered(1), 0, prompt(t, "u1", lap.space, 1, "out"), prompt(t, "u2", lap.in("secret"), 2, "before the click"), prompt(t, "u3", lap.space, 3, "out"))
	lap.session(t, numbered(2), 0, prompt(t, "u1", lap.space, 1, "out"), prompt(t, "u2", lap.in("secret"), 20, "after it"), prompt(t, "u3", lap.space, 21, "out"))
	lap.session(t, numbered(3), 40, prompt(t, "u1", lap.in("secret"), 1, "with "+plantedKey))
	lap.sync(t)
	for i := 1; i <= 3; i++ {
		lap.saysNothing(t, st, numbered(i))
	}
	if n := len(store.List()[0].Sessions); n > 0 {
		t.Errorf("%d sessions are noted while the folder only stops", n)
	}
	lap.keep(t, store, "secret", contract.KeepKept, at(10))
	lap.sync(t)
	if !lap.syncs(t, numbered(1)) {
		t.Error("the session with lines from before the click does not go on")
	}
	lap.saysNothing(t, st, numbered(2))
	lap.saysNothing(t, st, numbered(3))

	lap.again(t, store)
	lap.sync(t)
	for i := 1; i <= 3; i++ {
		if !lap.syncs(t, numbered(i)) {
			t.Errorf("session %d does not go up after Sync again", i)
		}
	}
	st.noKey(t, plantedKey)
}

// A session of today that was private goes through the filter too once its folder syncs again: nobody looked at it before.
func TestAfterSyncAgainKeysStayHere(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	store := lap.keeps(t)
	lap.keep(t, store, "secret", contract.KeepKept, at(10))
	lap.session(t, oldSid, 0, prompt(t, "u1", lap.space, 1, "known at the hub"))
	lap.sync(t)
	lap.add(t, oldSid, prompt(t, "u2", lap.in("secret"), 20, "the key is "+plantedKey))
	lap.sync(t)
	lap.again(t, store)
	lap.sync(t)
	if got, _ := w.stored(t, transcriptOf(oldSid)); !strings.Contains(got, "the key is") {
		t.Errorf("stored %q", got)
	}
	st.noKey(t, plantedKey)
}

// The rule comes in the middle of a reply. The flush of the release and every other way in send nothing, and none of them
// writes the stored conversation over the one here.
func TestEveryWayInAsks(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	store := lap.keeps(t)
	w.storage.SetSessionLease(oldSid, 1, lap.id, "", "")
	w.events.SetEpoch(oldSid, 1)
	lap.session(t, oldSid, 0, prompt(t, "u1", lap.in("secret"), 1, "go"))
	w.storage.SetSessionLease(oldSid, 1, lap.id, "", "")
	lap.leases.Grant(oldSid, 1)
	lap.run(t)
	was, ok := w.stored(t, transcriptOf(oldSid))
	events := len(w.events.Stored(oldSid))
	if !ok || events == 0 {
		t.Fatalf("before the click: stored %v, %d events", ok, events)
	}

	lap.keep(t, store, "secret", contract.KeepKept, at(10))
	lap.add(t, oldSid, reply(t, "a1", "m1", lap.in("secret"), 20, text("the middle of a reply")))
	mine := read(t, lap.pathOf(oldSid))
	ctx, puts := context.Background(), st.count()
	res, err := lap.s.FlushSession(ctx, oldSid, 1)
	if err != nil || res.Transcript == nil || res.Transcript.Size != int64(len(was)) {
		t.Errorf("the flush of the release: %+v %v", res, err)
	}
	for name, call := range map[string]func() error{
		"prepare": func() error { return lap.s.PrepareSession(ctx, oldSid, 1, contract.ResumeFrom{}, true) },
		"upload":  func() error { return lap.s.Upload(ctx, oldSid, contract.UploadFull) },
	} {
		if err := call(); !contract.IsCode(err, contract.CodeInvalidState) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	lap.leases.Lose(oldSid)
	w.storage.SetSessionLease(oldSid, 2, machineID, "", "")
	must(t, lap.s.OnStaleEpoch(ctx, oldSid, 2))
	lap.run(t)
	if now, _ := w.stored(t, transcriptOf(oldSid)); now != was || st.count() != puts || len(w.events.Stored(oldSid)) != events {
		t.Errorf("%d blobs and %d events went up", st.count()-puts, len(w.events.Stored(oldSid))-events)
	}
	if got := w.storedUnder(t, "conflicts/"); len(got) > 0 {
		t.Errorf("put aside at the hub: %q", got)
	}
	if read(t, lap.pathOf(oldSid)) != mine {
		t.Error("the conversation here changed")
	}
}

// Another computer writes on in a session that became private here: its version stays at the hub.
func TestNothingIsWrittenOverAPrivateSession(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	store := lap.keeps(t)
	lap.session(t, oldSid, 0, prompt(t, "u1", lap.space, 1, "out"))
	lap.sync(t)
	was, _ := w.stored(t, transcriptOf(oldSid))
	lap.keep(t, store, "secret", contract.KeepKept, at(10))
	lap.add(t, oldSid, prompt(t, "u2", lap.in("secret"), 20, "in"), prompt(t, "u3", lap.space, 21, "out"))
	mine := read(t, lap.pathOf(oldSid))
	w.storage.SetSessionLease(oldSid, 1, otherID, "", "")
	next := was + strings.ReplaceAll(lap.logical(t, prompt(t, "u9", lap.space, 30, "from elsewhere")), sid, oldSid)
	w.put(t, transcriptOf(oldSid), 1, next)
	lap.sync(t)
	if read(t, lap.pathOf(oldSid)) != mine {
		t.Error("the stored version replaced the private one")
	}
	if now, _ := w.stored(t, transcriptOf(oldSid)); now != next {
		t.Error("the stored version changed")
	}
}

// put stores text at lp as the other computer.
func (w *world) put(t *testing.T, lp string, epoch int64, text string) {
	t.Helper()
	sum, auto := w.storage.AddBlob([]byte(text)), true
	req := contract.CommitRequest{IdempotencyKey: contract.NewULID(w.clock.Now()), Options: &contract.CommitOptions{AutoParents: &auto},
		Changes: []contract.Change{contract.PutFile(lp, contract.BaseAny(), []contract.Chunk{{SHA256: sum, Size: int64(len(text))}},
			contract.CRC32Hex(crc(text)), w.clock.Now().UnixMilli(), false)}}
	if epoch > 0 {
		req.Epochs = map[string]int64{oldSid: epoch}
	}
	_, err := w.storage.As(otherID, "mini").Commit(context.Background(), ns, req)
	must(t, err)
}

// memoryOf is a memory file of the project at rel on this device, and where it is stored.
func (d *device) memoryOf(rel, name string) (dp, lp string) {
	key := strings.ReplaceAll(rel, "/", "%2F")
	lp = "memory/" + spaceID + "/" + key + "/" + name
	return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(d.in(rel)), "memory", name), lp
}

// The memory of a kept project goes neither way, and no delete of it does. While the folder stops, what is missing here
// still comes. After "Sync again" what was written meanwhile goes up, and what was deleted comes back.
func TestTheMemoryOfAKeptProject(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	mini, _ := w.watched(t, otherID, "mini")
	for _, d := range []*device{lap, mini} {
		must(t, os.MkdirAll(d.in("secret/.git"), 0o700))
	}
	store := lap.keeps(t)
	stays, staysLP := lap.memoryOf("secret", "stays.md")
	gone, goneLP := lap.memoryOf("secret", "gone.md")
	dropped, droppedLP := lap.memoryOf("secret", "dropped.md")
	beside, _ := lap.memoryOf("open", "note.md")
	for _, p := range []string{stays, gone, dropped} {
		writeFile(t, p, "one\n")
	}
	must(t, os.MkdirAll(lap.in("open/.git"), 0o700))
	scan := func(d *device) {
		w.clock.Advance(contract.FullRescanIntervalS*time.Second + time.Second)
		d.sync(t)
	}
	scan(lap)
	scan(mini)

	lap.keep(t, store, "secret", contract.KeepStopping, at(10))
	theirs, _ := mini.memoryOf("secret", "theirs.md")
	writeFile(t, theirs, "from the mini\n")
	writeFile(t, stays, "two\n")
	scan(mini)
	scan(lap)
	here, _ := lap.memoryOf("secret", "theirs.md")
	if read(t, here) != "from the mini\n" {
		t.Error("what was missing did not come while the folder stopped")
	}
	if got, _ := w.stored(t, staysLP); got != "one\n" {
		t.Errorf("a memory went up while the folder stopped: %q", got)
	}

	lap.keep(t, store, "secret", contract.KeepKept, at(10))
	must(t, os.Remove(gone))
	there, _ := mini.memoryOf("secret", "dropped.md") // the mini has not heard of the click
	must(t, os.Remove(there))
	writeFile(t, theirs, "from the mini, again\n")
	writeFile(t, beside, "open\n")
	mine, mineLP := lap.memoryOf("secret", "mine.md")
	writeFile(t, mine, "mine\n")
	scan(mini)
	scan(mini) // the second look at a file that is gone says so
	scan(lap)
	if got, ok := w.stored(t, staysLP); !ok || got != "one\n" {
		t.Errorf("the stored memory is %q %v", got, ok)
	}
	if _, ok := w.stored(t, goneLP); !ok {
		t.Error("the delete of a kept project's memory went up")
	}
	if _, ok := w.stored(t, mineLP); ok {
		t.Error("a new memory of a kept project went up")
	}
	if _, ok := w.stored(t, droppedLP); ok || read(t, dropped) != "one\n" {
		t.Errorf("a memory that was deleted elsewhere: at the hub %v, here %q", ok, read(t, dropped))
	}
	if read(t, here) != "from the mini\n" {
		t.Error("a memory of a kept project came down")
	}
	if _, lp := lap.memoryOf("open", "note.md"); !slices.Contains(w.storedUnder(t, "memory/"), lp) {
		t.Error("the memory of the project beside it did not go up")
	}
	if got := w.storedUnder(t, "conflicts/"); len(got) > 0 {
		t.Errorf("put aside at the hub: %q", got)
	}

	lap.again(t, store)
	scan(lap)
	if got, _ := w.stored(t, staysLP); got != "two\n" {
		t.Errorf("after Sync again the memory is stored as %q", got)
	}
	if got, _ := w.stored(t, mineLP); got != "mine\n" {
		t.Errorf("after Sync again the new memory is stored as %q", got)
	}
	if read(t, gone) != "one\n" || read(t, here) != "from the mini, again\n" {
		t.Error("after Sync again the stored memory does not come")
	}
}

// A plan and a task list go up only when a session that syncs names them and no private one does.
func TestOnlyPlansOfSessionsThatSync(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	store := lap.keeps(t)
	lap.keep(t, store, "secret", contract.KeepKept, at(0))
	for _, name := range []string{"slug-open", "text-open", "both", "slug-secret", "text-secret", "helper-secret", "outside", "nobody"} {
		writeFile(t, filepath.Join(lap.cfg, "plans", name+".md"), "the plan "+name+"\n")
	}
	for _, list := range []string{numbered(1), numbered(2), numbered(3), "team-open", "team-secret", "team-nobody"} {
		writeFile(t, filepath.Join(lap.cfg, "tasks", list, "1.json"), `{"subject":"the list `+list+`"}`)
	}
	slug := func(line, name string) string {
		var v map[string]any
		must(t, json.Unmarshal([]byte(line), &v))
		v["slug"] = name
		b, err := json.Marshal(v)
		must(t, err)
		return string(b) + "\n"
	}
	lap.session(t, numbered(1), 0, slug(prompt(t, "u1", lap.space, 1, "look at ~/.claude/plans/text-open.md, plans/both.md and tasks/team-open/1.json"), "slug-open"))
	lap.session(t, numbered(2), 0, slug(prompt(t, "u1", lap.in("secret"), 1, `see plans/text-secret.md. And "plans/both.md", tasks/team-secret`), "slug-secret"))
	writeFile(t, filepath.Join(strings.TrimSuffix(lap.pathOf(numbered(2)), ".jsonl"), "subagents", "agent-1.jsonl"), prompt(t, "s1", lap.in("secret"), 1, "plans/helper-secret.md"))
	lap.session(t, numbered(3), 0, prompt(t, "u1", lap.home, 1, "in no space: plans/outside.md"))
	lap.sync(t)
	want := []string{"plans/slug-open.md", "plans/text-open.md"}
	if got := w.storedUnder(t, "plans/"); !slices.Equal(got, want) {
		t.Errorf("plans stored: %q, want %q", got, want)
	}
	want = []string{"tasks/" + numbered(1) + "/1.json", "tasks/team-open/1.json"}
	if got := w.storedUnder(t, "tasks/"); !slices.Equal(got, want) {
		t.Errorf("lists stored: %q, want %q", got, want)
	}
	for _, text := range []string{"secret", numbered(2), numbered(3), "nobody", "the plan both"} {
		st.noKey(t, text)
	}

	// Another computer's version still comes over an unchanged plan, never over one with something of its own.
	lap.add(t, numbered(1), prompt(t, "u2", lap.in("secret"), 5, "in"))
	writeFile(t, filepath.Join(lap.cfg, "plans", "text-open.md"), "changed here\n")
	w.put(t, "plans/slug-open.md", 0, "from the mini\n")
	w.put(t, "plans/text-open.md", 0, "from the mini\n")
	w.clock.Advance(time.Minute)
	lap.sync(t)
	if got := read(t, filepath.Join(lap.cfg, "plans", "slug-open.md")); got != "from the mini\n" {
		t.Errorf("the unchanged plan is %q", got)
	}
	if got := read(t, filepath.Join(lap.cfg, "plans", "text-open.md")); got != "changed here\n" {
		t.Errorf("the changed plan is %q", got)
	}
	st.noKey(t, "changed here")
}

// The entry of a kept project in ~/.claude.json: not sent, and nobody hears of it; the stored one stays, and so does each
// computer's own. After "Sync again" it goes up, though the file did not change.
func TestTheSettingsEntryOfAKeptProject(t *testing.T) {
	f := newFleet()
	lap, mini := f.laptop(t, laptopID, "MacBook", nil), f.laptop(t, otherID, "mini", nil)
	st := &watchedStorage{Storage: f.storage.As(laptopID, "MacBook"), sent: map[string][]byte{}}
	lap.deps.Storage = struct {
		*watchedStorage
		contract.DeviceLister
	}{st, &fleetHub{lap.hub, f}}
	stores := map[*computer]*keephere.Store{lap: lap.keeps(t), mini: mini.keeps(t)}
	entry := func(c *computer, rel, server string) string {
		return fmt.Sprintf(`"%s":{"hasTrustDialogAccepted":true,"mcpServers":{"%s":{"command":"node"}}}`, inJSON(c.in(rel)), server)
	}
	const file, lp = "~/.claude.json", "config/claude.json"
	settings := func(entries ...string) string { return `{"projects":{` + strings.Join(entries, ",") + `}}` }
	lap.write(t, file, settings(entry(lap, "known", "old-server"), entry(lap, "open", "open-server")))
	f.meet(t, lap, mini)
	theirs := mini.read(t, file)
	if got, _ := f.stored(t, lp); !strings.Contains(got, "old-server") || !strings.Contains(theirs, "old-server") {
		t.Fatalf("stored %q, on the mini %q", got, theirs)
	}
	for c, store := range stores {
		c.keep(t, store, "known", contract.KeepKept, at(0))
		must(t, os.MkdirAll(c.in("new"), 0o700))
		_, err := store.Keep(c.space, keephere.Folder{ID: "kep_2", SpaceID: spaceID, Path: "new", State: contract.KeepKept})
		must(t, err)
	}
	mine := settings(entry(lap, "known", "new-server"), entry(lap, "open", "open-server-2"),
		strings.Replace(entry(lap, "new", "private-server"), `"node"`, `"node","env":{"API_TOKEN":"`+plantedKey+`"}`, 1))
	lap.write(t, file, mine)
	f.meet(t, lap, mini)
	got, _ := f.stored(t, lp)
	theirs = mini.read(t, file)
	for where, text := range map[string]string{"stored": got, "on the mini": theirs} {
		if !strings.Contains(text, "old-server") || !strings.Contains(text, "open-server-2") {
			t.Errorf("%s: %q", where, text)
		}
	}
	for _, text := range []string{"new-server", "private-server", "/new", plantedKey} {
		st.noKey(t, text)
	}
	if text := lap.read(t, file); !strings.Contains(text, "new-server") || !strings.Contains(text, "private-server") || strings.Contains(text, "old-server") {
		t.Errorf("the file here is %q", text)
	}
	for c, store := range stores {
		must(t, store.Drop("kep_2", c.space))
		c.again(t, store)
	}
	f.meet(t, lap, mini)
	if got, _ := f.stored(t, lp); !strings.Contains(got, "new-server") || !strings.Contains(got, "private-server") {
		t.Errorf("after Sync again: %q", got)
	}
	st.noKey(t, plantedKey)
}

// Before the welcome of this connection nobody knows what another computer closed: nothing goes, and nothing comes.
func TestNothingGoesBeforeTheWelcome(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	lap.keeps(t)
	lap.session(t, numbered(1), 0, prompt(t, "u1", lap.space, 1, "today"))
	lap.session(t, numbered(2), 40, prompt(t, "u1", lap.space, 1, "long ago"))
	memory, _ := lap.memoryOf("_root", "note.md")
	writeFile(t, filepath.Join(filepath.Dir(memory), "note.md"), "note\n")
	router := fakes.NewRouter()
	hello, _ := lap.deps.Router.Welcome()
	lap.deps.Router = router
	lap.restart(t)
	head := w.storage.Head(ns)
	w.clock.Advance(time.Minute)
	lap.sync(t)
	ctx := context.Background()
	must(t, lap.s.SyncConfig(ctx)) // the settings of a device wait for their first welcome without a word
	_, err := lap.s.Apply(ctx)
	must(t, err)
	for name, call := range map[string]func() error{
		"flush all": func() error { return lap.s.FlushAll(ctx) },
		"folder":    func() error { _, _, err := lap.s.InFolder(ctx, spaceID, "secret"); return err },
	} {
		if err := call(); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if now := w.storage.Head(ns); st.count() > 0 || now != head {
		t.Fatalf("%d blobs went up, and the head went from %d to %d", st.count(), head, now)
	}
	router.SetWelcome(hello)
	lap.sync(t)
	for i := 1; i <= 2; i++ {
		if !lap.syncs(t, numbered(i)) {
			t.Errorf("session %d does not go up after the welcome", i)
		}
	}
}

// The values of a kept project's .env files stay out of every other conversation.
func TestAKeptProjectsValuesStayOut(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	store := lap.keeps(t)
	lap.keep(t, store, "secret", contract.KeepKept, at(0))
	lap.deps.KeepOut = func(_ context.Context, folder string) {
		if folder != lap.in("secret") {
			return
		}
		tok, err := agentstate.NewTokenizer(lap.tok.Profile(), envValue, ownSecret)
		must(t, err)
		*lap.tok = *tok
	}
	lap.restart(t)
	lap.session(t, numbered(1), 0, prompt(t, "u1", lap.in("secret"), 1, "here"))
	lap.session(t, numbered(2), 0, prompt(t, "u1", lap.space, 1, "the value is "+envValue))
	lap.sync(t)
	if got, _ := w.stored(t, transcriptOf(numbered(2))); !strings.Contains(got, agentstate.SecretToken(envValue)) {
		t.Errorf("stored %q", got)
	}
	st.noKey(t, envValue)
	lap.saysNothing(t, st, numbered(1))
}

// What is stored of a kept folder is left out before anything of it is downloaded, on a computer and on a server. While
// the folder only stops, it still comes.
func TestNothingOfAKeptPlaceIsLoaded(t *testing.T) {
	for _, role := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		for _, state := range []contract.KeepState{contract.KeepKept, contract.KeepStopping} {
			t.Run(fmt.Sprint(role, " ", state), func(t *testing.T) {
				if role == contract.DeviceMachine {
					serverRunsHere(t)
				}
				w := newWorld()
				lap, _ := w.watched(t, laptopID, "MacBook")
				lap.session(t, numbered(1), 0, prompt(t, "u1", lap.in("secret"), 1, "in a kept folder"))
				lap.session(t, numbered(2), 0, prompt(t, "u1", lap.space, 1, "beside it"))
				lap.sync(t)
				l := &hubList{list: []contract.SessionSummary{{SessionID: numbered(1), SpaceID: spaceID, Cwd: "secret"}, {SessionID: numbered(2), SpaceID: spaceID}}}
				agentstate.ShowDisk(t, 80<<30, 100<<30)
				mini := w.device(t, role, otherID, "mini", "work/app", func(x *contract.AgentDeps) {
					l.watchedStorage = &watchedStorage{Storage: w.storage.As(otherID, "mini"), sent: map[string][]byte{}}
					x.Storage = l
				})
				store := mini.keeps(t)
				mini.keep(t, store, "secret", state, at(0))
				loaded := 0
				l.before = func(_ context.Context, request string) error {
					if request == "get" {
						loaded++
					}
					return nil
				}
				mini.sync(t)
				first := filepath.Join(mini.cfg, "projects", mini.a.ProjectDirName(mini.in("secret")), numbered(1)+".jsonl")
				_, err := os.Stat(first)
				if (err == nil) != (state == contract.KeepStopping) {
					t.Errorf("the conversation of the folder: %v", err)
				}
				want := map[contract.KeepState]int{contract.KeepKept: 1, contract.KeepStopping: 2}[state]
				if role == contract.DeviceMachine {
					want++ // the settings of the computer
				}
				if loaded != want {
					t.Errorf("%d downloads, want %d", loaded, want)
				}
				read(t, mini.pathOf(numbered(2)))
				mini.again(t, store)
				mini.sync(t)
				read(t, first)
			})
		}
	}
}

// Where the hub does not say the place of a conversation, as of an archived one, the text says it: it is loaded once and
// not put here, and no error names the folder.
func TestAKeptPlaceThatOnlyTheTextSays(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	mini, st := w.watched(t, otherID, "mini")
	lap.session(t, oldSid, 0, prompt(t, "u1", lap.in("secret"), 1, "in a kept folder"))
	lap.sync(t)
	store := mini.keeps(t)
	mini.keep(t, store, "secret", contract.KeepKept, at(0))
	loaded := 0
	st.before = func(_ context.Context, request string) error {
		if request == "get" {
			loaded++
		}
		return nil
	}
	for range 3 {
		mini.sync(t)
		w.clock.Advance(time.Hour)
		mini.restart(t)
	}
	first := filepath.Join(mini.cfg, "projects", mini.a.ProjectDirName(mini.in("secret")), oldSid+".jsonl")
	if _, err := os.Stat(first); err == nil || loaded != 1 {
		t.Errorf("on the disk: %v, %d downloads", err == nil, loaded)
	}
	mini.again(t, store)
	mini.sync(t)
	read(t, first)
}

// What the hub has of a folder, and whether some of it still comes.
func TestInFolder(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	mini, st := w.watched(t, otherID, "mini")
	for _, rel := range []string{"talk", "Notes"} {
		must(t, os.MkdirAll(lap.in(rel+"/.git"), 0o700))
	}
	lap.session(t, numbered(1), 0, prompt(t, "u1", lap.in("talk/api"), 1, "a conversation"))
	lap.session(t, numbered(2), 0, prompt(t, "u1", lap.space, 1, "out"), prompt(t, "u2", lap.in("between"), 2, "in"), prompt(t, "u3", lap.space, 3, "out"))
	note, _ := lap.memoryOf("Notes", "note.md")
	writeFile(t, note, "note\n")
	writeFile(t, filepath.Join(lap.home, ".claude.json"), fmt.Sprintf(`{"projects":{"%s":{"hasTrustDialogAccepted":true}}}`, inJSON(lap.in("trusted"))))
	w.clock.Advance(contract.FullRescanIntervalS*time.Second + time.Second) // the look for projects
	lap.sync(t)
	l := &hubList{watchedStorage: st, list: []contract.SessionSummary{{SessionID: numbered(1), SpaceID: spaceID, Cwd: "talk/api"}, {SessionID: numbered(2), SpaceID: spaceID}}}
	mini.deps.Storage = l
	mini.keeps(t)
	ask := func(d *device, rel string, known, coming bool) {
		t.Helper()
		if k, c, err := d.s.InFolder(context.Background(), spaceID, rel); err != nil || k != known || c != coming {
			t.Errorf("%s of %s: known %v, coming %v, %v; want %v and %v", rel, d.name, k, c, err, known, coming)
		}
	}
	ask(lap, "talk", true, false)
	ask(lap, "between", true, false) // only a line of the copy here says it
	ask(lap, "notes", true, false)   // the disk of a Mac or a PC does not tell the two names apart
	ask(lap, "trusted", true, false)
	ask(lap, "tal", false, false)
	ask(lap, "nothing", false, false)
	ask(mini, "talk", true, true)
	ask(mini, "talk/api", true, true)
	ask(mini, "nothing", false, false)
	ask(mini, "Notes", true, true)
	mini.sync(t)
	ask(mini, "talk", true, false)
	ask(mini, "Notes", true, false)
	if _, _, err := mini.s.InFolder(context.Background(), "spc_other", "talk"); err != nil {
		t.Error(err)
	}
}

// neverStored is a hub that has nothing of this agent yet.
type neverStored struct{ *watchedStorage }

func (neverStored) Index(context.Context, string, contract.IndexOptions) (contract.IndexPage, error) {
	return contract.IndexPage{}, contract.NewError(contract.CodeNotFound, "no such namespace")
}

func (neverStored) Changes(context.Context, string, int64, contract.ChangesOptions) (contract.ChangesPage, error) {
	return contract.ChangesPage{}, contract.NewError(contract.CodeNotFound, "no such namespace")
}

// A hub that never had anything of an agent has nothing of the folder either: the click does not wait for it.
func TestInFolderOfAnAgentThatNobodyUsed(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	lap.deps.Storage = neverStored{st}
	lap.keeps(t)
	if known, coming, err := lap.s.InFolder(context.Background(), spaceID, "secret"); known || coming || err != nil {
		t.Errorf("known %v, coming %v, %v", known, coming, err)
	}
}
