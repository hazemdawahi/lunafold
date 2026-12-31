package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const ignoresResults = "outputs/\nruns/\n*.pt\n*.bin\n.env\nnode_modules/\n"

func withRuns(fn func(ns, path string) bool) deviceOption {
	return func(c *deviceConfig) { c.runs = fn }
}

// freeOnly gives the disk of d so much room, and that of every other device a lot.
func (d *device) freeOnly(free func() int64) {
	old := diskFree
	diskFree = func(l *localFS) (int64, error) {
		root, err := os.Stat(d.root) // the engine has it by its real path
		if at, lerr := os.Stat(l.root); err == nil && lerr == nil && os.SameFile(root, at) {
			return free(), nil
		}
		return 1 << 40, nil
	}
	d.t.Cleanup(func() { diskFree = old })
}

// results sends what lies below paths, as the end of a command does.
func (d *device) results(paths ...string) contract.SentResults {
	d.t.Helper()
	return d.resultsAfter(contract.ResultsEnd{At: time.Now().UnixMilli()}, paths...)
}

func (d *device) resultsAfter(end contract.ResultsEnd, paths ...string) contract.SentResults {
	d.t.Helper()
	said, err := d.s.SendResults(testCtx(d.t), testNS, paths, end)
	if err != nil {
		d.t.Fatalf("%s: SendResults: %v", d.name, err)
	}
	return said
}

// land gets what is new, and the results that can be here now. By itself the engine does the second a moment after the first.
func (d *device) land() {
	d.t.Helper()
	d.apply()
	e := d.s.engine(testNS)
	if err := e.call(testCtx(d.t), func(ctx context.Context) error {
		e.landAt = time.Time{}
		return e.landResults(ctx)
	}); err != nil {
		d.t.Fatalf("%s: landResults: %v", d.name, err)
	}
}

func staysOf(said contract.SentResults) map[string]contract.JobResultWhy {
	out := map[string]contract.JobResultWhy{}
	for _, f := range said.Stays {
		out[f.Path] = f.Why
	}
	return out
}

// home has the project p on a server that ran a command, and on a computer.
func resultHome(t *testing.T, opts ...deviceOption) (c *cluster, box, mac *device) {
	c = newCluster(t)
	box = c.device("gpu-box", contract.DeviceMachine)
	mac = c.device("MacBook", contract.DeviceLaptop, opts...)
	mac.write("p/.gitignore", ignoresResults)
	mac.write("p/train.py", "print()")
	mac.flush()
	box.land()
	return c, box, mac
}

func TestWhatIsNoResult(t *testing.T) {
	c := newCluster(t)
	d := c.device("MacBook", contract.DeviceLaptop, withOverrides("**/.env.production"), withFiles(map[string]string{
		"p/.gitignore": ignoresResults, "p/.lunafoldignore": "scratch/\n*.tmp\n", "p/there/a.txt": "a", "p/m.pt": "m", "q/x": "x",
		"p/sub/.git/HEAD": "ref: refs/heads/main\n",
	}))
	d.symlink("p/away", filepath.Join(d.root, "q"))
	for _, x := range []struct {
		path string
		dir  bool
		want contract.ResultRefusal
	}{
		{"p/outputs", true, ""}, {"p/not/there/yet", false, ""}, {"p/m.pt", false, ""}, {"p/there", true, ""}, {"p/sub/outputs", true, ""},
		{"p", true, contract.ResultOutside}, {"q/x", false, contract.ResultOutside}, {"", true, contract.ResultOutside}, {"p/../q", false, contract.ResultOutside},
		{"p/.env", false, contract.ResultPrivate}, {"p/.env.production", false, contract.ResultPrivate}, {"p/.aws", true, contract.ResultPrivate},
		{"p/server.key", false, contract.ResultPrivate}, {"p/outputs/token.txt", false, contract.ResultPrivate}, {"p/secrets", true, contract.ResultPrivate},
		{"p/outputs/secrets/db.txt", false, contract.ResultPrivate}, {"p/prod.env", false, contract.ResultPrivate},
		{"p/.git", true, contract.ResultGit}, {"p/.git/config", false, contract.ResultGit}, {"p/.GIT", true, contract.ResultGit},
		{"p/node_modules", true, contract.ResultBuiltin}, {"p/a/__pycache__", true, contract.ResultBuiltin},
		{"p/scratch", true, contract.ResultRule}, {"p/scratch/log.txt", false, contract.ResultRule}, {"p/x.tmp", false, contract.ResultRule},
		{"p/.vscode", true, contract.ResultProtected}, {"p/.husky/pre-commit", false, contract.ResultProtected},
		{"p/away", false, contract.ResultLink}, {"p/away/x", false, contract.ResultLink},
	} {
		why, err := d.s.CheckResult(testCtx(t), testNS, "p", x.path, x.dir)
		if err != nil || why != x.want {
			t.Errorf("%s: %q, %v, want %q", x.path, why, err, x.want)
		}
	}
	if diskFolds(t) { // a PC's disk keeps ſ and s apart
		d.write("p/There2/a", "a")
		want := contract.ResultOutside
		if _, err := os.Stat(d.abs("p/ſub")); err != nil {
			want = "" // on Windows it is a name of its own, of a folder that is not there yet
		}
		if why, _ := d.s.CheckResult(testCtx(t), testNS, "p", "p/ſub", true); why != want {
			t.Errorf("a name that opens another folder: %q, want %q", why, want)
		}
	}
	if detectFold(d.root) {
		if why, _ := d.s.CheckResult(testCtx(t), testNS, "p", "p/.ENV", false); why != contract.ResultPrivate {
			t.Errorf(".ENV: %q", why)
		}
	}
}

func TestWhatWasNamedComes(t *testing.T) {
	tiny(t, contract.DataMinBytes, 4096)
	c, box, mac := resultHome(t)
	box.write("p/.lunafoldignore", "*.raw\n")
	box.flush()
	mac.land()
	for p, text := range map[string]string{
		"p/outputs/a.txt": "a", "p/outputs/deep/er/b.bin": "b", "p/model.pt": "m", "p/outputs/empty": "",
		"p/outputs/.env": "K=1", "p/outputs/prod.env": "K=2", "p/outputs/secrets/db.txt": "s", "p/outputs/token.txt": "t",
		"p/outputs/node_modules/x/index.js": "n", "p/outputs/x.raw": "r", "p/outputs/big.pt": strings.Repeat("b", 4097),
		"p/outputs/clone/.git/HEAD": "ref: refs/heads/main\n", "p/outputs/clone/keys.txt": "k", "p/outputs/clone/.gitignore": "keys.txt\n",
		"p/outputs/bare/HEAD": "ref: refs/heads/main\n", "p/outputs/bare/objects/x": "o", "p/outputs/bare/refs/y": "r",
		"p/runs/other.txt": "nobody named it", "p/last.pt": "nor this",
	} {
		box.write(p, text)
	}
	links := filepath.Separator == '/' // a PC needs a right of its own to make one
	if links {
		box.symlink("p/outputs/best.bin", "deep/er/b.bin")
		box.symlink("p/outputs/away.pt", "/mnt/checkpoints/9.pt")
		box.symlink("p/outputs/up.pt", "../last.pt")
	}
	box.flush()
	mac.land()
	if got := c.remotePaths("p/outputs"); len(got) != 0 {
		t.Fatalf("something went before the end: %v", got)
	}
	said := box.results("p/outputs", "p/model.pt")
	files := int64(4)
	want := map[string]contract.JobResultWhy{
		"p/outputs/.env": contract.JobResultPrivate, "p/outputs/prod.env": contract.JobResultPrivate, "p/outputs/secrets/": contract.JobResultPrivate,
		"p/outputs/token.txt": contract.JobResultPrivate, "p/outputs/node_modules/": contract.JobResultRule, "p/outputs/x.raw": contract.JobResultRule,
		"p/outputs/big.pt": contract.JobResultTooLarge, "p/outputs/clone/": contract.JobResultRepository, "p/outputs/bare/": contract.JobResultRepository,
	}
	if links {
		files += 3
		want["p/outputs/away.pt"], want["p/outputs/up.pt"] = contract.JobResultLink, contract.JobResultLink
	}
	if got := staysOf(said); !maps.Equal(got, want) {
		t.Errorf("what stays: %v\nwant %v", got, want)
	}
	if said.Files != files || said.Waits || !slices.Equal(said.Named, []string{"p/outputs/", "p/model.pt"}) || said.Seq == 0 {
		t.Errorf("said %+v", said)
	}
	if said.Stays[0].Why != contract.JobResultTooLarge || said.Stays[0].Size == nil || *said.Stays[0].Size != 4097 {
		t.Errorf("the first that stays: %+v", said.Stays[0])
	}
	mac.land()
	mac.mustRead("p/outputs/a.txt", "a")
	mac.mustRead("p/outputs/deep/er/b.bin", "b")
	mac.mustRead("p/outputs/empty", "")
	mac.mustRead("p/model.pt", "m")
	for _, p := range []string{"p/outputs/.env", "p/outputs/prod.env", "p/outputs/secrets", "p/outputs/token.txt", "p/outputs/x.raw", "p/outputs/clone",
		"p/outputs/bare", "p/outputs/node_modules", "p/outputs/big.pt", "p/runs", "p/last.pt"} {
		if mac.exists(p) {
			t.Errorf("%s came", p)
		}
		if at := c.remotePaths(p); len(at) != 0 {
			t.Errorf("the router has %v", at)
		}
	}
	if m := mac.s.ResultsIn(testNS, []string{"p/outputs", "p/model.pt"}, false); m.Count != 0 {
		t.Errorf("not here: %+v", m)
	}
	// Once more: nothing goes twice, and what is here stays as it is.
	before := len(box.st.requests())
	if again := box.results("p/outputs", "p/model.pt"); again.Files != files || again.Waits {
		t.Errorf("again: %+v", again)
	}
	if n := len(box.st.requests()); n != before {
		t.Errorf("%d commits for nothing", n-before)
	}
}

func TestAResultBesideWhatIsThere(t *testing.T) {
	c, box, mac := resultHome(t)
	mac.write("p/outputs/score.txt", "mine")
	mac.flush()
	box.write("p/outputs/score.txt", "one")
	box.write("p/outputs/model.bin", "one")
	box.results("p/outputs")
	mac.land()
	mac.mustRead("p/outputs/score.txt", "one")
	copies := mac.conflictCopies("p/outputs", "score")
	if len(copies) != 1 {
		t.Fatalf("copies %v", copies)
	}
	mac.mustRead("p/outputs/"+copies[0], "mine")

	// The next one takes the place of what nobody changed, and what somebody changed stays beside it.
	mac.write("p/outputs/model.bin", "my own model")
	box.write("p/outputs/score.txt", "two")
	box.write("p/outputs/model.bin", "two")
	box.results("p/outputs")
	mac.land()
	mac.mustRead("p/outputs/score.txt", "two")
	mac.mustRead("p/outputs/model.bin", "two")
	if got := mac.conflictCopies("p/outputs", "score"); len(got) != 1 {
		t.Errorf("copies of score.txt: %v", got)
	}
	if got := mac.conflictCopies("p/outputs", "model"); len(got) != 1 {
		t.Errorf("copies of model.bin: %v", got)
	} else {
		mac.mustRead("p/outputs/"+got[0], "my own model")
	}
	// All of that is the computer's: nothing of it goes to anybody.
	mac.rescan()
	mac.flush()
	box.land()
	if got := c.remotePaths("p/outputs"); !slices.Equal(got, []string{"p/outputs", "p/outputs/model.bin", "p/outputs/score.txt"}) {
		t.Errorf("the router has %v", got)
	}
	if got := box.names("p/outputs"); !slices.Equal(got, []string{"model.bin", "score.txt"}) {
		t.Errorf("the server has %v", got)
	}
}

func TestNoDeleteTakesAResult(t *testing.T) {
	c, box, mac := resultHome(t)
	air := c.device("Air", contract.DeviceLaptop)
	air.stop()
	box.write("p/outputs/one.bin", "one")
	box.write("p/outputs/gone.bin", "gone")
	box.results("p/outputs")
	mac.land()
	// A person deletes one here: it does not come back, and the others keep it.
	mac.remove("p/outputs/gone.bin")
	mac.rescan()
	mac.restart()
	if mac.exists("p/outputs/gone.bin") {
		t.Error("a result that was deleted here came back")
	}
	c.mustEntry("p/outputs/gone.bin")
	// The second command empties the folder first.
	box.remove("p/outputs")
	box.write("p/outputs/two.bin", "two")
	box.flush()
	box.results("p/outputs")
	box.rescan()
	mac.land()
	air.start()
	air.land()
	for _, d := range []*device{mac, air} {
		d.mustRead("p/outputs/one.bin", "one")
		d.mustRead("p/outputs/two.bin", "two")
	}
	if box.exists("p/outputs/one.bin") {
		t.Error("the server got back what its command deleted")
	}
	// Somebody takes the entry from the router: every disk keeps its file.
	en := c.mustEntry("p/outputs/two.bin")
	c.commitAs("dev_air", "Air", contract.Delete("p/outputs/two.bin", contract.BaseVersion(en.Version), false))
	mac.land()
	box.land()
	mac.rescan()
	mac.mustRead("p/outputs/two.bin", "two")
	box.mustRead("p/outputs/two.bin", "two")
}

func TestTwoMachinesWriteOneResult(t *testing.T) {
	c, box, mac := resultHome(t)
	pc := c.device("PC", contract.DeviceLaptop)
	box.write("p/best.pt", "of the server")
	pc.write("p/best.pt", "of the PC")
	if said := box.results("p/best.pt"); said.Waits || said.Files != 1 {
		t.Fatalf("server: %+v", said)
	}
	for i := 0; ; i++ {
		said := pc.results("p/best.pt")
		if !said.Waits {
			if said.Files != 2 {
				t.Errorf("PC: %+v", said)
			}
			break
		}
		if i == 5 {
			t.Fatalf("the PC still waits: %+v", said)
		}
	}
	mac.land()
	if m := mac.in("p/best.pt"); m.Here != 2 || m.Count != 0 { // the copy of a file that was named is one of its results
		t.Errorf("home says %+v", m)
	}
	for _, d := range []*device{box, mac, pc} {
		d.land()
		got := []string{}
		for _, n := range d.names("p") {
			if strings.HasSuffix(n, ".pt") {
				text, _ := d.read("p/" + n)
				got = append(got, text)
			}
		}
		if slices.Sort(got); !slices.Equal(got, []string{"of the PC", "of the server"}) {
			t.Errorf("%s has %v", d.name, got)
		}
	}
}

// A copy of a file that git ignores stays out as well, but a long name is cut for it: then git's line may not fit any more, and the copy
// would go to every machine. So the result of another machine stays in the hub, the file here stays what it is, and the end of the command
// is held up by neither.
func TestAResultWhoseCopyWouldSync(t *testing.T) {
	_, box, mac := resultHome(t)
	best := "q/" + strings.Repeat("best", 60) + ".bin"
	mac.write("q/.gitignore", baseOf(best)+"\n")
	mac.flush()
	box.land()
	mac.write(best, "of the Mac")
	if said := mac.results(best); said.Files != 1 || said.Waits {
		t.Fatalf("Mac: %+v", said)
	}
	box.write(best, "of the server")
	box.results(best)
	said := box.results(best)
	if want := map[string]contract.JobResultWhy{best: contract.JobResultRule}; said.Waits || said.Files != 0 || !maps.Equal(staysOf(said), want) {
		t.Fatalf("server: %+v", said)
	}
	box.mustRead(best, "of the server")
	mac.land()
	mac.mustRead(best, "of the Mac")
	if m := box.s.ResultsIn(testNS, []string{best}, false); m.Count != 1 || m.Rule != "kept_local" {
		t.Errorf("the server says of it %+v", m)
	}
	for _, d := range []*device{box, mac} {
		for _, n := range d.names("q") {
			if IsConflictPath("q/"+n, best) {
				t.Errorf("%s has %s", d.name, n)
			}
		}
	}
}

func TestResultsAndTheRoom(t *testing.T) {
	c, box, mac := resultHome(t)
	h := c.full(10000, 1000, contract.SystemClock)
	h.tell()
	for i, size := range []int{3000, 4000, 5000} {
		box.write(fmt.Sprintf("p/outputs/ckpt%d.bin", i+1), strings.Repeat(fmt.Sprint(i), size))
	}
	said := box.results("p/outputs")
	if want := map[string]contract.JobResultWhy{"p/outputs/ckpt3.bin": contract.JobResultNoRoom}; said.Files != 2 || !said.Waits || !maps.Equal(staysOf(said), want) {
		t.Fatalf("said %+v", said)
	}
	named := func() (out []any) {
		for _, w := range box.s.Warnings() {
			if w.Code == contract.WarnInvalidName && w.Details["rule"] == ruleNoRoom {
				out = append(out, w.Details["path"])
			}
		}
		return out
	}
	if got := named(); !slices.Equal(got, []any{"p/outputs/ckpt3.bin"}) {
		t.Errorf("warnings name %v", got)
	}
	// Code goes on.
	box.write("p/train.py", "print(2)")
	box.flush()
	mac.land()
	mac.mustRead("p/train.py", "print(2)")
	mac.mustRead("p/outputs/ckpt2.bin", strings.Repeat("1", 4000))
	h.change(func() { h.budget = 100000; h.tell() })
	if said = box.results("p/outputs"); said.Files != 3 || said.Waits || len(said.Stays) != 0 {
		t.Fatalf("with room: %+v", said)
	}
	if got := named(); len(got) != 0 {
		t.Errorf("warnings still name %v", got)
	}
	mac.land()
	mac.mustRead("p/outputs/ckpt3.bin", strings.Repeat("2", 5000))
}

func TestAResultWaitsForACommand(t *testing.T) {
	var runs atomic.Bool
	_, box, mac := resultHome(t, withRuns(func(ns, p string) bool { return ns == testNS && runs.Load() && isUnder(p, "p") }))
	runs.Store(true)
	mac.write("p/outputs/last.bin", "a training here writes it")
	box.write("p/outputs/last.bin", "of the server")
	seq := box.results("p/outputs").Seq
	mac.land()
	mac.rescan()
	mac.mustRead("p/outputs/last.bin", "a training here writes it")
	if m := mac.s.ResultsIn(testNS, []string{"p/outputs"}, false); m.Count != 1 || m.Rule != contract.ResultBusy || m.Path != "p/outputs/last.bin" {
		t.Errorf("missing %+v", m)
	}
	if at := mac.s.AppliedSeq(testNS); at < seq {
		t.Errorf("a result holds the position: %d < %d", at, seq)
	}
	runs.Store(false)
	mac.s.ResultsIn(testNS, []string{"p/outputs"}, false) // somebody asks again
	eventually(t, 10*time.Second, "the result", func() bool { text, _ := mac.read("p/outputs/last.bin"); return text == "of the server" })
	if got := mac.conflictCopies("p/outputs", "last"); len(got) != 1 {
		t.Errorf("copies %v", got)
	}
}

func TestAResultWithoutRoomHere(t *testing.T) {
	c, box, mac := resultHome(t)
	var free atomic.Int64
	free.Store(10)
	mac.freeOnly(free.Load)
	box.write("p/outputs/ckpt.bin", strings.Repeat("c", 1000))
	seq := box.results("p/outputs").Seq
	mac.land()
	if m := mac.s.ResultsIn(testNS, []string{"p/outputs"}, false); m.Count != 1 || m.Rule != "disk_full" || m.Size != 1000 {
		t.Errorf("missing %+v", m)
	}
	if at := mac.s.AppliedSeq(testNS); at < seq {
		t.Errorf("a result holds the position: %d < %d", at, seq)
	}
	if w := mac.warnings(contract.WarnUnsafePath); len(w) != 1 || w[0].Details["rule"] != "disk_full" {
		t.Errorf("warnings %+v", w)
	}
	if p, rule := mac.s.RefusedIn(testNS, "p"); rule != "" {
		t.Errorf("a start here would wait for %s: %s", p, rule)
	}
	// A first copy gets done as well.
	air := c.device("Air", contract.DeviceLaptop)
	eventually(t, 10*time.Second, "the result on a new computer", func() bool {
		text, _ := air.read("p/outputs/ckpt.bin")
		return text == strings.Repeat("c", 1000)
	})
	free.Store(1 << 40)
	mac.rescan()
	mac.mustRead("p/outputs/ckpt.bin", strings.Repeat("c", 1000))
	if w := mac.warnings(contract.WarnUnsafePath); len(w) != 0 {
		t.Errorf("warnings after it %+v", w)
	}
}

// The program is killed once the router has a result, before it wrote that down; and at each other request.
func TestResultsAfterAKill(t *testing.T) {
	for _, step := range []string{"before the pieces", "after the pieces", "before the commit", "after the commit"} {
		t.Run(step, func(t *testing.T) {
			c, box, mac := resultHome(t)
			box.write("p/outputs/a.bin", "a")
			box.write("p/outputs/b.bin", "b")
			var cut atomic.Bool
			gone := errors.New("the line is cut")
			box.st.mu.Lock()
			switch step {
			case "before the pieces":
				box.st.onMissing = func() { cut.Store(true) }
			case "after the pieces":
				box.st.onPutBlobs = func(context.Context, []contract.BlobSource) error { cut.Store(true); return nil }
			case "before the commit":
				box.st.onCommit = func(contract.CommitRequest) error { cut.Store(true); return gone }
			case "after the commit":
				box.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) { cut.Store(true) }
			}
			box.st.onAsk = func() error {
				if cut.Load() {
					return contract.NewError(contract.CodeUnavailable, "cut")
				}
				return nil
			}
			box.st.mu.Unlock()
			records := map[string]record{}
			if step == "after the commit" {
				box.stop()
				box.editRecords(func(_ *treeID, recs map[string]*record) {
					for p, r := range recs {
						records[p] = *r
					}
				})
				box.start()
			}
			ctx, cancel := context.WithTimeout(testCtx(t), 3*time.Second)
			_, _ = box.s.SendResults(ctx, testNS, []string{"p/outputs"}, contract.ResultsEnd{At: time.Now().UnixMilli()})
			cancel()
			box.stop()
			if step == "after the commit" { // what was written down since is not on the disk
				box.editRecords(func(_ *treeID, recs map[string]*record) {
					for p := range recs {
						if r, had := records[p]; had {
							*recs[p] = r
						} else {
							delete(recs, p)
						}
					}
				})
				// And the next command wrote one of the files anew.
				box.write("p/outputs/a.bin", "a, but newer")
			}
			box.st.mu.Lock()
			box.st.onMissing, box.st.onPutBlobs, box.st.onCommit, box.st.onCommitted, box.st.onAsk = nil, nil, nil, nil, nil
			box.st.mu.Unlock()
			box.start()
			var said contract.SentResults
			for i := 0; i < 5; i++ {
				if said = box.results("p/outputs"); !said.Waits {
					break
				}
			}
			if said.Files != 2 || said.Waits || len(said.Stays) != 0 {
				t.Fatalf("said %+v", said)
			}
			mac.land()
			want := "a"
			if step == "after the commit" {
				want = "a, but newer"
			}
			for _, d := range []*device{box, mac} {
				d.mustRead("p/outputs/a.bin", want)
				d.mustRead("p/outputs/b.bin", "b")
				if got := d.names("p/outputs"); len(got) != 2 {
					t.Errorf("%s has %v", d.name, got)
				}
			}
			if got := c.remotePaths("p/outputs"); len(got) != 3 {
				t.Errorf("the router has %v", got)
			}
		})
	}
}

func TestAProjectWithResultsMovesAndGoes(t *testing.T) {
	c, box, mac := resultHome(t)
	mac.write("other/x.txt", "x") // the space is never empty
	box.write("p/outputs/a.bin", "a")
	box.results("p/outputs")
	mac.land()
	if err := renameDir(mac.abs("p"), mac.abs("q")); err != nil {
		t.Fatal(err)
	}
	mac.rescan()
	mac.rescan()
	// It left the hub with the old folder, as the results of a deleted project do. Who has it keeps it.
	if got := c.remotePaths("p"); len(got) != 0 {
		t.Errorf("the router still has %v", got)
	}
	mac.mustRead("q/outputs/a.bin", "a")
	mac.mustRead("q/train.py", "print()")
	if mac.exists("p") {
		t.Errorf("the old folder is back: %v", mac.names("p"))
	}
	if got := mac.names("q/outputs"); !slices.Equal(got, []string{"a.bin"}) {
		t.Errorf("q/outputs has %v", got)
	}
	box.land()
	box.mustRead("q/train.py", "print()")
	air := c.device("Air", contract.DeviceLaptop)
	air.land()
	box.mustRead("p/outputs/a.bin", "a")
	// The next command brings its results into the new folder.
	box.write("q/outputs/b.bin", "b")
	box.results("q/outputs")
	mac.land()
	air.land()
	mac.mustRead("q/outputs/b.bin", "b")

	mac.remove("q")
	mac.rescan()
	mac.rescan()
	if mac.exists("q") {
		t.Errorf("the project is back: %v", mac.names("q"))
	}
	if got := c.remotePaths("q"); len(got) != 0 {
		t.Errorf("the router has %v", got)
	}
	air.land()
	box.land()
	for _, d := range []*device{air, box} {
		d.mustRead("q/outputs/b.bin", "b") // git ignores it, so no delete of the folder takes it
	}
}

func TestGitTakesAResultIn(t *testing.T) {
	c, box, mac := resultHome(t)
	box.write("p/outputs/a.txt", "a")
	box.results("p/outputs")
	mac.land()
	mac.write("p/.gitignore", "*.pt\n")
	mac.rescan()
	mac.flush()
	mac.write("p/outputs/a.txt", "edited at home")
	mac.flush()
	if got := c.remoteContent("p/outputs/a.txt"); got != "edited at home" {
		t.Errorf("the router has %q", got)
	}
	if c.mustEntry("p/outputs/a.txt").Result {
		t.Error("it is an ordinary file now, and still says that it is a result")
	}
	if got := mac.names("p/outputs"); !slices.Equal(got, []string{"a.txt"}) {
		t.Errorf("outputs/ has %v", got)
	}
}

// Commands on two machines write into one folder, two computers edit and delete in it, and every program is stopped at any time. No
// text that somebody wrote may go away but where somebody deletes it or writes over it, there or on a machine where it had landed, and in
// the end everything was sent and the computers have it.
func TestResultsStorm(t *testing.T) {
	for n := firstSeed(); n < firstSeed()+6; n++ {
		t.Run(fmt.Sprint(n), func(t *testing.T) { resultsStorm(t, n) })
	}
}

func resultsStorm(t *testing.T, seed uint64) {
	rnd := rand.New(rand.NewPCG(seed, 7))
	c, box, mac := resultHome(t)
	pc := c.device("PC", contract.DeviceLaptop)
	all := []*device{box, pc, mac}
	paths := []string{"p/outputs/a.bin", "p/outputs/b/c.bin", "p/outputs/d.txt"}
	own := map[*device]map[string]string{box: {}, pc: {}, mac: {}} // the text that this machine wrote at a path last, and did not delete
	seen := map[string]bool{}                                      // the texts that somebody deleted or wrote over, on any machine
	away := filepath.Join(t.TempDir(), "away")
	remove := func(d *device, p string) {
		if err := os.Rename(d.abs(p), away); err == nil { // in one step: a result can land at any moment
			b, _ := os.ReadFile(away)
			seen[string(b)] = true
		}
	}
	write := func(d *device, p, text string) {
		for {
			remove(d, p)
			if err := os.MkdirAll(filepath.Dir(d.abs(p)), 0o755); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(d.abs(p), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if errors.Is(err, os.ErrExist) {
				continue
			}
			if err == nil {
				_, err = f.WriteString(text)
				err = errors.Join(err, f.Close())
			}
			if err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	texts := func(d *device) map[string]bool {
		out := map[string]bool{}
		_ = filepath.WalkDir(d.abs("p/outputs"), func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() || strings.HasPrefix(e.Name(), tmpPrefix) { // a result that is on its way to its place
				return nil
			}
			b, err := os.ReadFile(p)
			if errors.Is(err, os.ErrNotExist) {
				return nil // it got the name of a conflict copy since its folder was listed: the next look finds it there
			}
			if out[string(b)] = true; len(b) == 0 {
				t.Errorf("%s: %s is empty (%v)", d.name, p, err)
			}
			return nil
		})
		return out
	}
	lost := func(d *device, have map[string]bool) string {
		for p, text := range own[d] {
			if !have[text] && !seen[text] {
				return fmt.Sprintf("%s lost %q of %s (it has %v)", d.name, text, p, slices.Sorted(maps.Keys(have)))
			}
		}
		return ""
	}
	check := func(when string) {
		for _, d := range all {
			// No look at a folder is one moment: a text that changes its name in between is in none of the two places. What is lost stays lost.
			why := lost(d, texts(d))
			for end := time.Now().Add(2 * time.Second); why != "" && time.Now().Before(end); why = lost(d, texts(d)) {
				time.Sleep(10 * time.Millisecond)
			}
			if why != "" {
				t.Fatalf("%s: %s", when, why)
			}
		}
	}
	for i := range 60 {
		d, p := all[rnd.IntN(len(all))], paths[rnd.IntN(len(paths))]
		what := rnd.IntN(8)
		switch what {
		case 0, 1, 2:
			text := fmt.Sprintf("%s %d", d.name, i)
			write(d, p, text)
			own[d][p] = text
		case 3:
			remove(d, p)
			delete(own[d], p)
		case 4, 5:
			ctx, cancel := testCtx(t), context.CancelFunc(func() {})
			if rnd.IntN(3) == 0 {
				ctx, cancel = context.WithTimeout(ctx, time.Duration(rnd.IntN(5))*time.Millisecond)
			}
			if d != mac {
				_, _ = d.s.SendResults(ctx, testNS, []string{"p/outputs"}, contract.ResultsEnd{At: time.Now().UnixMilli()})
			}
			cancel()
		case 6:
			d.land()
		case 7:
			d.restart()
		}
		check(fmt.Sprintf("step %d (%d of %s at %s)", i, what, d.name, p))
	}
	for _, d := range []*device{box, pc, box, pc} {
		for range 4 {
			if !d.results("p/outputs").Waits {
				break
			}
		}
	}
	for _, d := range all {
		d.land()
		d.rescan()
	}
	check("at the end")
	have := texts(mac)
	for _, p := range c.remotePaths("p/outputs") {
		if en := c.mustEntry(p); en.Kind == contract.EntryFile {
			if text := c.remoteContent(p); !have[text] && !seen[text] {
				t.Errorf("the computer has no %q of %s", text, p)
			}
		}
	}
	for _, d := range []*device{box, pc} {
		for p, text := range own[d] {
			sent := false
			for _, q := range c.remotePaths("p/outputs") {
				sent = sent || c.mustEntry(q).Kind == contract.EntryFile && c.remoteContent(q) == text
			}
			if !sent && !seen[text] {
				t.Errorf("%s never sent %q of %s", d.name, text, p)
			}
		}
	}
}
