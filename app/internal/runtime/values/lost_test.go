package values

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The stories of a person who lost a computer or removed one. In each of them a text that existed is still on a disk or behind the
// recovery code at the end, and he reads where (values.md §12.3, §12.6).

// recoverable is what somebody with the code alone would get for a file now, "-" for nothing.
func (o *home) recoverable(t *testing.T, root, name string) string {
	t.Helper()
	s, ok := o.texts[copyOf{fileRef(root, name), contract.ToRecovery}]
	if !ok {
		return "-"
	}
	c := textOf(&s)
	text, err := openText(o.code[0], contract.EnvSealContext(trustDep, c.To, c.ValuesFileRef, c.Version), c.Sealed)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func (d *desk) reads(rel string) string {
	data, err := os.ReadFile(filepath.Join(d.space, rel))
	if err != nil {
		return "-"
	}
	return string(data)
}

func (d *desk) says(t *testing.T, what, want string) {
	t.Helper()
	if lines := strings.Join(d.w.Lines(), "\n"); lines != want {
		t.Errorf("%s: status of %s says\n%s\nwant\n%s", what, d.DeviceID, lines, want)
	}
}

// The project came from git, he copied .env.example, and then he uses the recovery code.
func TestTheCodeAfterAnExample(t *testing.T) {
	for _, months := range []int{0, 1} {
		o := newHome(t)
		pro := o.add(t, "dev_pro", "MacBook Pro")
		pro.settled(t, "shop/.env", "KEY=s3cret-real\n")
		pro.welcome(t)
		d := o.add(t, "dev_new", "MacBook-New")
		d.settled(t, "shop/.env", "KEY=s3cret-changeme\n")
		at := d.clock.Now().Add(-time.Hour - time.Duration(months)*30*24*time.Hour)
		if err := os.Chtimes(filepath.Join(d.space, "shop/.env"), at, at); err != nil {
			t.Fatal(err)
		}
		if came, err := d.Recover(t.Context(), o.code[0]); err != nil || came.Files != 1 || d.Opened() != 1 {
			t.Fatalf("%+v %v, %d opened", came, err, d.Opened())
		}
		d.welcome(t)
		const line = "shop/.env.from-MacBook-Pro has values that shop/.env does not have. Take over what you need, then delete it."
		want := line
		if months > 0 {
			want += "\nshop/.env changed later on MacBook Pro than here. Each computer keeps its own values."
		}
		d.says(t, "after the first look", want)
		d.has(t, "his own", "shop/.env", "KEY=s3cret-changeme\n")
		d.has(t, "beside it", "shop/.env.from-MacBook-Pro", "KEY=s3cret-real\n")
		if d.Opened() != 0 {
			t.Error("it is kept in the folder of keys too")
		}
		d.edit(t, "shop/.env", "KEY=s3cret-changeme\nPORT=1\n")
		d.ticks(t, 5)
		d.welcome(t)
		if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-changeme\nPORT=1\n" {
			t.Errorf("the code has %q of his file", got)
		}
		if got := o.recoverable(t, "shop", ".env.from-MacBook-Pro"); got != "KEY=s3cret-real\n" {
			t.Errorf("the code has %q of the one beside it", got)
		}
		d.edit(t, "shop/.env", "KEY=s3cret-real\nPORT=1\n") // he took it over
		d.says(t, "taken over", shopWaits)
		d.ticks(t, 3)
		d.says(t, "and gone up", "")
	}
}

// A file beside another one goes to no server and to no computer, and no server waits for it.
func TestAFileBesideGoesOnlyToTheCode(t *testing.T) {
	o := newHome(t)
	s := newServer(t, o.hub, "dev_box")
	d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	o.allow("*", "*")
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.settled(t, "shop/.env.from-Old-Mac", "KEY=s3cret-old\n")
	d.welcome(t)
	other.welcome(t)
	s.ask(t)
	for _, c := range o.file("shop", ".env.from-Old-Mac").Copies {
		if c.To != contract.ToRecovery {
			t.Errorf("a copy for %s", c.To)
		}
	}
	if f := o.file("shop", ".env.from-Old-Mac"); len(f.Names) != 0 || len(f.Copies) != 1 {
		t.Errorf("the hub has %+v", f)
	}
	s.has(t, "the server", "shop/.env", "KEY=s3cret-1\n")
	s.has(t, "the server", "shop/.env.from-Old-Mac", "-")
	for name, of := range map[string]string{besideName(".env", "Hazel's Mac (2)", 1): ".env", besideName("web/.env.local", "a", 2): "web/.env.local", besideName(".dev.vars", "é", 1): ".dev.vars"} {
		if got, ok := Beside(name); !ok || got != of || !contract.IsValuesFile(name) || strings.ContainsAny(name, " '()") {
			t.Errorf("%q lies beside %q %v, want %q", name, got, ok, of)
		}
	}
	for _, name := range []string{".env", ".env.production", ".env.from", ".from-a"} {
		if _, ok := Beside(name); ok {
			t.Errorf("%s is one", name)
		}
	}
}

// Both have the file, and the later edit was on the one that is lost. The one that removes it, and a third one that hears of the
// removal later, leave the copy with that edit until the person has it.
func TestALaterEditOnTheLostOne(t *testing.T) {
	o := newHome(t)
	pro, air, mini := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air"), o.add(t, "dev_mini", "Mac-mini")
	pro.settled(t, "shop/.env", "KEY=s3cret-one\n")
	rounds(t, 1, pro, air, mini)
	air.has(t, "the first text", "shop/.env", "KEY=s3cret-one\n")
	pro.clock.Advance(time.Hour)
	pro.edit(t, "shop/.env", "KEY=s3cret-two\n")
	pro.clock.Advance(time.Minute)
	rounds(t, 2, pro, air)
	air.says(t, "while it is there", "shop/.env changed later on MacBook-Pro than here. Each computer keeps its own values.")
	others, err := air.KeepOf(t.Context(), "dev_pro")
	if err != nil || !slices.Equal(others, []string{"shop/.env"}) {
		t.Fatalf("at the removal he hears of %q, %v", others, err)
	}
	o.removes("dev_pro")
	for _, d := range []*desk{air, mini} { // the mini was off, and its file was edited there meanwhile
		d.clock.Advance(time.Hour)
		d.edit(t, "shop/.env", d.reads("shop/.env")+"PORT=1\n")
		d.ticks(t, 5)
		d.welcome(t)
		d.says(t, "after the removal", "MacBook-Pro, which you removed, had another shop/.env than this computer. To bring it: lunafold yes --code")
		if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-two\n" {
			t.Fatalf("%s wrote %q over the only copy of the later text", d.DeviceID, got)
		}
	}
	if _, err := air.Recover(t.Context(), o.code[0]); err != nil {
		t.Fatal(err)
	}
	air.welcome(t)
	air.has(t, "his own", "shop/.env", "KEY=s3cret-one\nPORT=1\n")
	air.has(t, "the later one", "shop/.env.from-MacBook-Pro", "KEY=s3cret-two\n")
	if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-one\nPORT=1\n" {
		t.Errorf("with both on this disk his own goes up again: the code has %q", got)
	}
}

// The computer that is removed had the same text as the others: nobody hears a word, and their next edit goes up.
func TestTheSameTextOnTheRemovedOne(t *testing.T) {
	o := newHome(t)
	pro, air, mini := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air"), o.add(t, "dev_mini", "Mac-mini")
	pro.settled(t, "shop/.env", "KEY=s3cret-one\n")
	rounds(t, 1, pro, air, mini)
	mini.clock.Advance(time.Hour)
	mini.edit(t, "shop/.env", "KEY=s3cret-one\nPORT=1\n") // it is off from here on
	if others, err := air.KeepOf(t.Context(), "dev_pro"); err != nil || len(others) != 0 {
		t.Fatalf("%q %v", others, err)
	}
	o.removes("dev_pro")
	air.welcome(t)
	air.says(t, "after the removal", "")
	mini.ticks(t, 5)
	mini.welcome(t)
	mini.says(t, "after its own edit", "")
	if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-one\nPORT=1\n" {
		t.Errorf("the code has %q", got)
	}
}

// A computer was off for a month. Meanwhile the one that had the file was removed by a third one that has no such project.
func TestOffWhileTheOneThatHadItWasRemoved(t *testing.T) {
	o := newHome(t)
	s := newServer(t, o.hub, "dev_box")
	o.allow("*", "*")
	pro, air, mini := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air"), o.add(t, "dev_mini", "Mac-mini")
	mini.remove(t, "shop")
	pro.settled(t, "shop/.env", "KEY=s3cret-only\n")
	pro.welcome(t)
	if _, err := mini.KeepOf(t.Context(), "dev_pro"); err != nil {
		t.Fatal(err)
	}
	o.removes("dev_pro")
	air.welcome(t)
	air.says(t, "on again", "shop/.env was sent by MacBook-Pro, which you removed, so it was not used. To bring it: lunafold yes --code")
	if _, err := air.Recover(t.Context(), o.code[0]); err != nil {
		t.Fatal(err)
	}

	// A start on a server that did not take it yet ends with that reason: nothing else would end the wait.
	if err := s.Pass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	s.begun, s.ended = 1, 1
	const why = "They were sent by MacBook-Pro, which you removed. They come again when another computer that has them is on. Does none have them? On a computer, type: lunafold yes --code"
	if state, _ := s.Asked(spc, "shop"); state != AskedNone || s.Missing(spc, "shop") != why {
		t.Errorf("a start hears %q: %s", state, s.Missing(spc, "shop"))
	}
	if got := s.Unused(); got != "shop/.env was sent by MacBook-Pro, which you removed, so it was not used. It comes again from another computer that has it." {
		t.Errorf("status of the server: %q", got)
	}

	air.welcome(t)
	air.has(t, "with the code", "shop/.env", "KEY=s3cret-only\n")
	air.clock.Advance(time.Minute)
	air.welcome(t)
	s.ask(t)
	s.has(t, "sealed again by the one that has it", "shop/.env", "KEY=s3cret-only\n")
	if state, _ := s.Asked(spc, "shop"); state != AskedNothing || s.Unused() != "" {
		t.Errorf("then it hears %q, status %q", state, s.Unused())
	}
}

// A backup of last month is put back on the only computer, with Lunafold's own files. The later text is at the hub alone, sealed for the
// code: the older one never goes over it, and he reads how it comes.
func TestABackupIsPutBack(t *testing.T) {
	o := newHome(t)
	d := o.add(t, "dev_pro", "MacBook-Pro")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	var backup []func()
	for _, file := range []string{d.seenFile(), d.hereFile(), filepath.Join(d.space, "shop/.env")} {
		data, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		backup = append(backup, func() {
			if err := errors.Join(os.WriteFile(file, data, 0o600), os.Chtimes(file, st.ModTime(), st.ModTime())); err != nil {
				t.Fatal(err)
			}
		})
	}
	d.clock.Advance(time.Hour)
	d.edit(t, "shop/.env", "KEY=s3cret-two\n")
	d.ticks(t, 5)
	d.welcome(t)
	d.says(t, "before", "")
	if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-two\n" {
		t.Fatalf("the code has %q", got)
	}
	d.clock.Advance(time.Hour)
	for _, put := range backup {
		put()
	}
	d.restart()
	const line = "This computer sent another shop/.env before than the one here. To bring it: lunafold yes --code"
	d.welcome(t)
	d.says(t, "put back", line)
	d.edit(t, "shop/.env", "KEY=s3cret-one\nPORT=1\n")
	d.ticks(t, 5)
	d.welcome(t)
	d.says(t, "after an edit of the old text", line)
	if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-two\n" {
		t.Fatalf("%q went over the only copy of the later text", got)
	}
	if _, err := d.Recover(t.Context(), o.code[0]); err != nil {
		t.Fatal(err)
	}
	d.welcome(t)
	d.has(t, "his own", "shop/.env", "KEY=s3cret-one\nPORT=1\n")
	d.has(t, "the later one", "shop/.env.from-MacBook-Pro", "KEY=s3cret-two\n")
	if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-one\nPORT=1\n" {
		t.Errorf("with both on this disk his own goes up again: the code has %q", got)
	}
}

// Edited on two computers one after the other: each keeps its own, and the one with the older text says so.
func TestTwoTextsAreNamed(t *testing.T) {
	o := newHome(t)
	pro, air := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	pro.settled(t, "shop/.env", "KEY=s3cret-one\n")
	rounds(t, 1, pro, air)
	pro.clock.Advance(time.Hour)
	pro.edit(t, "shop/.env", "KEY=s3cret-a\n")
	pro.clock.Advance(time.Minute)
	air.edit(t, "shop/.env", "KEY=s3cret-b\n")
	pro.clock.Advance(time.Minute)
	rounds(t, 2, pro, air)
	pro.has(t, "its own", "shop/.env", "KEY=s3cret-a\n")
	air.has(t, "its own", "shop/.env", "KEY=s3cret-b\n")
	pro.says(t, "the older one", "shop/.env changed later on MacBook-Air than here. Each computer keeps its own values.")
	air.says(t, "the later one", "")
}

// A project is renamed on one computer, and the other one had a name of its own in the file: it says where that one is.
func TestARenamedProjectWithANameOfItsOwn(t *testing.T) {
	o := newHome(t)
	pro, air := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	pro.settled(t, "shop/.env", "KEY=s3cret-one\n")
	rounds(t, 1, pro, air)
	air.clock.Advance(time.Hour)
	air.edit(t, "shop/.env", "KEY=s3cret-one\nMINE=s3cret-mine\n")
	air.ticks(t, 5)
	o.moves(t, "shop", "store", pro, air)
	rounds(t, 2, pro, air)
	air.has(t, "the old folder", "shop/.env", "KEY=s3cret-one\nMINE=s3cret-mine\n")
	air.says(t, "after the move", "shop/.env stayed in its old folder when its project moved. More: lunafold values bring")
}

// A file in which no name has a value says nothing: it takes nothing from the copies that have values.
func TestAStubIsNoText(t *testing.T) {
	o := newHome(t)
	s := newServer(t, o.hub, "dev_box")
	o.allow("*", "*")
	d := o.add(t, "dev_pro", "MacBook-Pro")
	d.settled(t, "shop/.env", "KEY=s3cret-one\n")
	d.welcome(t)
	s.ask(t)
	for _, stub := range []string{"# KEY goes here\n", "KEY=\n"} {
		d.clock.Advance(time.Hour)
		d.edit(t, "shop/.env", stub)
		d.ticks(t, 5)
		d.welcome(t)
		s.ask(t)
		s.has(t, stub, "shop/.env", "KEY=s3cret-one\n")
		if got := o.recoverable(t, "shop", ".env"); got != "KEY=s3cret-one\n" {
			t.Errorf("%q: the code has %q", stub, got)
		}
	}
	d.edit(t, "shop/.env", "PORT=1\n")
	d.ticks(t, 5)
	d.welcome(t)
	s.ask(t)
	s.has(t, "with a value again", "shop/.env", "PORT=1\n")
}
