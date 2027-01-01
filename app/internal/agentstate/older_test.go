package agentstate_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
)

// The older sessions of a computer go up in the background without their keys, and come to every other one (state.md
// §13.3 and §13.8).

const (
	day     = 24 * time.Hour
	otherID = "dev_other"
	oldSid  = "3c1f5a52-7a0e-4a35-9a53-5d8f3a1c0001"
	// plantedKey has the form of a maker's key and is none.
	plantedKey = "ghp_" + "n7Rt2Kq9Lw4Xv8Bz3Mc6Jd1Hf5Gs0PyTaEuQ"
)

// watchedStorage is a device's storage client: it remembers what was stored through it, and before and after see each request.
type watchedStorage struct {
	*fakes.Storage
	mu            sync.Mutex
	sent          map[string][]byte
	puts          int // blobs, one that is sent again counts again
	before, after func(ctx context.Context, request string) error
}

func (s *watchedStorage) around(ctx context.Context, request string, do func() error) error {
	if s.before != nil {
		if err := s.before(ctx, request); err != nil {
			return err
		}
	}
	if err := do(); err != nil {
		return err
	}
	if s.after != nil {
		return s.after(ctx, request)
	}
	return nil
}

func (s *watchedStorage) MissingBlobs(ctx context.Context, hashes []string) (out []string, err error) {
	err = s.around(ctx, "check", func() (err error) { out, err = s.Storage.MissingBlobs(ctx, hashes); return err })
	return out, err
}

func (s *watchedStorage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	return s.around(ctx, "put", func() error {
		if err := s.Storage.PutBlobs(ctx, blobs); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, b := range blobs {
			s.sent[b.SHA256], _ = s.Blob(b.SHA256)
			s.puts++
		}
		return nil
	})
}

func (s *watchedStorage) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (out io.ReadCloser, err error) {
	err = s.around(ctx, "get", func() (err error) { out, err = s.Storage.GetBlob(ctx, sha, r); return err })
	return out, err
}

func (s *watchedStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (out contract.CommitResult, err error) {
	err = s.around(ctx, "commit", func() (err error) { out, err = s.Storage.Commit(ctx, ns, req); return err })
	return out, err
}

func (s *watchedStorage) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.puts
}

// watched is a computer with such a client, on a disk with room.
func (w *world) watched(t *testing.T, id, name string, secrets ...string) (*device, *watchedStorage) {
	t.Helper()
	agentstate.ShowDisk(t, 80<<30, 100<<30)
	st := &watchedStorage{Storage: w.storage.As(id, name), sent: map[string][]byte{}}
	d := w.device(t, contract.DeviceLaptop, id, name, "dev/app", func(x *contract.AgentDeps) { x.Storage = st })
	d.secrets(t, append(secrets, ownSecret)...)
	writeFile(t, filepath.Join(d.cfg, "settings.json"), fmt.Sprintf(`{"cleanupPeriodDays":%d}`, contract.KeepSessionsDays))
	d.run(t) // the settings go up
	st.puts = 0
	return d, st
}

// secrets restarts d with other values of its own.
func (d *device) secrets(t *testing.T, values ...string) {
	t.Helper()
	tok, err := agentstate.NewTokenizer(d.tok.Profile(), values...)
	must(t, err)
	d.tok, d.deps.Tokenizer = tok, tok
	d.restart(t)
}

// pathOf is the transcript of session id in this device's space.
func (d *device) pathOf(id string) string {
	return filepath.Join(d.cfg, "projects", d.a.ProjectDirName(d.space), id+".jsonl")
}

// session writes a conversation that ended days ago, and registers it from this device.
func (d *device) session(t *testing.T, id string, days int, lines ...string) string {
	t.Helper()
	p := d.pathOf(id)
	text := strings.ReplaceAll(strings.Join(lines, ""), sid, id)
	writeFile(t, p, text)
	at := d.w.clock.Now().Add(-time.Duration(days) * day)
	must(t, os.Chtimes(p, at, at))
	d.w.storage.SetSessionLease(id, 0, "", "", d.id)
	d.leases.SetRegistrar(id, true)
	return text
}

// older is what the goroutine does until nothing is left to do, some seconds after the last upload.
func (d *device) older(t *testing.T) (steps int) {
	t.Helper()
	d.w.clock.Advance(contract.SessionBackfillIdleMs*time.Millisecond + time.Second)
	for more := true; more; steps++ {
		var err error
		if more, err = d.s.Older(context.Background()); err != nil {
			t.Fatalf("%s Older: %v", d.name, err)
		}
		if steps > 20000 {
			t.Fatal("the steps do not end")
		}
	}
	return steps - 1
}

func (d *device) sync(t *testing.T) {
	t.Helper()
	d.run(t)
	d.older(t)
	d.run(t)
}

func transcriptOf(id string) string { return "sessions/" + id + "/transcript.jsonl" }

func read(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	must(t, err)
	return string(data)
}

// noKey fails when something that was sent has value.
func (s *watchedStorage) noKey(t *testing.T, value string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.sent {
		if bytes.Contains(b, []byte(value)) {
			t.Fatalf("a key went up in %d bytes", len(b))
		}
	}
}

// A conversation of 200 days ago has a key in twelve places and a value of the owner's own in one. It goes up once and
// without them, the files here stay as they are, and the other computer gets every byte but the keys.
func TestAnOldSessionGoesUpOnceWithoutItsKeys(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	const k = plantedKey
	picture := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("\x89PNG not a key, but long and without a space \x00\xff"), 40))
	split := `gh\u0070_` + k[4:] // the same key, for who reads the JSON
	thought := map[string]any{"type": "thinking", "thinking": "a thought", "signature": "c2lnbmVk"}
	lines := []string{
		prompt(t, "u1", lap.space, 1, []map[string]any{text("look"), {"type": "image", "source": map[string]any{
			"type": "base64", "media_type": "image/png", "data": picture}}}),
		reply(t, "a1", "msg_1", lap.space, 2, thought, text("a picture")),
		prompt(t, "u2", lap.space, 3, "my token is "+k),
		toolResult(t, "r1", "t1", lap.space, "$ cat .env\nPORT=1\nGITHUB_TOKEN="+k+"\nB=2", 4),
		toolResult(t, "r2", "t2", lap.space, "    12\tGITHUB_TOKEN="+k+"\n    13\tB=2", 5),
		reply(t, "a2", "msg_2", lap.space, 6, text("I use `"+k+"` now"),
			toolUse("t3", "Bash", map[string]any{"command": "curl -H 'Authorization: Bearer " + k + "' https://example.com"})),
		toolResult(t, "r3", "t3", lap.space, `{"token":"`+k+`","n":1}`, 7),
		strings.Replace(prompt(t, "u3", lap.space, 8, "split SPLIT here"), "SPLIT", split, 1),
		rec(t, map[string]any{"type": "user", "uuid": "r4", "timestamp": ts(9), "cwd": lap.space,
			"message":       map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "t4", "content": "ok"}}},
			"toolUseResult": map[string]any{"stdout": "GITHUB_TOKEN=" + k, "stderr": ""}}),
		compactSummary(t, "u4", lap.space, 10),
		prompt(t, "u5", lap.space, 11, "own "+ownSecret+" and "+filepath.Join(lap.space, "a.go")),
	}
	lines[9] = strings.Replace(lines[9], "Summary of", "The key "+k+". Summary of", 1)
	have := lap.session(t, oldSid, 200, lines...)
	dir := strings.TrimSuffix(lap.pathOf(oldSid), ".jsonl")
	others := map[string]string{
		"tool-results/r9.txt":           "GITHUB_TOKEN=" + k + "\n",
		"subagents/agent-1.jsonl":       prompt(t, "s1", lap.space, 5, "the key is "+k),
		"subagents/agent-1.meta.json":   `{"prompt":"with ` + k + `"}`,
		"tool-results/plain-output.txt": "nothing to see\n",
	}
	for rel, content := range others {
		writeFile(t, filepath.Join(dir, rel), content)
	}

	lap.run(t)
	if n := st.count(); n != 0 {
		t.Fatalf("a pass sent %d blobs of an older session itself", n)
	}
	lap.sync(t)
	st.noKey(t, k)
	st.noKey(t, k[4:])
	st.noKey(t, ownSecret)
	if len(w.storedUnder(t, "sessions/"+oldSid+"/")) != 1+len(others) {
		t.Fatalf("stored: %v", w.storedUnder(t, "sessions/"+oldSid+"/"))
	}
	e, _ := w.storage.Entry(ns, transcriptOf(oldSid))
	if at := w.clock.Now().Add(-200 * day); e.MtimeMs > at.Add(time.Hour).UnixMilli() || e.MtimeMs < at.Add(-time.Hour).UnixMilli() {
		t.Errorf("the stored session has the time %v", time.UnixMilli(e.MtimeMs))
	}
	if n := len(w.events.Stored(oldSid)); n != 0 {
		t.Errorf("%d events for a session of which nobody asked", n)
	}
	if _, held := lap.leases.Held(oldSid); held {
		t.Error("the session was taken")
	}
	once := st.count()
	lap.sync(t)
	lap.restart(t)
	lap.sync(t)
	if again, _ := w.storage.Entry(ns, transcriptOf(oldSid)); again.Version != e.Version || st.count() != once {
		t.Errorf("it went up again: version %d after %d, %d blobs after %d", again.Version, e.Version, st.count(), once)
	}
	if read(t, lap.pathOf(oldSid)) != have {
		t.Error("the conversation on its own computer changed")
	}
	for rel, content := range others {
		if read(t, filepath.Join(dir, rel)) != content {
			t.Errorf("%s changed on its own computer", rel)
		}
	}

	mini, _ := w.watched(t, otherID, "mini")
	mini.sync(t)
	want := strings.NewReplacer(split, agentstate.SecretToken(k), k, agentstate.SecretToken(k), inJSON(lap.home), inJSON(mini.home))
	if got := read(t, mini.pathOf(oldSid)); got != want.Replace(have) {
		t.Errorf("the other computer has\n%s\nwant\n%s", got, want.Replace(have))
	}
	for rel, content := range others {
		if got := read(t, filepath.Join(strings.TrimSuffix(mini.pathOf(oldSid), ".jsonl"), rel)); got != want.Replace(content) {
			t.Errorf("%s = %q", rel, got)
		}
	}
	info, err := os.Stat(mini.pathOf(oldSid))
	must(t, err)
	if info.ModTime().UnixMilli() != e.MtimeMs {
		t.Errorf("the session came with the time %v, want %v", info.ModTime(), time.UnixMilli(e.MtimeMs))
	}
	// A computer that has the value sees it.
	pro, _ := w.watched(t, "dev_pro", "pro", k)
	pro.sync(t)
	if got := read(t, pro.pathOf(oldSid)); strings.Contains(got, "LF_SECRET") || strings.Count(got, k) != strings.Count(have, k)+1 {
		t.Errorf("a computer with the value shows its placeholder: %s", got)
	}
}

// The signed thoughts behind the first key go, those before it stay.
func TestThoughtsBehindAKeyStayHome(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	thought := func(s string) map[string]any {
		return map[string]any{"type": "thinking", "thinking": s, "signature": "c2ln"}
	}
	have := lap.session(t, oldSid, 60, prompt(t, "u1", lap.space, 1, "go"),
		reply(t, "a1", "msg_1", lap.space, 2, thought("before"), text("one")), prompt(t, "u2", lap.space, 3, "use "+plantedKey),
		reply(t, "a2", "msg_2", lap.space, 4, thought("behind"), text("two")))
	lap.sync(t)
	got, _ := w.stored(t, transcriptOf(oldSid))
	if !strings.Contains(got, `"before"`) || strings.Contains(got, `"behind"`) || strings.Count(got, "\n") != 4 || !strings.Contains(got, `"two"`) {
		t.Errorf("stored %s", got)
	}
	if read(t, lap.pathOf(oldSid)) != have {
		t.Error("the conversation on its own computer changed")
	}
}

// A value becomes a secret after its session went up, and another is none any more. Neither changes a line that was sent,
// and the session goes on here.
func TestAValueThatIsASecretLaterChangesNoLine(t *testing.T) {
	const later = "a-value-that-was-no-secret-0123456789"
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	have := lap.session(t, sid, 40, prompt(t, "u1", lap.space, 1, "one "+later), reply(t, "a1", "msg_1", lap.space, 2, text("own "+ownSecret)))
	lap.sync(t)
	before, _ := w.stored(t, transcriptLP)
	version := func() int64 { e, _ := w.storage.Entry(ns, transcriptLP); return e.Version }
	v, n := version(), st.count()
	for _, values := range [][]string{{later, ownSecret}, {later}, {ownSecret}} {
		lap.secrets(t, values...)
		lap.sync(t)
	}
	if version() != v || st.count() != n {
		t.Fatalf("a changed list sent the session again: version %d after %d", version(), v)
	}
	lap.secrets(t, later)
	lap.leases.SetRegistrar(sid, false)
	lap.lease(1, "")
	lap.appendTranscript(t, prompt(t, "u2", lap.space, 5, "and "+later))
	lap.run(t)
	got, _ := w.stored(t, transcriptLP)
	if !strings.HasPrefix(got, before) || strings.Count(got, "\n") != 3 || strings.Contains(got[len(before):], later) {
		t.Errorf("stored %s", got)
	}
	if text := lap.readTranscript(t); !strings.HasPrefix(text, have) || !strings.Contains(text[len(have):], later) {
		t.Errorf("this computer has %s", text)
	}
	lap.wantNoBranch(t)
}

// numbered is the id of the i-th of many sessions.
func numbered(i int) string { return fmt.Sprintf("3c1f5a52-7a0e-4a35-9a53-%012d", i) }

// The newest of them goes first, what is needed to go on of all before any subagent file, and all come to a new computer
// in the same order.
func TestTheOlderSessionsGoInTheirOrder(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	for i, days := range []int{90, 30, 60} {
		lap.session(t, numbered(i), days, prompt(t, "u1", lap.space, 1, fmt.Sprintf("conversation %d", i)))
		writeFile(t, filepath.Join(strings.TrimSuffix(lap.pathOf(numbered(i)), ".jsonl"), "subagents", "agent-1.jsonl"), prompt(t, "s1", lap.space, 1, "help"))
	}
	var order []string
	st.after = func(_ context.Context, request string) error {
		if request == "commit" {
			for _, lp := range w.storedUnder(t, "sessions/") {
				if !slices.Contains(order, lp) {
					order = append(order, lp)
				}
			}
		}
		return nil
	}
	lap.sync(t)
	sub := func(i int) string { return "sessions/" + numbered(i) + "/dir/subagents/agent-1.jsonl" }
	want := []string{transcriptOf(numbered(1)), transcriptOf(numbered(2)), transcriptOf(numbered(0)), sub(1), sub(2), sub(0)}
	if !slices.Equal(order, want) {
		t.Errorf("they went up as\n%v\nwant\n%v", order, want)
	}

	mini, _ := w.watched(t, otherID, "mini")
	mini.run(t)
	var came []string
	for more := true; more; {
		var err error
		more, err = mini.s.Older(context.Background())
		must(t, err)
		for i := range 3 {
			for _, p := range []string{mini.pathOf(numbered(i)), filepath.Join(strings.TrimSuffix(mini.pathOf(numbered(i)), ".jsonl"), "subagents", "agent-1.jsonl")} {
				lp := transcriptOf(numbered(i))
				if strings.Contains(p, "subagents") {
					lp = sub(i)
				}
				if _, err := os.Stat(p); err == nil && !slices.Contains(came, lp) {
					came = append(came, lp)
				}
			}
		}
	}
	if !slices.Equal(came, want) {
		t.Errorf("they came as\n%v\nwant\n%v", came, want)
	}
	if b := mini.s.Restore(); !b.Listed || len(b.Sessions) != 3 || slices.ContainsFunc(b.Sessions, func(x restore.Session) bool { return !x.Here || x.LeftRest != 0 }) {
		t.Errorf("Restore = %+v", b)
	}
}

// Something else goes up while a request of an older session runs: that request ends and the other one goes at once.
func TestAnOlderSessionWaitsForWhatGoesUpNow(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	lap.session(t, oldSid, 90, prompt(t, "u1", lap.space, 1, "long ago"))
	lap.lease(1, "")
	lap.writeTranscript(t, prompt(t, "u1", lap.space, 1, "today"))
	lap.run(t)
	if _, err := lap.s.Older(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.stored(t, transcriptOf(oldSid)); ok {
		t.Fatal("an older session went up right after a new message")
	}

	w.clock.Advance(contract.SessionBackfillIdleMs * time.Millisecond)
	started, ended := make(chan struct{}), make(chan error, 1)
	var once sync.Once
	st.before = func(ctx context.Context, request string) error {
		if request != "put" {
			return nil
		}
		hold := false
		once.Do(func() { hold = true })
		if hold {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	go func() {
		_, err := lap.s.Older(context.Background())
		ended <- err
	}()
	<-started
	lap.appendTranscript(t, reply(t, "a1", "msg_1", lap.space, 2, text("the answer")))
	begin := time.Now()
	lap.run(t)
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("a new answer waited %v", took)
	}
	select {
	case err := <-ended:
		must(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("the older session went on")
	}
	lap.holds(t)
	lap.older(t)
	if _, ok := w.stored(t, transcriptOf(oldSid)); !ok {
		t.Error("the older session did not go up later")
	}
}

// The lid closes while a request of an older session runs: the flush before the sleep ends it, also with nothing to send.
func TestAnOlderSessionStopsForAClosingLid(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	lap.session(t, oldSid, 90, prompt(t, "u1", lap.space, 1, "long ago"))
	lap.run(t)
	w.clock.Advance(contract.SessionBackfillIdleMs*time.Millisecond + time.Second)
	started, ended := make(chan struct{}), make(chan struct{})
	st.before = func(ctx context.Context, request string) error {
		if request != "put" {
			return nil
		}
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	go func() {
		defer close(ended)
		if more, err := lap.s.Older(context.Background()); more || err != nil {
			t.Errorf("Older = %v, %v", more, err)
		}
	}()
	<-started
	must(t, lap.s.FlushAll(context.Background()))
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the request goes on under the closed lid")
	}
	st.before = nil
	lap.older(t)
	if _, ok := w.stored(t, transcriptOf(oldSid)); !ok {
		t.Error("it did not go up after the sleep")
	}
}

// A day has its limit, a restart does not begin a new one, and the next day goes on where it was.
func TestOlderSessionsKeepToTheirPartOfTheDay(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	big := strings.Repeat("words of a long conversation. ", 2000)
	for i := range 6 {
		lap.session(t, numbered(i), 30+i, prompt(t, "u1", lap.space, 1, fmt.Sprint(i, big)))
	}
	up := func() (n int) {
		for i := range 6 {
			if _, ok := w.stored(t, transcriptOf(numbered(i))); ok {
				n++
			}
		}
		return n
	}
	limit := int64(len(big))*2 + 5000
	for d, want := range []int{2, 4, 6} {
		for range 2 {
			lap.restart(t)
			lap.s.OlderDayMax(limit)
			lap.sync(t)
			if n := up(); n != want {
				t.Fatalf("day %d: %d sessions are up, want %d", d+1, n, want)
			}
		}
		if ws := lap.s.Warnings(); len(ws) != 0 {
			t.Errorf("warnings %+v", ws)
		}
		w.clock.Advance(day)
	}
	if st.count() != 6 {
		t.Errorf("%d blobs went up, want 6", st.count())
	}
}

// The hub is full, or its day is used up, in the middle: the rest is told as a count and no error, and goes when it can.
func TestOlderSessionsWithoutRoomWait(t *testing.T) {
	for name, refusal := range map[string]error{
		"full": noRoom(),
		"day": func() error {
			err := contract.NewError(contract.CodePlatformQuotaExceeded, "the day is used up")
			err.RetryAfterMs = (6 * time.Hour).Milliseconds()
			return err
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()
			lap, st := w.watched(t, laptopID, "MacBook")
			for i := range 5 {
				lap.session(t, numbered(i), 30+i, prompt(t, "u1", lap.space, 1, fmt.Sprint("conversation ", i)))
			}
			puts, tries := 0, 0
			st.before = func(_ context.Context, request string) error {
				if request != "put" {
					return nil
				}
				tries++
				if puts++; puts > 2 {
					return refusal
				}
				return nil
			}
			lap.sync(t)
			got := lap.s.Status()[0].Waiting
			if got == nil || got.Files != 3 || got.Bytes <= 0 || (got.For == contract.WaitForDay) != (name == "day") || (got.Until != nil) != (name == "day") {
				t.Fatalf("waiting = %+v", got)
			}
			if ws := lap.s.Warnings(); len(ws) != 0 {
				t.Errorf("warnings %+v", ws)
			}
			tried := tries
			for range 10 {
				lap.older(t)
			}
			if name == "day" && tries != tried {
				t.Errorf("%d more tries before the day ended", tries-tried)
			}
			st.before = nil
			w.clock.Advance(7 * time.Hour)
			lap.sync(t)
			for i := range 5 {
				if _, ok := w.stored(t, transcriptOf(numbered(i))); !ok {
					t.Errorf("session %d is not up", i)
				}
			}
			if got := lap.s.Status()[0].Waiting; got != nil || st.count() != 5 {
				t.Errorf("waiting = %+v after %d blobs", got, st.count())
			}
		})
	}
}

// A disk keeps its free part: nothing more comes, the count says why, and it goes on once there is room.
func TestOlderSessionsLeaveRoomOnTheDisk(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	lap.session(t, oldSid, 90, prompt(t, "u1", lap.space, 1, "long ago"))
	lap.sync(t)
	mini, _ := w.watched(t, otherID, "mini")
	e, _ := w.storage.Entry(ns, transcriptOf(oldSid))
	agentstate.ShowDisk(t, 15<<20+e.Size*3/2, 100<<20) // room for one copy of it, and it takes two
	mini.sync(t)
	if _, err := os.Stat(mini.pathOf(oldSid)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a session came to a disk without room: %v", err)
	}
	if b := mini.s.Restore(); len(b.Failed) != 1 || b.Failed[0].What != "1 session" || len(b.Sessions) != 1 || b.Sessions[0].Here || b.Sessions[0].Left <= 0 {
		t.Errorf("Restore = %+v", b)
	}
	agentstate.ShowDisk(t, 42<<30, 1000<<30) // a big disk that is nearly full: 10 GB stay free, and no share of it
	mini.sync(t)
	if b := mini.s.Restore(); len(b.Failed) != 0 || !b.Sessions[0].Here {
		t.Errorf("Restore = %+v", b)
	}
}

// A computer that was set up once before still has a conversation of its folder of then. Nothing is written over it, so the stored one
// does not come, and nobody waits for it.
func TestNobodyWaitsForAConversationOfAnotherFolderHere(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	lap.session(t, oldSid, 90, prompt(t, "u1", lap.space, 1, "long ago")) // the first pass of a computer brings none so old
	lap.sync(t)
	mini, _ := w.watched(t, otherID, "mini")
	before := filepath.Join(filepath.Dir(mini.space), "before")
	must(t, os.MkdirAll(before, 0o755))
	copyHere := filepath.Join(mini.cfg, "projects", mini.a.ProjectDirName(before), oldSid+".jsonl")
	text := strings.ReplaceAll(prompt(t, "u1", before, 1, "long ago")+prompt(t, "u2", before, 2, "only here"), sid, oldSid)
	writeFile(t, copyHere, text)
	mini.sync(t)
	if _, err := os.Stat(mini.pathOf(oldSid)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the stored one came: %v", err)
	}
	b := mini.s.Restore()
	if len(b.Sessions) != 0 || len(b.Cannot) != 1 || b.Cannot[0].What != "1 session" {
		t.Errorf("Restore = %+v", b)
	}
	if got := read(t, copyHere); got != text {
		t.Errorf("the copy of before is %q", got)
	}
}

// An agent that deletes after 30 days gets no session of 90, but one of 20. What it deletes stays in the hub and does not
// come again by itself.
func TestWhatTheAgentDeletesStaysInTheHub(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	lap.session(t, numbered(1), 90, prompt(t, "u1", lap.space, 1, "long ago"))
	lap.session(t, numbered(2), 20, prompt(t, "u1", lap.space, 1, "not so long ago"))
	lap.sync(t)
	mini, _ := w.watched(t, otherID, "mini")
	settings := filepath.Join(mini.cfg, "settings.json")
	must(t, os.Remove(settings))
	mini.sync(t)
	if _, err := os.Stat(mini.pathOf(numbered(1))); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a session came that the agent deletes at its next start")
	}
	read(t, mini.pathOf(numbered(2)))

	must(t, os.Remove(mini.pathOf(numbered(2))))
	w.clock.Advance(time.Minute)
	mini.sync(t)
	writeFile(t, settings, fmt.Sprintf(`{"cleanupPeriodDays":%d}`, contract.KeepSessionsDays))
	mini.sync(t)
	read(t, mini.pathOf(numbered(1)))
	if _, err := os.Stat(mini.pathOf(numbered(2))); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a deleted session came back by itself")
	}
	for i := 1; i <= 2; i++ {
		if _, ok := w.stored(t, transcriptOf(numbered(i))); !ok {
			t.Errorf("session %d is gone from the hub", i)
		}
	}
	w.storage.SetSessionLease(numbered(2), 1, otherID, laptopID, "")
	mini.leases.Grant(numbered(2), 1)
	must(t, mini.s.PrepareSession(context.Background(), numbered(2), 1, contract.ResumeFrom{}, false))
	read(t, mini.pathOf(numbered(2))) // it was opened
}

// The owner takes a turn of an old conversation back while it goes up: the hub ends with the new text and nothing beside it.
func TestARewindWhileAnOldSessionGoesUp(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	first := prompt(t, "u1", lap.space, 1, "one")
	lap.session(t, sid, 60, first, reply(t, "a1", "msg_1", lap.space, 2, text("the first way "+plantedKey)))
	done := false
	st.before = func(_ context.Context, request string) error {
		if request == "put" && !done {
			done = true
			writeFile(t, lap.transcriptPath(), first+reply(t, "a2", "msg_2", lap.space, 3, text("the other way")))
			at := w.clock.Now().Add(-50 * day)
			must(t, os.Chtimes(lap.transcriptPath(), at, at))
		}
		return nil
	}
	lap.sync(t)
	w.clock.Advance(time.Minute)
	lap.sync(t)
	if !done {
		t.Fatal("nothing went up")
	}
	lap.holds(t)
	lap.wantNoBranch(t)
	st.noKey(t, plantedKey)
}

// Two computers have the same old session, since the owner copied his folder once. It is stored once, and both keep theirs.
func TestTwoComputersWithTheSameOldSession(t *testing.T) {
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	mini, st2 := w.watched(t, otherID, "mini")
	have := map[*device]string{}
	for _, d := range []*device{mini, lap} { // the hub takes the registration of the last one
		have[d] = d.session(t, sid, 80, prompt(t, "u1", d.space, 1, "use "+plantedKey), reply(t, "a1", "msg_1", d.space, 2, text("done")))
	}
	mini.leases.SetRegistrar(sid, false)
	lap.sync(t)
	first, _ := w.storage.Entry(ns, transcriptLP)
	for range 3 {
		mini.sync(t)
		w.clock.Advance(time.Minute)
		lap.sync(t)
	}
	for d, text := range have {
		if d.readTranscript(t) != text {
			t.Errorf("%s has another text now", d.name)
		}
		d.wantNoBranch(t)
	}
	if e, ok := w.storage.Entry(ns, transcriptLP); !ok || e.Version != first.Version || st2.count() != 0 {
		t.Errorf("stored at version %d after %d, the second computer sent %d blobs", e.Version, first.Version, st2.count())
	}
	st.noKey(t, plantedKey)
	st2.noKey(t, plantedKey)
}

// The daemon is killed at each of the first places of an upload, and of the way back: what is on the disk at that moment,
// and what the hub has, is all that the next one gets. It ends as if nothing happened.
func TestAKillAtAnyPlace(t *testing.T) {
	const places = 30
	killed := 0
	kill := func(t *testing.T, d *device, st *watchedStorage, place int) {
		state := d.state
		n, dead := 0, false
		stop := errors.New("the daemon is gone")
		snap := t.TempDir()
		at := func() bool {
			if n++; n == place && !dead {
				dead = true
				must(t, os.CopyFS(filepath.Join(snap, "state"), os.DirFS(state)))
				must(t, os.CopyFS(filepath.Join(snap, "projects"), os.DirFS(filepath.Join(d.cfg, "projects"))))
			}
			return dead
		}
		see := func(context.Context, string) error {
			if at() {
				return stop
			}
			return nil
		}
		st.before, st.after = see, see
		agentstate.TraceDisk(t, func(string, string) { at() })
		must(t, os.MkdirAll(filepath.Join(d.cfg, "projects"), 0o700))
		must(t, os.MkdirAll(state, 0o700))
		d.s.OnHead(ns, d.w.storage.Head(ns))
		_ = d.s.RunOnce(context.Background())
		d.w.clock.Advance(contract.SessionBackfillIdleMs * time.Millisecond)
		for more := true; more && !dead; {
			more, _ = d.s.Older(context.Background())
		}
		agentstate.TraceDisk(t, nil)
		st.before, st.after = nil, nil
		if dead {
			killed++
			must(t, os.RemoveAll(state))
			must(t, os.CopyFS(state, os.DirFS(filepath.Join(snap, "state"))))
			projects := filepath.Join(d.cfg, "projects")
			must(t, os.RemoveAll(projects))
			must(t, os.CopyFS(projects, os.DirFS(filepath.Join(snap, "projects"))))
			if d.id == laptopID { // a copy has the time of now
				ended := d.w.clock.Now().Add(-70 * day)
				must(t, filepath.WalkDir(projects, func(p string, _ fs.DirEntry, err error) error {
					if err == nil {
						err = os.Chtimes(p, ended, ended)
					}
					return err
				}))
			}
		}
		d.restart(t)
		d.w.clock.Advance(time.Minute)
		d.sync(t)
	}
	for place := 1; place <= places; place++ {
		t.Run(fmt.Sprint(place), func(t *testing.T) {
			w := newWorld()
			lap, st := w.watched(t, laptopID, "MacBook")
			have := lap.session(t, sid, 70, prompt(t, "u1", lap.space, 1, "use "+plantedKey), reply(t, "a1", "msg_1", lap.space, 2, text("done")))
			files := []string{"tool-results/r1.txt", "tool-results/r2.txt", "subagents/agent-1.jsonl"}
			for _, rel := range files {
				writeFile(t, filepath.Join(strings.TrimSuffix(lap.transcriptPath(), ".jsonl"), rel), prompt(t, rel, lap.space, 1, "for "+rel))
			}
			kill(t, lap, st, place)
			if n := len(w.storedUnder(t, "sessions/"+sid+"/")); n != 1+len(files) {
				t.Fatalf("%d files are up", n)
			}
			if lap.readTranscript(t) != have {
				t.Error("the conversation here changed")
			}
			st.noKey(t, plantedKey)
			lap.wantNoBranch(t)

			mini, st2 := w.watched(t, otherID, "mini")
			kill(t, mini, st2, place)
			want := strings.NewReplacer(plantedKey, agentstate.SecretToken(plantedKey), inJSON(lap.home), inJSON(mini.home))
			if got := mini.readTranscript(t); got != want.Replace(have) {
				t.Errorf("the other computer has %s", got)
			}
			for _, rel := range files {
				read(t, filepath.Join(strings.TrimSuffix(mini.transcriptPath(), ".jsonl"), rel))
			}
			mini.wantNoBranch(t)
			if st2.count() != 0 {
				t.Errorf("the other computer sent %d blobs", st2.count())
			}
		})
	}
	if killed < places {
		t.Errorf("%d kills, want at least %d", killed, places)
	}
}

// Two thousand old conversations go up, and a new computer gets the newest of them first.
func TestTwoThousandOldSessions(t *testing.T) {
	const many, first = 2000, 200
	w := newWorld()
	lap, st := w.watched(t, laptopID, "MacBook")
	for i := range many {
		lap.session(t, numbered(i), 20+i, prompt(t, "u1", lap.space, 1, fmt.Sprint("conversation ", i)))
	}
	lap.sync(t)
	for i := range many {
		if _, ok := w.stored(t, transcriptOf(numbered(i))); !ok {
			t.Fatalf("session %d is not up", i)
		}
	}
	if st.count() != many {
		t.Errorf("%d blobs went up", st.count())
	}
	mini, _ := w.watched(t, otherID, "mini")
	for i := range first {
		if more, err := mini.s.Older(context.Background()); !more || err != nil {
			t.Fatalf("Older = %v, %v", more, err)
		}
		read(t, mini.pathOf(numbered(i)))
	}
	w.clock.Advance(time.Minute)
	mini.run(t)
	b := mini.s.Restore()
	here := 0
	for _, x := range b.Sessions {
		if x.Here {
			here++
		}
	}
	if len(b.Sessions) != many || here != first {
		t.Errorf("%d of %d sessions are counted as here", here, len(b.Sessions))
	}
}

// The goroutine does it all by itself, beside the passes, and ends with them.
func TestTheOlderSessionsGoByThemselves(t *testing.T) {
	w := newWorld()
	lap, _ := w.watched(t, laptopID, "MacBook")
	have := lap.session(t, oldSid, 90, prompt(t, "u1", lap.space, 1, "long ago"))
	mini, _ := w.watched(t, otherID, "mini")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, d := range []*device{lap, mini} {
		must(t, d.s.Start(ctx, d.a, d.tok, d.leases, w.events))
	}
	came := func() bool {
		_, err := os.Stat(mini.pathOf(oldSid))
		return err == nil
	}
	for end := time.Now().Add(time.Minute); !came(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the session did not come to the other computer")
		}
		w.clock.Advance(time.Second)
		for _, d := range []*device{lap, mini} {
			d.s.OnHead(ns, w.storage.Head(ns))
		}
	}
	cancel()
	for _, d := range []*device{lap, mini} {
		select {
		case <-d.s.Stopped():
		case <-time.After(time.Minute):
			t.Fatal("the syncer does not end")
		}
	}
	if got := read(t, mini.pathOf(oldSid)); got != strings.ReplaceAll(have, inJSON(lap.home), inJSON(mini.home)) {
		t.Errorf("it came as %s", got)
	}
}
