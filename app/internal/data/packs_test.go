//go:build !windows

package data

import (
	"maps"
	"slices"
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

// both is a laptop that has the pack of another one, and the server's own data/0000.txt. The pack's is newer by that much.
func both(t *testing.T, newer time.Duration) *device {
	maker := newLaptop(t)
	server, laptop := maker.beside("dev_server", contract.DeviceMachine), maker.beside("dev_other", contract.DeviceLaptop)
	texts := elevenOf(maker)
	for p, text := range texts {
		maker.writeAt("data/"+p, text, maker.clock.Now().Add(newer-time.Hour))
	}
	server.write("data/0000.txt", "of the server")
	server.sync()
	maker.sync()
	alone, pack := maker.record("alone", "data/0000.txt", 1, server.id), maker.record("the pack", "data", 1, maker.id)
	laptop.takeManifest(server, alone)
	laptop.place(alone, map[string]string{".": "of the server"}, nil)
	laptop.takeManifest(maker, pack)
	delete(texts, "0000.txt")
	laptop.place(pack, texts, nil)
	laptop.quiet("both are here")
	return laptop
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
	// The file of its own came from a server and is deleted here: nobody would ever take the pack's line out, and that server put its
	// old text back.
	laptop := both(t, 0)
	laptop.remove("data/0000.txt")
	laptop.said("both go", laptop.settled(), "put data 1 10", "delete data/0000.txt 1")
	laptop.sync()

	// Or it is renamed.
	laptop = both(t, 0)
	laptop.rename("data/0000.txt", "runs/a.txt")
	laptop.said("renamed", laptop.look(), "move runs/a.txt 1 1 from data/0000.txt", "put data 1 10")
	laptop.sync()

	// The pack's is newer, so it is no old text of the server's file.
	laptop = both(t, time.Minute)
	laptop.remove("data/0000.txt")
	laptop.said("only the server's goes", laptop.settled(), "delete data/0000.txt 1")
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

// Two laptops made a file of one name, and one of them deletes its own before the other has seen it: the other's file stays.
func TestPackKeepsTheFileOfTheOther(t *testing.T) {
	maker, laptop := met(t, contract.DeviceLaptop)
	laptop.remove("data/0000.txt")
	laptop.said("only its own goes", laptop.settled(), "delete data/0000.txt 1")
	laptop.sync()
	maker.record("the pack stays as it is", "data", 1, maker.id)

	// What is written there next is a data set of its own again, beside what else is new in the pack.
	laptop.write("data/0000.txt", "written again")
	laptop.write("data/new.txt", "x")
	laptop.said("two new ones", laptop.settled(), "put data 1 12", "put data/0000.txt 0 1")
	laptop.sync()
	again := laptop.record("written again", "data/0000.txt", 3, laptop.id)
	pack := laptop.record("the pack", "data", 2, laptop.id)
	if lines := laptop.lines(pack); len(lines) != 12 || lines[0] != "0000.txt" {
		t.Errorf("the pack lists %q", lines)
	}

	// The other one sees both now, and keeps its own beside.
	maker.takeManifest(laptop, pack)
	maker.place(pack, map[string]string{"new.txt": "x"}, nil)
	maker.takeManifest(laptop, again)
	maker.rename("data/0000.txt", "data/0000 (conflict).txt")
	maker.place(again, map[string]string{".": "written again"},
		map[string]contract.ConflictOf{"data/0000 (conflict).txt": {Path: "data/0000.txt", DeviceName: "Mac", At: 1}})
	maker.said("the maker saw it", maker.settled(), "put data 2 11", "put data/0000 (conflict).txt 0 1 beside data/0000.txt")
	maker.sync()

	// Or it is renamed, here or by somebody else.
	for _, here := range []bool{true, false} {
		maker, laptop = met(t, contract.DeviceLaptop)
		if here {
			laptop.rename("data/0000.txt", "runs/a.txt")
			laptop.said("renamed", laptop.look(), "move runs/a.txt 1 1 from data/0000.txt")
			laptop.sync()
		} else {
			to := laptop.record("alone", "data/0000.txt", 1, laptop.id)
			to.Path, to.Version = "runs/a.txt", 2
			step := contract.DataStep{Op: contract.DataStepMove, Set: to, From: "data/0000.txt"}
			if err := laptop.layer.Begin(step); err != nil {
				t.Fatal(err)
			}
			laptop.rename(step.From, to.Path)
			stats := map[string]contract.DataStat{to.Path: statOf(t, laptop.path(to.Path))}
			if err := laptop.layer.End(step, &to, maps.All(stats), nil); err != nil {
				t.Fatal(err)
			}
			laptop.quiet("it was renamed elsewhere")
		}
		// The file sync takes nothing there that is somebody else's either.
		if _, err := laptop.layer.Release(t.Context(), testSpace, "data/0000.txt", 0); err != nil {
			t.Fatal(err)
		}
		laptop.quiet("nothing was let go")
		maker.record("the pack stays as it is", "data", 1, maker.id)
		laptop.write("data/0000.txt", "written again")
		laptop.said("written again", laptop.settled(), "put data/0000.txt 0 1")
	}
}

// A file grows out of the pack while the other computer changes the pack, whose next version still has the line. It is no file of the
// other one's, only an older text of this one: it goes with it.
func TestPackLosesTheOldTextOfAFileThatGrew(t *testing.T) {
	maker := newLaptop(t)
	other := maker.beside("dev_other", contract.DeviceLaptop)
	texts := elevenOf(maker)
	for p, text := range texts {
		maker.write("data/"+p, text)
	}
	maker.sync()
	pack := maker.record("the pack", "data", 1, maker.id)
	other.takeManifest(maker, pack)
	other.place(pack, texts, nil)
	other.write("data/0005.txt", "changed there")
	other.sync()
	pack = other.record("changed there", "data", 2, other.id)

	maker.big("data/0000.txt", 200*mib)
	l := maker.settled()
	maker.said("it grew", l, "put data 1 10", "put data/0000.txt 0 1")
	if refused := maker.say(l); len(refused) != 1 || refused[0] != contract.CodeConflict {
		t.Fatalf("answered %v", refused)
	}
	maker.takeManifest(other, pack)
	maker.place(pack, map[string]string{"0005.txt": "changed there"}, nil)
	maker.quiet("the other's version is here")
	maker.remove("data/0000.txt")
	maker.said("both go", maker.settled(), "put data 2 10", "delete data/0000.txt 1")
	maker.sync()
}

// emptied is a device whose program deleted the whole pack of the maker and wrote eleven new files after that, while the router was
// away. l is what it has to say then, and other the one of the two that did not do it.
func emptied(t *testing.T, server, itsOwn bool) (d, other *device, l Look) {
	d = newLaptop(t)
	if server {
		d = d.beside("dev_server", contract.DeviceMachine)
	}
	other = d.beside("dev_other", contract.DeviceLaptop)
	maker, taker := other, d
	if itsOwn {
		maker, taker = d, other
	}
	texts := elevenOf(maker)
	for p, text := range texts {
		maker.write("data/"+p, text)
	}
	maker.sync()
	pack := maker.record("the pack", "data", 1, maker.id)
	taker.takeManifest(maker, pack)
	taker.place(pack, texts, nil)
	taker.quiet("it is here")
	d.remove("data")
	d.said("all went", d.settled(), "delete data 1")
	if held := slices.Collect(d.layer.Held()); len(held) != 1 || held[0].ManifestID != pack.ManifestID || held[0].DeletedAt == nil {
		t.Errorf("its manifest is not held: %+v", held)
	}
	for p, text := range texts {
		d.write("data/new/"+p, text+", new")
	}
	return d, other, d.settled()
}

// The other computer changed the pack meanwhile. Its version comes first, and what was deleted here is said on top of it: else the
// others would keep files that this computer lacks.
func TestPackAllGoneAndChangedElsewhere(t *testing.T) {
	d, other, l := emptied(t, false, false)
	d.said("new ones came", l, "put data 1 11")
	other.write("data/0005.txt", "changed there")
	other.sync()
	if refused := d.say(l); len(refused) != 1 || refused[0] != contract.CodeConflict {
		t.Fatalf("answered %v", refused)
	}
	pack := other.record("changed there", "data", 2, other.id)
	d.takeManifest(other, pack)
	d.place(pack, map[string]string{"0005.txt": "changed there"}, nil)
	d.said("ten are deleted", d.settled(), "put data 2 12")
	d.sync()
}

// What a program on a server deletes is deleted there alone, also its own results: the others keep theirs, whether the router heard of
// that before the new ones came or not.
func TestPackClearedOnAServer(t *testing.T) {
	for _, itsOwn := range []bool{false, true} {
		d, _, l := emptied(t, true, itsOwn)
		d.said("new ones came", l, "put data 1 22")
		d.sync()
	}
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
