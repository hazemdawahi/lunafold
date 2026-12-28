package values

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

func keptIn(folder string, kept *fakes.Kept) func() []contract.LocalSpace {
	return func() []contract.LocalSpace {
		return []contract.LocalSpace{{SpaceID: spc, Path: folder, Name: "dev", Kept: kept}}
	}
}

// Of a project that is kept on this computer no edit goes out and no delete, in any state, and its values stay out of chats.
func TestNothingOfAKeptProjectGoes(t *testing.T) {
	h := newHub()
	d := newDesk(t, h, "dev_mac", newServer(t, h, "dev_box"))
	h.allow("*", "*")
	kept := &fakes.Kept{}
	d.w.Spaces = keptIn(d.space, kept)
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.ticks(t, 4)
	d.welcome(t)
	d.asked(t, "before the click", "projects", "values", "devices", "put shop/.env")

	kept.Set("shop", contract.KeepStopping)
	d.edit(t, "shop/.env", "KEY=s3cret-two\n")
	d.edit(t, "shop/.env.local", "API_KEY=s3cret-new\n")
	d.ticks(t, tenMinutes)
	d.welcome(t)
	kept.Set("shop", contract.KeepKept)
	d.remove(t, "shop/.env")
	d.ticks(t, tenMinutes)
	d.welcome(t)
	for _, c := range d.hub.calls {
		if strings.Contains(c, "shop") {
			t.Errorf("the hub was asked %q", c)
		}
	}
	if !slices.Contains(d.secrets, "s3cret-new") {
		t.Errorf("its values are kept out of chats no more: %q", d.secrets)
	}
	if _, err := d.Send(t.Context(), d.w.Spaces()[0], "shop"); err == nil || !strings.Contains(err.Error(), statustext.StaysHere) {
		t.Errorf("the owner sends it himself: %v", err)
	}
	if len(h.puts) != 1 {
		t.Errorf("%d files reached the hub", len(h.puts))
	}
	d.hub.calls = nil
	kept.Set("shop", contract.KeepNone)
	d.welcome(t)
	d.ticks(t, 4)
	if !slices.Contains(d.hub.calls, "put shop/.env.local") {
		t.Errorf("it syncs again, and the hub was asked %q", d.hub.calls)
	}
}

// Another computer that has not heard of the click sends on: nothing of it comes into a kept project of a computer, and nobody
// hears which names stand there now. A project of which the hub has something is not forgotten there when its folder is away.
func TestNoValueComesToAKeptProjectOfAComputer(t *testing.T) {
	o := newHome(t)
	air := o.add(t, "dev_air", "MacBook-Air")
	pro := o.add(t, "dev_pro", "MacBook-Pro")
	air.settled(t, "shop/.env", "A=s3cret-1\n")
	air.welcome(t)
	pro.welcome(t)
	pro.has(t, "before the click", "shop/.env", "A=s3cret-1\n")

	kept := &fakes.Kept{}
	kept.Set("shop", contract.KeepKept)
	air.w.Spaces = keptIn(air.space, kept)
	air.edit(t, "shop/.env", "A=s3cret-1\nPRIVATE=s3cret-2\n")
	pro.edit(t, "shop/.env", "A=s3cret-3\nB=s3cret-4\n")
	pro.ticks(t, 4)
	if f := o.file("shop", ".env"); f.By != "dev_pro" || !slices.Contains(f.Names, "B") {
		t.Fatalf("the other computer did not send its edit: %+v", f)
	}
	air.hub.calls = nil
	air.welcome(t)
	air.ticks(t, 4)
	air.has(t, "after the click", "shop/.env", "A=s3cret-1\nPRIVATE=s3cret-2\n")
	if slices.Contains(air.hub.calls, "have") || slices.Contains(air.hub.calls, "copy") || slices.Contains(o.file("shop", ".env").Names, "PRIVATE") {
		t.Errorf("the hub was asked %q and knows of %q", air.hub.calls, o.file("shop", ".env").Names)
	}

	kept.Set("shop", contract.KeepNone)
	air.welcome(t)
	air.ticks(t, 4)
	pro.welcome(t)
	kept.Set("shop", contract.KeepKept)
	if f := o.file("shop", ".env"); !slices.Contains(f.Names, "PRIVATE") {
		t.Fatalf("it synced again, and the hub knows of %q", f.Names)
	}
	air.edit(t, "shop/.env", "A=s3cret-5\n")
	kept.Set("shop", contract.KeepNone)
	air.ticks(t, 4)
	if f := o.file("shop", ".env"); f.By != "dev_air" {
		t.Fatalf("the last one that sent it is %s", f.By)
	}
	kept.Set("shop", contract.KeepKept)
	air.projects = nil // the hub lists it no more, and here its folder has another name
	if err := os.Rename(filepath.Join(air.space, "shop"), filepath.Join(air.space, "mine")); err != nil {
		t.Fatal(err)
	}
	air.hub.calls = nil
	air.ticks(t, 4)
	air.welcome(t)
	air.clock.Advance(2 * contract.ValuesForgetAfterMs * time.Millisecond)
	air.welcome(t)
	air.ticks(t, 4)
	if slices.ContainsFunc(air.hub.calls, func(c string) bool { return strings.HasPrefix(c, "forget") }) || len(o.file("shop", ".env").Names) == 0 {
		t.Errorf("the hub was asked %q", air.hub.calls)
	}
}

// A folder that is kept in a project that syncs: the project's own files go on, and nothing of that folder does, whatever
// was said of its files before the click.
func TestAKeptFolderInAProjectThatSyncs(t *testing.T) {
	o := newHome(t)
	d := o.add(t, "dev_air", "MacBook-Air")
	o.add(t, "dev_pro", "MacBook-Pro")
	kept := &fakes.Kept{}
	d.w.Spaces = keptIn(d.space, kept)
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.edit(t, "shop/in/.env", "KEY=s3cret-two\n")
	d.edit(t, "shop/in/.env.local", "KEY="+strings.Repeat("x", contract.ValueFileMaxBytes)+"\n")
	d.ticks(t, 4)
	d.welcome(t)
	for _, want := range []string{"put shop/.env", "put shop/in/.env", "put shop/in/.env.local"} { // the last one is too large, and that is said
		if !slices.Contains(d.hub.calls, want) {
			t.Fatalf("before the click the hub was asked %q", d.hub.calls)
		}
	}

	d.hub.calls = nil
	kept.Set("shop/in", contract.KeepKept)
	d.remove(t, "shop/in/.env")
	d.edit(t, "shop/in/.env.local", "KEY=s3cret-three\n")
	d.edit(t, "shop/in/.env.new", "KEY=s3cret-four\n")
	d.edit(t, "shop/.env", "KEY=s3cret-five\n")
	d.ticks(t, tenMinutes)
	d.welcome(t)
	if slices.ContainsFunc(d.hub.calls, func(c string) bool { return strings.Contains(c, "/in/") }) || !slices.Contains(d.hub.calls, "put shop/.env") {
		t.Errorf("after the click the hub was asked %q", d.hub.calls)
	}
}

// On a server the values that came stay in the file, also when the owner takes his yes back, and none comes.
func TestAKeptProjectKeepsItsValues(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	takeBack := h.allow("shop", "dev_box")
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-1\n")
	s.ask(t)
	s.has(t, "before the click", "shop/.env", "A=s3cret-1\n")
	kept := &fakes.Kept{}
	kept.Set("shop", contract.KeepKept)
	s.d.Spaces = keptIn(s.space, kept)
	h.seal(t, "dev_box", fileRef("shop", ".env"), "A=s3cret-2\n")
	s.ask(t)
	s.has(t, "a new value", "shop/.env", "A=s3cret-1\n")
	takeBack()
	s.ask(t)
	s.has(t, "the yes is gone", "shop/.env", "A=s3cret-1\n")
}

// Quiet waits for the look that began before the click.
func TestQuietWaitsForTheLook(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.edit(t, "shop/.env", "KEY=s3cret-one\n")
	d.ticks(t, 4)
	in, out, once := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	projects := d.w.Projects
	d.w.Projects = func(ctx context.Context) ([]contract.Project, error) {
		select {
		case once <- struct{}{}:
			close(in)
			<-out
		default:
		}
		return projects(ctx)
	}
	looked := make(chan struct{})
	go func() { defer close(looked); d.welcome(t) }()
	<-in
	short, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := d.w.Quiet(short); err == nil {
		t.Error("it did not wait")
	}
	close(out)
	if err := d.w.Quiet(t.Context()); err != nil {
		t.Error(err)
	}
	<-looked
}
