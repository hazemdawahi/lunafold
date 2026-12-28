package agentstate_test

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/codex"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// Two sessions out of one (state.md §13.9), for Claude and for Codex, in a real folder.

const codexSid = "019ad95a-d500-7a31-8f02-5d6e7f8091a2"

// killable is an adapter whose process dies at the question numbered dies: splitOff asks where a file goes before it
// writes each one.
type killable struct {
	contract.AgentAdapter
	asked, dies int
}

type killed struct{}

func (k *killable) SessionDevicePath(sid, cwd, rest string) (string, bool) {
	if k.asked++; k.asked == k.dies {
		panic(killed{})
	}
	return k.AgentAdapter.(agentstate.Placer).SessionDevicePath(sid, cwd, rest)
}

func (k *killable) SharedDevicePath(lp string, spaces []contract.LocalSpace) (string, bool) {
	return k.AgentAdapter.(agentstate.Placer).SharedDevicePath(lp, spaces)
}

func (k *killable) TranscriptCwd(text []byte) string {
	return k.AgentAdapter.(agentstate.Placer).TranscriptCwd(text)
}

func (k *killable) Said(lines []byte) bool {
	return k.AgentAdapter.(agentstate.SaidChecker).Said(lines)
}

func (k *killable) DeviceRoots() []string {
	return k.AgentAdapter.(agentstate.DeviceRooter).DeviceRoots()
}

func (k *killable) Split(sid string, text []byte, seed [16]byte, suffix string) (string, []byte, error) {
	return k.AgentAdapter.(contract.SessionSplitter).Split(sid, text, seed, suffix)
}

// splitRig is one computer with a session that went its own way.
type splitRig struct {
	sid, path string
	root      string // of the session files
	shared    string // the lines that both computers have
	say       func(text string) string
	kill      *killable
	deps      contract.AgentDeps
	s         *agentstate.Sync
	files     int // of the session's own files, which the second one gets too
}

func (r *splitRig) restart(t *testing.T) {
	t.Helper()
	s, err := agentstate.NewSync(r.deps)
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
}

// split does what a pass does with a copy whose own lines are own.
func (r *splitRig) split(t *testing.T, own ...string) (bool, error) {
	t.Helper()
	writeFile(t, r.path, r.shared+strings.Join(own, ""))
	return r.s.SplitOff(t.Context(), r.sid, r.path, []byte(r.shared+strings.Join(own, "")), []byte(strings.Join(own, "")))
}

func (r *splitRig) mustSplit(t *testing.T, own ...string) {
	t.Helper()
	if made, err := r.split(t, own...); err != nil || !made {
		t.Fatalf("made %v, %v", made, err)
	}
}

var sessionFile = regexp.MustCompile(`([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})\.jsonl$`)

// seconds are the sessions on the disk but the first one, by id.
func (r *splitRig) seconds(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if m := sessionFile.FindStringSubmatch(p); m != nil && m[1] != r.sid {
			if out[m[1]] != "" {
				t.Errorf("two files of the session %s", m[1])
			}
			out[m[1]] = p
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// only is the one second session.
func (r *splitRig) only(t *testing.T) (id, path, text string) {
	t.Helper()
	all := r.seconds(t)
	if len(all) != 1 {
		t.Fatalf("%d second sessions: %v", len(all), all)
	}
	for id, path = range all {
	}
	return id, path, read(t, path)
}

func claudeRig(t *testing.T) *splitRig {
	t.Helper()
	return claudeRigIn(t, "dev/app")
}

// claudeRigIn has the project in folder, below the home.
func claudeRigIn(t *testing.T, folder string) *splitRig {
	t.Helper()
	d := newWorld().device(t, contract.DeviceLaptop, laptopID, "My PC", folder)
	n := 0
	r := &splitRig{sid: sid, path: d.transcriptPath(), root: filepath.Join(d.cfg, "projects"), deps: d.deps, files: 3,
		shared: prompt(t, "u0", d.space, 0, "Fix the login") + reply(t, "a0", "m0", d.space, 1, text("On it")),
		say: func(words string) string {
			n++
			return prompt(t, "u"+words, d.space, 10+n, words)
		}}
	dir := filepath.Join(filepath.Dir(r.path), sid)
	writeFile(t, filepath.Join(dir, "tool-results", "t1.txt"), "one")
	writeFile(t, filepath.Join(dir, "tool-results", "t2.txt"), "two")
	writeFile(t, filepath.Join(dir, "subagents", "agent-1.jsonl"), "{}\n")
	writeFile(t, filepath.Join(d.cfg, "file-history", sid, "0123456789abcdef@v1"), "before")
	r.kill = &killable{AgentAdapter: d.a}
	r.deps.Adapter = r.kill
	r.restart(t)
	return r
}

func codexRig(t *testing.T) *splitRig {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, app := newWorld(), filepath.Join(home, "dev", "app")
	a, err := codex.New(codex.Options{Role: contract.DeviceLaptop, Home: home, LunafoldDir: filepath.Join(home, ".lunafold"),
		Executable: filepath.Join(home, "no-codex"), Environ: func() []string { return nil }, Clock: w.clock})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := agentstate.NewTokenizer(contract.PathProfile{Home: home, Spaces: map[string]string{spaceID: app}})
	if err != nil {
		t.Fatal(err)
	}
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: laptopID, DeviceName: "My PC", Kind: contract.DeviceLaptop})
	say := func(words string) string {
		return `{"timestamp":"2026-12-01T10:00:01.000Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"` + codexSid +
			`","turn_id":"t","item":{"type":"UserMessage","id":"i` + words + `","content":[{"type":"text","text":"` + words + `"}]}}}` + "\n"
	}
	root := filepath.Join(home, ".codex", "sessions")
	r := &splitRig{sid: codexSid, root: root, say: say, kill: &killable{AgentAdapter: a},
		// A name of the computer's own time, as Codex gives it: the second one gets its name from the id.
		path: filepath.Join(root, "2025", "12", "01", "rollout-2025-12-01T11-00-00-"+codexSid+".jsonl"),
		shared: `{"timestamp":"2025-12-01T10:00:00.000Z","type":"session_meta","payload":{"session_id":"` + codexSid + `","id":"` + codexSid +
			`","timestamp":"2025-12-01T10:00:00.000Z","cwd":"` + inJSON(app) + `","originator":"codex-tui","cli_version":"0.171.0","source":"cli",` +
			`"history_mode":"paginated"}}` + "\n" + say("Train the model")}
	r.deps = contract.AgentDeps{Storage: w.storage.As(laptopID, "My PC"), Router: router, Clock: w.clock, Leases: fakes.NewLeases(w.clock.Now),
		Events: w.events, Tokenizer: tok, Adapter: r.kill, Role: contract.DeviceLaptop, StateDir: filepath.Join(home, ".lunafold", "state")}
	r.restart(t)
	return r
}

func eachAgent(t *testing.T, test func(t *testing.T, r *splitRig)) {
	t.Run("claude", func(t *testing.T) { test(t, claudeRig(t)) })
	t.Run("codex", func(t *testing.T) { test(t, codexRig(t)) })
}

// whole fails unless the second session at path has every word of said in that order, its own id and its own files.
func (r *splitRig) whole(t *testing.T, id, path string, said ...string) {
	t.Helper()
	text, at := read(t, path), 0
	for _, words := range said {
		i := strings.Index(text[at:], `"`+words+`"`)
		if i < 0 {
			t.Fatalf("%q is not in the second session, or not in its place:\n%s", words, text)
		}
		at += i
	}
	if strings.Contains(text, r.sid) || !strings.Contains(text, id) {
		t.Errorf("the second session names the first one:\n%s", text)
	}
	files, err := r.kill.StateMap(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1+r.files {
		t.Errorf("the second session has the files %+v", files)
	}
	for _, f := range files {
		if strings.Contains(f.LogicalPath, "subagents") {
			t.Errorf("a helper's file came along: %s", f.LogicalPath)
		}
	}
}

func TestACopyBecomesASession(t *testing.T) {
	eachAgent(t, func(t *testing.T, r *splitRig) {
		own := r.say("My own words")
		r.mustSplit(t, own)
		id, path, _ := r.only(t)
		r.whole(t, id, path, "My own words")
		if got := read(t, r.path); got != r.shared+own {
			t.Error("the first session changed")
		}
		// The same again finds it.
		r.restart(t)
		r.mustSplit(t, own)
		if again, _, _ := r.only(t); again != id {
			t.Errorf("a second try made %s", again)
		}
		sessions, err := r.kill.ListLocal(t.Context())
		if err != nil || len(sessions) != 2 {
			t.Fatalf("the agent has %+v, %v", sessions, err)
		}
		for _, s := range sessions {
			if s.SessionID == id && r.sid == sid && s.Title != "Fix the login (My PC)" {
				t.Errorf("its title is %q", s.Title)
			}
		}
	})
}

// A process that dies after any step leaves nothing that the next try does not finish, also when the copy is longer then.
func TestAKillAtEachStepOfASplit(t *testing.T) {
	for _, grows := range []bool{false, true} {
		for step, more := 1, true; more; step++ {
			more = false
			eachAgent(t, func(t *testing.T, r *splitRig) {
				own := []string{r.say("First words"), r.say("More words")}
				first := own
				if grows {
					first = own[:1]
				}
				r.kill.dies = step
				func() {
					defer func() {
						if p := recover(); p != nil {
							if _, ok := p.(killed); !ok {
								panic(p)
							}
							more = true
						}
					}()
					r.mustSplit(t, first...)
				}()
				r.kill.dies = 0
				r.restart(t)
				r.mustSplit(t, own...)
				id, path, _ := r.only(t)
				r.whole(t, id, path, "First words", "More words")
			})
		}
	}
}

// The pass holds Codex's own lock meanwhile, so nothing here may ask for it: neither for a new session nor for one that
// gets a longer copy. That one stays the same file, since a Codex can have it open.
func TestASplitInsideCodexsLock(t *testing.T) {
	r := codexRig(t)
	guard, first := r.kill.AgentAdapter.(contract.SessionGuard), r.say("First words")
	var was fs.FileInfo
	for _, own := range [][]string{{first}, {first, r.say("More words")}} {
		if err := guard.WhileClosed(r.sid, func() error { r.mustSplit(t, own...); return nil }); err != nil {
			t.Fatal(err)
		}
		_, path, _ := r.only(t)
		now, err := os.Stat(path)
		must(t, err)
		if was != nil && !os.SameFile(was, now) {
			t.Error("the second session is another file now")
		}
		was = now
	}
	id, path, _ := r.only(t)
	r.whole(t, id, path, "First words", "More words")
}

// Somebody went on in the second session before the next try, as after a crash: its words stay. It has every word of a copy
// that did not grow; one that did gets another session.
func TestTheSecondSessionWentOn(t *testing.T) {
	eachAgent(t, func(t *testing.T, r *splitRig) {
		own := r.say("My own words")
		r.mustSplit(t, own)
		id, path, was := r.only(t)
		theirs := strings.ReplaceAll(r.say("Said in the second one"), r.sid, id)
		writeFile(t, path, was+theirs)
		r.restart(t)
		r.mustSplit(t, own)
		if again, _, text := r.only(t); again != id || text != was+theirs {
			t.Fatalf("the second session is %s with\n%s", again, text)
		}
		longer := []string{own, r.say("Said here since")}
		for range 2 { // and that one is found again
			r.restart(t)
			r.mustSplit(t, longer...)
			all := r.seconds(t)
			if len(all) != 2 {
				t.Fatalf("%d second sessions", len(all))
			}
			if got := read(t, path); got != was+theirs {
				t.Errorf("the one that went on is now\n%s", got)
			}
			for other, at := range all {
				if other != id {
					r.whole(t, other, at, "My own words", "Said here since")
				}
			}
		}
	})
}

// A second session that is split again: another id, and the computer's name once.
func TestASecondSessionSplitsAgain(t *testing.T) {
	eachAgent(t, func(t *testing.T, r *splitRig) {
		r.mustSplit(t, r.say("My own words"))
		id, path, text := r.only(t)
		first := r.sid
		say := r.say
		r.sid, r.path, r.shared = id, path, text
		r.say = func(words string) string { return strings.ReplaceAll(say(words), first, id) }
		r.mustSplit(t, r.say("Once more"))
		all := r.seconds(t)
		delete(all, first)
		if len(all) != 1 {
			t.Fatalf("%v", all)
		}
		for third, at := range all {
			r.whole(t, third, at, "My own words", "Once more")
			if lines := strings.Split(strings.TrimSpace(read(t, at)), "\n"); first == sid &&
				(!strings.Contains(lines[len(lines)-1], `"Fix the login (My PC)"`) || strings.Contains(read(t, at), "(My PC) (My PC)")) {
				t.Errorf("its title: %s", lines[len(lines)-1])
			}
		}
	})
}

// The second session is beside the first one, where the agent lists both: also when the session went into another folder
// since it began, and when the disk has the folder's name in the other Unicode form.
func TestTheSecondSessionIsBesideTheFirst(t *testing.T) {
	for name, folder := range map[string]string{"plain": "dev/app", "NFC": "dev/Gr\u00f6\u00dfe", "NFD": "dev/Gro\u0308\u00dfe"} {
		t.Run(name, func(t *testing.T) {
			r := claudeRigIn(t, folder)
			for _, own := range []string{r.say("My own words"), rec(t, map[string]any{"type": "user", "uuid": "cd", "timestamp": ts(99),
				"cwd":     filepath.Join(filepath.Dir(r.deps.Tokenizer.(*agentstate.Tokenizer).Profile().Spaces[spaceID]), "lib"),
				"message": map[string]any{"role": "user", "content": "In lib"}})} {
				before := r.seconds(t)
				r.mustSplit(t, own)
				for id, at := range r.seconds(t) {
					if before[id] != "" {
						continue
					}
					if filepath.Dir(at) != filepath.Dir(r.path) {
						t.Errorf("it is in %s, the first one in %s", filepath.Dir(at), filepath.Dir(r.path))
					}
					r.whole(t, id, at)
				}
				if n := len(r.seconds(t)); n != len(before)+1 {
					t.Errorf("%d second sessions", n)
				}
			}
		})
	}
}

func TestWhatCannotBeSplit(t *testing.T) {
	nothing := func(t *testing.T, r *splitRig, own ...string) {
		t.Helper()
		if made, err := r.split(t, own...); made || err != nil {
			t.Errorf("made %v, %v", made, err)
		}
		if all := r.seconds(t); len(all) != 0 {
			t.Errorf("there are %v", all)
		}
	}
	t.Run("nothing of its own", func(t *testing.T) { nothing(t, claudeRig(t)) })
	t.Run("a forked session", func(t *testing.T) {
		r := codexRig(t)
		r.shared = strings.Replace(r.shared, `"history_mode"`, `"history_base":{"thread_id":"019ad962-2800-7c44-9e15-0a1b2c3d4e5f"},"history_mode"`, 1)
		nothing(t, r, r.say("My own words"))
	})
	t.Run("an adapter that cannot", func(t *testing.T) {
		r := claudeRig(t)
		r.deps.Adapter = struct{ contract.AgentAdapter }{r.kill.AgentAdapter}
		r.restart(t)
		nothing(t, r, r.say("My own words"))
	})
}

// A split that is not done is an error, and the caller replaces nothing.
func TestAnErrorOfASplitIsTheCallers(t *testing.T) {
	r := claudeRig(t)
	own := r.say("My own words")
	writeFile(t, r.path, r.shared+own)
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if made, err := r.s.SplitOff(ctx, r.sid, r.path, []byte(r.shared+own), []byte(own)); made || err == nil {
		t.Errorf("made %v, %v", made, err)
	}
	r.mustSplit(t, own)
	id, path, _ := r.only(t)
	r.whole(t, id, path, "My own words")
}

// What stays out of an older session stays out of the second one, also when nothing in the file says how old it is.
func TestASecondSessionIsFilteredToo(t *testing.T) {
	d, st := newWorld().watched(t, laptopID, "My PC")
	undated := func(line string) string { return regexp.MustCompile(`"timestamp":"[^"]*",`).ReplaceAllString(line, "") }
	shared := d.session(t, oldSid, 60, undated(prompt(t, "u0", d.space, 0, "Use "+plantedKey)))
	d.sync(t)
	path, own := d.pathOf(oldSid), strings.ReplaceAll(undated(prompt(t, "u1", d.space, 1, "Now with "+plantedKey)), sid, oldSid)
	writeFile(t, path, shared+own) // now
	if made, err := d.s.SplitOff(t.Context(), oldSid, path, []byte(shared+own), []byte(own)); err != nil || !made {
		t.Fatalf("made %v, %v", made, err)
	}
	all := (&splitRig{sid: oldSid, root: filepath.Join(d.cfg, "projects")}).seconds(t)
	if len(all) != 1 {
		t.Fatalf("%v", all)
	}
	for id, at := range all {
		if strings.Count(read(t, at), plantedKey) < 2 {
			t.Errorf("the file on this disk changed:\n%s", read(t, at))
		}
		d.w.storage.SetSessionLease(id, 0, "", "", d.id)
		d.leases.SetRegistrar(id, true)
		d.sync(t)
		if _, ok := d.w.stored(t, transcriptOf(id)); !ok {
			t.Error("the second session did not go up")
		}
	}
	st.noKey(t, plantedKey)
}

// The names of the new files are on the disk before splitOff says made: the old place is written over next.
func TestASplitIsOnTheDiskFirst(t *testing.T) {
	r := claudeRig(t)
	var flushed []string
	agentstate.TraceDisk(t, func(op, path string) { flushed = append(flushed, path) })
	r.mustSplit(t, r.say("My own words"))
	_, path, _ := r.only(t)
	if !slices.Contains(flushed, filepath.Dir(path)) {
		t.Errorf("flushed: %v", flushed)
	}
}

func TestStringsWith(t *testing.T) {
	line := []byte(`{"id":"x1","x1":"no","a":[{"b":"see x1"},"x1"],"n":1.5e3,"c":{"d/e":"\u00e9x1"},"none":"y"} trailing`)
	var got []string
	agentstate.StringsWith(line, []byte("x1"), func(at string, raw []byte) {
		got = append(got, at+"="+string(raw))
		copy(raw[bytes.Index(raw, []byte("x1")):], "x2")
	})
	want := []string{`/id="x1"`, `/a/0/b="see x1"`, `/a/1="x1"`, `/c/d~1e="\u00e9x1"`}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if s := string(line); s != `{"id":"x2","x1":"no","a":[{"b":"see x2"},"x2"],"n":1.5e3,"c":{"d/e":"\u00e9x2"},"none":"y"} trailing` {
		t.Errorf("the line is %s", s)
	}
}
