package values

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

const shopWaits = "The values of shop/.env wait to go up."

// Somebody changes a value and shuts the computer. Until the hub has it, `lunafold status` names the file, and no longer.
func TestTheStatusNamesValuesThatHaveNotGoneYet(t *testing.T) {
	o := newHome(t)
	d, other := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	moved := 0
	d.w.Moved = func() { moved++ }
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.welcome(t)
	d.says(t, "after the first look", "")
	d.ticks(t, 1)

	d.edit(t, "shop/.env", "KEY=s3cret-2\n")
	d.says(t, "right after an edit", shopWaits)
	if moved = 0; len(d.w.Waits()) != 1 {
		t.Errorf("%v wait", d.w.Waits())
	}
	d.w.tick(t.Context()) // it is too young to go
	d.says(t, "while it is being written", shopWaits)
	if moved != 1 {
		t.Errorf("the icon heard of it %d times", moved)
	}
	d.ticks(t, 3)
	d.says(t, "after it went", "")
	if got := o.file("shop", ".env"); len(got.Copies) == 0 || moved != 2 {
		t.Errorf("the hub has %+v, and the icon heard %d times", got, moved)
	}

	// What comes from another computer is there already, and the same text again is no change.
	other.welcome(t)
	other.says(t, "the other one has it now", "")
	d.edit(t, "shop/.env", "KEY=s3cret-2\n")
	d.says(t, "saved again as it was", "")
	d.edit(t, "shop/.env.local", "KEY=s3cret-3\n")
	d.says(t, "a new file", "The values of shop/.env.local wait to go up.")
	d.clock.Advance(time.Second) // no file has two texts at one time
	d.edit(t, "shop/.env", "KEY=s3cret-4\n")
	d.says(t, "two", "The values of shop/.env and 1 more wait to go up.")
	d.ticks(t, 4)
	d.says(t, "after both went", "")
	other.welcome(t) // it keeps its own .env, and has the new file
	other.says(t, "the other one has both", "shop/.env changed later on MacBook-Pro than here. Each computer keeps its own values.")
}

// With no hub it waits, over a new start too, and goes once there is one.
func TestValuesWaitForTheHub(t *testing.T) {
	o := newHome(t)
	d := o.add(t, "dev_pro", "MacBook-Pro")
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.welcome(t)
	away := contract.NewError(contract.CodeUnavailable, "away")
	for _, call := range []string{"put shop/.env", "projects"} { // it breaks off late, or nothing answers
		d.hub.before = func(c string) error {
			if c == call {
				return away
			}
			return nil
		}
		d.edit(t, "shop/.env", "KEY=s3cret-"+call[:2]+"\n")
		d.ticks(t, 4)
		d.says(t, "the hub is away at "+call, shopWaits)
		d.restart()
		d.says(t, "after a new start", shopWaits)
		d.hub.before = nil
		d.welcome(t)
		d.ticks(t, 3)
		d.says(t, "the hub is back", "")
	}
}

// The hub answers, and takes no copy for one machine.
func TestACopyThatTheHubDidNotTakeWaits(t *testing.T) {
	h := newHub()
	s := newServer(t, h, "dev_box")
	h.allow("*", "*")
	d := newDesk(t, h, "dev_mac", s)
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.welcome(t)
	d.says(t, "after the first look", "")
	var ref contract.ValuesFileRef
	for _, f := range h.files {
		ref = f.ValuesFileRef
	}
	refuse, version := true, int64(1000)
	d.hub.hidden = map[copyOf]int64{}
	d.hub.before = func(c string) error {
		if refuse && c == "put shop/.env" {
			version++ // another one came first each time
			d.hub.hidden[copyOf{ref, "dev_box"}] = version
		}
		return nil
	}
	d.edit(t, "shop/.env", "KEY=s3cret-2\n")
	d.ticks(t, 3)
	d.says(t, "a copy was refused", shopWaits)
	refuse = false
	clear(d.hub.hidden)
	d.ticks(t, 8)
	d.says(t, "it went", "")
	s.ask(t)
	s.has(t, "the server", "shop/.env", "KEY=s3cret-2\n")
}

// What stays on this computer waits for nothing: the line about it says why it stays.
func TestValuesThatStayDoNotWait(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.synced = true
	d.write(t, "shop/.git/HEAD", "ref: refs/heads/main\n")
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.settled(t, "shop/.env.empty", "# nothing yet\n")
	d.settled(t, "shop/.env.from-MacBook-Air", "KEY=s3cret-old\n")
	d.settled(t, "shop/.env.left", "KEY=s3cret-left\n")
	d.settled(t, "shop/.lunafoldignore", ".env.left\n")
	d.settled(t, ".env", "KEY=s3cret-nobodys\n") // in the folder itself, which is a place of its own
	d.welcome(t)
	beside := "shop/.env.from-MacBook-Air has values that shop/.env does not have. Take over what you need, then delete it."
	d.says(t, "at rest", beside)
	d.ticks(t, 2)
	d.says(t, "still", beside)
	d.edit(t, "shop/.env.left", "KEY=s3cret-left-2\n")
	d.says(t, "a file that stays was edited", beside)
	d.edit(t, ".env", "KEY=s3cret-nobodys-2\n")
	d.says(t, "a file that goes was edited", beside+"\nThe values of .env wait to go up.")

	d.settled(t, "shop/.env", "KEY=\x00s3cret-2\n")
	d.ticks(t, 3)
	d.says(t, "a file that is no text", beside+"\nThe values of shop/.env stay on this computer, since the file is no plain text. Save it as text in UTF-8, then they go.")
	d.remove(t, "shop")
	d.ticks(t, 3)
	d.says(t, "the project is gone", "")
}

// Two projects, one inside the other, know the same file.
func TestAFileOfAProjectInsideAnotherWaitsOnce(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.projects = []contract.Project{listed("shop"), listed("shop/web")}
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.settled(t, "shop/web/.env", "KEY=s3cret-web\n")
	d.welcome(t)
	d.says(t, "after the first look", "")
	d.edit(t, "shop/web/.env", "KEY=s3cret-web-2\n")
	d.says(t, "after an edit", "The values of shop/web/.env wait to go up.")
	d.ticks(t, 4)
	d.says(t, "after it went", "")
}

// A project that stays on this computer has nothing that waits, and the line goes when it becomes one.
func TestValuesOfAPrivateProjectDoNotWait(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-1\n")
	d.welcome(t)
	d.edit(t, "shop/.env", "KEY=s3cret-2\n")
	d.says(t, "before", shopWaits)
	kept := &fakes.Kept{}
	d.w.Spaces = keptIn(d.space, kept)
	for _, is := range []contract.KeepState{contract.KeepStopping, contract.KeepKept} {
		kept.Set("shop", is)
		d.edit(t, "shop/.env.local", "KEY=s3cret-3\n")
		d.says(t, "once it is private", "")
		d.ticks(t, 3)
		d.says(t, "and later", "")
	}
	kept.Set("shop", contract.KeepNone)
	d.hub.before = func(c string) error {
		if strings.HasPrefix(c, "put ") {
			return contract.NewError(contract.CodeUnavailable, "away")
		}
		return nil
	}
	d.welcome(t)
	d.says(t, "shared again, and the hub is away", "The values of shop/.env and 1 more wait to go up.")
	d.hub.before = nil
	d.welcome(t)
	d.says(t, "after both went", "")
}

// The status asks from a goroutine of its own, while Run looks and the person writes.
func TestTheStatusAsksWhileValuesGo(t *testing.T) {
	d := newDesk(t, newHub(), "dev_mac")
	d.settled(t, "shop/.env", "KEY=s3cret-0\n")
	d.welcome(t)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			d.w.Lines()
			d.w.Waits()
		}
	}()
	for i := range 40 {
		name := filepath.Join(d.space, "shop", []string{".env", ".env.local"}[i%2])
		if err := os.WriteFile(name, []byte("KEY=s3cret-"+string(rune('a'+i%26))+"\n"), 0o600); err != nil {
			t.Error(err)
		}
		d.ticks(t, 1)
	}
	stop()
	<-done
	d.ticks(t, 4)
	d.says(t, "at rest", "")
}
