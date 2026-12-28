//go:build !windows

package data

import (
	"maps"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// One path can be in a pack and a data set of its own: two devices had the folder before they met, or a file grew out of the
// pack. The file's own data set counts then, on every device (data.md §2.3).

// elevenOf are a pack's files, by their manifest paths, with texts of the device.
func elevenOf(d *device) map[string]string {
	texts := map[string]string{}
	for _, p := range names("", ".txt", 11) {
		texts[p] = p + " of " + d.id
	}
	return texts
}

// met is a laptop with the pack data of eleven files, and another device that said its own data/0000.txt before it got the pack
// without that file.
func met(t *testing.T, kind contract.DeviceKind) (maker, other *device) {
	maker = newLaptop(t)
	other = maker.beside("dev_other", kind)
	texts := elevenOf(maker)
	for p, text := range texts {
		maker.write("data/"+p, text)
	}
	other.write("data/0000.txt", "of the other")
	other.sync()
	maker.sync()
	pack := maker.record("the pack", "data", 1, maker.id)
	other.takeManifest(maker, pack)
	delete(texts, "0000.txt") // the disk leaves it out (data.md §5.4)
	other.place(pack, texts, nil)
	return maker, other
}

func TestPackLosesTheLineOfAFileOfItsOwn(t *testing.T) {
	maker, other := met(t, contract.DeviceLaptop)
	other.quiet("a line that somebody else made stays: he has to see the other file first")

	alone := other.record("alone", "data/0000.txt", 1, other.id)
	maker.takeManifest(other, alone)
	maker.place(alone, map[string]string{".": "of the other"}, nil)
	maker.said("the maker saw it", maker.look(), "put data 1 10")
	maker.sync()
	two := maker.record("the maker saw it", "data", 2, maker.id)
	if maker.lines(two)[0] != "0001.txt" {
		t.Errorf("the pack lists %q", maker.lines(two))
	}
	other.takeManifest(maker, two)
	other.place(two, nil, nil)
	other.quiet("both have the same")

	// The other file can come with a move of a data set that this device has, too.
	maker, other = met(t, contract.DeviceLaptop)
	other.write("runs/a.txt", "moved")
	other.sync()
	from := other.record("alone", "runs/a.txt", 1, other.id)
	maker.takeManifest(other, from)
	maker.place(from, map[string]string{".": "moved"}, nil)
	to := from
	to.Path, to.Version = "data/0000.txt", 2
	step := contract.DataStep{Op: contract.DataStepMove, Set: to, From: from.Path}
	if err := maker.layer.Begin(step); err != nil {
		t.Fatal(err)
	}
	maker.rename(from.Path, to.Path)
	stats := map[string]contract.DataStat{to.Path: statOf(t, maker.path(to.Path))}
	if err := maker.layer.End(step, &to, maps.All(stats), nil); err != nil {
		t.Fatal(err)
	}
	maker.said("a move over it", maker.look(), "put data 1 10")
}

func TestPackWithoutTheFilesThatWent(t *testing.T) {
	// The file of its own is deleted: nobody would ever take the pack's line out, and a server put that text back.
	_, laptop := met(t, contract.DeviceLaptop)
	laptop.remove("data/0000.txt")
	laptop.said("both go", laptop.settled(), "put data 1 10", "delete data/0000.txt 1")
	laptop.sync()

	// Or it is renamed.
	_, laptop = met(t, contract.DeviceLaptop)
	laptop.rename("data/0000.txt", "runs/a.txt")
	laptop.said("renamed", laptop.look(), "move runs/a.txt 1 1 from data/0000.txt", "put data 1 10")
	laptop.sync()

	// On a server neither goes for the others. What a program writes there next is a file of its own, too.
	maker, other := met(t, contract.DeviceMachine)
	alone := maker.record("alone", "data/0000.txt", 1, other.id)
	maker.takeManifest(other, alone)
	maker.place(alone, map[string]string{".": "of the other"}, nil)
	other.remove("data/0000.txt")
	other.write("data/new.txt", "x")
	other.said("a server", other.settled(), "put data 1 12", "delete data/0000.txt 1")
	other.sync()
	other.write("data/0000.txt", "written again")
	other.said("written again", other.settled(), "put data/0000.txt 1 1")
	other.sync()
}

// Every file of the pack that this device has goes. The pack stays, for it has the line of a file that this device never got.
func TestPackStaysForALineThatNeverCame(t *testing.T) {
	maker, other := met(t, contract.DeviceLaptop)
	for _, p := range names("data/", ".txt", 11)[1:] {
		other.remove(p)
	}
	other.said("ten went", other.settled(), "put data 1 1")
	other.sync()
	if lines := join(other.lines(maker.record("ten went", "data", 2, other.id))); lines != "0000.txt" {
		t.Errorf("the pack lists %q", lines)
	}
}

// Each file of the pack is a data set of its own here, so nothing is recorded for the pack: it is no copy that is lost.
func TestPackOfFilesOfTheirOwn(t *testing.T) {
	for _, kind := range []contract.DeviceKind{contract.DeviceLaptop, contract.DeviceMachine} {
		maker := newLaptop(t)
		other := maker.beside("dev_other", kind)
		other.layer.packMin = 100
		for p, text := range elevenOf(maker) {
			maker.write("data/"+p, text)
			other.write("data/"+p, text)
		}
		other.sync()
		maker.sync()
		pack := maker.record("the pack", "data", 1, maker.id)
		other.takeManifest(maker, pack)
		other.place(pack, nil, nil)
		other.quiet("it stays")
		other.restart()
		other.look()
		other.quiet("it stays in the next process")

		other.remove("data/0000.txt")
		l := other.settled()
		if kind == contract.DeviceMachine {
			other.said("a server", l, "delete data/0000.txt 1")
			continue
		}
		other.said("one went", l, "put data 1 10", "delete data/0000.txt 1")
		other.sync()
		other.remove("data")
		if l = other.settled(); len(l.Changes) != 11 || changes(l)[0] != "delete data 2" {
			t.Errorf("all went: %q", changes(l))
		}
		other.sync()
	}
}

// Two packs of one folder meet. What is new here is said after the other version was placed.
func TestPacksMeet(t *testing.T) {
	maker := newLaptop(t)
	other := maker.beside("dev_other", contract.DeviceLaptop)
	texts := elevenOf(maker)
	for p, text := range texts {
		maker.write("data/"+p, text)
		other.write("data/own/"+p, text+", and own")
	}
	maker.sync()
	l := other.settled()
	other.said("before they met", l, "put data 0 11")
	if refused := other.say(l); len(refused) != 1 || refused[0] != contract.CodeConflict {
		t.Fatalf("answered %v", refused)
	}
	pack := maker.record("the first", "data", 1, maker.id)
	other.takeManifest(maker, pack)
	other.place(pack, texts, nil)
	other.said("the other's is here", other.look(), "put data 1 22")
	other.sync()
}

// The file sync takes a file that has a data set of its own, and the pack's line of it goes as well.
func TestReleaseAFileInAPackAndAlone(t *testing.T) {
	_, other := met(t, contract.DeviceLaptop)
	if _, err := other.layer.Release(t.Context(), testSpace, "data/0000.txt", 1); err != nil {
		t.Fatal(err)
	}
	other.remove("data/0000.txt")
	other.said("released", other.look(), "put data 1 10")
	other.sync()
	other.clock.Advance(time.Hour)
	other.quiet("an hour later")
}
