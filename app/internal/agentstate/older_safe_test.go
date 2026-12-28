package agentstate_test

import (
	"bytes"
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What an old session takes with it, and what must never be lost of one (state.md §13.3 and §13.8, D-877, D-878).

// The files beside an old session go up too. One that the agent does not write for itself stays when a key is in it or in its
// name, and goes when the key is out again. No key is in anything that went up.
func TestTheFilesBesideAnOldSession(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook", envValue)
	id := oldSid
	lap.session(t, id, 200, prompt(t, "u1", lap.space, 1, "go"), reply(t, "a1", "msg_1", lap.space, 2, text("done")))
	dir := strings.TrimSuffix(lap.pathOf(id), ".jsonl")
	backup := claude.BackupHash(filepath.Join(lap.space, "config.js"))
	places := map[string]string{ // the stored path and the one here
		"dir/tool-results/r9.txt":        filepath.Join(dir, "tool-results", "r9.txt"),
		"dir/subagents/agent-1.jsonl":    filepath.Join(dir, "subagents", "agent-1.jsonl"),
		"file-history/" + backup + "@v1": filepath.Join(lap.cfg, "file-history", id, backup+"@v1"),
		"file-history/" + backup + "@v2": filepath.Join(lap.cfg, "file-history", id, backup+"@v2"),
		"uploads/notes.txt":              filepath.Join(lap.cfg, "uploads", id, "notes.txt"),
		"uploads/plain.txt":              filepath.Join(lap.cfg, "uploads", id, "plain.txt"),
		"uploads/" + plantedKey + ".txt": filepath.Join(lap.cfg, "uploads", id, plantedKey+".txt"),
		"uploads/film.bin":               filepath.Join(lap.cfg, "uploads", id, "film.bin"),
		"uploads/clean.bin":              filepath.Join(lap.cfg, "uploads", id, "clean.bin"),
	}
	noise := func(key string) string { // no text, and longer than one look at it
		b := make([]byte, 3<<20)
		r := rand.NewChaCha8([32]byte{1})
		_, _ = r.Read(b)
		copy(b[1<<20-20:], key) // across two looks
		return string(b)
	}
	for lp, content := range map[string]string{
		"dir/tool-results/r9.txt":        "API=" + envValue + "\nGITHUB_TOKEN=" + plantedKey + "\n",
		"dir/subagents/agent-1.jsonl":    prompt(t, "s1", lap.space, 5, "use "+plantedKey),
		"file-history/" + backup + "@v1": "const key = '" + plantedKey + "'\n",
		"file-history/" + backup + "@v2": "const key = process.env.KEY\n",
		"uploads/notes.txt":              "the value is " + envValue + "\n",
		"uploads/plain.txt":              "nothing\n",
		"uploads/" + plantedKey + ".txt": "nothing either\n",
		"uploads/film.bin":               noise(plantedKey),
		"uploads/clean.bin":              noise(""),
	} {
		writeFile(t, places[lp], content)
	}
	writeFile(t, filepath.Join(lap.cfg, "tasks", id, "1.json"), `{"subject":"use `+plantedKey+`"}`)
	if mayLink(t) {
		must(t, os.Symlink(filepath.Join(lap.home, plantedKey), filepath.Join(lap.cfg, "uploads", id, "link")))
	}
	lap.sync(t)
	lap.sync(t)
	stored := func() (out []string) {
		for _, lp := range w.storedUnder(t, "sessions/"+id+"/") {
			out = append(out, strings.TrimPrefix(lp, "sessions/"+id+"/"))
		}
		return out
	}
	want := []string{"dir/subagents/agent-1.jsonl", "dir/tool-results/r9.txt", "file-history/" + backup + "@v2", "transcript.jsonl",
		"uploads/clean.bin", "uploads/plain.txt"}
	if got := stored(); !slices.Equal(got, want) {
		t.Errorf("stored %q, want %q", got, want)
	}
	if text, _ := w.stored(t, "tasks/"+id+"/1.json"); !strings.Contains(text, "@@LF_SECRET:") {
		t.Errorf("its task is stored as %q", text)
	}
	st.noKey(t, envValue)
	st.noKey(t, plantedKey)

	writeFile(t, places["uploads/notes.txt"], "no value any more\n")
	if err := lap.s.Upload(context.Background(), id, contract.UploadFull); err != nil {
		t.Fatal(err)
	}
	if got := stored(); !slices.Contains(got, "uploads/notes.txt") || len(got) != len(want)+1 {
		t.Errorf("without its key the file is not stored: %q", got)
	}
}

// The values of a project's .env files are read before the first text of it goes up: of an old session, one of today and the
// setup. Each folder once.
func TestAProjectsValuesAreReadBeforeItsTextGoesUp(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	asked := map[string]int{}
	lap.deps.KeepOut = func(_ context.Context, folder string) {
		asked[folder]++
		tok, err := agentstate.NewTokenizer(lap.tok.Profile(), envValue, ownSecret)
		must(t, err)
		*lap.tok = *tok
	}
	lap.restart(t)
	lap.session(t, numbered(1), 40, prompt(t, "u1", lap.space, 1, "the value is "+envValue))
	lap.session(t, numbered(2), 1, prompt(t, "u1", lap.space, 1, "the value is "+envValue+", as plans/p.md says"))
	writeFile(t, filepath.Join(lap.cfg, "plans", "p.md"), "with "+envValue+"\n")
	for range 3 {
		lap.sync(t)
	}
	for i := 1; i <= 2; i++ {
		if got, ok := w.stored(t, transcriptOf(numbered(i))); !ok || !strings.Contains(got, agentstate.SecretToken(envValue)) {
			t.Errorf("session %d is stored as %.200q", i, got)
		}
	}
	st.noKey(t, envValue)
	if len(asked) != 1 || asked[lap.space] != 1 {
		t.Errorf("asked for %v", asked)
	}
}

// KEYCLOAK_REALM=other-project makes the name of a folder a value that is kept out. The sessions of that folder still lie where
// the agent looks for them, and the value goes out of every text that is no path of the folder.
func TestAValueThatIsAFoldersName(t *testing.T) {
	const own = "other-project"
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook", own)
	mini, _ := w.watched(t, otherID, "mini")
	id := oldSid
	at := func(d *device) string {
		cwd := filepath.Join(d.space, own)
		must(t, os.MkdirAll(cwd, 0o700))
		return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(cwd), id+".jsonl")
	}
	cwd := filepath.Dir(filepath.Join(lap.space, own, "x"))
	p := at(lap)
	writeFile(t, p, strings.ReplaceAll(prompt(t, "u1", cwd, 1, "the realm is "+own+", see "+cwd+"/main.go"), sid, id))
	long := w.clock.Now().Add(-40 * day)
	must(t, os.Chtimes(p, long, long))
	w.storage.SetSessionLease(id, 0, "", "", lap.id)
	lap.leases.SetRegistrar(id, true)
	lap.sync(t)
	if got, _ := w.stored(t, transcriptOf(id)); !strings.Contains(got, `/`+own+`"`) || strings.Contains(got, "realm is "+own) {
		t.Errorf("stored as %.400s", got)
	}
	mini.sync(t)
	if _, err := os.Stat(at(mini)); err != nil {
		t.Errorf("on the other computer the session is not where the agent looks for it: %v", err)
	}
}

// A server can write a session. A link in it that leads out of its folder is not made on a computer: the agent there would
// write through it.
func TestALinkOutOfASession(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	writeFile(t, filepath.Join(lap.home, ".zshrc"), "# mine\n")
	base, auto := "sessions/"+sid+"/", true
	line := prompt(t, "u1", "@@LF_SPACE:"+spaceID+"@@", 1, "hi")
	w.storage.SetSessionLease(sid, 1, machineID, machineID, machineID)
	changes := []contract.Change{contract.PutFile(base+"transcript.jsonl", contract.BaseAny(),
		[]contract.Chunk{{SHA256: w.storage.AddBlob([]byte(line)), Size: int64(len(line))}}, contract.CRC32Hex(crc(line)), w.clock.Now().UnixMilli(), false)}
	out := map[string]string{"file-history/aaaaaaaaaaaaaaaa@v1": "@@LF_HOME@@/.zshrc", "uploads/up": "../../../.zshrc", "uploads/all": "@@LF_HOME@@",
		"dir/tool-results/other": "../../" + oldSid + ".jsonl", "uploads/dots": "x/../../../../.zshrc"}
	for rel, to := range out {
		changes = append(changes, contract.PutSymlink(base+rel, contract.BaseAny(), to, 1))
	}
	changes = append(changes, contract.PutSymlink(base+"uploads/in", contract.BaseAny(), "sub/file.txt", 1))
	_, err := w.storage.As(machineID, "cloud").Commit(context.Background(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(w.clock.Now()),
		Epochs: map[string]int64{sid: 1}, Options: &contract.CommitOptions{AutoParents: &auto}, Changes: changes})
	must(t, err)
	for range 2 {
		lap.sync(t)
	}
	if _, err := os.Stat(lap.transcriptPath()); err != nil {
		t.Fatal("the session itself did not come")
	}
	if to, err := os.Readlink(filepath.Join(lap.cfg, "uploads", sid, "in")); mayLink(t) != (filepath.ToSlash(to) == "sub/file.txt") {
		t.Errorf("a link inside is %q %v", to, err)
	}
	dir := strings.TrimSuffix(lap.transcriptPath(), ".jsonl")
	for rel := range out {
		p := filepath.Join(dir, strings.TrimPrefix(rel, "dir/"))
		if top, rest, _ := strings.Cut(rel, "/"); top != "dir" {
			p = filepath.Join(lap.cfg, top, sid, rest)
		}
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s was made: %v", rel, err)
		}
	}
	if left := restoreLeft(lap); left != 0 {
		t.Errorf("%d bytes are still to come", left)
	}
}

func restoreLeft(d *device) (left int64) {
	for _, s := range d.s.Restore().Sessions {
		left += s.Left + s.LeftRest
	}
	return left
}

// A conversation from long ago that got a line just now is an old one, also when something sends it before the first pass.
func TestAnOldSessionThatWentOnJustNow(t *testing.T) {
	for _, way := range []string{"pass", "upload", "flush"} {
		t.Run(way, func(t *testing.T) {
			w := newWorld()
			lap, st := w.watched(t, laptopID, "MacBook")
			lap.session(t, oldSid, 40, strings.ReplaceAll(prompt(t, "u1", lap.space, 1, "the key is "+plantedKey), "2026-12-01", "2026-10-20"))
			now := w.clock.Now()
			must(t, os.Chtimes(lap.pathOf(oldSid), now, now))
			lap.restart(t)
			switch way {
			case "pass":
				lap.sync(t)
			case "upload":
				must(t, lap.s.Upload(context.Background(), oldSid, contract.UploadFull))
			case "flush":
				lap.leases.Grant(oldSid, 1)
				w.storage.SetSessionLease(oldSid, 1, lap.id, "", lap.id)
				_, err := lap.s.FlushSession(context.Background(), oldSid, 1)
				must(t, err)
			}
			if _, ok := w.stored(t, transcriptOf(oldSid)); !ok {
				t.Error("the session is not stored")
			}
			st.noKey(t, plantedKey)
		})
	}
}

// The lid closes behind the last words, before they went up, and opens weeks later.
func TestTheLastWordsBeforeALongSleep(t *testing.T) {
	for name, days := range map[string]int{"from before Lunafold": 60, "of last week": 3} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap, _ := w.watched(t, laptopID, "MacBook")
			lap.session(t, sid, days, prompt(t, "u1", lap.space, 1, "go"), reply(t, "a1", "msg_1", lap.space, 2, text("one")))
			lap.sync(t)
			lap.appendTranscript(t, prompt(t, "u2", lap.space, 3, "the last words"), reply(t, "a2", "msg_2", lap.space, 4, text("the last answer")))
			at := w.clock.Now()
			must(t, os.Chtimes(lap.pathOf(sid), at, at))
			lap.restart(t)
			w.clock.Advance(35 * day)
			for range 3 {
				lap.sync(t)
				w.clock.Advance(time.Minute)
			}
			if got, _ := w.stored(t, transcriptLP); !strings.Contains(got, "the last words") || !strings.Contains(got, "the last answer") {
				t.Errorf("stored without them: %.300q", got)
			}
			before := w.storage.Head(ns)
			for range 5 {
				w.clock.Advance(time.Hour)
				lap.sync(t)
			}
			if w.storage.Head(ns) != before {
				t.Error("it goes up again and again")
			}
		})
	}
}

// Without the agent's whole folder nobody deleted a conversation, so each comes back by itself. One that was deleted alone
// stays in the hub until somebody opens it.
func TestSessionsAfterAWipe(t *testing.T) {
	for name, wipe := range map[string]func(t *testing.T, d *device){
		"the folder is made again": func(t *testing.T, d *device) {
			must(t, os.RemoveAll(d.cfg))
			d.w.clock.Advance(time.Minute)
			d.run(t)
		},
		"all in it is deleted": func(t *testing.T, d *device) {
			list, err := os.ReadDir(d.cfg)
			must(t, err)
			for _, e := range list {
				must(t, os.RemoveAll(filepath.Join(d.cfg, e.Name())))
			}
		},
		"only the conversations": func(t *testing.T, d *device) { must(t, os.RemoveAll(filepath.Join(d.cfg, "projects"))) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap, _ := w.watched(t, laptopID, "MacBook")
			ages := []int{3, 20, 200}
			for i, days := range ages {
				lap.session(t, numbered(i), days, prompt(t, "u1", lap.space, 1, "talk"))
			}
			writeFile(t, filepath.Join(lap.cfg, "agents", "a.md"), "a\n")
			lap.sync(t)
			mini, _ := w.watched(t, otherID, "mini")
			writeFile(t, filepath.Join(mini.cfg, "agents", "a.md"), "a\n")
			mini.sync(t)
			for i := range ages {
				read(t, mini.pathOf(numbered(i)))
			}
			wipe(t, mini)
			writeFile(t, filepath.Join(mini.cfg, "settings.json"), `{"cleanupPeriodDays":3650}`)
			for range 3 {
				w.clock.Advance(10 * time.Minute)
				mini.sync(t)
			}
			whole := name != "only the conversations"
			for i, days := range ages {
				if _, ok := w.stored(t, transcriptOf(numbered(i))); !ok {
					t.Errorf("the session of %d days is gone from the hub", days)
				}
				if _, err := os.Stat(mini.pathOf(numbered(i))); (err == nil) != whole && days > contract.SessionRecentDays {
					t.Errorf("the session of %d days: %v", days, err)
				}
			}
			for _, x := range mini.s.Restore().Sessions {
				if _, err := os.Stat(mini.pathOf(x.ID)); x.Here && err != nil {
					t.Errorf("session %s counts as here, and it is not on the disk", x.ID)
				}
			}
		})
	}
}

// hubList is the storage client of a daemon: it can ask the hub for its sessions, which leaves the archived ones out.
type hubList struct {
	*watchedStorage
	list  []contract.SessionSummary
	asked int
}

func (l *hubList) ListSessions(context.Context) ([]contract.SessionSummary, error) {
	l.asked++
	return l.list, nil
}

// The hub's list leaves out an archived conversation: one look says that, and nobody asks again on an idle day.
func TestAnIdleDayAsksForNoSessions(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	lap.session(t, numbered(1), 20, prompt(t, "u1", lap.space, 1, "archived"))
	lap.session(t, numbered(2), 20, prompt(t, "u1", lap.space, 1, "not archived"))
	lap.sync(t)
	mini, st := w.watched(t, otherID, "mini")
	l := &hubList{watchedStorage: st, list: []contract.SessionSummary{{SessionID: numbered(2), SpaceID: spaceID}}}
	mini.deps.Storage = l
	mini.restart(t)
	mini.sync(t)
	if _, err := os.Stat(mini.pathOf(numbered(1))); err != nil {
		t.Error("the archived one did not come")
	}
	l.asked = 0
	for range 24 * 60 {
		w.clock.Advance(time.Minute)
		if more, err := mini.s.Older(context.Background()); more || err != nil {
			t.Fatalf("Older = %v, %v", more, err)
		}
	}
	if l.asked > 0 {
		t.Errorf("the list was read %d times", l.asked)
	}
	lap.session(t, numbered(3), 20, prompt(t, "u1", lap.space, 1, "a new one"))
	lap.sync(t)
	mini.sync(t)
	if l.asked != 1 {
		t.Errorf("for a new one the list was read %d times", l.asked)
	}
}

// A path of the workspace keeps the names in it, whatever counts as a value. Anything else does not.
func TestValuesInPaths(t *testing.T) {
	tok, err := agentstate.MacTokenizer(contract.PathProfile{Home: "/Users/me", Spaces: map[string]string{"spc_1": "/Users/me/dev"}}, "my-company", "s3cret-value")
	must(t, err)
	hidden := agentstate.SecretToken("my-company")
	for in, want := range map[string]string{
		"/Users/me/dev/my-company":           "@@LF_SPACE:spc_1@@/my-company",
		"/Users/me/dev/my-company/src/a.ts":  "@@LF_SPACE:spc_1@@/my-company/src/a.ts",
		"/Users/me/my-company":               "@@LF_HOME@@/" + hidden,
		"/Users/me/dev/my-company/run --all": "@@LF_SPACE:spc_1@@/" + hidden + "/run --all",
		"/Users/me/dev/a?token=s3cret-value": "@@LF_SPACE:spc_1@@/a?token=" + agentstate.SecretToken("s3cret-value"),
		"my-company":                         hidden,
	} {
		line := []byte(`{"cwd":"` + in + `"}`)
		if got := tok.TokenizeLine(line); !bytes.Equal(got, []byte(`{"cwd":"`+want+`"}`)) {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}
