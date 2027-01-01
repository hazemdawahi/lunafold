//go:build !windows

package jobhost

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/keeper"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store/storetest"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/wsclient"
)

// hostEnv makes this test's own program a daemon that keeps the jobs of a folder, until a signal.
const hostEnv = "LUNAFOLD_TEST_KEEPS_JOBS_OF"

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == contract.JobShellName {
		keeper.Help = store.Help
		os.Exit(keeper.Main(os.Args[1:]))
	}
	if dir := os.Getenv(hostEnv); dir != "" {
		os.Exit(standInDaemon(dir))
	}
	storetest.Main()
	os.Exit(m.Run())
}

// waitMax is for what should come: a busy computer takes its time.
const waitMax = 40 * time.Second

func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(waitMax); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: it did not come", what)
		}
	}
}

// fakeStarts are the starts of a device, as a test says them.
type fakeStarts struct {
	mu   sync.Mutex
	list []contract.JobRef
	of   map[string]contract.JobStart
	said map[string]string
}

func (s *fakeStarts) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func (s *fakeStarts) List() []contract.JobRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.list)
}

func (s *fakeStarts) Of(id string) (contract.JobStart, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	of, ok := s.of[id]
	return of, ok
}

func (s *fakeStarts) Said(_ context.Context, id string, _ time.Duration) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text, ok := s.said[id]
	return text, ok
}

func (s *fakeStarts) Cancel(_ context.Context, id string, by contract.JobStopper) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.list {
		if r.JobID == id && r.EndedAt == nil {
			now := time.Now().UnixMilli()
			s.list = slices.Clone(s.list)
			s.list[i].EndedAt, s.list[i].Waits, s.list[i].StoppedBy = &now, "", by
			return true, nil
		}
	}
	return false, nil
}

// device is a Host and the router that it talks to.
type device struct {
	*Host
	t      testing.TB
	dir    string
	space  string
	starts *fakeStarts
	helped *atomic.Pointer[exec.Cmd] // the last helper of a server
	helps  *atomic.Int32             // how many there were

	news  chan struct{}
	mu    sync.Mutex
	away  error                              // what the router says to every job.ended
	lists [][]contract.JobRef                // of each device.status
	ended map[string][]*contract.JobEndedMsg // by job
}

const spaceID = "spc_01test"

// kinds are the two kinds of device: a computer reads the folder itself, a server asks a helper.
var kinds = map[string]func(d *device, o store.Options) contract.JobStore{
	"computer": func(d *device, o store.Options) contract.JobStore { return store.New(d.dir, o) },
	"server": func(d *device, o store.Options) contract.JobStore {
		r := store.Connect(func() *exec.Cmd {
			cmd := shell(context.Background(), nil, "__help", d.dir)
			d.helped.Store(cmd)
			d.helps.Add(1)
			return cmd
		}, o)
		d.t.Cleanup(r.Close)
		return r
	},
}

func each(t *testing.T, test func(t *testing.T, d *device)) {
	for name, kind := range kinds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, newDevice(t, t.TempDir(), kind))
		})
	}
}

// ownSecret is what a device itself keeps secret.
const ownSecret = "lfd_FAKE-token-of-this-device"

// newDevice makes the Host over the jobs in the folder jobs of base; its space is beside them.
func newDevice(t testing.TB, base string, kind func(d *device, o store.Options) contract.JobStore) *device {
	t.Helper()
	base, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	d := &device{t: t, dir: filepath.Join(base, "jobs"), space: filepath.Join(base, "work"), starts: &fakeStarts{of: map[string]contract.JobStart{}, said: map[string]string{}},
		helped: new(atomic.Pointer[exec.Cmd]), helps: new(atomic.Int32), news: make(chan struct{}, 1), ended: map[string][]*contract.JobEndedMsg{}}
	if err := os.MkdirAll(d.space, 0o700); err != nil {
		t.Fatal(err)
	}
	d.Host = New(Options{Dir: d.dir, Shell: shell, Spaces: func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spaceID, Path: d.space}} },
		Store: kind(d, store.Options{Fresh: func() ([]string, []string) { return []string{ownSecret}, []string{d.space} }}),
		Send:  func() { wake(d.news) }, Tell: d.tell, Book: machines.Book(devHere), Refusals: &signed.Refusals{}})
	d.Starts = d.starts
	return d
}

// shell calls this test's own program under the name lunafold-sh, as a daemon does.
func shell(ctx context.Context, stdin io.Reader, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Args[0], cmd.Stdin = contract.JobShellName, stdin
	// The race detector lets each program wait a second at its end, for reports that nobody reads here.
	cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// tell is the router: it takes the end of a job only when a list named that job, and once.
func (d *device) tell(_ context.Context, end *contract.JobEndedSignedMsg) error {
	m := endOf(d.t, end)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.away != nil {
		return d.away
	}
	if !slices.ContainsFunc(d.lists, func(l []contract.JobRef) bool {
		return slices.ContainsFunc(l, func(r contract.JobRef) bool { return r.JobID == m.JobID })
	}) {
		d.t.Errorf("the end of %s comes before any list with it", m.JobID)
	}
	d.ended[m.JobID] = append(d.ended[m.JobID], m)
	return nil
}

// status is what the engine does when it sends a device.status.
func (d *device) status() {
	l := d.List()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.away == nil {
		d.lists = append(d.lists, l)
	}
}

// run runs the Host and the connection until the test ends or stop is called.
func (d *device) run() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	var all sync.WaitGroup
	all.Go(func() { _ = d.Run(ctx) })
	all.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.news:
				d.status()
			}
		}
	})
	stop = sync.OnceFunc(func() {
		cancel()
		all.Wait()
	})
	d.t.Cleanup(stop)
	return stop
}

func (d *device) setAway(err error) { d.mu.Lock(); d.away = err; d.mu.Unlock() }

// last is a job in the last list that the router got.
func (d *device) last(id string) (contract.JobRef, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.lists) == 0 {
		return contract.JobRef{}, false
	}
	l := d.lists[len(d.lists)-1]
	i := slices.IndexFunc(l, func(r contract.JobRef) bool { return r.JobID == id })
	if i < 0 {
		return contract.JobRef{}, false
	}
	return l[i], true
}

func (d *device) ends(id string) []*contract.JobEndedMsg {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.ended[id])
}

// start starts a real command with a real keeper, whose reader leaves at once.
func (d *device) start(command, cwd string) string {
	d.t.Helper()
	id := start(d.t, d.Host, contract.JobRecord{Command: command, Cwd: cwd})
	d.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitMax)
		defer cancel()
		_ = jobs.StopJobs(ctx, d.dir, nil, contract.JobStopperOwner, 0)
	})
	d.Changed()
	return id
}

func start(t testing.TB, h *Host, rec contract.JobRecord) string {
	t.Helper()
	rec = storetest.Fill(rec)
	reader, err := jobs.Create(h.Dir, rec)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	syscall.CloseOnExec(fds[0])
	ours, theirs := os.NewFile(uintptr(fds[0]), "ours"), os.NewFile(uintptr(fds[1]), "theirs")
	defer ours.Close()
	launch := h.Shell(t.Context(), nil, "__launch", h.Dir, rec.JobID)
	launch.ExtraFiles = []*os.File{theirs}
	out, err := launch.CombinedOutput()
	theirs.Close()
	if err != nil {
		t.Fatalf("the job did not start: %v %s", err, out)
	}
	if word, err := bufio.NewReader(ours).ReadString('\n'); err != nil || word != "ready\n" {
		t.Fatalf("the keeper says %q, %v", word, err)
	}
	return rec.JobID
}

func (d *device) read(m contract.JobReadMsg) (contract.JobReadResult, error) {
	d.t.Helper()
	m.For = cmp.Or(m.For, contract.JobForOwner)
	return ask[contract.JobReadResult](d.t, d.Host, &m)
}

func (d *device) stop(m contract.JobStopMsg) (contract.JobStopResult, error) {
	d.t.Helper()
	if m.For == "" { // else it is one of the older form
		m = *stopOf(d.t, m.JobID, devAir)
	}
	return ask[contract.JobStopResult](d.t, d.Host, &m)
}

func p[T any](v T) *T { return &v }

// A command that ends in its first second: the router hears of it from a list, then of its end, then a list says so.
func TestAJobOfASecond(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		d.run()
		id := d.start("echo 'Tests: 1 failed, 2 passed'; echo "+ownSecret+"; exit 3", filepath.Join(d.space))
		eventually(t, "the list with its end", func() bool { r, ok := d.last(id); return ok && r.EndedAt != nil })
		eventually(t, "its end", func() bool { return len(d.ends(id)) == 1 })
		r, _ := d.last(id)
		if r.Name != "echo" || !r.Failed || r.Lost || r.SpaceID != spaceID || r.Cwd != "" || r.EndSeq != nil || r.From != nil || r.StoppedBy != "" {
			t.Errorf("%+v", r)
		}
		if m := d.ends(id)[0]; m.Text != "Tests: 1 failed, 2 passed\n[redacted]\n" || m.From != 0 {
			t.Errorf("%+v", m)
		}
		// Who comes later asks the folder, also when nothing runs any more.
		if got, err := d.read(contract.JobReadMsg{JobID: id, Tail: p(int64(10000))}); err != nil || got.Text != d.ends(id)[0].Text || got.Job.EndedAt == nil {
			t.Errorf("%+v, %v", got, err)
		}
		if got, err := d.stop(contract.JobStopMsg{JobID: id}); err != nil || !reflect.DeepEqual(got.Job, r) {
			t.Errorf("a Stop behind the end: %+v, %v", got, err)
		}
	})
}

// The whole way of a job that waits first, runs and is stopped, and who may ask for what.
func TestTheListAndTheAnswers(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		elsewhere := t.TempDir()
		from := contract.JobFrom{DeviceID: "dev_01asks", Agent: "claude"}
		waiting := contract.JobRef{JobID: contract.NewID(contract.IDPrefixJob, time.Now()), SpaceID: spaceID, Cwd: "api", StartedAt: time.Now().UnixMilli(), Name: "npm test", Waits: "files", From: &from}
		d.starts.set(func() {
			d.starts.list = []contract.JobRef{waiting}
			d.starts.said[waiting.JobID] = "waits for the files"
		})
		d.run()
		eventually(t, "the start", func() bool { r, ok := d.last(waiting.JobID); return ok && r.Waits == "files" })
		if got, err := d.read(contract.JobReadMsg{JobID: waiting.JobID, Tail: p(int64(100))}); err != nil || got.Text != "waits for the files" || got.Job.Waits != "files" {
			t.Errorf("a start: %+v, %v", got, err)
		}

		below := filepath.Join(d.space, "api")
		if err := os.Mkdir(below, 0o700); err != nil {
			t.Fatal(err)
		}
		outside := d.start("sleep 300", elsewhere)
		id := d.start("trap 'echo saved; exit 0' TERM; echo began; while :; do sleep 0.1; done", below)
		d.starts.set(func() { // the same job in both lists is the store's
			both := waiting
			both.JobID = id
			d.starts.list = append(d.starts.list, both)
			d.starts.of[id] = contract.JobStart{From: from, Notes: []string{"no_gpu"}}
		})
		d.Changed()
		eventually(t, "the job", func() bool { r, ok := d.last(id); return ok && r.From != nil })
		if r, _ := d.last(id); r.Waits != "" || r.Name != "trap" || r.Cwd != "api" || r.EndedAt != nil || *r.From != from || !slices.Equal(r.Notes, []string{"no_gpu"}) || r.EndSeq != nil {
			t.Errorf("%+v", r)
		}
		d.mu.Lock()
		if n := len(d.lists[len(d.lists)-1]); n != 2 {
			t.Errorf("%d jobs in the list, want the job and the start", n)
		}
		d.mu.Unlock()
		if _, err := d.read(contract.JobReadMsg{JobID: outside, Tail: p(int64(1))}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("a job outside every space: %v", err)
		}
		if runs, known := d.Runs(); !known || len(runs) != 2 || !d.Busy() {
			t.Errorf("%d jobs run, known %v", len(runs), known)
		}

		none := contract.NewID(contract.IDPrefixJob, time.Now())
		if _, err := d.read(contract.JobReadMsg{JobID: none, Tail: p(int64(1))}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("no such job: %v", err)
		}
		if _, err := d.stop(contract.JobStopMsg{JobID: none}); !contract.IsCode(err, contract.CodeNotFound) {
			t.Errorf("a Stop of no such job: %v", err)
		}
		if _, err := d.stop(contract.JobStopMsg{JobID: id, For: "ses_01other"}); !contract.IsCode(err, contract.CodeForbidden) {
			t.Errorf("a session ends the job of nobody: %v", err)
		}
		if _, err := d.read(contract.JobReadMsg{JobID: id, Tail: p(int64(1)), Find: "x"}); !contract.IsCode(err, contract.CodeInvalidRequest) {
			t.Errorf("two questions in one: %v", err)
		}
		// Whoever asked has given up: nothing ends the next morning.
		late := wsclient.WithOnWay(t.Context(), (contract.JobAnswerMs+1)*time.Millisecond)
		if _, err := d.Take(late, &contract.JobStopMsg{JobID: id, For: contract.JobForOwner}); !contract.IsCode(err, contract.CodeUnavailable) {
			t.Errorf("a question from long ago: %v", err)
		}

		got, err := d.stop(contract.JobStopMsg{JobID: waiting.JobID})
		if err != nil || got.Job.EndedAt == nil || got.Job.StoppedBy != contract.JobStopperOwner {
			t.Errorf("a start that is cancelled: %+v, %v", got, err)
		}
		if begun, err := d.read(contract.JobReadMsg{JobID: id, From: p(int64(0)), WaitMs: p(int64(contract.JobRemoteWaitMs))}); err != nil || begun.Text != "began\n" {
			t.Fatalf("%+v, %v", begun, err)
		}
		got, err = d.stop(contract.JobStopMsg{JobID: id})
		if err != nil || got.Job.EndedAt == nil || got.Job.StoppedBy != contract.JobStopperOwner || got.Job.Failed {
			t.Fatalf("a Stop: %+v, %v", got, err)
		}
		eventually(t, "the end", func() bool { return len(d.ends(id)) == 1 && len(d.ends(waiting.JobID)) == 1 })
		if m := d.ends(id)[0]; !strings.HasPrefix(m.Text, "began\n") || !strings.HasSuffix(m.Text, "saved\n") { // the shell can say in between that its sleep ended
			t.Errorf("%q", m.Text)
		}
		d.starts.set(func() { d.starts.of[id] = contract.JobStart{From: from, EndSeq: 42} })
		d.Changed()
		eventually(t, "its results", func() bool { r, _ := d.last(id); return r.EndSeq != nil && *r.EndSeq == 42 })
		if len(d.ends(outside)) > 0 {
			t.Error("the router hears of a job outside every space")
		}
	})
}

// A stop has begun when its message is here: the line that brought it can go, and a command that ignores it ends all the same.
func TestAStopWhoseLineIsGone(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		id := d.start("trap '' TERM; echo works; while :; do sleep 0.05; done", d.space)
		eventually(t, "it ignores the signal", func() bool {
			got, err := d.read(contract.JobReadMsg{JobID: id, Tail: p(int64(100))})
			return err == nil && strings.Contains(got.Text, "works")
		})
		line, cut := context.WithTimeout(t.Context(), time.Second)
		defer cut()
		got, err := d.Host.stop(line, &contract.JobStopMsg{JobID: id, For: contract.JobForOwner})
		if err != nil {
			t.Fatal(err)
		}
		if j := got.(*contract.JobStopResult).Job; line.Err() == nil || j.EndedAt == nil || j.StoppedBy != contract.JobStopperOwner {
			t.Fatalf("after a stop whose line went away: %+v", j)
		}
	})
}

// A reader on a page asks from where it was and waits for more, and no answer holds up another.
func TestReadWaits(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		d.run()
		// Two pipes: one that is opened again while its first writer still has it gives the job an end, and the second writer nobody.
		for _, name := range []string{"go", "on"} {
			if err := syscall.Mkfifo(filepath.Join(d.space, name), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		id := d.start("echo one; read x < go; printf '10%%\\r20%%\\r'; read x < on; echo; echo done", d.space)
		var got contract.JobReadResult
		eventually(t, "the first line", func() bool {
			var err error
			got, err = d.read(contract.JobReadMsg{JobID: id, From: p(int64(0)), WaitMs: p(int64(contract.JobRemoteWaitMs))})
			if err != nil {
				t.Fatal(err)
			}
			return got.Text == "one\n"
		})
		next := make(chan contract.JobReadResult, 1)
		go func() {
			r, err := d.read(contract.JobReadMsg{JobID: id, From: p(got.To), WaitMs: p(int64(contract.JobRemoteWaitMs))})
			if err != nil {
				t.Error(err)
			}
			next <- r
		}()
		if err := os.WriteFile(filepath.Join(d.space, "go"), []byte("\n"), 0); err != nil {
			t.Fatal(err)
		}
		if got = <-next; got.From != 4 || strings.TrimSpace(got.Text) != "20%" {
			t.Errorf("%+v", got)
		}
		// Whoever has the state 20% reads on: the line comes from its beginning, to be written over.
		if err := os.WriteFile(filepath.Join(d.space, "on"), []byte("\n"), 0); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the end", func() bool { r, ok := d.last(id); return ok && r.EndedAt != nil })
		if again, err := d.read(contract.JobReadMsg{JobID: id, From: &got.To}); err != nil || again.From >= got.To || !strings.HasSuffix(again.Text, "\ndone\n") {
			t.Errorf("behind %d: %+v, %v", got.To, again, err)
		}
	})
}

// A long output comes part by part, and whoever asks from the end of the last one gets all of it, once.
func TestReadPartByPart(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		text := strings.Repeat("a line of the output\n", 4000)
		id := storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space}, text, storetest.Ended(time.Now(), 0))
		d.run()
		eventually(t, "the list", func() bool { _, ok := d.last(id); return ok })
		var all strings.Builder
		for at := int64(0); at < int64(len(text)); {
			r, err := d.read(contract.JobReadMsg{JobID: id, From: &at})
			if err != nil || r.From != at || r.To <= at || r.To > at+contract.JobToolChars || r.Size != int64(len(text)) {
				t.Fatalf("from %d: %d to %d of %d, %v", at, r.From, r.To, r.Size, err)
			}
			all.WriteString(r.Text)
			at = r.To
		}
		if all.String() != text {
			t.Errorf("%d bytes of %d", all.Len(), len(text))
		}
	})
}

// No order of reads gives a secret in two pieces.
func TestASecretAcrossTheCut(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		if err := os.WriteFile(filepath.Join(d.space, ".env"), []byte("API_TOKEN=abcdefgh12345678\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		text := strings.Repeat("a line before\n", 20) + "with abcdefgh12345678 and " + ownSecret + " in it\n" + strings.Repeat("a line behind\n", 20)
		id := storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space}, text, storetest.Ended(time.Now(), 0))
		d.run()
		eventually(t, "the list", func() bool { _, ok := d.last(id); return ok })
		hidden := func(what, s string) {
			t.Helper()
			for _, piece := range []string{"abcdefgh", "12345678", "FAKE-tok", "is-device"} {
				if strings.Contains(s, piece) {
					t.Errorf("%s: %q in %q", what, piece, s)
				}
			}
		}
		at := int64(strings.Index(text, "with"))
		for from := at - 2; from < at+60; from += 3 {
			got, err := d.read(contract.JobReadMsg{JobID: id, From: &from})
			if err != nil {
				t.Fatal(err)
			}
			hidden(fmt.Sprintf("from %d", from), got.Text)
			tail := int64(len(text)) - from
			if got, err = d.read(contract.JobReadMsg{JobID: id, Tail: &tail}); err != nil {
				t.Fatal(err)
			}
			hidden(fmt.Sprintf("the last %d", tail), got.Text)
		}
		if got, err := d.read(contract.JobReadMsg{JobID: id, Find: "abcdefgh"}); err != nil || got.Text != "" {
			t.Errorf("a search for it: %+v, %v", got, err)
		}
		eventually(t, "the end", func() bool { return len(d.ends(id)) == 1 })
		hidden("the end", d.ends(id)[0].Text)
	})
}

// What a start says of itself, such as the last lines of an install that failed, leaves the device like an output: without the
// secrets of the start's folder, and no longer than an output there (jobs.md §6).
func TestTheWordsOfAStart(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		below := filepath.Join(d.space, "apps", "web")
		if err := errors.Join(os.MkdirAll(below, 0o700), os.WriteFile(filepath.Join(below, ".env"), []byte("API_TOKEN=abcdefgh12345678\n"), 0o600)); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		failed := contract.JobRef{JobID: contract.NewID(contract.IDPrefixJob, now), SpaceID: spaceID, Cwd: "apps/web", StartedAt: now.UnixMilli(), EndedAt: p(now.UnixMilli()), Failed: true, NotStarted: "setup"}
		long := failed
		long.JobID = contract.NewID(contract.IDPrefixJob, now.Add(time.Millisecond))
		d.starts.set(func() {
			d.starts.list = []contract.JobRef{failed, long}
			d.starts.said[failed.JobID] = "npm error the registry said no to abcdefgh12345678 and " + ownSecret
			d.starts.said[long.JobID] = strings.Repeat("ä", contract.JobEndKeepBytes) + " an end" // the cut is in the middle of an ä
		})
		d.run()
		eventually(t, "the ends", func() bool { return len(d.ends(failed.JobID)) == 1 && len(d.ends(long.JobID)) == 1 })
		read := func(id string) string {
			t.Helper()
			got, err := d.read(contract.JobReadMsg{JobID: id, Tail: p(int64(1000))})
			if err != nil {
				t.Fatal(err)
			}
			return got.Text
		}
		for where, text := range map[string]string{"job.ended": d.ends(failed.JobID)[0].Text, "job.read": read(failed.JobID)} {
			if text != "npm error the registry said no to [redacted] and [redacted]" {
				t.Errorf("%s: %q", where, text)
			}
		}
		for where, text := range map[string]string{"job.ended": d.ends(long.JobID)[0].Text, "job.read": read(long.JobID)} {
			if len(text) != contract.JobEndKeepBytes-1 || !strings.HasPrefix(text, "ä") || !strings.HasSuffix(text, "ä an end") {
				t.Errorf("%s: %d bytes, %.10q", where, len(text), text)
			}
		}
	})
	t.Run("a store that masks nothing", func(t *testing.T) {
		now := time.Now().UnixMilli()
		h := newTold(time.Now())
		h.Starts = &fakeStarts{list: []contract.JobRef{{JobID: "job_01a", SpaceID: "spc_01a", StartedAt: now, EndedAt: &now}}, said: map[string]string{"job_01a": "it says no"}}
		h.look(t)
		h.clock.Advance(contract.JobScanMs * time.Millisecond)
		h.look(t)
		got, err := ask[contract.JobReadResult](t, h.Host, &contract.JobReadMsg{JobID: "job_01a", For: contract.JobForOwner, Tail: p(int64(9))})
		if err != nil || got.Text != "" || got.Job.JobID != "job_01a" || len(h.ends) != 1 || h.ends[0].Text != "" {
			t.Errorf("%+v, %v, %+v", got, err, h.ends)
		}
	})
}

// A job that printed 1 GB, whose middle its keeper gave back: an answer and the message of its end stay short.
func TestAnOutputOfAGigabyte(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		id := storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space}, "first\n", storetest.Ended(time.Now(), 0))
		f, err := os.OpenFile(filepath.Join(d.dir, id, "out.log"), os.O_RDWR|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		// A hole takes no room on the disk.
		if err := errors.Join(f.Truncate(1<<30), func() error { _, err := f.WriteString(strings.Repeat("a line of it\n", 20_000) + "last\n"); return err }()); err != nil {
			t.Fatal(err)
		}
		d.run()
		eventually(t, "the end", func() bool { return len(d.ends(id)) == 1 })
		m := d.ends(id)[0]
		if m.Size < 1<<30 || len(m.Text) > contract.JobEndKeepBytes+200 || !strings.HasSuffix(m.Text, "\nlast\n") {
			t.Errorf("%d bytes of %d, %q", len(m.Text), m.Size, m.Text[max(0, len(m.Text)-30):])
		}
		for _, q := range []contract.JobReadMsg{{Tail: p(int64(1 << 40))}, {From: p(int64(0))}, {Find: "a line"}} {
			q.JobID = id
			got, err := d.read(q)
			if err != nil || len(got.Text) > contract.JobReadMaxBytes+200 || got.Size != m.Size {
				t.Errorf("%d bytes of %d, %v", len(got.Text), got.Size, err)
			}
		}
	})
}

// Sixty jobs: the list has the ones that run and the newest, and each end that it names goes once.
func TestSixtyJobs(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		began := time.Now().Add(-time.Hour)
		runs := storetest.Start(t, d.dir, contract.JobRecord{Command: "npm run dev", Cwd: d.space, StartedAt: began.Add(-time.Hour).UnixMilli()})
		var ids []string
		for i := range 60 {
			at := began.Add(time.Duration(i) * time.Second)
			ids = append(ids, storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space, StartedAt: at.UnixMilli()}, "ok\n", storetest.Ended(at.Add(time.Millisecond), 0)))
		}
		d.run()
		eventually(t, "the ends", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return len(d.ended) == contract.JobsReportMax-1 })
		d.mu.Lock()
		defer d.mu.Unlock()
		l := d.lists[len(d.lists)-1]
		if len(l) != contract.JobsReportMax || l[0].JobID != runs.ID || l[1].JobID != ids[59] || l[49].JobID != ids[11] {
			t.Fatalf("%d jobs, first %+v", len(l), l[0])
		}
		for id, all := range d.ended {
			if len(all) != 1 {
				t.Errorf("%s ended %d times", id, len(all))
			}
		}
	})
}

// A program of the agents' user can write a record of its own. The router takes no list that is too long, so one with a folder, a
// session or a stopper that the router would refuse anyway is in none: the other jobs of the device stay on the page.
func TestAPlantedRecord(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		good := storetest.Start(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: filepath.Join(d.space, "shop"), SessionID: p("ses_01one")})
		long := strings.Repeat("a", 96_000)
		by := storetest.Ended(time.Now(), 0)
		by.StoppedBy = contract.JobStopper(long)
		for _, planted := range []struct {
			rec contract.JobRecord
			end *contract.JobEnd
		}{
			{contract.JobRecord{Cwd: d.space + strings.Repeat("/a", 48_000)}, storetest.Ended(time.Now(), 0)},
			{contract.JobRecord{Cwd: d.space, SessionID: &long}, storetest.Ended(time.Now(), 0)},
			{contract.JobRecord{Cwd: d.space}, by},
			{contract.JobRecord{Cwd: d.space + "/a\nb"}, storetest.Ended(time.Now(), 0)},
			{contract.JobRecord{Cwd: d.space, SessionID: p("ses 01")}, storetest.Ended(time.Now(), 0)},
		} {
			planted.rec.Command = "npm test"
			storetest.Put(t, d.dir, planted.rec, "ok\n", planted.end)
		}
		d.run()
		eventually(t, "the good one", func() bool { _, ok := d.last(good.ID); return ok })
		if l := d.List(); len(l) != 1 || l[0].Cwd != "shop" || l[0].SessionID != "ses_01one" {
			b, _ := contract.Marshal(l)
			t.Errorf("%d jobs with %d bytes: %.300s", len(l), len(b), b)
		}
	})
}

// What a command puts in the place of its own files leads nowhere and holds up nobody.
func TestAFolderFullOfTraps(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		secret := filepath.Join(d.space, "id")
		if err := os.WriteFile(secret, []byte("nobody may read this\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		put := func() string {
			return storetest.Put(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space}, "ok\n", storetest.Ended(time.Now(), 0))
		}
		in := func(id, name string, make func(path string) error) string {
			path := filepath.Join(d.dir, id, name)
			_ = os.Remove(path)
			if err := make(path); err != nil {
				t.Fatal(err)
			}
			return id
		}
		link := func(path string) error { return os.Symlink(secret, path) }
		pipe := func(path string) error { return syscall.Mkfifo(path, 0o600) }
		good := put()
		traps := []string{in(put(), "out.log", link), in(put(), "out.log", pipe), in(put(), "job.json", pipe), in(put(), "end.json", pipe), in(put(), "seen-router.json", pipe),
			in(put(), "stop.json", link), in(put(), "main.json", pipe)}
		if err := errors.Join(syscall.Mkfifo(filepath.Join(d.dir, contract.NewID(contract.IDPrefixJob, time.Now())), 0o600), os.Symlink(d.space, filepath.Join(d.dir, contract.NewID(contract.IDPrefixJob, time.Now())))); err != nil {
			t.Fatal(err)
		}
		d.run()
		eventually(t, "the end of the good one", func() bool { return len(d.ends(good)) == 1 })
		for _, id := range traps {
			for _, q := range []contract.JobReadMsg{{Tail: p(int64(100))}, {Find: "nobody"}} {
				q.JobID = id
				if got, err := d.read(q); err == nil && strings.Contains(got.Text, "nobody may") {
					t.Errorf("%s: %q", id, got.Text)
				}
			}
			if _, err := d.stop(contract.JobStopMsg{JobID: id}); err != nil && !contract.IsCode(err, contract.CodeNotFound) {
				t.Errorf("a Stop of %s: %v", id, err)
			}
			for _, m := range d.ends(id) {
				if strings.Contains(m.Text, "nobody") {
					t.Errorf("%s: %q", id, m.Text)
				}
			}
		}
	})
}

// A computer that restarted has no keeper any more: its jobs are lost, and the router hears what they said last.
func TestAfterARestart(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		id := storetest.Put(t, d.dir, contract.JobRecord{Command: "python3 train.py", Cwd: d.space, SessionID: p("ses_01one")}, "step 5/100\nstep 6/100\nstep 7/100\n", nil)
		d.run()
		eventually(t, "its end", func() bool { return len(d.ends(id)) == 1 })
		r, ok := d.last(id)
		if !ok || !r.Lost || r.EndedAt == nil || r.Failed || r.SessionID != "ses_01one" || r.Done == nil || *r.Done != 7 || *r.Total != 100 {
			t.Errorf("%+v", r)
		}
		if m := d.ends(id)[0]; m.SessionID != "ses_01one" || !strings.HasSuffix(m.Text, "\nstep 7/100\n") {
			t.Errorf("%+v", m)
		}
	})
}

// Without a job a device pays nothing: no folder, no program that stays, no look at the disk. And the list is not there before
// the folder was read, and empty from then on.
func TestAnIdleDevice(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		if d.List() != nil || !d.Busy() {
			t.Error("a list before anybody looked")
		}
		clock := fakes.NewClock(time.Now())
		d.o.Clock = clock
		counts := &countedStore{JobStore: d.Store, helps: d.helps}
		d.Store = counts
		d.run()
		eventually(t, "the first status", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return len(d.lists) == 1 })
		if l := d.List(); l == nil || len(l) != 0 || d.Busy() {
			t.Errorf("%v", l)
		}
		for range 100 {
			clock.Advance(6 * time.Minute)
			time.Sleep(time.Millisecond)
			d.List()
		}
		if n := counts.lists.Load(); n != 1 {
			t.Errorf("%d looks in 10 hours", n)
		}
		if d.mu.Lock(); len(d.lists) != 1 {
			t.Errorf("%d times news of nothing", len(d.lists))
		}
		d.mu.Unlock()
		if _, err := os.Lstat(d.dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the folder of the jobs: %v", err)
		}
		eventually(t, "the end of the last helper", func() bool { return counts.rested.Load() == d.helps.Load() })
	})
}

type countedStore struct {
	contract.JobStore
	helps         *atomic.Int32
	lists, rested atomic.Int32 // rested: how many helpers there were at the last Rest
}

func (c *countedStore) List(ctx context.Context) ([]contract.Job, error) {
	c.lists.Add(1)
	return c.JobStore.List(ctx)
}

func (c *countedStore) Rest() {
	if r, ok := c.JobStore.(interface{ Rest() }); ok {
		r.Rest()
	}
	c.rested.Store(c.helps.Load())
}

// A router that was away hears of each end later, also from the next daemon, and of none twice.
func TestEndsWhileTheRouterIsAway(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		stop := d.run()
		id := d.start("sleep 300", d.space)
		eventually(t, "the job", func() bool { _, ok := d.last(id); return ok })
		d.setAway(contract.NewError(contract.CodeUnavailable, "away"))
		if _, err := d.stop(contract.JobStopMsg{JobID: id}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the end in the list", func() bool { l := d.List(); return len(l) == 1 && l[0].EndedAt != nil })
		stop()
		if len(d.ends(id)) != 0 {
			t.Fatal("a router that is away heard of it")
		}

		next := newDevice(t, filepath.Dir(d.dir), kinds["computer"])
		stop = next.run()
		eventually(t, "the end from the next daemon", func() bool { return len(next.ends(id)) == 1 })
		eventually(t, "the note", func() bool {
			all, err := next.Store.List(t.Context())
			return err == nil && len(all) == 1 && all[0].SeenBy(router).End
		})
		stop()
		third := newDevice(t, filepath.Dir(d.dir), kinds["computer"])
		third.run()
		eventually(t, "the list of the third", func() bool { _, ok := third.last(id); return ok })
		third.LastWords(t.Context())
		if third.Changed(); len(third.ends(id)) != 0 {
			t.Error("the router hears of an end twice")
		}
	})
}

// Before a sleep or a stop: the ends that the router has not heard of go out at once, and a job that runs holds up nobody.
func TestLastWords(t *testing.T) {
	each(t, func(t *testing.T, d *device) {
		d.LastWords(t.Context()) // nobody has looked yet
		d.run()
		runs := d.start("sleep 300", d.space)
		short := storetest.Start(t, d.dir, contract.JobRecord{Command: "npm test", Cwd: d.space})
		d.Changed()
		eventually(t, "both", func() bool { _, a := d.last(runs); _, b := d.last(short.ID); return a && b })
		short.Print("42 passed\n")
		short.End(0)
		ctx, cancel := context.WithTimeout(t.Context(), waitMax)
		defer cancel()
		d.LastWords(ctx)
		if ctx.Err() != nil {
			t.Fatal("it waits for the job that runs")
		}
		if ends := d.ends(short.ID); len(ends) != 1 || ends[0].Text != "42 passed\n" || len(d.ends(runs)) != 0 {
			t.Errorf("%+v", ends)
		}
	})
}

// A helper that hangs holds up nobody for long, and one that is killed is followed by the next. So is one whose program an
// update replaced.
func TestAHelperThatFails(t *testing.T) {
	d := newDevice(t, t.TempDir(), kinds["server"])
	// The program is a file of its own, which an update puts another one in the place of.
	exe := filepath.Join(t.TempDir(), "lunafold")
	update := func() {
		t.Helper()
		raw, err := os.ReadFile(os.Args[0])
		if err == nil {
			err = os.WriteFile(exe+".new", raw, 0o700)
		}
		if err := errors.Join(err, os.Rename(exe+".new", exe)); err != nil {
			t.Fatal(err)
		}
	}
	update()
	r := store.Connect(func() *exec.Cmd {
		cmd := shell(context.Background(), nil, "__help", d.dir)
		cmd.Path = exe
		d.helped.Store(cmd)
		d.helps.Add(1)
		return cmd
	}, store.Options{Spaces: []string{d.space}})
	defer r.Close()
	d.Store = r
	d.run()
	first := d.start("sleep 300", d.space)
	eventually(t, "the first job", func() bool { _, ok := d.last(first); return ok })

	update() // the helper lives on in the program that is gone
	second := d.start("sleep 300", d.space)
	eventually(t, "a job behind an update", func() bool { _, ok := d.last(second); return ok })

	if err := d.helped.Load().Process.Kill(); err != nil {
		t.Fatal(err)
	}
	third := d.start("sleep 300", d.space)
	eventually(t, "a job behind the end of the helper", func() bool { _, ok := d.last(third); return ok })

	if err := d.helped.Load().Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	eventually(t, "an answer behind a helper that hangs", func() bool {
		_, err := d.read(contract.JobReadMsg{JobID: first, Tail: p(int64(10))})
		return err == nil
	})
	if len(d.List()) != 3 { // it stays as it was
		t.Errorf("%+v", d.List())
	}
	eventually(t, "the next helper", func() bool {
		got, err := d.stop(contract.JobStopMsg{JobID: first})
		return err == nil && got.Job.EndedAt != nil
	})
}

// standInDaemon keeps the jobs of dir until a signal: SIGTERM ends it as a daemon ends.
func standInDaemon(dir string) int {
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	h := New(Options{Dir: dir, Store: store.New(dir, store.Options{}), Shell: shell, Send: func() {}, Tell: func(context.Context, *contract.JobEndedSignedMsg) error { return nil }, Book: machines.Book(devHere),
		Spaces: func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spaceID, Path: "/"}} }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = h.Run(ctx) }()
	go func() {
		var id string
		for id == "" { // it says which jobs it lists
			time.Sleep(20 * time.Millisecond)
			if l := h.List(); len(l) > 0 {
				id = l[0].JobID
			}
		}
		fmt.Println(id)
	}()
	// The job is a child of this process as far as a job can be: it started it.
	if os.Getenv("LUNAFOLD_TEST_STARTS") != "" {
		t := &testing.T{}
		start(plainT{t}, h, contract.JobRecord{Command: "sleep 300", Cwd: "/"})
		h.Changed()
	}
	<-term
	h.LastWords(ctx)
	cancel()
	<-done
	return 0
}

// plainT is for start outside a test.
type plainT struct{ *testing.T }

func (plainT) Helper()                  {}
func (plainT) Context() context.Context { return context.Background() }
func (plainT) Fatal(a ...any)           { fmt.Fprintln(os.Stderr, a...); os.Exit(1) }
func (plainT) Fatalf(f string, a ...any) {
	fmt.Fprintf(os.Stderr, f+"\n", a...)
	os.Exit(1)
}

// No end of a daemon ends a job, and the next one lists it under the same id.
func TestAJobOutlivesItsDaemon(t *testing.T) {
	for _, how := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
		t.Run(how.String(), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "jobs")
			t.Cleanup(func() { _ = jobs.StopJobs(context.Background(), dir, nil, contract.JobStopperOwner, 0) })
			daemon := func(env ...string) (id string, end func(syscall.Signal)) {
				cmd := exec.Command(os.Args[0])
				cmd.Env = append(append(os.Environ(), hostEnv+"="+dir, "GORACE=atexit_sleep_ms=0"), env...)
				cmd.Stderr = os.Stderr
				cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				out, err := cmd.StdoutPipe()
				if err == nil {
					err = cmd.Start()
				}
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = cmd.Process.Kill() })
				id, err = bufio.NewReader(out).ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(id), func(s syscall.Signal) {
					// The whole group, as a terminal or a service manager signals it.
					_ = syscall.Kill(-cmd.Process.Pid, s)
					_ = cmd.Wait()
				}
			}
			first, end := daemon("LUNAFOLD_TEST_STARTS=1")
			end(how)
			all, err := store.New(dir, store.Options{}).List(t.Context())
			if err != nil || len(all) != 1 || all[0].State != contract.JobRunning || all[0].StopAsked != nil {
				t.Fatalf("behind the daemon: %+v, %v", all, err)
			}
			second, end := daemon()
			end(syscall.SIGTERM)
			if second != first || first != all[0].JobID {
				t.Errorf("the first daemon listed %s, the next one %s", first, second)
			}
		})
	}
}
