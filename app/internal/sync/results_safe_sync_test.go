package sync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// sent is results until nothing waits, as the end of a command asks for it.
func (d *device) sent(paths ...string) (said contract.SentResults) {
	d.t.Helper()
	for range 8 {
		if said = d.results(paths...); !said.Waits {
			break
		}
	}
	return said
}

// textsIn are the texts of the files directly in dir that a person can see, by their text.
func (d *device) textsIn(dir string) map[string]string {
	out := map[string]string{}
	for _, n := range d.names(dir) {
		if text, ok := d.read(dir + "/" + n); ok && !strings.HasPrefix(n, tmpPrefix) {
			out[text] = n
		}
	}
	return out
}

func (d *device) in(paths ...string) contract.MissingResults {
	return d.s.ResultsIn(testNS, paths, false)
}

func settleFor(t *testing.T, d time.Duration) {
	old := resultSettle
	resultSettle = d
	t.Cleanup(func() { resultSettle = old })
}

// refuses has the store of a device answer the first n commits with an error.
func (d *device) refuses(n int64, code contract.ErrorCode) *atomic.Int64 {
	var asked atomic.Int64
	d.st.mu.Lock()
	defer d.st.mu.Unlock()
	d.st.onCommit = func(contract.CommitRequest) error {
		if asked.Add(1) <= n {
			return contract.NewError(code, "for a moment")
		}
		return nil
	}
	return &asked
}

// Nobody says that a result is here when it is not, and one that was deleted comes when somebody asks for it anew.
func TestAResultThatWasDeletedHere(t *testing.T) {
	_, box, mac := resultHome(t)
	box.write("p/outputs/a.bin", "a")
	box.write("p/outputs/b.bin", "b")
	box.sent("p/outputs")
	mac.land()
	if m := mac.in("p/outputs"); m.Count != 0 || m.Here != 2 {
		t.Fatalf("both are here: %+v", m)
	}
	mac.remove("p/outputs/a.bin")
	mac.rescan()
	m := mac.in("p/outputs")
	mac.land()
	if m.Count != 1 || m.Here != 1 || m.Coming != 0 || m.Rule != contract.ResultDeleted || m.Path != "p/outputs/a.bin" || mac.exists("p/outputs/a.bin") {
		t.Errorf("one was deleted: %+v, and it is back: %v", m, mac.exists("p/outputs/a.bin"))
	}
	mac.s.ResultsIn(testNS, []string{"p/outputs"}, true) // the check of a start that names it again
	if said := box.sent("p/outputs"); said.Files != 2 {
		t.Errorf("the server says %+v", said)
	}
	eventually(t, 10*time.Second, "the deleted one", func() bool { text, _ := mac.read("p/outputs/a.bin"); return text == "a" })
	// The file has its name a moment before the note that it is here: until then it counts as one that comes, and not as missing.
	eventually(t, 10*time.Second, "both are here again", func() bool {
		m := mac.in("p/outputs")
		if m.Count != m.Coming || m.Here+m.Coming != 2 {
			t.Fatalf("a file that is here counts as missing: %+v", m)
		}
		return m.Count == 0 && m.Here == 2
	})
}

// The project got another name while this computer was off, so its results left the hub: none is here, and nothing says so.
func TestResultsThatLeftTheHub(t *testing.T) {
	c, box, mac := resultHome(t)
	air := c.device("Air", contract.DeviceLaptop)
	air.land()
	mac.stop()
	box.write("p/outputs/a.bin", "a")
	box.sent("p/outputs")
	air.land()
	if err := renameDir(air.abs("p"), air.abs("q")); err != nil {
		t.Fatal(err)
	}
	air.rescan()
	air.rescan()
	mac.start()
	mac.land()
	if m := mac.in("p/outputs"); m.Here != 0 || mac.exists("p/outputs/a.bin") {
		t.Errorf("%+v, and it is on the disk: %v", m, mac.exists("p/outputs/a.bin"))
	}
}

// A command that empties a folder, and a person who makes room, take no result from a computer that sleeps.
func TestAFolderThatGoesTakesNoResult(t *testing.T) {
	for _, name := range []string{"on the server", "with a file of git in it", "on a computer"} {
		t.Run(name, func(t *testing.T) {
			c, box, mac := resultHome(t)
			air := c.device("Air", contract.DeviceLaptop)
			if name == "with a file of git in it" {
				mac.write("p/.gitignore", "ckpt/*\n!ckpt/.gitkeep\n")
				mac.write("p/ckpt/.gitkeep", "")
				mac.flush()
				box.land()
			}
			air.land()
			air.stop()
			box.write("p/ckpt/a.pt", "a")
			box.sent("p/ckpt")
			mac.land()
			who := box
			if name == "on a computer" {
				who = mac
			}
			who.remove("p/ckpt")
			for range 3 {
				who.rescan()
				who.flush()
			}
			if who.exists("p/ckpt/a.pt") {
				t.Error("what was deleted is back")
			}
			if c.mustEntry("p/ckpt/a.pt"); c.remoteContent("p/ckpt/a.pt") != "a" {
				t.Error("the hub has another text")
			}
			air.start()
			air.land()
			air.mustRead("p/ckpt/a.pt", "a")
		})
	}
}

// Nothing of the hub is deleted for a result of another kind: it stays, and its reason is said.
func TestAResultOfAnotherKind(t *testing.T) {
	for _, folder := range []bool{true, false} {
		t.Run(fmt.Sprintf("a folder now: %v", folder), func(t *testing.T) {
			_, box, mac := resultHome(t)
			file, below := "p/outputs/last", "p/outputs/last/w.bin"
			was, is, stays := file, below, file+"/"
			if !folder {
				was, is, stays = below, file, file
			}
			box.write(was, "one")
			box.sent("p/outputs")
			mac.land()
			box.remove(file)
			box.write(is, "two")
			box.write("p/outputs/other.bin", "other")
			said := box.sent("p/outputs")
			if got := staysOf(said); said.Waits || said.Files != 1 || len(got) != 1 || got[stays] != contract.JobResultTaken {
				t.Errorf("said %+v", said)
			}
			mac.land()
			mac.mustRead(was, "one")
			mac.mustRead("p/outputs/other.bin", "other")
			box.mustRead(is, "two")
		})
	}
}

// A file that git ignores only on the server is an ordinary one at home: a result never replaces it unseen.
func TestAResultOverAnOrdinaryFile(t *testing.T) {
	c := newCluster(t)
	box := c.device("gpu-box", contract.DeviceMachine)
	mac := c.device("MacBook", contract.DeviceLaptop)
	box.write("p/.git/info/exclude", "outputs/\n")
	box.write("p/.git/HEAD", "ref: refs/heads/main\n")
	mac.write("p/train.py", "x")
	mac.write("p/outputs/notes.txt", "of home")
	mac.flush()
	box.land()
	box.write("p/outputs/notes.txt", "of the command")
	said := box.sent("p/outputs")
	mac.land()
	mac.flush()
	mac.rescan()
	for _, d := range []*device{mac, box} {
		if got := d.textsIn("p/outputs"); got["of home"] == "" && d == mac || got["of the command"] == "" && (d == box || !said.Waits && len(said.Stays) == 0) {
			t.Errorf("%s has %v, and the server said %+v", d.name, got, said)
		}
	}
}

// Of two results, the hub refuses one for the ordinary file of a computer: the other goes at once, and the file of the computer stays
// until this server has it too.
func TestOneConflictHoldsUpNoOtherResult(t *testing.T) {
	c := newCluster(t)
	box := c.device("gpu-box", contract.DeviceMachine)
	mac := c.device("MacBook", contract.DeviceLaptop)
	box.write("p/.git/info/exclude", "outputs/\n")
	box.write("p/.git/HEAD", "ref: refs/heads/main\n")
	mac.write("p/outputs/notes.txt", "of home")
	mac.flush()
	box.land()
	box.write("p/outputs/last.bin", "weights")
	box.write("p/outputs/notes.txt", "of the command")
	if said := box.results("p/outputs"); !said.Waits { // one look
		t.Errorf("nothing waits: %+v", said)
	}
	if got := c.remoteContent("p/outputs/last.bin"); got != "weights" {
		t.Errorf("the hub has %q as the other result", got)
	}
	if got := c.remoteContent("p/outputs/notes.txt"); got != "of home" {
		t.Errorf("the file of the computer became %q, and this server never had it", got)
	}
	said := box.sent("p/outputs")
	mac.land()
	for _, d := range []*device{mac, box} {
		if got := d.textsIn("p/outputs"); said.Waits || got["of home"] == "" || got["of the command"] == "" || got["weights"] == "" {
			t.Errorf("%s has %v, and the server said %+v", d.name, got, said)
		}
	}
}

// A database is whole only once it was closed: the rows beside it never lie next to another version of it, on no machine.
func TestAResultThatIsADatabase(t *testing.T) {
	_, box, mac := resultHome(t)
	db := "p/outputs/study.db"
	box.putDB(db, "10", "5 more") // its command was killed
	said := box.sent("p/outputs")
	if got := staysOf(said); said.Waits || said.Files != 0 || len(got) != 1 || got[db] != contract.JobResultDatabase {
		t.Fatalf("not closed: %+v", said)
	}
	mac.land()
	if mac.exists(db) {
		t.Fatal("a part of a database came")
	}
	box.putDB(db, "15", "")
	_ = os.Remove(box.abs(db + "-shm"))
	if said = box.sent("p/outputs"); said.Files != 1 || len(said.Stays) != 0 {
		t.Fatalf("closed: %+v", said)
	}
	mac.land()
	mac.holdsDB(db, "15", "")

	// The computer has rows of its own in it now, and some of them are beside it.
	mac.putDB(db, "mine", "mine too")
	box.putDB(db, "20", "")
	_ = os.Remove(box.abs(db + "-shm"))
	box.sent("p/outputs")
	closes := mac.opens(db)
	mac.land()
	if m := mac.in("p/outputs"); m.Rule != "in_use" {
		t.Errorf("a program has it open: %+v", m)
	}
	mac.holdsDB(db, "mine", "mine too")
	closes()
	mac.land()
	mac.holdsDB(db, "20", "")
	mac.noMixture()
	copies := slices.DeleteFunc(mac.conflictCopies("p/outputs", "study"), func(n string) bool { return !strings.HasSuffix(n, ".db") })
	if len(copies) != 1 {
		t.Fatalf("copies %v", mac.names("p/outputs"))
	}
	mac.holdsDB("p/outputs/"+copies[0], "mine", "mine too")
}

// A database whose second part cannot take the name of the copy stays whole at its own name.
func TestADatabaseThatMovesHalfWay(t *testing.T) {
	_, box, mac := resultHome(t)
	db := "p/outputs/study.db"
	mac.putDB(db, "mine", "mine too")
	box.putDB(db, "20", "")
	_ = os.Remove(box.abs(db + "-shm"))
	box.sent("p/outputs")
	e := mac.s.engine(testNS)
	var inTheWay []string
	for i := range 120 { // the name of the copy has the second in it
		cp := conflictPath(db, e.deviceName(), e.s.id.now().Add(time.Duration(i-5)*time.Second), nil)
		inTheWay = append(inTheWay, mac.abs(cp+"-wal"))
		if err := os.Mkdir(inTheWay[i], 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mac.land()
	mac.holdsDB(db, "mine", "mine too")
	if m := mac.in("p/outputs"); m.Count != 1 || m.Rule == "" {
		t.Errorf("it did not land: %+v", m)
	}
	for _, n := range mac.names("p/outputs") {
		if !strings.HasPrefix(n, "study.db") && !strings.HasSuffix(n, "-wal") {
			t.Errorf("beside it lies %s", n)
		}
	}
	for _, p := range inTheWay {
		_ = os.Remove(p)
	}
	mac.land()
	mac.holdsDB(db, "20", "")
	mac.noMixture()
	copies := slices.DeleteFunc(mac.conflictCopies("p/outputs", "study"), func(n string) bool { return !strings.HasSuffix(n, ".db") })
	if len(copies) != 1 {
		t.Fatalf("copies %v", mac.names("p/outputs"))
	}
	mac.holdsDB("p/outputs/"+copies[0], "mine", "mine too")
}

// While a command can still write there only what stands still goes, and what is written after the end is named.
func TestAResultOfACommandThatGoesOn(t *testing.T) {
	settleFor(t, 1500*time.Millisecond)
	_, box, mac := resultHome(t)
	box.write("p/outputs/old.bin", "whole")
	time.Sleep(1600 * time.Millisecond)
	box.write("p/outputs/last.bin", "ha")
	end := contract.ResultsEnd{At: time.Now().Add(50 * time.Millisecond).UnixMilli(), On: true}
	if said := box.resultsAfter(end, "p/outputs"); !said.Waits || said.Files != 1 || len(said.Stays) != 0 {
		t.Fatalf("in the middle: %+v", said)
	}
	mac.land()
	if mac.exists("p/outputs/last.bin") {
		t.Fatal("half a file came")
	}
	time.Sleep(200 * time.Millisecond)
	box.write("p/outputs/last.bin", "half and more")
	if said := box.resultsAfter(end, "p/outputs"); said.Waits || said.Files != 1 || staysOf(said)["p/outputs/last.bin"] != contract.JobResultUnreadable {
		t.Fatalf("written after the end: %+v", said)
	}
	time.Sleep(1600 * time.Millisecond)
	if said := box.resultsAfter(end, "p/outputs"); said.Waits || said.Files != 2 || len(said.Stays) != 0 {
		t.Fatalf("it stands still: %+v", said)
	}
	mac.land()
	mac.mustRead("p/outputs/last.bin", "half and more")
}

// The person's own file keeps its name until the new one is here.
func TestAResultThatCannotBeFetched(t *testing.T) {
	c, box, mac := resultHome(t)
	mac.write("p/outputs/a.bin", "mine")
	box.write("p/outputs/a.bin", "of the server")
	box.sent("p/outputs")
	sha := c.mustEntry("p/outputs/a.bin").Chunks[0].SHA256
	var gone atomic.Bool
	gone.Store(true)
	mac.st.mu.Lock()
	mac.st.onGetBlob = func(s string) error {
		if s == sha && gone.Load() {
			return contract.NewError(contract.CodeNotFound, "gone")
		}
		return nil
	}
	mac.st.mu.Unlock()
	mac.land()
	mac.land()
	mac.mustRead("p/outputs/a.bin", "mine")
	if got := mac.names("p/outputs"); len(got) != 1 {
		t.Errorf("beside it lies something: %v", got)
	}
	gone.Store(false)
	mac.land()
	if got := mac.textsIn("p/outputs"); got["of the server"] != "a.bin" || got["mine"] == "" {
		t.Errorf("it has %v", got)
	}
}

// What a result replaced does not stay beside it under a hidden name, and a line that a program wrote at that moment has a name.
func TestWhatAResultReplaced(t *testing.T) {
	_, box, mac := resultHome(t)
	hidden := func() []string {
		return slices.DeleteFunc(mac.names("p/outputs"), func(n string) bool { return !strings.HasPrefix(n, tmpPrefix) })
	}
	for i := range 3 {
		box.write("p/outputs/last.bin", fmt.Sprintf("version %d", i))
		box.sent("p/outputs")
		mac.land()
		mac.mustRead("p/outputs/last.bin", fmt.Sprintf("version %d", i))
		if got := hidden(); len(got) != 0 {
			t.Errorf("after version %d: %v", i, got)
		}
	}
	// A program was killed in the middle of the next one.
	mac.write("p/outputs/"+tmpPrefix+"0123456789abcdef", "half of 5 GB")
	mac.setMtime("p/outputs/"+tmpPrefix+"0123456789abcdef", time.Now().Add(-time.Hour))
	f, err := os.OpenFile(mac.abs("p/outputs/last.bin"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mac.st.mu.Lock()
	mac.st.onGetBlob = func(string) error { return nil }
	mac.st.mu.Unlock()
	box.write("p/outputs/last.bin", "version 3")
	box.sent("p/outputs")
	mac.land()
	if got := hidden(); len(got) != 0 {
		t.Errorf("after a kill: %v", got)
	}
	if filepath.Separator == '\\' { // there a file that a program has open keeps its place until that program closes it
		mac.mustRead("p/outputs/last.bin", "version 2")
		if m := mac.in("p/outputs"); m.Count != 1 || m.Rule != "in_use" {
			t.Errorf("a program has it open: %+v", m)
		}
		_ = f.Close()
		mac.land()
	}
	mac.mustRead("p/outputs/last.bin", "version 3")
}

// A command that was cut off while it wrote leaves half a file: the whole one of before stays beside it at home.
func TestHalfAResult(t *testing.T) {
	settleFor(t, time.Second)
	c, box, mac := resultHome(t)
	box.write("p/outputs/last.bin", "a whole checkpoint")
	box.write("p/outputs/first.bin", "one")
	box.sent("p/outputs")
	mac.land()
	box.write("p/outputs/first.bin", "two")
	time.Sleep(1200 * time.Millisecond)
	box.write("p/outputs/last.bin", "a wh")
	if said := box.resultsAfter(contract.ResultsEnd{At: time.Now().UnixMilli(), Bad: true}, "p/outputs"); said.Files != 2 || said.Waits {
		t.Fatalf("said %+v", said)
	}
	if !c.mustEntry("p/outputs/last.bin").Cut || c.mustEntry("p/outputs/first.bin").Cut {
		t.Error("only the last one can be half of a file")
	}
	mac.land()
	if got := mac.textsIn("p/outputs"); got["a wh"] != "last.bin" || got["a whole checkpoint"] == "" || got["two"] != "first.bin" || got["one"] != "" {
		t.Errorf("home has %v", got)
	}
	// The next command writes a whole one again, and nothing more is kept.
	box.write("p/outputs/last.bin", "a whole checkpoint, the second")
	box.sent("p/outputs")
	mac.land()
	if got := mac.textsIn("p/outputs"); got["a whole checkpoint, the second"] != "last.bin" || got["a wh"] != "" || got["a whole checkpoint"] == "" {
		t.Errorf("home has %v", got)
	}
}

// Somebody brings an older version of a result back from the history: it comes to the disks as the result that it was.
func TestARestoredResult(t *testing.T) {
	c, box, mac := resultHome(t)
	for _, text := range []string{"a whole model", ""} {
		box.write("p/outputs/last.bin", text)
		box.sent("p/outputs")
		mac.land()
	}
	back := c.fileChange("p/outputs/last.bin", "a whole model", c.baseOf("p/outputs/last.bin"))
	back.Result = true // router/src/control/routes-files.ts keeps the mark
	c.commitAs("dev_air", "Air", back)
	mac.land()
	mac.mustRead("p/outputs/last.bin", "a whole model")
}

// Two servers write one name, and the version of the second one arrives between two parts of what the first one sends.
func TestAResultBetweenTwoParts(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("another command runs on the first: %v", busy), func(t *testing.T) {
			tiny(t, 100, 1<<30)
			var runs atomic.Bool
			runs.Store(busy)
			c := newCluster(t)
			box := c.device("gpu-box", contract.DeviceMachine, withRuns(func(string, string) bool { return runs.Load() }))
			other := c.device("gpu-two", contract.DeviceMachine)
			mac := c.device("MacBook", contract.DeviceLaptop)
			mac.write("p/.gitignore", ignoresResults)
			mac.flush()
			box.land()
			other.land()
			ofBox, ofOther := strings.Repeat("1", 200), strings.Repeat("2", 200)
			box.write("p/outputs/a.bin", strings.Repeat("a", 200))
			box.write("p/outputs/last.bin", ofBox)
			other.write("p/outputs/last.bin", ofOther)
			var once atomic.Bool
			box.st.mu.Lock()
			box.st.onCommitted = func(contract.CommitRequest, contract.CommitResult) {
				if !once.Swap(true) {
					other.sent("p/outputs/last.bin")
					time.Sleep(200 * time.Millisecond) // the feed says it
				}
			}
			box.st.mu.Unlock()
			said := box.sent("p/outputs")
			if busy && !said.Waits {
				t.Errorf("another server's version cannot come here yet, and nothing waits: %+v", said)
			}
			mac.land()
			if got := mac.textsIn("p/outputs"); got[ofOther] == "" {
				t.Errorf("home has not got the result of the second server")
			}
			runs.Store(false)
			if said = box.sent("p/outputs"); said.Waits || said.Files != 3 {
				t.Errorf("said %+v", said)
			}
			mac.land()
			other.land()
			for _, d := range []*device{box, other, mac} {
				if got := d.textsIn("p/outputs"); got[ofBox] == "" || got[ofOther] == "" {
					t.Errorf("%s has only %v", d.name, d.names("p/outputs"))
				}
			}
		})
	}
}

// A refusal that ends by itself is no end for a result, and what changed meanwhile is read again.
func TestARefusalForAMoment(t *testing.T) {
	for _, code := range []contract.ErrorCode{contract.CodeLocked, contract.CodeBlobMissing} {
		t.Run(string(code), func(t *testing.T) {
			_, box, mac := resultHome(t)
			box.write("p/outputs/a.bin", "a")
			box.refuses(1, code)
			if said := box.results("p/outputs"); !said.Waits || said.Files != 0 || len(said.Stays) != 0 {
				t.Fatalf("said %+v", said)
			}
			box.write("p/outputs/a.bin", "b")
			if said := box.sent("p/outputs"); said.Waits || said.Files != 1 {
				t.Fatalf("again: %+v", said)
			}
			mac.land()
			mac.mustRead("p/outputs/a.bin", "b")
		})
	}
}

// One name that the hub refuses makes no commit of each other file.
func TestOneRefusedResultAmongMany(t *testing.T) {
	_, box, _ := resultHome(t)
	for i := range 200 {
		box.write(fmt.Sprintf("p/outputs/f%d.bin", i), fmt.Sprint(i))
	}
	var commits atomic.Int64
	box.st.mu.Lock()
	box.st.onCommit = func(r contract.CommitRequest) error {
		commits.Add(1)
		if slices.ContainsFunc(r.Changes, func(c contract.Change) bool { return c.Path == "p/outputs/f77.bin" }) {
			return contract.NewError(contract.CodeInvalidPath, "no")
		}
		return nil
	}
	box.st.mu.Unlock()
	said := box.sent("p/outputs")
	if got := staysOf(said); said.Files != 199 || len(got) != 1 || got["p/outputs/f77.bin"] != contract.JobResultUnreadable || commits.Load() > 20 {
		t.Errorf("%d commits: %+v", commits.Load(), said)
	}
}

// At home outputs is a link to another disk: nothing is written through it, and the word for that is a true one.
func TestAResultBehindALinkHere(t *testing.T) {
	_, box, mac := resultHome(t)
	away := t.TempDir()
	if err := os.Symlink(away, mac.abs("p/outputs")); err != nil {
		t.Skip(err)
	}
	mac.write("p/runs", "a file where the server has a folder")
	box.write("p/outputs/a.bin", "a")
	box.write("p/runs/b.bin", "b")
	box.sent("p/outputs", "p/runs")
	mac.land()
	if list, _ := os.ReadDir(away); len(list) != 0 {
		t.Errorf("written through the link: %v", list)
	}
	rules := map[string]any{}
	for _, w := range mac.warnings(contract.WarnUnsafePath) {
		rules[w.Details["path"].(string)] = w.Details["rule"]
	}
	if rules["p/outputs/a.bin"] != contract.ResultLinkHere || rules["p/runs/b.bin"] != contract.ResultFileHere {
		t.Errorf("rules %v", rules)
	}
	mac.mustRead("p/runs", "a file where the server has a folder")
}

// A command that begins here while results come reads one version of each for as long as it runs.
func TestACommandBeginsWhileResultsLand(t *testing.T) {
	var runs atomic.Bool
	_, box, mac := resultHome(t, withRuns(func(string, string) bool { return runs.Load() }))
	for _, v := range []string{"1", "2"} {
		box.write("p/outputs/a.bin", "a "+v)
		box.write("p/outputs/b.bin", "b "+v)
		box.sent("p/outputs")
		if v == "2" {
			mac.st.mu.Lock()
			mac.st.onGetBlob = func(string) error { runs.Store(true); return nil }
			mac.st.mu.Unlock()
		}
		mac.land()
	}
	mac.mustRead("p/outputs/a.bin", "a 1")
	mac.mustRead("p/outputs/b.bin", "b 1")
	if m := mac.in("p/outputs"); m.Count != 2 || m.Rule != contract.ResultBusy || m.Coming != 0 {
		t.Errorf("missing %+v", m)
	}
	mac.st.mu.Lock()
	mac.st.onGetBlob = nil
	mac.st.mu.Unlock()
	runs.Store(false)
	mac.land()
	mac.mustRead("p/outputs/a.bin", "a 2")
	mac.mustRead("p/outputs/b.bin", "b 2")
}

// A large result leaves this disk its reserve, and a small one comes all the same.
func TestALargeResultLeavesRoom(t *testing.T) {
	tiny(t, 1000, 1<<30)
	_, box, mac := resultHome(t)
	mac.freeOnly(func() int64 { return 2000 })
	box.write("p/outputs/ckpt.bin", strings.Repeat("c", 1000))
	box.write("p/outputs/score.txt", "0.9")
	box.sent("p/outputs")
	mac.land()
	if m := mac.in("p/outputs"); m.Count != 1 || m.Rule != "disk_full" || m.Here != 1 {
		t.Errorf("missing %+v", m)
	}
	mac.mustRead("p/outputs/score.txt", "0.9")
}

// Each named path that brings nothing is named, a reason is a true one, and what no person misses is not listed.
func TestTheReasonsOfWhatStays(t *testing.T) {
	tiny(t, contract.DataMinBytes, 4096)
	_, box, mac := resultHome(t)
	for _, p := range []string{"outputs/a.bin", "outputs/.DS_Store", "outputs/Thumbs.db", "outputs/a.swp", "outputs/node_modules/x.js", `outputs/back\slash.bin`} {
		if filepath.Separator == '\\' && strings.Contains(p, `\`) {
			continue
		}
		box.write("p/"+p, "x")
	}
	box.write("p/plain/big.dat", strings.Repeat("b", 4097)) // git does not ignore it
	box.write("p/plain/small.dat", "s")
	box.flush()
	said := box.sent("p/outputs", "p/model.pt", "p/plain")
	want := map[string]contract.JobResultWhy{"p/model.pt": contract.JobResultMissing, "p/outputs/node_modules/": contract.JobResultRule, "p/plain/big.dat": contract.JobResultTooLarge}
	if filepath.Separator == '/' {
		want["p/outputs/back?slash.bin"] = contract.JobResultUnreadable
	}
	got := staysOf(said)
	for p, why := range want {
		if got[p] != why {
			t.Errorf("%s: %q, want %q", p, got[p], why)
		}
	}
	if len(got) != len(want) || said.Files != 2 || said.Waits {
		t.Errorf("said %+v", said)
	}
	mac.land()
	if m := mac.in("p/outputs", "p/model.pt", "p/plain"); m.Here != 2 || m.Count != 0 {
		t.Errorf("home says %+v", m)
	}
	mac.write("p/tools/.git/HEAD", "ref: refs/heads/main\n")
	if why, err := mac.s.CheckResult(testCtx(t), testNS, "p", "p/tools", true); why != contract.ResultRepo || err != nil {
		t.Errorf("a repository of its own: %q, %v", why, err)
	}
}

// A listing of a folder in which a program renames files all the time names each file that was there before and after.
func TestALookWhileAProgramRenames(t *testing.T) {
	_, box, _ := resultHome(t)
	box.write("p/outputs/last.bin", "0")
	for i := range 50 {
		box.write(fmt.Sprintf("p/outputs/f%d.bin", i), "x")
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for n := 0; ctx.Err() == nil; n++ {
			tmp := box.abs("p/outputs/ckpt.tmp")
			if os.WriteFile(tmp, []byte(fmt.Sprint(n)), 0o644) == nil {
				_ = os.Rename(tmp, box.abs("p/outputs/last.bin"))
			}
		}
	}()
	e := box.s.engine(testNS)
	missed := 0
	for range 200 {
		if names, err := e.allNames("p/outputs"); err != nil || !slices.Contains(names, "last.bin") {
			missed++
		}
	}
	stop()
	<-done
	if missed > 0 {
		t.Errorf("%d of 200 looks did not see a file that was there all the time", missed)
	}
}

// The program is killed after each step of a landing that gives a person's database another name: what lies beside it has the name of
// that very copy at the end, never that of another one.
func TestAKillWhileADatabaseMakesRoom(t *testing.T) {
	for _, beside := range []string{"-wal", "-journal"} {
		t.Run(beside, func(t *testing.T) {
			steps := 1
			for at := 0; at < steps; at++ {
				t.Run(fmt.Sprint("step ", at), func(t *testing.T) { steps = max(steps, killedMakingRoom(t, beside, at)) })
			}
			if steps < 4 {
				t.Fatalf("only %d steps", steps)
			}
		})
	}
}

// killedMakingRoom cuts such a landing off after its step at (0 is the first), and returns how many steps it took.
func killedMakingRoom(t *testing.T, beside string, at int) (steps int) {
	sees := trace(t)
	_, box, mac := resultHome(t)
	db, rest := "p/outputs/study.db", walText("mine", "mine too")
	mac.write(db, dbText("mine"))
	if beside == "-journal" {
		rest = dbJournalMagic + rest
	}
	mac.write(db+beside, rest)
	box.putDB(db, "20", "")
	box.sent("p/outputs")
	box.stop() // what it does would count, too
	mac.apply()
	cut, step := t.TempDir(), ""
	files, state := filepath.Join(cut, "files"), filepath.Join(cut, "state")
	var mu gosync.Mutex
	look := func(op, p string) {
		if op != "rename" && op != "remove" && op != "save" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if steps++; steps == at+1 {
			step = op + " " + p
			linkFiles(t, mac.abs("p/outputs"), files)
			if err := os.CopyFS(state, os.DirFS(mac.stateDir)); err != nil {
				t.Error(err)
			}
		}
	}
	sees.Store(&look)
	mac.land()
	sees.Store(nil)
	mac.stop()
	if step == "" {
		t.Skipf("%d steps in this run", steps)
	}
	for _, n := range mac.names("p/outputs") {
		if err := os.Remove(mac.abs("p/outputs/" + n)); err != nil {
			t.Fatal(err)
		}
	}
	linkFiles(t, files, mac.abs("p/outputs"))
	mac.stateDir, mac.stopped = state, false
	t.Logf("killed after %s: %q", step, mac.names("p/outputs"))
	mac.start()
	mac.land()
	mac.holdsDB(db, "20", "")
	copies := slices.DeleteFunc(mac.conflictCopies("p/outputs", "study"), func(n string) bool { return !strings.HasSuffix(n, ".db") })
	if len(copies) != 1 {
		t.Fatalf("it has %q", mac.names("p/outputs"))
	}
	mac.mustRead("p/outputs/"+copies[0], dbText("mine"))
	if got, _ := mac.read("p/outputs/" + copies[0] + beside); got != rest {
		t.Errorf("beside the copy lies %q: %q", got, mac.names("p/outputs"))
	}
	return steps
}

// goesBack puts the hub's storage back to was, and connects the devices anew.
func (c *cluster) goesBack(was *fakes.Storage, devices ...*device) {
	c.base.GoBack(was)
	for _, d := range devices {
		wel, _ := d.router.Welcome()
		wel.ServerTime++
		d.router.SetWelcome(wel)
	}
}

// The hub goes back to a day before the last results. The machine of the command does not say that it has them, and sends them again.
func TestResultsAndAHubThatGoesBack(t *testing.T) {
	for _, tc := range []struct{ name, older, more string }{
		{"to before the folder", "", ""}, {"to before the folder, and one more file", "", "b.bin"}, {"to an older text", "old", ""}, {"to an older text, and one more file", "old", "b.bin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, box, mac := resultHome(t)
			if tc.older != "" {
				box.write("p/outputs/d/a.bin", tc.older)
				box.sent("p/outputs")
				mac.land()
			}
			was := c.base.Copy()
			box.write("p/outputs/d/a.bin", "a")
			if said := box.sent("p/outputs"); said.Files != 1 {
				t.Fatalf("%+v", said)
			}
			mac.land()
			c.goesBack(was, box, mac)
			for range 3 {
				box.rescan()
				box.flush()
				box.apply()
				mac.land()
			}
			files := int64(1)
			if tc.more != "" {
				box.write("p/outputs/d/"+tc.more, "b")
				files++
			}
			if said := box.sent("p/outputs"); said.Waits || said.Files != files || len(said.Stays) != 0 {
				t.Errorf("it says %+v", said)
			}
			for range 3 {
				box.rescan()
				mac.land()
			}
			if got := mac.names("p/outputs/d"); int64(len(got)) != files {
				t.Errorf("the computer has %q", got)
			}
			for _, n := range box.names("p/outputs/d") {
				want, _ := box.read("p/outputs/d/" + n)
				if _, there := c.entry("p/outputs/d/" + n); !there || c.remoteContent("p/outputs/d/"+n) != want {
					t.Errorf("the hub does not have %s (there %v)", n, there)
				}
				mac.mustRead("p/outputs/d/"+n, want)
			}
		})
	}
}

// The hub has the folder of the results from a server that was taken off, and no other machine had it by then. The results of the next
// server go into it all the same.
func TestResultsInTheFolderOfARemovedServer(t *testing.T) {
	c := newCluster(t)
	c.ownList() // one that changes
	mac, box, next := c.device("MacBook", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine), c.device("new-box", contract.DeviceMachine)
	mac.write("p/.gitignore", ignoresResults)
	mac.write("p/train.py", "print()")
	mac.flush()
	box.land()
	next.land()
	next.stop()
	mac.stop()
	box.write("p/outputs/d/a.bin", "of the old one")
	if said := box.sent("p/outputs"); said.Files != 1 || said.Waits {
		t.Fatalf("%+v", said)
	}
	box.stop()
	c.signs.takeOff(mac.id, box.id)
	next.start()
	next.s.ListsChanged()
	next.apply()
	next.write("p/outputs/d/b.bin", "of the new one")
	if said := next.sent("p/outputs"); said.Files != 1 || said.Waits || len(said.Stays) != 0 {
		t.Errorf("it says %+v", said)
	}
	mac.start()
	mac.land()
	mac.mustRead("p/outputs/d/b.bin", "of the new one")
}

// The hub goes back to a day before the last results, and a person deletes their project: it does not come back, also when the hub has an
// older text of a result, or the folder around the one that it lost.
func TestAProjectGoesAfterTheHubWentBack(t *testing.T) {
	for _, older := range []string{"", "p/outputs/d/a.bin", "p/outputs/b.bin"} {
		t.Run("had "+older, func(t *testing.T) {
			c, box, mac := resultHome(t)
			mac.write("other/x.txt", "x") // else the folder of work is suddenly empty
			mac.flush()
			if older != "" {
				box.write(older, "old")
				box.sent("p/outputs")
				mac.land()
			}
			was := c.base.Copy()
			box.write("p/outputs/d/a.bin", "a")
			box.sent("p/outputs")
			mac.land()
			mac.mustRead("p/outputs/d/a.bin", "a")
			c.goesBack(was, box, mac)
			for range 3 {
				mac.rescan()
				mac.flush()
				mac.land()
			}
			box.stop()
			mac.remove("p")
			for range 4 {
				mac.rescan()
				mac.flush()
				mac.land()
			}
			if got := c.remotePaths("p"); len(got) != 0 {
				t.Errorf("the hub still has %q", got)
			}
			if mac.exists("p") {
				t.Errorf("the project is back with %q", mac.names("p"))
			}
		})
	}
}

// The hub has the folder of the results from a server that was taken off, and it is gone there between two tries of the next one.
func TestResultsWhenTheFolderOfARemovedServerGoes(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	mac, box, next := c.device("MacBook", contract.DeviceLaptop), c.device("gpu-box", contract.DeviceMachine), c.device("new-box", contract.DeviceMachine)
	mac.write("p/.gitignore", ignoresResults)
	mac.write("p/train.py", "print()")
	mac.flush()
	box.land()
	next.land()
	next.stop()
	mac.stop()
	was := c.base.Copy()
	box.write("p/outputs/d/a.bin", "of the old one")
	box.sent("p/outputs")
	box.stop()
	c.signs.takeOff(mac.id, box.id)
	next.start()
	next.s.ListsChanged()
	next.apply()
	next.write("p/outputs/d/b.bin", "of the new one")
	if said := next.results("p/outputs"); !said.Waits {
		t.Fatalf("the first try says %+v", said)
	}
	c.goesBack(was, next)
	if said := next.sent("p/outputs"); said.Waits || said.Files != 1 {
		t.Errorf("it says %+v", said)
	}
	if got := c.remoteContent("p/outputs/d/b.bin"); got != "of the new one" {
		t.Errorf("the hub has %q", got)
	}
}

// A server that was taken off had sent a newer text of a result, and no computer has it yet. The next server has the older one and nothing
// to send: it does not wait for a computer, and sends nothing over that text. A computer that comes back keeps it.
func TestResultsWithANewerTextOfARemovedServer(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	clk := fakes.NewClock(time.Now())
	mac, box, next := c.device("MacBook", contract.DeviceLaptop, withClock(clk)), c.device("gpu-box", contract.DeviceMachine, withClock(clk)), c.device("new-box", contract.DeviceMachine, withClock(clk))
	mac.write("p/.gitignore", ignoresResults)
	mac.write("p/train.py", "print()")
	mac.flush()
	box.land()
	next.land()
	next.write("p/outputs/a.bin", "first")
	next.sent("p/outputs")
	box.land()
	mac.land()
	next.stop()
	mac.stop()
	box.write("p/outputs/a.bin", "second")
	if said := box.sent("p/outputs"); said.Files != 1 {
		t.Fatalf("%+v", said)
	}
	box.stop()
	c.signs.takeOff(mac.id, box.id)
	next.start()
	next.s.ListsChanged()
	next.apply()
	if said := next.sent("p/outputs"); said.Waits || said.Files != 1 {
		t.Errorf("without a computer it says %+v", said)
	}
	if got := c.remoteContent("p/outputs/a.bin"); got != "second" {
		t.Errorf("the text that no computer has was replaced at the hub by %q", got)
	}
	mac.start()
	said := contract.SentResults{}
	for range 6 {
		mac.rescan()
		mac.flush()
		mac.land()
		next.rescan()
		next.land()
		said = next.sent("p/outputs")
		clk.Advance((contract.SignAgainWaitMs/1000 + 1) * time.Second)
	}
	if said.Waits {
		t.Errorf("with a computer it says %+v", said)
	}
	if mac.keptTexts()["second"] == 0 && mac.textsIn("p/outputs")["second"] == "" {
		t.Errorf("the computer has only %v and keeps %v", mac.textsIn("p/outputs"), mac.keptTexts())
	}
}
