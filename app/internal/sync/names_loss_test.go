package sync

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// twinsWorld is a Mac or a PC that has one of README.md and readme.md, while the hub and a Linux computer have both.
type twinsWorld struct {
	t   *testing.T
	c   *cluster
	d   *device
	log []string
}

const upper, lower = "README.md", "readme.md"

func newTwins(t *testing.T, first string) *twinsWorld {
	if !diskOpens(t, "a", "A") {
		t.Skip("this disk tells the two names apart")
	}
	w := &twinsWorld{t: t, c: newCluster(t)}
	w.c.base.SetCaseInsensitive(testNS, false)
	w.put(map[string]string{"stays.txt": "s", first: "1"})
	w.d = w.c.device("PC", contract.DeviceLaptop, withCaseSensitiveSpace(), onWindowsDisk())
	return w
}

func (w *twinsWorld) put(files map[string]string) {
	var changes []contract.Change
	for p, s := range files {
		base := contract.BaseAbsent()
		if e, ok := w.c.entry(p); ok {
			base = contract.BaseVersion(e.Version)
		}
		changes = append(changes, w.c.fileChange(p, s, base))
	}
	w.c.commitAs("dev_linux", "Linux", changes...)
	w.log = append(w.log, fmt.Sprintf("Linux writes %v", files))
}

func (w *twinsWorld) settle(order string) {
	n := len(w.d.st.requests())
	for range 5 {
		for _, do := range order {
			switch do {
			case 'r':
				w.d.rescan()
			case 'f':
				w.d.flush()
			case 'a':
				w.d.apply()
			}
		}
	}
	for _, req := range w.d.st.requests()[n:] {
		for _, ch := range req.Changes {
			w.log = append(w.log, fmt.Sprintf("  PC sends %s %q after %v", ch.Op, ch.Path, baseOfChange(ch)))
		}
	}
	w.log = append(w.log, fmt.Sprintf("  hub %q, PC %q, lacks %q", w.hub(), w.d.names(""), w.d.notHere("")))
}

func (w *twinsWorld) hub() (out []string) {
	for _, p := range w.c.remotePaths("") {
		if p != "stays.txt" {
			out = append(out, p+"="+w.c.remoteContent(p))
		}
	}
	return out
}

func (w *twinsWorld) has(want ...string) {
	w.t.Helper()
	if got := w.hub(); !slices.Equal(got, want) {
		w.t.Errorf("the hub has %q, want %q\n%s", got, want, strings.Join(w.log, "\n"))
	}
}

// holds: each of these texts is in the hub under some name.
func (w *twinsWorld) holds(want ...string) {
	w.t.Helper()
	for _, s := range want {
		if !slices.ContainsFunc(w.hub(), func(x string) bool { return strings.HasSuffix(x, "="+s) }) {
			w.t.Errorf("LOST the text %s: the hub has %q\n%s", s, w.hub(), strings.Join(w.log, "\n"))
		}
	}
}

// texts: holds, and what is not on this disk is named.
func (w *twinsWorld) texts(want ...string) {
	w.t.Helper()
	w.holds(want...)
	for _, x := range w.hub() {
		p, _, _ := strings.Cut(x, "=")
		if named := slices.ContainsFunc(w.d.notHere(""), func(s string) bool { return strings.HasPrefix(s, p+" ") }); named == slices.Contains(w.d.names(""), p) {
			w.t.Errorf("%s is on the disk %v, named as missing %v\n%s", p, !named, named, strings.Join(w.log, "\n"))
		}
	}
}

var turns = []string{"rfa", "arf", "fa", "af"}

// A person deletes the one that this disk has while it is changed elsewhere: the change wins, now and when it gets its old text back.
func TestLossATwinThatWasDeletedOnce(t *testing.T) {
	for _, order := range turns {
		for _, held := range []string{upper, lower} {
			for _, next := range []string{"1", "4"} { // the text that was deleted, as after git checkout, or another one
				t.Run(order+" "+held+" "+next, func(t *testing.T) {
					w := newTwins(t, held)
					other := map[string]string{upper: lower, lower: upper}[held]
					w.put(map[string]string{other: "2"})
					w.settle(order)
					w.d.remove(held)
					w.log = append(w.log, "the person deletes "+held)
					w.put(map[string]string{held: "3"})
					w.settle(order)
					w.texts("3", "2")
					w.put(map[string]string{held: next})
					w.settle(order)
					w.texts(next, "2")
				})
			}
		}
	}
}

// A person gives the one that this disk has the name of the other, while the two texts change places elsewhere, or not.
func TestLossATwinThatGetsTheOthersName(t *testing.T) {
	for _, order := range turns {
		for _, held := range []string{upper, lower} {
			for _, there := range []string{"nothing", "swap", "edit", "edit of the other"} {
				t.Run(order+" "+held+" "+there, func(t *testing.T) {
					w := newTwins(t, held)
					other := map[string]string{upper: lower, lower: upper}[held]
					w.put(map[string]string{other: "2"})
					w.settle(order)
					switch there {
					case "swap":
						w.put(map[string]string{held: "2", other: "1"})
					case "edit":
						w.put(map[string]string{held: "3"})
					case "edit of the other":
						w.put(map[string]string{other: "3"})
					}
					if err := renameDir(w.d.abs(held), w.d.abs(other)); err != nil {
						t.Fatal(err)
					}
					w.log = append(w.log, "the person renames "+held+" to "+other)
					w.settle(order)
					switch there {
					case "edit":
						w.texts("1", "2", "3")
					case "edit of the other":
						w.texts("1", "3")
					default:
						w.texts("1", "2")
					}
				})
			}
		}
	}
}

// There was only one of the two: other capitals here, an edit there.
func TestLossOtherCapitalsWhileItIsEdited(t *testing.T) {
	for _, order := range turns {
		for _, held := range []string{upper, lower} {
			t.Run(order+" "+held, func(t *testing.T) {
				w := newTwins(t, held)
				w.settle(order)
				w.put(map[string]string{held: "2"})
				if err := renameDir(w.d.abs(held), w.d.abs(map[string]string{upper: lower, lower: upper}[held])); err != nil {
					t.Fatal(err)
				}
				w.log = append(w.log, "the person gives "+held+" other capitals")
				w.settle(order)
				w.texts("2")
			})
		}
	}
}

// The two texts change places elsewhere while a person deletes the one that this disk has, and change places again later.
func TestLossTwoTextsThatSwapTwice(t *testing.T) {
	for _, order := range turns {
		for _, held := range []string{upper, lower} {
			t.Run(order+" "+held, func(t *testing.T) {
				w := newTwins(t, held)
				other := map[string]string{upper: lower, lower: upper}[held]
				w.put(map[string]string{other: "2"})
				w.settle(order)
				w.d.remove(held)
				w.log = append(w.log, "the person deletes "+held)
				w.put(map[string]string{held: "2", other: "1"})
				w.settle(order)
				w.texts("2", "1")
				w.put(map[string]string{held: "1", other: "2"})
				w.settle(order)
				w.texts("2", "1")
			})
		}
	}
}

// The same with two folders: the disk has one of Lib/ and lib/, so nothing of the other can lie here.
func TestLossTwoFoldersThatSwapTwice(t *testing.T) {
	for _, order := range turns {
		for _, held := range []string{"Lib/a.md", "lib/a.md"} {
			for _, how := range []string{"deleted", "renamed"} {
				t.Run(order+" "+held+" "+how, func(t *testing.T) {
					w := newTwins(t, held)
					other := map[string]string{"Lib/a.md": "lib/a.md", "lib/a.md": "Lib/a.md"}[held]
					w.put(map[string]string{other: "2"})
					w.settle(order)
					if how == "deleted" {
						w.d.remove(parentOf(held))
					} else if err := renameDir(w.d.abs(parentOf(held)), w.d.abs(parentOf(other))); err != nil {
						t.Fatal(err)
					}
					w.log = append(w.log, "the person's "+parentOf(held)+" is "+how)
					w.put(map[string]string{held: "2", other: "1"})
					w.settle(order)
					w.holds("2", "1")
					w.put(map[string]string{held: "1", other: "2"})
					w.settle(order)
					w.holds("2", "1")
					w.d.restart()
					w.settle(order)
					w.holds("2", "1")
				})
			}
		}
	}
}
