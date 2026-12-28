//go:build darwin || linux

package sync_test

import (
	"context"
	"fmt"
	"hash/crc32"
	"os"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// page commits as somebody who sees only the index: the page, a network drive.
func (w *town) page(changes ...contract.Change) {
	w.t.Helper()
	parents := true
	_, err := w.st.As("dev_page", "Page").Commit(context.Background(), handNS, contract.CommitRequest{
		IdempotencyKey: contract.NewULID(time.Now()), Changes: changes, Options: &contract.CommitOptions{AutoParents: &parents}})
	ok(w.t, err)
}

// pagePuts and pageDeletes are changes of the page to the entry at p.
func (w *town) pagePuts(p, text string) {
	w.t.Helper()
	w.st.AddBlob([]byte(text))
	base := contract.BaseAbsent()
	if en, has := w.st.Entry(handNS, p); has {
		base = contract.BaseVersion(en.Version)
	}
	w.page(contract.PutFile(p, base, []contract.Chunk{{SHA256: contract.SHA256Hex([]byte(text)), Size: int64(len(text))}},
		fmt.Sprintf("%08x", crc32.ChecksumIEEE([]byte(text))), time.Now().UnixMilli(), false))
}

func (w *town) pageDeletes(p string) {
	w.t.Helper()
	en, has := w.st.Entry(handNS, p)
	if !has {
		w.t.Fatalf("there is no entry at %s", p)
	}
	c := contract.Change{Op: contract.OpDelete, Path: p, Base: contract.BaseVersion(en.Version)}
	if en.Kind == contract.EntryDir {
		all, seen := true, w.st.Head(handNS)
		c.Recursive, c.SeenSeq = &all, &seen
	}
	w.page(c)
}

// The files of a folder were synced, and the folder is ignored now: they are a pack, and their old entries are still in the index. Whoever
// deletes one of those sees only the old text. The entry goes then, and the line, which is newer, stays on every device.
func TestHandTheOldEntryUnderALineIsDeleted(t *testing.T) {
	const line, was, other = "p/data/a.txt", "p/data/w.pt", "p/m.pt"
	for name, c := range map[string]struct {
		line   string
		before func(w *town, lap, gpu *hand) // the folder is synced
		play   func(w *town, lap, gpu *hand) // it is a pack
	}{
		"once":       {line, nil, func(w *town, lap, gpu *hand) { w.pageDeletes(line) }},
		"the folder": {line, nil, func(w *town, lap, gpu *hand) { w.pageDeletes("p/data") }},
		"read twice, since something else waits": {line, nil, func(w *town, lap, gpu *hand) {
			lap.write(other, weights("one"))
			w.settle()
			lap.hold(other, true)
			w.gives(gpu, other)
			lap.scan()
			w.pageDeletes(line)
			lap.scan()
			lap.restart()
			lap.scan()
			lap.hold(other, false)
		}},
		"while this computer was off, and its feed is gone": {line, nil, func(w *town, lap, gpu *hand) {
			lap.stop()
			w.pageDeletes(line)
			lap.st.FailNext("Changes", contract.NewError(contract.CodeFeedExpired, "the feed is gone"))
			lap.start()
		}},
		"one that the page made for a moment": {line, nil, func(w *town, lap, gpu *hand) {
			w.pageDeletes(line)
			w.rests()
			w.pagePuts(line, "of the page")
			w.pageDeletes(line)
		}},
		"one that came after a big file": {was, func(w *town, lap, gpu *hand) {
			lap.write(was, weights("one"))
			w.settle()
			w.isData(was)
			w.gives(gpu, was)
			lap.write(was, "small")
			w.rests()
			w.isOrdinary(was)
		}, func(w *town, lap, gpu *hand) { w.pageDeletes(was) }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newTown(t)
			w.pack = 1
			lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
			w.repo(lap)
			for _, n := range []string{"a", "b", "c"} {
				lap.write("p/data/"+n+".txt", n)
			}
			if w.settle(); c.before != nil {
				c.before(w, lap, gpu)
			}
			lap.write("p/.gitignore", "data/\n")
			w.rests()
			lap.write(c.line, "newer")
			w.rests()
			if gpu.has(c.line, "newer"); !lap.inPack(c.line) {
				t.Fatalf("no pack has %s", c.line)
			}
			c.play(w, lap, gpu)
			w.rests()
			for _, d := range w.devs {
				d.has(c.line, "newer")
				d.has("p/data/b.txt", "b")
				d.noCopies()
			}
		})
	}
}

// Somebody no longer ignores a folder of small files and gives it to git, while a server is off. The server starts: its first round
// takes the files as ordinary ones, and a moment later its data layer hears that their pack is over. Nobody deleted a file, so each
// one stays on every device.
func TestHandAFolderGoesToGitWhileAServerIsOff(t *testing.T) {
	names := []string{"u", "x", "y", "z"}
	for try := range 8 { // which of the two is first is a matter of a moment
		t.Run(fmt.Sprint(try), func(t *testing.T) {
			t.Parallel()
			w := newTown(t)
			w.pack = 2
			w.roomBig(1 << 40)
			lap, gpu := w.device("lap", contract.DeviceLaptop), w.device("gpu", contract.DeviceMachine)
			w.repo(lap)
			lap.write("p/.gitignore", "data/\n")
			for _, n := range names {
				lap.write("p/data/"+n+".csv", "text "+n)
			}
			w.settle()
			w.isData("p/data")
			gpu.has("p/data/x.csv", "text x")
			gpu.stop()
			lap.write("p/.gitignore", "")
			lap.git("p", "add", "-A")
			for range 4 {
				lap.scan()
				lap.look()
			}
			w.late = true
			gpu.start()
			w.rests()
			w.same()
			for _, n := range names {
				w.isOrdinary("p/data/" + n + ".csv")
				for _, d := range w.devs {
					d.has("p/data/"+n+".csv", "text "+n)
				}
			}
		})
	}
}

// A link was synced before a rule left its folder out, so its entry stays in the index, and no device deletes it there. The big file
// that a program puts at the place of the link comes to the server all the same, also when it is renamed to that.
func TestHandABigFileWhereALinkWasBeforeTheRule(t *testing.T) {
	const one, latest = "p/ckpt/one.pt", "p/ckpt/latest.pt"
	for name, c := range map[string]struct {
		does func(lap *hand)
		want string
	}{
		"written": {func(lap *hand) { lap.write(latest, weights("two")) }, "two"},
		"renamed": {func(lap *hand) { lap.rename(one, latest) }, "one"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, lap, gpu := pair(t)
			w.repo(lap)
			lap.write(one, weights("one"))
			ok(t, os.Symlink("one.pt", lap.abs(latest)))
			w.settle()
			lap.write("p/.gitignore", "ckpt/\n")
			w.settle()
			for _, d := range w.devs {
				ok(t, os.Remove(d.abs(latest)))
			}
			w.settle()
			c.does(lap)
			w.rests()
			w.isData(latest)
			for _, d := range w.devs {
				d.has(latest, c.want)
			}
			gpu.noCopies()
		})
	}
}
