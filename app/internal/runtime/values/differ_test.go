package values

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// removes is what the hub does when the owner removes a computer (values.md §10.2).
func (o *home) removes(id string) {
	at := o.now().UnixMilli()
	o.devices[slices.IndexFunc(o.devices, func(d contract.Device) bool { return d.DeviceID == id })].RevokedAt = &at
	o.computers = slices.DeleteFunc(o.computers, func(c contract.ValuesComputer) bool { return c.DeviceID == id })
	for i, f := range o.files {
		o.files[i].On = slices.DeleteFunc(slices.Clone(f.On), func(on contract.ValuesOn) bool { return on.DeviceID == id })
	}
}

// rounds lets each computer look n times, in this order.
func rounds(t *testing.T, n int, all ...*desk) {
	t.Helper()
	for range n {
		for _, d := range all {
			d.welcome(t)
			d.ticks(t, 4)
		}
	}
}

// A file that names were added to is no later edit: a third computer gets the text that the owner edited last.
func TestAMergeNeverWins(t *testing.T) {
	o := newHome(t)
	a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	b.edited(t, 48*time.Hour, "DB=s3cret-stale\n")
	a.settled(t, "shop/.env", "DB=s3cret-later\nKEY=s3cret-key\n")
	a.welcome(t)
	b.welcome(t)
	b.has(t, "after the merge", "shop/.env", "DB=s3cret-stale\n# From MacBook-Pro (Lunafold)\nKEY=s3cret-key\n")
	b.ticks(t, 4)
	c := o.add(t, "dev_air", "MacBook-Air")
	b.welcome(t) // it looks before the other one
	a.welcome(t)
	c.welcome(t)
	c.has(t, "a third computer", "shop/.env", "DB=s3cret-later\nKEY=s3cret-key\n")
}

// The computer with the older text is the first that seals. The later edit comes all the same, however long its computer was
// off, and is not written over what the owner changed in between.
func TestTheLaterEditCounts(t *testing.T) {
	const his = "KEY=s3cret-his\n"
	for name, c := range map[string]struct {
		off        int // looks
		edit, more bool
	}{"both are on": {}, "one is off for a while": {off: 100}, "the owner changed the file": {edit: true}, "Lunafold added a name": {more: true}} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
			a.edited(t, 48*time.Hour, "KEY=s3cret-rotated-out\n")
			b.settled(t, "shop/.env", "KEY=s3cret-new\n")
			rounds(t, 2, a, b)
			young := o.add(t, "dev_air", "MacBook-Air")
			a.welcome(t)
			young.welcome(t)
			young.has(t, "the first that came", "shop/.env", "KEY=s3cret-rotated-out\n")
			want, differ := "KEY=s3cret-new\n", []string(nil)
			if c.edit {
				young.edit(t, "shop/.env", his)
				want, differ = his, []string{"KEY"}
			}
			if c.more { // out of a file that is older still, and it goes on to the one with the later edit
				old := o.add(t, "dev_box", "Mac-box")
				old.edited(t, 72*time.Hour, "KEY=s3cret-older\nMORE=s3cret-more\n")
				old.welcome(t)
				young.edit(t, "shop/.env", "KEY=s3cret-rotated-out\n") // Lunafold wrote this very text just now, so nothing waits
				young.welcome(t)
				young.has(t, "with one more name", "shop/.env", "KEY=s3cret-rotated-out\n# From Mac-box (Lunafold)\nMORE=s3cret-more\n")
				want += "# From MacBook-Air (Lunafold)\nMORE=s3cret-more\n"
			}
			young.ticks(t, 4+c.off)
			b.welcome(t)
			young.welcome(t)
			young.has(t, "the later edit", "shop/.env", want)
			if k := young.kept(".env"); !slices.Equal(k.Differ, differ) {
				t.Errorf("the owner's terminal has %+v, want %q", k, differ)
			}
		})
	}
}

// Every name is on both computers, so nothing is written. The terminal names the value that differs, whoever was first.
func TestADifferenceIsNamed(t *testing.T) {
	const own = "KEY=s3cret-rotated-out\nPORT=1\n"
	for name, late := range map[string]bool{"both were there": false, "it came with a file of its own": true} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			a := o.add(t, "dev_pro", "MacBook-Pro")
			a.settled(t, "shop/.env", "KEY=s3cret-new\nPORT=1\n")
			if late {
				a.welcome(t)
			}
			b := o.add(t, "dev_mini", "Mac-mini")
			if b.settled(t, "shop/.env", own); !late {
				b.edited(t, 2*time.Hour, own)
			}
			b.welcome(t)
			rounds(t, 3, a, b)
			b.has(t, "its own", "shop/.env", own)
			if k := b.kept(".env"); !slices.Equal(k.Differ, []string{"KEY"}) || k.From != "MacBook-Pro" {
				t.Errorf("the owner's terminal has %+v", k)
			}
		})
	}
}

// A name that only the older file has comes to the other computers too. One that the owner takes out later is not brought
// back by a file that still has it.
func TestNamesOfTwoComputers(t *testing.T) {
	o := newHome(t)
	a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	const onA = "KEY=s3cret-a\nOLD=s3cret-old\n# From Mac-mini (Lunafold)\nNEW=s3cret-new\n"
	a.edited(t, 48*time.Hour, "KEY=s3cret-a\nOLD=s3cret-old\n")
	b.settled(t, "shop/.env", "KEY=s3cret-b\nNEW=s3cret-new\n")
	rounds(t, 3, b, a)
	a.has(t, "the older one", "shop/.env", onA)
	b.has(t, "the newer one", "shop/.env", "KEY=s3cret-b\nNEW=s3cret-new\n# From MacBook-Pro (Lunafold)\nOLD=s3cret-old\n")
	names := func(want ...string) {
		t.Helper()
		if got := slices.Sorted(slices.Values(o.file("shop", ".env").Names)); !slices.Equal(got, want) {
			t.Errorf("the hub lists %q, want %q", got, want)
		}
	}
	names("KEY", "NEW", "OLD")
	b.edit(t, "shop/.env", "KEY=s3cret-b\nNEW=s3cret-new\n")
	b.ticks(t, 4)
	rounds(t, 3, a, b)
	a.has(t, "after it was taken out elsewhere", "shop/.env", onA)
	names("KEY", "NEW")
	c := o.add(t, "dev_air", "MacBook-Air")
	rounds(t, 2, a, b, c)
	c.has(t, "a third computer", "shop/.env", "KEY=s3cret-b\nNEW=s3cret-new\n")
	names("KEY", "NEW")
}

// A name is as new in a file that it was merged into as where the owner added it. So a file from before that edit does not get
// it from there either, however soon after the file the edit was.
func TestAMergeIsAsNewAsTheEdit(t *testing.T) {
	const first, edit = "KEY=s3cret-key\n", "KEY=s3cret-key\nNEW=s3cret-new\n"
	for soon := range 4 {
		after := time.Duration(soon)*10*time.Second + time.Second
		t.Run(after.String(), func(t *testing.T) {
			o := newHome(t)
			a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
			a.settled(t, "shop/.env", first)
			a.welcome(t)
			b.welcome(t)
			b.has(t, "it came", "shop/.env", first)
			b.clock.Advance(after)
			b.edit(t, "shop/.env", edit)
			b.ticks(t, 4)
			c := o.add(t, "dev_air", "MacBook-Air")
			c.settled(t, "shop/.env", "KEY=s3cret-own\n")
			b.welcome(t)
			c.welcome(t)
			c.has(t, "the edit goes into its own file", "shop/.env", "KEY=s3cret-own\n# From Mac-mini (Lunafold)\nNEW=s3cret-new\n")
			rounds(t, 2, c, a, b)
			a.has(t, "the file from before the edit", "shop/.env", first)
			if on := onOf(o.file("shop", ".env"), "dev_pro"); on == nil || !slices.Equal(on.Lacks, []string{"NEW"}) {
				t.Errorf("the hub knows %+v of the file that did not get it", on)
			}
		})
	}
}

// A change stays where it was made. The hub knows then that the file here lacks a name, and a computer that comes later gets
// all of them.
func TestANameThatComesLater(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	young.welcome(t)
	old.clock.Advance(time.Minute)
	old.edit(t, "shop/.env", "A=s3cret-1\nLATER=s3cret-2\n")
	rounds(t, 2, old, young)
	young.has(t, "after an edit elsewhere", "shop/.env", "A=s3cret-1\n")
	if on := onOf(o.file("shop", ".env"), "dev_air"); on == nil || !slices.Equal(on.Lacks, []string{"LATER"}) {
		t.Errorf("the hub knows %+v of the file here", on)
	}
	third := o.add(t, "dev_mini", "Mac-mini")
	young.welcome(t)
	third.welcome(t)
	rounds(t, 1, old, third)
	third.has(t, "a new one", "shop/.env", "A=s3cret-1\nLATER=s3cret-2\n")
}

// Another value for the same name seals nothing for a computer that has the file. The hub hears of the later edit all the
// same: it says which computer a new one waits for.
func TestALaterEditIsTold(t *testing.T) {
	o := newHome(t)
	old, young := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.welcome(t)
	young.welcome(t)
	young.clock.Advance(time.Minute)
	young.edit(t, "shop/.env", "A=s3cret-2\n")
	young.ticks(t, 4)
	if f := o.file("shop", ".env"); f.By != "dev_air" || waits(f) != 0 {
		t.Errorf("the hub lists %+v", f)
	}
}

// The owner deletes a file while the new computer still waits for it. It does not come, and nobody waits for it.
func TestAFileThatIsGoneMeanwhile(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	old.settled(t, "shop/.env", "A=s3cret-1\n")
	old.settled(t, "shop/.env.local", "A=s3cret-last-year\n")
	old.welcome(t)
	old.remove(t, "shop/.env.local")
	old.ticks(t, 4)
	if f := o.file("shop", ".env.local"); len(f.Names)+waits(f) != 0 {
		t.Errorf("the hub still has %+v", f)
	}
	young.welcome(t)
	young.has(t, "one that no computer has", "shop/.env.local", "-")
	young.has(t, "the other one", "shop/.env", "A=s3cret-1\n")
}

// A quote that never ends in the text of the other computer: nobody knows its names, so the file here stays, whoever it is
// from. What waits follows the file there: it comes when the quote ends.
func TestAnOpenQuoteThatComes(t *testing.T) {
	const (
		own   = "A=s3cret-1\n"
		ended = own + "B=\"s3cret-2\"\n"
		added = own + "# From MacBook-Pro (Lunafold)\nB=\"s3cret-2\"\n"
	)
	for name, c := range map[string]struct {
		here, before, want string // before: the file of a computer that was on before
	}{"its own file": {here: own, want: added}, "one that it compared before": {here: own, before: own, want: added}, "one that came": {before: "A=s3cret-0\n", want: ended}} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			mini, old, young := o.add(t, "dev_mini", "Mac-mini"), o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
			if c.before != "" {
				mini.edited(t, 48*time.Hour, c.before)
			}
			if c.here != "" {
				young.settled(t, "shop/.env", c.here)
			}
			mini.welcome(t)
			young.welcome(t)
			old.settled(t, "shop/.env", own+"B=\"s3cret-2\n")
			old.welcome(t)
			young.welcome(t)
			young.has(t, "with the open quote", "shop/.env", cmp.Or(c.here, c.before))
			if k := young.kept(".env"); k.Why != WhyOpenText {
				t.Errorf("the owner's terminal has %+v", k)
			}
			old.clock.Advance(time.Minute)
			old.edit(t, "shop/.env", ended)
			rounds(t, 2, old, young)
			young.has(t, "when it ends", "shop/.env", c.want)
			if k := young.kept(".env"); k.Name != "" {
				t.Errorf("the owner's terminal still has %+v", k)
			}
		})
	}
}

// The later edit replaces a text that came from other computers, and takes no value away: a name that only that text had
// stays, also when no other computer has it any more. One that the owner took out where he made the edit goes.
func TestTheLaterEditTakesNothingAway(t *testing.T) {
	const (
		older = "KEY=s3cret-rotated-out\nOLD=s3cret-old\n"
		later = "KEY=s3cret-new\n"
		both  = later + "# From MacBook-Pro (Lunafold)\nOLD=s3cret-old\n"
	)
	for name, c := range map[string]struct {
		before  string // the edit
		unheard error  // why the hub did not hear what came here
		want    string
	}{"it never had the name": {want: both}, "he took the name out there": {before: later + "OLD=s3cret-old\n", want: later},
		"the hub does not know what is here": {before: later + "OUT=s3cret-out\n", unheard: errors.New("no connection"), want: both}} {
		t.Run(name, func(t *testing.T) {
			o := newHome(t)
			a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
			o.none["dev_mini"] = true // it sends, and nothing comes to it
			if c.before != "" {
				b.edited(t, 48*time.Hour, c.before)
				b.welcome(t)
			}
			b.edited(t, 24*time.Hour, later)
			b.welcome(t)
			a.edited(t, 72*time.Hour, older)
			young := o.add(t, "dev_air", "MacBook-Air")
			a.welcome(t)
			o.unheard = c.unheard
			young.welcome(t)
			o.unheard = nil
			young.has(t, "the first that came", "shop/.env", older)
			o.removes("dev_pro")
			young.clock.Advance(time.Minute)
			b.welcome(t)
			young.welcome(t)
			young.has(t, "the later edit", "shop/.env", c.want)
			rounds(t, 2, b, young)
			young.has(t, "at the end", "shop/.env", c.want)
			if f := o.file("shop", ".env"); waits(f) != 0 || onOf(f, "dev_air") == nil || len(onOf(f, "dev_air").Lacks) != 0 {
				t.Errorf("the hub lists %+v", f)
			}
		})
	}
}

// A file that stays as it is lacks nothing. That is no word that the owner took a name out there.
func TestAFileThatStaysTookNothingOut(t *testing.T) {
	const older, later = "KEY=s3cret-key\nOLD=s3cret-old\n", "KEY=s3cret-new\n"
	o := newHome(t)
	a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	a.edited(t, 72*time.Hour, older)
	b.edited(t, 24*time.Hour, later)
	if err := os.Link(filepath.Join(b.space, "shop/.env"), filepath.Join(b.space, "twin")); err != nil {
		t.Fatal(err)
	}
	rounds(t, 2, a, b)
	b.has(t, "a file with another hard link", "shop/.env", later)
	young := o.add(t, "dev_air", "MacBook-Air")
	a.welcome(t)
	young.welcome(t)
	young.has(t, "the first that came", "shop/.env", older)
	young.clock.Advance(time.Minute)
	for range 3 { // the first computer is off from here on
		b.welcome(t)
		young.welcome(t)
		young.has(t, "the later edit", "shop/.env", later+"# From MacBook-Pro (Lunafold)\nOLD=s3cret-old\n")
	}
}

// What the owner took out stays out when a computer that got the whole text since is the first to pass it on.
func TestATextThatIsPassedOnIsNoEdit(t *testing.T) {
	const with, without = "KEY=s3cret-key\nOUT=s3cret-out\n", "KEY=s3cret-key\n"
	o := newHome(t)
	a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	b.write(t, "shop/page.ts", "x")
	a.settled(t, "shop/.env", with)
	rounds(t, 2, a, b)
	b.has(t, "it came", "shop/.env", with)
	a.edit(t, "shop/.env", without)
	rounds(t, 2, a, b)
	c, d := o.add(t, "dev_air", "MacBook-Air"), o.add(t, "dev_box", "Mac-box")
	c.write(t, "shop/page.ts", "x")
	rounds(t, 2, a, c, b)
	d.write(t, "shop/page.ts", "x")
	rounds(t, 3, c, a, b, d)
	for _, young := range []*desk{c, d} {
		young.has(t, young.DeviceID, "shop/.env", without)
	}
}

// `lunafold values bring`: the daemon takes what waits at once, says which files it wrote, and keeps their values out of
// chats. A file that the owner made just now is no error: it gets the rest with a later look.
func TestBringAtOnce(t *testing.T) {
	o := newHome(t)
	old := o.add(t, "dev_pro", "MacBook-Pro")
	young := o.add(t, "dev_air", "MacBook-Air")
	const secret = "s3cret-of-a-whole-key-1"
	old.settled(t, "shop/.env", "API_KEY="+secret+"\n")
	old.settled(t, "shop/.env.big", "A=s3cret-2\n")
	young.write(t, "shop/.env.big/x", "x")
	old.settled(t, "shop/.env.local", "B=s3cret-3\nC=s3cret-4\n")
	young.edit(t, "shop/.env.local", "B=mine\n")
	old.welcome(t)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		young.w.Run(ctx)
	}()
	came, err := young.w.Bring(t.Context())
	stop()
	<-done
	if got := Written(came); err != nil || len(came) != 2 || !slices.Equal(got, []contract.ValuesFileRef{fileRef("shop", ".env")}) {
		t.Errorf("it brought %+v %v", came, err)
	}
	young.has(t, "at once", "shop/.env", "API_KEY="+secret+"\n")
	if !slices.Contains(young.secrets, secret) {
		t.Error("the value is not kept out of chats")
	}
	if _, err := young.w.Bring(ctx); !errors.Is(err, context.Canceled) { // no daemon looks any more
		t.Errorf("without a daemon: %v", err)
	}
	if came, err := young.Take(t.Context(), young.projects, young.w.Spaces()); err != nil || len(came) != 0 { // the command does it then
		t.Errorf("without a daemon it took %+v %v", came, err)
	}
	young.has(t, "made just now", "shop/.env.local", "B=mine\n")
	young.ticks(t, 4)
	young.has(t, "a minute later", "shop/.env.local", "B=mine\n# From MacBook-Pro (Lunafold)\nC=s3cret-4\n")
}

// Three computers whose files of one project were made apart, each with a name that no other one has.
func TestNamesOfThreeComputers(t *testing.T) {
	o := newHome(t)
	a, b, c := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini"), o.add(t, "dev_box", "Mac-box")
	a.edited(t, 72*time.Hour, "KEY=s3cret-key\nA=s3cret-a\n")
	b.edited(t, 48*time.Hour, "KEY=s3cret-key\nB=s3cret-b\n")
	c.settled(t, "shop/.env", "KEY=s3cret-key\nC=s3cret-c\n")
	rounds(t, 5, a, b, c)
	young := o.add(t, "dev_air", "MacBook-Air")
	rounds(t, 3, young, a, b, c)
	for _, d := range []*desk{a, b, c, young} {
		text, _ := d.text(filepath.Join(d.space, "shop/.env"), false)
		if got, want := envfile.Listed(envfile.Parse(text).Names()), []string{"A", "B", "C", "KEY"}; !slices.Equal(got, want) {
			t.Errorf("%s has %q, want %q", d.DeviceID, got, want)
		}
		if on := onOf(o.file("shop", ".env"), d.DeviceID); on == nil || len(on.Lacks) != 0 {
			t.Errorf("the hub knows %+v of the file on %s", on, d.DeviceID)
		}
	}
}

// What the owner takes out here stays out when something else of the same file comes.
func TestOnlyWhatIsLackingComes(t *testing.T) {
	o := newHome(t)
	a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	young := o.add(t, "dev_air", "MacBook-Air")
	a.edited(t, 48*time.Hour, "KEY=s3cret-key\nOUT=s3cret-out\nOLD=s3cret-old\n")
	b.settled(t, "shop/.env", "KEY=s3cret-key\nOUT=s3cret-out\nNEW=s3cret-new\n")
	b.welcome(t)
	young.welcome(t)
	young.has(t, "the first that came", "shop/.env", "KEY=s3cret-key\nOUT=s3cret-out\nNEW=s3cret-new\n")
	young.edit(t, "shop/.env", "KEY=s3cret-key\nNEW=s3cret-new\n")
	young.ticks(t, 4)
	rounds(t, 2, a, young)
	young.has(t, "with what only the older file has", "shop/.env", "KEY=s3cret-key\nNEW=s3cret-new\n# From MacBook-Pro (Lunafold)\nOLD=s3cret-old\n")
}

// A computer that was removed joins anew, with its files. What the owner took out of one meanwhile comes once more: the name comes
// a second time rather than being gone here, and on no other computer it goes.
func TestAComputerThatJoinsAnewLacksNoName(t *testing.T) {
	const all = "KEY=s3cret-key\nOUT=s3cret-out\nOLD=s3cret-old\n"
	o := newHome(t)
	a, b := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_mini", "Mac-mini")
	a.settled(t, "shop/.env", all)
	a.welcome(t)
	b.welcome(t)
	b.has(t, "it came", "shop/.env", all)
	o.removes("dev_mini")
	anew := o.add(t, "dev_mini2", "Mac-mini")
	if err := os.CopyFS(filepath.Join(anew.Dir, "kept"), os.DirFS(filepath.Join(b.Dir, "state"))); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"values.json", "values-here.json"} {
		if err := os.Rename(filepath.Join(anew.Dir, "kept", f), filepath.Join(anew.Dir, "state", f)); err != nil {
			t.Fatal(err)
		}
	}
	told := func(d *desk) bool {
		return slices.ContainsFunc(d.readSeen().Files, func(f seenFile) bool { return f.Told != "" })
	}
	if !told(b) || told(anew) {
		t.Fatal("the hub heard the names of the computer that was removed, and none of the one that joined anew")
	}
	anew.settled(t, "shop/.env", "KEY=s3cret-mine\nOLD=s3cret-old\n")
	anew.welcome(t)
	rounds(t, 3, a, anew)
	anew.has(t, "after it joined anew", "shop/.env", "KEY=s3cret-mine\nOLD=s3cret-old\n# From MacBook-Pro (Lunafold)\nOUT=s3cret-out\n")
	a.has(t, "where nobody changed it", "shop/.env", all)
}

// Any computers with any texts of one file, edited at any time, and looking in any order. No value that the owner wrote is
// ever changed. At the end nobody sends anything, the hub knows what is in each file, and a new computer has what was edited
// last with the names that only the other ones have.
func TestComputersThatDiffer(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 1))
			o := newHome(t)
			had := map[string]bool{}   // a computer and a name that was in its file once
			taken := map[string]bool{} // the names that the owner took out anywhere
			values := func(d *desk) map[string]string {
				data, err := os.ReadFile(filepath.Join(d.space, "shop/.env"))
				if errors.Is(err, os.ErrNotExist) {
					return nil
				} else if err != nil {
					t.Fatal(err)
				}
				out, f := map[string]string{}, envfile.Parse(data)
				for _, name := range f.Names() {
					out[name], _ = f.Get(name)
					had[d.DeviceID+" "+name] = true
				}
				return out
			}
			text := func(values map[string]string) string {
				var b strings.Builder
				for _, name := range slices.Sorted(maps.Keys(values)) {
					fmt.Fprintf(&b, "%s=%s\n", name, values[name])
				}
				return b.String()
			}
			var all []*desk
			var last *desk                     // the one with the latest edit
			known := func() (names []string) { // those of all files, without what the latest edit took out
				for _, d := range all {
					for name := range values(d) {
						if _, there := values(last)[name]; there || !had[last.DeviceID+" "+name] {
							names = append(names, name)
						}
					}
				}
				slices.Sort(names)
				return slices.Compact(names)
			}
			for i := range 2 + r.IntN(3) {
				d := o.add(t, fmt.Sprintf("dev_%d", i), fmt.Sprintf("Mac-%d", i))
				all = append(all, d)
				if mine := map[string]string{}; i < 2 || r.IntN(3) > 0 {
					for _, name := range []string{"A", "B", "C", "D"} {
						if len(mine) == 0 || r.IntN(2) > 0 {
							mine[name] = fmt.Sprintf("s3cret-%d", r.IntN(3))
						}
					}
					d.edited(t, time.Duration(100-i)*time.Hour, text(mine))
					last = d
				}
			}
			look := func(n int) {
				t.Helper()
				for range n {
					for _, i := range r.Perm(len(all)) {
						d := all[i]
						was, whole := values(d), d.cameHere().of(fileRef("shop", ".env")).Text
						untouched := whole != "" && whole == d.read(filepath.Join(d.space, "shop/.env"))
						d.welcome(t)
						d.ticks(t, r.IntN(5))
						for name, value := range was {
							if now, is := values(d)[name]; !untouched && (!is || now != value) || !is && !taken[name] {
								t.Errorf("%s: %s was %q and is %q", d.DeviceID, name, value, now)
							}
						}
					}
				}
			}
			quiet := func() {
				t.Helper()
				for n, still := 0, 0; still < 3; n++ {
					puts := len(o.puts)
					if look(1); len(o.puts) == puts {
						still++
					} else if still = 0; n > 12 {
						t.Fatal("they go on sending")
					}
				}
				on, _ := o.on(*o.at("shop", ".env"))
				for _, d := range all {
					i := slices.IndexFunc(on, func(o has) bool { return o.DeviceID == d.DeviceID })
					if names := slices.Sorted(maps.Keys(values(d))); i < 0 || !slices.Equal(on[i].names, names) {
						t.Errorf("%s has %q, and the hub knows %+v", d.DeviceID, names, on)
					}
				}
			}
			quiet()
			for _, d := range all {
				if names := slices.Sorted(maps.Keys(values(d))); !slices.Equal(names, known()) {
					t.Errorf("%s has %q of %q", d.DeviceID, names, known())
				}
			}
			for edit := range r.IntN(4) {
				d := all[r.IntN(len(all))]
				mine := values(d)
				if mine == nil {
					continue
				}
				switch names := slices.Sorted(maps.Keys(mine)); r.IntN(3) {
				case 0:
					mine[names[r.IntN(len(names))]] = fmt.Sprintf("s3cret-edit-%d", edit)
				case 1:
					mine[fmt.Sprintf("N%d", edit)] = "s3cret-added"
				case 2:
					if len(names) > 1 {
						out := names[r.IntN(len(names))]
						taken[out] = true
						delete(mine, out)
					}
				}
				if d.clock.Advance(time.Minute); maps.Equal(mine, values(d)) {
					continue // the same text is no edit
				}
				d.edit(t, "shop/.env", text(mine))
				last = d
				look(2)
			}
			quiet()
			want, latest := known(), values(last)
			young := o.add(t, "dev_new", "MacBook-Air")
			all = append(all, young)
			quiet()
			got := values(young)
			if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, want) {
				t.Errorf("the new computer has %q, want %q", names, want)
			}
			for name, value := range latest {
				if got[name] != value {
					t.Errorf("the new computer has %s=%q, and %s, which was edited last, %q", name, got[name], last.DeviceID, value)
				}
			}
		})
	}
}
