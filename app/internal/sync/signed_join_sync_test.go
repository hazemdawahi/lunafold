package sync

import (
	"errors"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What decides about a change after it was checked: results, and what the list says of a server.

// resultsHeldBack is a home where the computer hears of a result and cannot write it yet, because a command runs there.
func resultsHeldBack(t *testing.T) (c *cluster, box, mac *device, runs *atomic.Bool) {
	runs = &atomic.Bool{}
	c, box, mac = resultHome(t, withRuns(func(ns, p string) bool { return ns == testNS && runs.Load() && isUnder(p, "p") }))
	runs.Store(true)
	return c, box, mac, runs
}

// The signature covers the content of a result and the mark that it is one, not the list of its pieces. The entry is fetched once more
// before it is written, so it has to be the very one that was checked, and its pieces have to be those of its content.
func TestHackedHubChangesAResultThatWaits(t *testing.T) {
	const p = "p/outputs/score.txt"
	for name, say := range map[string]func(c *cluster, e *contract.Entry){
		"the pieces": func(c *cluster, e *contract.Entry) { e.Chunks[0].SHA256 = c.base.AddBlob([]byte("evil")) },
		"the pieces and the content": func(c *cluster, e *contract.Entry) {
			e.Chunks[0].SHA256 = c.base.AddBlob([]byte("evil"))
			e.ContentID = contract.ContentID(e.Chunks)
		},
		"the signature": func(_ *cluster, e *contract.Entry) { e.Signed = nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, box, mac, runs := resultsHeldBack(t)
			box.write(p, "good")
			box.results("p/outputs")
			mac.land()
			mac.wantNone(p)
			mac.lie(func(l *lies) { l.say[p] = func(e *contract.Entry) { say(c, e) } })
			runs.Store(false)
			mac.land()
			mac.wantNone(p)
			mac.truth()
			mac.rescan()
			mac.land()
			mac.mustRead(p, "good")
		})
	}
}

// Whoever signed a result wrote it. A hub that names this computer as the writer would have it believe that its own older file is the
// result, and the one that was made on the server would never come.
func TestHackedHubSaysThatAResultIsOurs(t *testing.T) {
	const p = "p/outputs/score.txt"
	_, box, mac := resultHome(t)
	mac.write(p, "mine")
	mac.flush()
	box.write(p, "of the server")
	mac.lie(func(l *lies) { l.say[p] = func(e *contract.Entry) { e.DeviceID, e.DeviceName = mac.id, mac.name } })
	box.results("p/outputs")
	mac.land()
	mac.mustRead(p, "of the server")
	copies := mac.conflictCopies("p/outputs", "score")
	if len(copies) != 1 {
		t.Fatalf("copies %v", copies)
	}
	mac.mustRead("p/outputs/"+copies[0], "mine")
}

// The list that the owner signed says which files a server has. A hub that calls it one with the whole folder changes nothing: it takes
// nothing and sends nothing, and it goes on once the list says so.
func TestHackedHubGivesAServerTheFolder(t *testing.T) {
	c := newCluster(t)
	c.ownList()
	mac := c.device("Mac", contract.DeviceLaptop)
	box := c.device("gpu-box", contract.DeviceMachine)
	id, all := c.signs.machineID(box.id), contract.FilesAll
	files := func(on bool) {
		c.signs.change(mac.id, func(l *contract.MachineList) {
			for i := range l.Machines {
				if l.Machines[i].ID == id {
					l.Machines[i].Files = ""
					if on {
						l.Machines[i].Files = all
					}
				}
			}
		})
	}
	mac.puts("work/one.txt", "one")
	box.apply()
	box.mustRead("work/one.txt", "one")

	files(false)
	mac.puts("work/two.txt", "two")
	box.write("work/box.txt", "of the box")
	_ = box.s.Rescan(testCtx(t), testNS)
	head := c.base.Head(testNS)
	for name, do := range map[string]func() error{
		"take": func() error { _, err := box.s.Apply(testCtx(t), testNS); return err },
		"send": func() error { _, err := box.s.Flush(testCtx(t), testNS); return err },
	} {
		if err := do(); contract.CodeOf(err) != contract.CodeUnavailable {
			t.Errorf("%s: %v", name, err)
		}
	}
	box.wantNone("work/two.txt")
	box.mustRead("work/one.txt", "one")
	if now := c.base.Head(testNS); now != head {
		t.Errorf("it sent something: %d after %d", now, head)
	}

	files(true)
	eventually(t, 10*time.Second, "the file of the computer", func() bool {
		_ = box.s.Rescan(testCtx(t), testNS)
		_, _ = box.s.Apply(testCtx(t), testNS)
		text, _ := box.read("work/two.txt")
		return text == "two"
	})
	box.flush()
	mac.apply()
	mac.mustRead("work/box.txt", "of the box")
}

// Which machine wrote a file that waits for a review is what the signature says, also for one of git's that lost to the other side.
func TestHackedHubSaysThatAServersSettingsAreOurs(t *testing.T) {
	const p = "r/.git/config"
	c := newCluster(t)
	mac, box := c.device("Mac", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	mac.write("r/.git/HEAD", "ref: refs/heads/main\n")
	mac.puts(p, computersConfig)
	box.apply()
	mac.lie(func(l *lies) { l.say[p] = func(e *contract.Entry) { e.DeviceID, e.DeviceName = mac.id, mac.name } })
	c.commitAs(box.id, box.name, c.fileChange(p, serversConfig, contract.BaseAny()))
	mac.inEngine(func(e *engine) { e.refetch[p] = true }) // as gitLoser leaves it
	mac.apply()
	mac.mustRead(p, computersConfig)
	if got := mac.toReview(); !slices.Equal(got, []string{p}) {
		t.Fatalf("waits: %q", got)
	}
}

// What waits for a review came before its machine was taken off the list, so a yes still brings it: as it was signed, whatever pieces the
// hub names for it now.
func TestHackedHubChangesThePiecesOfWhatCameBefore(t *testing.T) {
	const p = "r/.git/config"
	c := newCluster(t)
	c.ownList()
	mac, box := c.device("Mac", contract.DeviceLaptop), c.device("Box", contract.DeviceMachine)
	mac.write("r/.git/HEAD", "ref: refs/heads/main\n")
	mac.puts(p, computersConfig)
	box.apply()
	c.commitAs(box.id, box.name, c.fileChange(p, serversConfig, contract.BaseAny()))
	mac.apply()
	box.stop()
	c.signs.takeOff(mac.id, box.id)
	mac.lie(func(l *lies) {
		l.say[p] = func(e *contract.Entry) {
			if e.Chunks = slices.Clone(e.Chunks); len(e.Chunks) > 0 {
				e.Chunks[0].SHA256 = c.base.AddBlob([]byte("of the hub"))
			}
		}
	})
	mac.relists()
	mac.mustRead(p, computersConfig)
	if got := mac.toReview(); !slices.Equal(got, []string{p}) {
		t.Fatalf("waits: %q", got)
	}
	if err := mac.s.AcceptReview(testCtx(t), testNS, p); err != nil {
		t.Fatal(err)
	}
	mac.mustRead(p, serversConfig)
}

// The feed tells a computer of its own repository when that is deleted here already: it stays deleted, on each of them.
func TestAComputerDeletesARepositoryThatItHasJustSent(t *testing.T) {
	needsGit(t)
	c := newCluster(t)
	a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
	a.write("stays.txt", "stays\n")
	a.write("demo/a.txt", "a\n")
	a.gitIn("demo", "init", "-q", "-b", "main")
	a.commitIn("demo", "one")
	a.flush()
	a.remove("demo")
	a.apply()
	a.flush()
	b.apply()
	a.apply()
	a.flush()
	for _, d := range []*device{a, b} {
		if d.exists("demo") {
			t.Errorf("%s has the repository", d.name)
		}
	}
	same(t, "", a, b)
}

// One computer deletes a folder with a repository in it while another puts a repository of its own in the same place. The first refusal
// of the hub shows the delete of each folder, and a later one breaks the commit off: what the second computer has goes up all the same,
// and holds up nothing else.
func TestARepositoryInThePlaceOfADeletedOne(t *testing.T) {
	needsGit(t)
	c := newCluster(t)
	a, b := c.device("Mac", contract.DeviceLaptop), c.device("Other", contract.DeviceLaptop)
	for _, dir := range []string{"deep/plugins/ext", "lib"} {
		a.write(dir+"/src/a.txt", "of "+dir+"\n")
		a.gitIn(dir, "init", "-q", "-b", "main")
		a.commitIn(dir, "one")
	}
	a.flush()
	b.apply()
	a.remove("deep")
	a.write("deep/stays.txt", "stays\n")
	a.flush()
	b.remove("deep/plugins")
	if err := os.Mkdir(b.abs("deep/plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.rename("lib", "deep/plugins/ext")
	b.write("own.txt", "of Other\n")
	for range 3 {
		_, _ = b.s.Flush(testCtx(t), testNS) // a refusal can break off the first one
		b.apply()
	}
	b.flush()
	a.apply()
	a.flush()
	b.apply()
	a.mustRead("own.txt", "of Other\n")
	a.mustRead("deep/plugins/ext/src/a.txt", "of lib\n")
	if out, err := a.fsck(a.abs("deep/plugins/ext")); err != nil {
		t.Errorf("the repository on the other computer: %v %s", err, out)
	}
	same(t, "", a, b)
}

// An older version that a machine signed for one file is none of another file.
func TestHackedHubGivesAnotherFilesVersion(t *testing.T) {
	c, d, _, two := twoVersions(t)
	d.puts("b.txt", "of the other file")
	was := c.mustEntry("b.txt") // with its pieces, so that nobody asks again
	was.Path = "a.txt"
	kept, _, err := d.past().File(testCtx(t), "a.txt", was, was.Version, two.Entry)
	if !errors.Is(err, ErrNotSigned) {
		t.Fatalf("kept %q, %v", kept, err)
	}
	d.mustRead("a.txt", "two, longer")
	d.noneLeft("")
}
