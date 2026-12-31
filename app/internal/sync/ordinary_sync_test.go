package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	gosync "sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/testfiles"
)

// Ordinary files in ordinary folders: no code, no Git, no agent. They are real sheets, letters, photos and videos (package
// testfiles), saved as their programs save them. What must hold is the same everywhere: a file is never empty, never gone and
// never a mix of two, and nobody gets a conflict copy when only one person worked.

// officeWay is how a program puts the new version of doc in the place of the old one, in the folder dir.
type officeWay struct {
	name string
	doc  string // the document that it saves
	lock string // what lies beside the document while the program has it open
	kind testfiles.Kind
	save func(dir, doc string, n int, data []byte) error
}

// officeWays are the ways of the programs that people have.
var officeWays = []officeWay{
	// Excel writes a file of eight signs, takes the old one away under another such name, and gives the new one its name.
	{"Excel", "Budget 2026.xlsx", "~$Budget 2026.xlsx", testfiles.XLSX, func(dir, doc string, n int, data []byte) error {
		return replaceByTwoRenames(dir, doc, fmt.Sprintf("%08X", 0xA1B2C300+n), fmt.Sprintf("%08X.tmp", 0x5D000000+n), data)
	}},
	// Word does the same with names of its own. It leaves the first two signs of a long name out of its lock file.
	{"Word", "Letter to the bank.docx", "~$tter to the bank.docx", testfiles.DOCX, func(dir, doc string, n int, data []byte) error {
		return replaceByTwoRenames(dir, doc, fmt.Sprintf("~WRD%04d.tmp", n), fmt.Sprintf("~WRL%04d.tmp", n), data)
	}},
	// Both of them with the system's own call for it, which keeps the old one under another name for a moment.
	{"the system's replace", "Übersicht März.xlsx", "~$Übersicht März.xlsx", testfiles.XLSX, func(dir, doc string, n int, data []byte) error {
		fresh, old := filepath.Join(dir, fmt.Sprintf("%08X", 0xB1B2C300+n)), filepath.Join(dir, fmt.Sprintf("%08X.tmp", 0x6D000000+n))
		if err := os.WriteFile(fresh, data, 0o644); err != nil {
			return err
		}
		if err := tryAgain(func() error { return replaceFile(filepath.Join(dir, doc), fresh, old) }); err != nil {
			return err
		}
		return tryAgain(func() error { return os.Remove(old) })
	}},
	// LibreOffice, Preview and most others: one rename over the old one.
	{"LibreOffice", "ميزانية ٢٠٢٦.xlsx", ".~lock.ميزانية ٢٠٢٦.xlsx#", testfiles.XLSX, func(dir, doc string, n int, data []byte) error {
		fresh := filepath.Join(dir, fmt.Sprintf("lu%05dtmp.tmp", n))
		if err := os.WriteFile(fresh, data, 0o644); err != nil {
			return err
		}
		return renameDir(fresh, filepath.Join(dir, doc))
	}},
}

func replaceByTwoRenames(dir, doc, fresh, old string, data []byte) error {
	doc, fresh, old = filepath.Join(dir, doc), filepath.Join(dir, fresh), filepath.Join(dir, old)
	if err := os.WriteFile(fresh, data, 0o644); err != nil {
		return err
	}
	if err := renameDir(doc, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	time.Sleep(5 * time.Millisecond) // a scanner for viruses looks at the new one first
	if err := renameDir(fresh, doc); err != nil {
		return err
	}
	if err := tryAgain(func() error { return os.Remove(old) }); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// tryAgain does what Windows refuses for a moment, while another program has the file, as those programs do.
func tryAgain(do func() error) error {
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		err := do()
		if err == nil || runtime.GOOS != "windows" || time.Now().After(end) || errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
}

// numbered are the versions of one document, by what is in them.
type numbered map[string]int

func (v numbered) say(data string) string {
	if n, ok := v[data]; ok {
		return fmt.Sprintf("version %d", n)
	}
	return fmt.Sprintf("%d bytes that nobody saved", len(data))
}

// Two hundred saves in each of these programs, with the document open all the time, while the file sync works on both computers.
func TestOrdinaryOfficeSaves(t *testing.T) {
	const saves = 200
	for _, way := range officeWays {
		for _, disk := range []string{"this disk", "a Windows disk"} {
			t.Run(way.name+" on "+disk, func(t *testing.T) {
				t.Parallel()
				holds(t, func(t testing.TB) {
					c := newCluster(t)
					// Two hundred saves in ten seconds delete more names of the programs' own than a person does in a day.
					opts := []deviceOption{withWatcher(20 * time.Millisecond), withGoneLook(contract.GoneLookMs * time.Millisecond),
						func(cfg *deviceConfig) { cfg.settings.MassDeleteMinFiles = 1 << 30 }}
					if disk != "this disk" {
						opts = append(opts, onWindowsDisk())
					}
					doc := "Office/" + way.doc
					versions := numbered{}
					made := func(n int) []byte {
						data := testfiles.Make(way.kind, int64(n), 2000+n*97%30_000)
						versions[string(data)] = n
						return data
					}
					all := make([][]byte, saves+1)
					for n := range all {
						all[n] = made(n)
					}
					// The first version is there before anybody looks: a new file that is written in its place is empty for a moment.
					first := withBefore(func(d *device) { d.write(doc, string(all[0])) })
					a := c.device("Alpha", contract.DeviceLaptop, append(opts, first)...)
					b := c.device("Beta", contract.DeviceLaptop, opts...)
					c.sendHeads(a, b)
					a.flush()
					b.apply()
					a.write("Office/"+way.lock, "\x03Sam")

					// Whoever opens it on the other computer, at any moment.
					over, looked := make(chan struct{}), make(chan string, 1)
					var looks int
					go func() {
						last, bad := 0, ""
						for ; ; time.Sleep(2 * time.Millisecond) {
							select {
							case <-over:
								looked <- bad
								return
							default:
							}
							looks++
							data, err := os.ReadFile(b.abs(doc))
							n, whole := versions[string(data)]
							switch {
							case bad != "" || runtime.GOOS == "windows" && err != nil && !errors.Is(err, os.ErrNotExist): // in use for a moment
							case err != nil:
								bad = fmt.Sprintf("after version %d it was gone: %v", last, err)
							case !whole || n < last:
								bad = fmt.Sprintf("after version %d it was %s", last, versions.say(string(data)))
							default:
								last = n
							}
						}
					}()
					rnd := rand.New(rand.NewSource(1))
					slept := 0 // saves in which this computer let the program wait for longer than a device waits for the file
					for n := 1; n <= saves; n++ {
						began := time.Now()
						if err := way.save(a.abs("Office"), way.doc, n, all[n]); err != nil {
							t.Fatalf("save %d: %v", n, err)
						}
						if took := time.Since(began); took >= contract.GoneLookMs*time.Millisecond {
							slept++
							t.Logf("save %d took %v", n, took)
						}
						time.Sleep(time.Duration(rnd.Intn(50)) * time.Millisecond)
					}
					a.remove("Office/" + way.lock)
					want := map[string]string{"Office": "(folder)", doc: string(all[saves])}
					c.settle(want, a, b)
					close(over)
					if bad := <-looked; bad != "" && (slept == 0 || !strings.Contains(bad, " it was gone: ")) {
						t.Errorf("Beta, %s", bad)
					}
					if looks == 0 {
						t.Error("nobody looked")
					}

					// And in the hub, where the older versions stay.
					sent := 0
					items := c.items()
					for i, it := range items {
						switch {
						case it.Path != doc:
							if it.Entry != nil && it.Entry.ConflictOf != nil {
								t.Errorf("a conflict copy, and only one person worked: %s", it.Path)
							}
						case it.Entry == nil || it.Op != contract.OpPut:
							if slept--; slept < 0 {
								t.Errorf("the hub had it as gone: %s", it.Op)
							}
						default:
							sent++
							if text := c.textOf(it.Entry); versions[text] == 0 && text != string(all[0]) {
								t.Errorf("the hub got %s, an entry of %d bytes in %d pieces. Before and after it:%s", versions.say(text), it.Entry.Size, len(it.Entry.Chunks), around(items, i))
							}
						}
					}
					t.Logf("%d of %d saves went to the hub, %d looks at Beta", sent, saves, looks)
				})
			})
		}
	}
}

// A program that writes in place, such as Notepad or a script, empties the document and then writes the new text. A look in between
// must not send the empty one: the other computer would have nothing, for as long as this one is off then.
func TestOrdinaryEmptiedForAMoment(t *testing.T) {
	const doc, moment = "Office/Shopping.csv", 2 * time.Second
	for _, round := range []struct {
		name string
		opts []deviceOption
		look func(a *device)
	}{
		{"a flush", nil, func(a *device) { a.flush() }},
		{"the look at the whole folder", nil, func(a *device) { a.rescan() }},
		{"a round after a change", []deviceOption{withWatcher(20 * time.Millisecond)}, func(*device) {}},
	} {
		t.Run(round.name, func(t *testing.T) {
			c := newCluster(t)
			a := c.device("Alpha", contract.DeviceLaptop, append(round.opts, withGoneLook(2*moment))...)
			b := c.device("Beta", contract.DeviceLaptop)
			before, after := testfiles.Make(testfiles.CSV, 1, 3000), testfiles.Make(testfiles.CSV, 2, 4000)
			a.write(doc, string(before))
			a.flush()
			b.apply()

			f, err := os.Create(a.abs(doc))
			if err != nil {
				t.Fatal(err)
			}
			wrote := make(chan error, 1)
			time.AfterFunc(moment, func() {
				_, err := f.Write(after)
				wrote <- errors.Join(err, f.Close())
			})
			began := time.Now()
			round.look(a)
			if err := <-wrote; err != nil {
				t.Fatal(err)
			}
			if round.name == "a flush" { // it takes the new text along, and does not wait for longer than that takes
				if got := c.remoteContent(doc); got != string(after) {
					t.Errorf("after the flush the hub has %d bytes, the document %d", len(got), len(after))
				}
				if took := time.Since(began); took < moment {
					t.Errorf("the flush took %v and did not wait for the text", took)
				}
			}
			eventually(t, time.Minute, "the new text in the hub", func() bool { return c.remoteContent(doc) == string(after) })
			a.flush()
			b.apply()
			for _, it := range c.items() {
				if it.Path == doc && it.Entry != nil && it.Entry.Size == 0 {
					t.Errorf("the hub had it empty, as version %d", it.Entry.Version)
				}
			}
			c.settle(map[string]string{"Office": "(folder)", doc: string(after)}, a, b)
		})
	}
}

// Somebody saves in the moment when a delete from the other computer lands. On a disk that cannot swap two names, as on a PC, one look
// right before the delete is all that keeps the new text.
func TestOrdinarySavedAsADeleteLands(t *testing.T) {
	fs, _ := openTestRoot(t)
	const doc = "Budget 2026.xlsx"
	saves := func(n int) string {
		data := testfiles.Make(testfiles.XLSX, int64(n), 3000*n)
		if err := os.WriteFile(filepath.Join(fs.root, doc), data, 0o644); err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	saves(1)
	seen, err := fs.lstat(doc)
	if err != nil {
		t.Fatal(err)
	}
	mine := saves(2)
	if err := fs.removeSame(doc, seen); !errors.Is(err, errLocalChanged) {
		t.Errorf("the delete says %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(fs.root, doc)); string(got) != mine {
		t.Errorf("%d bytes are left of what somebody saved: %v", len(got), err)
	}
}

// around are the changes next to the one at i, for a message.
func around(items []contract.ChangeItem, i int) string {
	var b strings.Builder
	for _, it := range items[max(i-4, 0):min(i+4, len(items))] {
		fmt.Fprintf(&b, "\n    %s %s", it.Op, it.Path)
		if it.Entry != nil {
			fmt.Fprintf(&b, ", %d bytes, by %s, version %d", it.Entry.Size, it.Entry.DeviceName, it.Entry.Version)
		}
	}
	return b.String()
}

// settle waits until the hub and the folders of devs are want and nothing waits. Names count in the spelling of the space.
func (c *cluster) settle(want map[string]string, devs ...*device) {
	c.t.Helper()
	c.settleIn(2*time.Minute, want, devs...)
}

func (c *cluster) settleIn(limit time.Duration, want map[string]string, devs ...*device) {
	c.t.Helper()
	spelled := func(tree map[string]string) map[string]string {
		out := map[string]string{}
		for p, text := range tree {
			out[norm.NFC.String(p)] = text
		}
		return out
	}
	want = spelled(want)
	for deadline := time.Now().Add(limit); ; time.Sleep(50 * time.Millisecond) {
		head := c.base.Head(testNS)
		wrong := other("the hub", want, c.inHub())
		for _, d := range devs {
			wrong = append(wrong, other(d.name, want, spelled(d.onDisk()))...)
			if st := d.s.Status()[0]; st.AppliedSeq != head || st.PendingUploads+st.PendingDownloads > 0 || st.LastError != nil {
				wrong = append(wrong, fmt.Sprintf("%s is not done: at %d of %d, %d up, %d down, %+v", d.name, st.AppliedSeq, head, st.PendingUploads, st.PendingDownloads, st.LastError))
			}
		}
		if len(wrong) == 0 && c.base.Head(testNS) == head {
			return
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("after %v:\n  %s", limit, strings.Join(wrong[:min(len(wrong), 30)], "\n  "))
		}
	}
}

// other says where a tree is not as want: the files here are too big to print.
func other(who string, want, got map[string]string) (out []string) {
	for p, text := range want {
		if have, there := got[p]; !there {
			out = append(out, fmt.Sprintf("%s: %q is missing", who, p))
		} else if have != text {
			out = append(out, fmt.Sprintf("%s: %q has %d other bytes, not the %d", who, p, len(have), len(text)))
		}
	}
	for p, text := range got {
		if _, asked := want[p]; !asked {
			out = append(out, fmt.Sprintf("%s: %q should not be there, %d bytes", who, p, len(text)))
		}
	}
	slices.Sort(out)
	return out
}

// inHub is inRouter for any number of files.
func (c *cluster) inHub() map[string]string {
	c.t.Helper()
	tree := map[string]string{}
	for opts := (contract.IndexOptions{}); ; {
		page, err := c.base.Index(context.Background(), testNS, opts)
		if err != nil {
			c.t.Fatal(err)
		}
		for _, e := range page.Entries {
			if e.Kind == contract.EntryDir {
				note(tree, e.Path, "(folder)")
			} else {
				note(tree, e.Path, c.textOf(&e))
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return tree
		}
		opts.Cursor = *page.NextCursor
	}
}

func (c *cluster) textOf(e *contract.Entry) string {
	var b strings.Builder
	for _, ch := range e.Chunks {
		data, _ := c.base.Blob(ch.SHA256)
		b.Write(data)
	}
	return b.String()
}

// items is all that ever happened in the hub, in order.
func (c *cluster) items() (out []contract.ChangeItem) {
	c.t.Helper()
	for since, head := int64(0), c.base.Head(testNS); since < head; {
		page, err := c.base.Changes(context.Background(), testNS, since, contract.ChangesOptions{})
		if err != nil || page.NextSince <= since {
			c.t.Fatalf("the hub's history ends at %d of %d: %v", since, head, err)
		}
		for _, rec := range page.Changes {
			out = append(out, rec.Items...)
		}
		since = page.NextSince
	}
	return out
}

// withFolders is files with the folders that they are in, as onDisk and inHub show them.
func withFolders(files map[string][]byte) map[string]string {
	out := map[string]string{}
	for p, b := range files {
		out[p] = string(b)
		for dir := parentOf(p); dir != ""; dir = parentOf(dir) {
			out[dir] = "(folder)"
		}
	}
	return out
}

// Every kind of file, from 0 bytes to 20 MB, with every sort of name, reaches the others byte for byte. What one of them then
// changes comes back to the same file, however its name is spelled there.
func TestOrdinaryFolder(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop)
	b := c.device("Beta", contract.DeviceLaptop, withBatch())
	pc := c.device("PC", contract.DeviceLaptop, onWindowsDisk(), withBatch())
	box := c.device("gpu-box", contract.DeviceMachine, withBatch()) // a server has the whole folder, too
	c.sendHeads(a, b, pc, box)
	files := testfiles.Folder(1)
	if err := testfiles.Write(a.root, files); err != nil {
		t.Fatal(err)
	}
	a.mkdir("New folder/with nothing in it")
	want := func() map[string]string {
		tree := withFolders(files)
		tree["New folder"], tree["New folder/with nothing in it"] = "(folder)", "(folder)"
		return tree
	}
	a.rescan()
	a.flush()
	c.settle(want(), a, b, pc, box)

	n := int64(1000)
	for _, p := range slices.Sorted(maps.Keys(files)) {
		kind := testfiles.Kind(strings.TrimPrefix(filepath.Ext(p), "."))
		if !slices.Contains(testfiles.Kinds, kind) {
			continue
		}
		n++
		files[p] = testfiles.Make(kind, n, 3000)
		from := b
		if n%2 == 0 {
			from = pc
		}
		from.write(norm.NFC.String(p), string(files[p])) // the way that a program there writes the name
	}
	b.flush()
	pc.flush()
	c.settle(want(), a, b, pc, box)
}

// The same document saved on two computers: the version that arrives first keeps the name, the other one lies beside it. Both are
// whole, on both computers and in the hub.
func TestOrdinarySameDocumentOnTwoComputers(t *testing.T) {
	for _, how := range []string{"on the network", "off the network", "one is off"} {
		for _, p := range []string{"Budget 2026.xlsx", "Office/" + testfiles.Names.Long + ".docx", "العمل/" + testfiles.Names.Arabic + ".pptx", testfiles.Names.NFD + ".xlsx", testfiles.Names.Emoji + ".jpg"} {
			t.Run(how+", "+filepath.Ext(p)[1:]+" "+fmt.Sprint(len(p)), func(t *testing.T) {
				t.Parallel()
				kind := testfiles.Kind(filepath.Ext(p)[1:])
				c := newCluster(t)
				a := c.device("Alpha", contract.DeviceLaptop, withWatcher(20*time.Millisecond))
				b := c.device("Beta", contract.DeviceLaptop, withWatcher(20*time.Millisecond))
				first, mine, yours := testfiles.Make(kind, 1, 9000), testfiles.Make(kind, 2, 9000), testfiles.Make(kind, 3, 12_000)
				a.write(p, string(first))
				a.flush()
				b.apply()
				atBeta := norm.NFC.String(p) // a computer that gets a file writes its name so; Linux and Windows take the other spelling for another file
				b.mustRead(atBeta, string(first))
				if how == "on the network" {
					c.sendHeads(a, b)
				}
				if how != "on the network" {
					b.stop()
				}
				if how == "off the network" {
					a.stop()
				}
				var both gosync.WaitGroup
				both.Go(func() { a.write(p, string(mine)) })
				both.Go(func() { b.write(atBeta, string(yours)) })
				both.Wait()
				if how != "on the network" {
					if how == "off the network" {
						a.start()
					}
					a.flush()
					b.start()
					c.sendHeads(a, b)
				}
				// Whose version came last shows in the copy's name.
				p := norm.NFC.String(p)
				stem, ext := splitExt(baseOf(p))
				var seen []string
				defer func() {
					if t.Failed() {
						t.Logf("the hub, Alpha and Beta: %q; the last has %q", seen, slices.Sorted(maps.Keys(b.onDisk())))
					}
				}()
				right := func() bool {
					seen = nil
					for _, tree := range []map[string]string{c.inHub(), a.onDisk(), b.onDisk()} {
						name, copied, from := "", "", ""
						for q, text := range tree {
							switch q := norm.NFC.String(q); {
							case text == "(folder)":
							case q == p:
								name = text
							case strings.Contains(q, " (conflict from ") && strings.HasSuffix(q, ext) && strings.HasPrefix(baseOf(q), stem[:min(len(stem), 100)]):
								copied += text
								_, from, _ = strings.Cut(q, " (conflict from ")
							default:
								copied += "and " + q
							}
						}
						good := name == string(mine) && copied == string(yours) && from == "Beta)"+ext || name == string(yours) && copied == string(mine) && from == "Alpha)"+ext
						seen = append(seen, fmt.Sprintf("%v (%d and %d bytes, the copy is from %s; mine has %d, yours %d)", good, len(name), len(copied), from, len(mine), len(yours)))
						if !good {
							return false
						}
					}
					return true
				}
				eventually(t, 5*time.Minute, "both versions on both computers", right)
				// And it stays so: neither of them takes the other one's version for a change of its own.
				for _, d := range []*device{a, b, a, b} {
					d.flush()
					d.apply()
				}
				if !right() || len(seen) != 3 {
					t.Fatalf("it was right, and is not any more: %q", seen)
				}
			})
		}
	}
}

// Renamed or deleted on one computer while the other one, off the network, saved a new version of it.
func TestOrdinaryMovedHereChangedThere(t *testing.T) {
	for _, what := range []string{"renamed", "moved to another folder", "its folder renamed", "deleted", "its folder deleted"} {
		for _, first := range []string{"the change comes first", "the change comes last"} {
			t.Run(what+", "+first, func(t *testing.T) {
				t.Parallel()
				c := newCluster(t)
				a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
				before, after := testfiles.Make(testfiles.XLSX, 1, 9000), testfiles.Make(testfiles.XLSX, 2, 9500)
				a.write("Office/Budget.xlsx", string(before))
				a.write("keep.txt", "this folder is never empty")
				a.flush()
				b.apply()
				a.stop()
				b.stop()
				to := map[string]string{"renamed": "Office/Budget old.xlsx", "moved to another folder": "Archive/Budget.xlsx", "its folder renamed": "Papers/Budget.xlsx"}[what]
				switch {
				case what == "its folder renamed":
					if err := renameDir(a.abs("Office"), a.abs("Papers")); err != nil {
						t.Fatal(err)
					}
				case to != "":
					a.mkdir(parentOf(to))
					if err := os.Rename(a.abs("Office/Budget.xlsx"), a.abs(to)); err != nil {
						t.Fatal(err)
					}
				case what == "deleted":
					a.remove("Office/Budget.xlsx")
				default:
					a.remove("Office")
				}
				b.write("Office/Budget.xlsx", string(after))
				turn := []*device{a, b}
				if first == "the change comes first" {
					turn = []*device{b, a}
				}
				for _, d := range turn {
					d.start()
					d.flush()
				}
				c.sendHeads(a, b)
				var at map[string]string
				eventually(t, 5*time.Minute, "the new version on both computers", func() bool {
					at = c.inHub()
					for _, d := range turn {
						if st := d.s.Status()[0]; len(other(d.name, at, d.onDisk())) > 0 || st.PendingUploads+st.PendingDownloads > 0 {
							return false
						}
					}
					return true
				})
				var texts []string
				for p, text := range at {
					switch text {
					case "(folder)":
					case string(before), string(after):
						texts = append(texts, text)
					default:
						if p != "keep.txt" || text != "this folder is never empty" {
							t.Errorf("%s has %d bytes that nobody saved", p, len(text))
						}
					}
				}
				if at["keep.txt"] == "" {
					t.Error("a file that nobody touched is gone")
				}
				if to == "" && at["Office/Budget.xlsx"] != string(after) {
					t.Errorf("the version of Beta is not in its place: %q", slices.Sorted(maps.Keys(at)))
				}
				if !slices.Contains(texts, string(after)) {
					t.Errorf("the version of Beta is nowhere: %q", slices.Sorted(maps.Keys(at)))
				}
				if to != "" && !slices.Contains(texts, string(before)) && at[to] == "" {
					t.Errorf("what Alpha moved to %s is not there: %q", to, slices.Sorted(maps.Keys(at)))
				}
			})
		}
	}
}

// Ten thousand photos from a camera, all at once.
func TestOrdinaryTenThousandPhotos(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(20*time.Millisecond))
	b := c.device("Beta", contract.DeviceLaptop, withBatch())
	c.sendHeads(a, b)
	photos := map[string][]byte{}
	for i := range 10_000 {
		photos[fmt.Sprintf("Fotos/2026-%02d/IMG_%04d.jpg", i%12+1, i)] = testfiles.Make(testfiles.JPG, int64(i), 400)
	}
	start := time.Now()
	if err := testfiles.Write(a.root, photos); err != nil {
		t.Fatal(err)
	}
	written := time.Now()
	c.settleIn(10*time.Minute, withFolders(photos), a, b)
	t.Logf("written in %v, on the other computer %v later", written.Sub(start).Round(time.Millisecond), time.Since(written).Round(time.Millisecond))
	for _, it := range c.items() {
		if it.Entry == nil || it.Entry.ConflictOf != nil {
			t.Fatalf("only one person worked, and %s: %s", it.Op, it.Path)
		}
	}
	head := c.base.Head(testNS)
	b.rescan()
	a.rescan()
	if now := c.base.Head(testNS); now != head {
		t.Errorf("a commit follows when all is done: %d, then %d", head, now)
	}
}

// A folder of data that a program fills while it syncs: a new part again and again, each written in pieces, and one table that
// grows. Whoever looks at the other computer finds the beginning of each file, or all of it, and never less than before.
func TestOrdinaryDataThatGrows(t *testing.T) {
	c := newCluster(t)
	a := c.device("Alpha", contract.DeviceLaptop, withWatcher(20*time.Millisecond))
	b := c.device("Beta", contract.DeviceLaptop, withWatcher(20*time.Millisecond), withBatch())
	c.sendHeads(a, b)
	const parts = 150
	whole := map[string][]byte{"data/all.csv": testfiles.Make(testfiles.CSV, 1, 3<<20)}
	for i := range parts {
		whole[fmt.Sprintf("data/part-%04d.csv", i)] = testfiles.Make(testfiles.CSV, int64(100+i), 60_000)
	}
	var writes atomic.Bool
	writes.Store(true)
	looked := make(chan []string, 1)
	go func() {
		var bad []string
		longest := map[string]int{}
		for writes.Load() {
			parts, _ := os.ReadDir(b.abs("data")) // none at first
			for _, e := range parts {
				n, p := e.Name(), "data/"+e.Name()
				got, err := os.ReadFile(b.abs(p))
				switch {
				case strings.HasPrefix(n, tmpPrefix) || runtime.GOOS == "windows" && err != nil:
				case err != nil:
					bad = append(bad, fmt.Sprintf("%s is gone again: %v", p, err))
				case !bytes.HasPrefix(whole[p], got):
					bad = append(bad, fmt.Sprintf("%s has %d bytes that are not its beginning", p, len(got)))
				case len(got) < longest[p]:
					bad = append(bad, fmt.Sprintf("%s had %d bytes, and then %d", p, longest[p], len(got)))
				default:
					longest[p] = len(got)
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		if len(longest) == 0 {
			bad = append(bad, "nobody saw a file there")
		}
		looked <- bad
	}()
	add := func(p string, data []byte) {
		f, err := os.OpenFile(a.abs(p), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			_, err = f.Write(data)
			err = errors.Join(err, f.Close())
		}
		if err != nil {
			t.Error(err)
		}
	}
	a.mkdir("data")
	table := whole["data/all.csv"]
	for i := range parts {
		p := fmt.Sprintf("data/part-%04d.csv", i)
		for third := range 3 {
			add(p, whole[p][len(whole[p])*third/3:len(whole[p])*(third+1)/3])
			from, to := len(table)*(3*i+third)/(3*parts), len(table)*(3*i+third+1)/(3*parts)
			add("data/all.csv", table[from:to])
			time.Sleep(10 * time.Millisecond)
		}
	}
	c.settle(withFolders(whole), a, b)
	writes.Store(false)
	if bad := <-looked; len(bad) > 0 {
		t.Errorf("%d times on Beta, the first ones:\n  %s", len(bad), strings.Join(bad[:min(len(bad), 10)], "\n  "))
	}
	for _, it := range c.items() {
		if it.Entry == nil || it.Entry.ConflictOf != nil {
			t.Errorf("only one program worked, and %s: %s", it.Op, it.Path)
		}
	}
}

// An older version comes back on every computer, and what it takes the place of stays in the history. A computer that was off
// with a version of its own keeps that one too, and one that has the document open loses nothing that is not saved yet.
func TestOrdinaryOlderVersionBack(t *testing.T) {
	withoutBook(t, "the page puts it back; with a Book a computer does, and signs it: TestAnOlderVersionComesBackAsAChangeOfThisComputer")
	ctx := context.Background()
	c := newCluster(t)
	a, b := c.device("Alpha", contract.DeviceLaptop), c.device("Beta", contract.DeviceLaptop)
	const sheet, letter = "Office/Budget 2026.xlsx", "Office/Letter.docx"
	var saved [][]byte
	for n := range 4 {
		saved = append(saved, testfiles.Make(testfiles.XLSX, int64(n), 5000+n*3000))
		a.write(sheet, string(saved[n]))
		a.flush()
	}
	text := testfiles.Make(testfiles.DOCX, 9, 8000)
	a.write(letter, string(text))
	a.flush()
	a.remove(letter)
	a.flush()
	b.apply()
	b.mustRead(sheet, string(saved[3]))

	page := c.base.As("wss_web", "iPhone")
	versions := func(p string) []contract.HistoryVersion {
		t.Helper()
		h, err := page.History(ctx, testNS, contract.HistoryOptions{Path: p})
		if err != nil {
			t.Fatal(err)
		}
		return h.Versions
	}
	restore := func(p string, seq int64) error {
		_, err := page.Restore(ctx, testNS, contract.RestoreRequest{IdempotencyKey: contract.NewULID(time.Now()), Path: p, Seq: seq})
		return err
	}
	old := versions(sheet)
	if len(old) != 4 {
		t.Fatalf("%d versions of the sheet, want 4", len(old))
	}
	slices.SortFunc(old, func(x, y contract.HistoryVersion) int { return int(x.Seq - y.Seq) })

	// The first version, and the letter that was deleted.
	gone, err := page.Deleted(ctx, testNS, contract.DeletedOptions{})
	if err != nil || len(gone.Items) != 1 || gone.Items[0].Path != letter {
		t.Fatalf("deleted: %+v, %v", gone.Items, err)
	}
	if err := errors.Join(restore(sheet, old[0].Seq), restore(letter, gone.Items[0].DeletedSeq-1)); err != nil {
		t.Fatal(err)
	}
	a.apply()
	b.apply()
	c.settle(map[string]string{"Office": "(folder)", sheet: string(saved[0]), letter: string(text)}, a, b)
	if now := versions(sheet); len(now) != 5 {
		t.Errorf("%d versions after it came back, want 5: nothing goes out of the history", len(now))
	}

	// Beta is off, and somebody writes in it there.
	b.stop()
	own := testfiles.Make(testfiles.XLSX, 50, 7000)
	b.write(sheet, string(own))
	if err := restore(sheet, old[3].Seq); err != nil {
		t.Fatal(err)
	}
	b.start()
	b.flush()
	c.sendHeads(a, b)
	copied := "Office/Budget 2026 (conflict from Beta).xlsx"
	want := map[string]string{"Office": "(folder)", sheet: string(saved[3]), copied: string(own), letter: string(text)}
	c.settle(want, a, b)

	// It is open on Alpha.
	a.write("Office/~$Budget 2026.xlsx", "\x03Sam")
	a.flush()
	if err := restore(sheet, old[0].Seq); contract.CodeOf(err) != contract.CodeLocked {
		t.Fatalf("it went over a document that is open: %v", err)
	}
	last := testfiles.Make(testfiles.XLSX, 51, 6000)
	a.write(sheet, string(last))
	a.remove("Office/~$Budget 2026.xlsx")
	a.flush()
	want[sheet] = string(last)
	c.settle(want, a, b)
}

// A video of 3 GB whose line is cut in the middle, on its way up and on its way down. It goes on where it was, nobody ever sees a
// part of it, and at the end it is the same file.
func TestOrdinaryHugeVideo(t *testing.T) {
	const size, pieces = 3 << 30, 3 << 30 / contract.WorkerChunkBytes
	dir := t.TempDir()
	if free := freeOn(t, dir); free < 3*size {
		t.Skipf("NOT TESTED HERE: two videos of 3 GB need a disk with 9 GB free, and %s has %d MB", dir, free>>20)
	}
	holds(t, func(t testing.TB) {
		c := newCluster(t)
		a := c.device("Alpha", contract.DeviceLaptop, withRoot(filepath.Join(dir, "a")))
		b := c.device("Beta", contract.DeviceLaptop, withRoot(filepath.Join(dir, "b")))
		const video = "Videos/Ferien 2026.mp4"
		a.mkdir("Videos")
		if err := testfiles.WriteVideo(a.abs(video), 1, size); err != nil {
			t.Fatal(err)
		}
		// cut lets limit calls pass and none after them, until the line is back.
		var calls atomic.Int64
		limit := int64(1 << 40)
		cut := func() error {
			if calls.Add(1) > atomic.LoadInt64(&limit) {
				return routerDown()
			}
			return nil
		}
		set := func(d *device) {
			d.st.mu.Lock()
			defer d.st.mu.Unlock()
			d.st.onAsk = cut // before each request, that for a piece too
		}
		seen := func() string {
			if st, err := os.Stat(b.abs(video)); err == nil && st.Size() != size {
				return fmt.Sprintf("Beta shows %d bytes of the video", st.Size())
			}
			return ""
		}
		set(a)
		set(b)
		var mu gosync.Mutex
		back, there, again := false, map[string]bool{}, map[string]bool{} // the pieces that the hub got until the cut, and which of them it got after it
		a.st.mu.Lock()
		a.st.onPutBlobs = func(_ context.Context, blobs []contract.BlobSource) error {
			mu.Lock()
			defer mu.Unlock()
			for _, b := range blobs {
				if !back {
					there[b.SHA256] = true
				} else if there[b.SHA256] {
					again[b.SHA256] = true
				}
			}
			return nil
		}
		a.st.mu.Unlock()

		atomic.StoreInt64(&limit, 40)
		if _, err := a.s.Flush(testCtx(t), testNS); err == nil {
			t.Fatal("the line was not cut on the way up")
		}
		b.stop()
		atomic.StoreInt64(&limit, 1<<40)
		b.start()
		if there, ok := c.entry(video); ok {
			t.Errorf("the hub has a video of %d bytes that it did not get", there.Size)
		}
		mu.Lock()
		back = true
		mu.Unlock()
		a.flush()
		mu.Lock()
		t.Logf("the hub had %d different pieces at the cut, and got %d of them once more", len(there), len(again))
		if len(there) == 0 || len(again) > len(there)/2 {
			t.Errorf("it began anew after the cut on the way up: %d of the %d pieces that the hub had went again", len(again), len(there))
		}
		mu.Unlock()

		calls.Store(0)
		atomic.StoreInt64(&limit, pieces/2)
		if _, err := b.s.Apply(testCtx(t), testNS); err == nil {
			t.Fatal("the line was not cut on the way down")
		}
		if bad := seen(); bad != "" {
			t.Error(bad)
		}
		var kept []string // what the cut one left
		for _, p := range b.parts("Videos") {
			if st, err := os.Stat(p); err == nil {
				kept = append(kept, fmt.Sprintf("%s with %d bytes", filepath.Base(p), st.Size()))
			}
		}
		before := calls.Load()
		atomic.StoreInt64(&limit, 1<<40)
		calls.Store(0)
		start := time.Now()
		b.apply()
		t.Logf("%d calls until the cut, and %d in %v after it, for %d pieces", before, calls.Load(), time.Since(start).Round(time.Millisecond), pieces)
		if calls.Load() > pieces*3/4 {
			t.Errorf("it began anew after the cut: %d calls for a file of %d pieces, of which half was there: %q", calls.Load(), pieces, kept)
		}
		if want, got := sumOfFile(t, a.abs(video)), sumOfFile(t, b.abs(video)); want != got {
			t.Error("the video on Beta is another one")
		}
		if got := b.names("Videos"); len(got) != 1 {
			t.Errorf("Beta has %q", got)
		}
	})
}

func sumOfFile(t testing.TB, p string) (d string) {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	sum, err := digestReader(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	return sum.ContentID
}
