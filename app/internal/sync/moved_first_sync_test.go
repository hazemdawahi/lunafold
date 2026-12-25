package sync

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type loseRig struct {
	*retryRig
	h      *fullHub
	router *hub
	first  map[string]int
}

// newLoseRig: four projects and a folder of projects that the router has, then no room for first copies and room for edits.
func newLoseRig(t *testing.T) *loseRig {
	r, h := newFullRig(t, 40*gb, func(d *device) {})
	l := &loseRig{retryRig: r, h: h, router: newHub(r.d)}
	r.d.write("keep.txt", "the space is never empty")
	names := []string{"api", "web", "shop", "all/one"}
	for i, p := range names {
		r.d.project(p, gb/4, i+3)
	}
	r.e.notify(append([]string{"keep.txt", "all"}, names...), false)
	r.until("the projects", 100*time.Millisecond, 20*time.Second, func() bool {
		for _, p := range names {
			if !r.committed(p + "/.git/HEAD") {
				return false
			}
		}
		return r.allUp()
	})
	l.first = l.router.ids()
	l.router.reset()
	h.change(func() { h.budget = h.used + gb/4 })
	return l
}

func (l *loseRig) look(paths ...string) {
	l.t.Helper()
	l.e.notify(paths, false)
	l.advance(2*time.Minute, time.Second)
}

func (l *loseRig) state(when string) {
	l.t.Helper()
	st := l.d.s.Status()[0]
	l.t.Logf("%s: moves %q; error %v; waiting %+v; First %v Inside; router %v", when, l.router.moves, st.LastError, st.Waiting, l.e.meta.First, l.router.ids())
}

// edits: an edit of a project that the router has goes up while others wait for room.
func (l *loseRig) edits(when, p string) {
	l.t.Helper()
	l.pause()
	want := "edited " + when
	l.edit(p+"/a.txt", want)
	for range 120 {
		l.clk.Advance(time.Second)
		l.settle()
		if en, ok := l.c.entry(p + "/a.txt"); ok && en.Kind == contract.EntryFile && l.c.remoteContent(p+"/a.txt") == want {
			return
		}
	}
	l.t.Errorf("%s: the edit of %s did not go up in two minutes", when, p)
}

func (l *loseRig) room(now map[string]string) {
	l.t.Helper()
	l.h.change(func() { l.h.budget = 80 * gb })
	l.until("the rest", 10*time.Second, 30*time.Minute, l.allUp)
	l.d.rescan()
	l.t.Logf("all moves: %q", l.router.moves)
	l.router.want(l.t, l.first, l.router.moves, now)
}

func TestLoseF1ANewOneRenamedAndAnotherInItsPlace(t *testing.T) {
	l := newLoseRig(t)
	l.d.project("mono", gb, 0)
	l.d.mv("api", "mono/api")
	l.look("mono", "api")
	l.state("api in mono")
	l.edits("one", "shop")
	l.d.mv("mono", "mono2")
	l.d.mv("web", "mono")
	l.look("mono", "mono2", "web")
	l.state("web at mono")
	l.edits("two", "shop")
	l.state("after the edit")
	l.room(map[string]string{"mono2": "", "mono2/api": "api", "mono": "web", "shop": "shop", "all/one": "all/one"})
}

func TestLoseF1bABegunOneMovesAndTwoTakePlaces(t *testing.T) {
	l := newLoseRig(t)
	l.h.change(func() { l.h.budget = l.h.used + 10*gb })
	halfCopy(t, l.retryRig, l.h)
	l.d.write("begun/more.bin", text("more", gb))
	l.look("begun")
	l.h.change(func() { l.h.budget = l.h.used + gb/4 })
	l.advance(5*time.Minute, time.Second)
	l.state("begun is cut")
	l.edits("one", "shop")
	l.d.mv("begun", "begun2")
	l.d.mv("api", "begun")
	l.d.mv("web", "api")
	l.look("begun", "begun2", "api", "web")
	l.state("three moves")
	l.edits("two", "shop")
	l.room(map[string]string{"begun2": "", "begun": "api", "api": "web", "shop": "shop", "all/one": "all/one"})
}

func TestLoseF2TheNewOneIsRenamedAndAnotherTakesThePlaceInside(t *testing.T) {
	l := newLoseRig(t)
	l.d.project("mono", gb, 0)
	l.d.mv("api", "mono/api")
	l.look("mono", "api")
	l.state("api in mono")
	l.d.mv("mono", "mono2")
	l.look("mono", "mono2")
	l.state("mono2")
	l.edits("two", "mono2/api")
	l.d.mkdir("mono")
	l.d.mv("web", "mono/api")
	l.look("mono", "web")
	l.state("web at mono/api")
	l.edits("three", "shop")
	l.room(map[string]string{"mono2": "", "mono2/api": "api", "mono/api": "web", "shop": "shop", "all/one": "all/one"})
}

func TestLoseF3AFolderWithOneThatWaitsMovesIntoANewOne(t *testing.T) {
	l := newLoseRig(t)
	l.d.project("all/two", gb, 0)
	l.look("all/two")
	l.state("two waits")
	l.edits("one", "shop")
	l.d.project("mono", gb, 0)
	l.d.mv("all", "mono/all")
	l.look("mono", "all")
	l.state("all in mono")
	l.edits("two", "shop")
	l.edits("three", "mono/all/one")
	l.room(map[string]string{"mono": "", "mono/all/one": "all/one", "mono/all/two": "", "api": "api", "web": "web", "shop": "shop"})
}

// The same with a plain rename of the folder: is it older than this change?
func TestLoseF3bAFolderWithOneThatWaitsIsRenamed(t *testing.T) {
	l := newLoseRig(t)
	l.d.project("all/two", gb, 0)
	l.look("all/two")
	l.edits("one", "shop")
	l.d.mv("all", "every")
	l.look("every", "all")
	l.state("every")
	l.edits("two", "shop")
	l.room(map[string]string{"every/one": "all/one", "every/two": "", "api": "api", "web": "web", "shop": "shop"})
}

func TestLoseF4ARepositoryAroundIt(t *testing.T) {
	l := newLoseRig(t)
	l.d.project("all/mono", gb, 0)
	l.d.mv("api", "all/mono/api")
	l.look("all", "api")
	l.state("api in all/mono")
	l.edits("one", "all/mono/api")
	l.d.write("all/.git/HEAD", "ref: refs/heads/main\n")
	l.look("all/.git")
	l.state("git init all")
	l.edits("two", "all/mono/api")
	l.d.mv("all/mono/api", "api2")
	l.look("all/mono", "api2")
	l.state("api2")
	l.d.mv("web", "all/mono/api")
	l.look("all/mono", "web")
	l.state("web in its place")
	l.edits("three", "shop")
	l.room(map[string]string{"all": "", "all/one": "all/one", "all/mono": "", "all/mono/api": "web", "api2": "api", "shop": "shop"})
}

// Only a rename of the new project, and the computer starts again, or an hour passes.
func TestLoseF2bTheNewOneIsRenamedAndTheComputerStartsAgain(t *testing.T) {
	for _, how := range []string{"restart", "rescan", "another folder moves"} {
		t.Run(how, func(t *testing.T) {
			l := newLoseRig(t)
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "api")
			l.d.mv("mono", "mono2")
			l.look("mono", "mono2")
			l.state("mono2")
			l.edits("one", "shop")
			switch how {
			case "restart":
				l.d.restart()
				l.e = l.d.s.engine(testNS)
			case "rescan":
				l.advance(61*time.Minute, 10*time.Second)
			default:
				l.d.mv("web", "web2")
				l.look("web", "web2")
			}
			l.state("after it")
			l.edits("two", "shop")
			now := map[string]string{"mono2": "", "mono2/api": "api", "web": "web", "shop": "shop", "all/one": "all/one"}
			if how == "another folder moves" {
				delete(now, "web")
				now["web2"] = "web"
			}
			l.room(now)
		})
	}
}

// The hub got full in the middle of a first copy, whose folder is renamed then. Nothing else moves.
func TestLoseF5ACutOneIsRenamed(t *testing.T) {
	for _, how := range []string{"nothing", "restart", "rescan"} {
		t.Run(how, func(t *testing.T) {
			l := newLoseRig(t)
			l.h.change(func() { l.h.budget = l.h.used + 10*gb })
			halfCopy(t, l.retryRig, l.h)
			l.d.write("begun/more.bin", text("more", gb))
			l.look("begun")
			l.h.change(func() { l.h.budget = l.h.used + gb/4 })
			l.advance(5*time.Minute, time.Second)
			l.d.mv("begun", "begun2")
			l.look("begun", "begun2")
			l.state("begun2")
			l.edits("one", "shop")
			switch how {
			case "restart":
				l.d.restart()
				l.e = l.d.s.engine(testNS)
			case "rescan":
				l.advance(61*time.Minute, 10*time.Second)
			}
			l.state("after it")
			l.edits("two", "shop")
			l.room(map[string]string{"begun2": "", "api": "api", "web": "web", "shop": "shop", "all/one": "all/one"})
		})
	}
}

// Names that differ only in case, in a space that folds them.
func TestLoseF6CaseOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		steps func(l *loseRig)
		now   map[string]string
	}{
		"the new one": {func(l *loseRig) {
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "api")
			l.d.mv("mono", "Mono")
			l.look("mono", "Mono")
			l.edits("one", "Mono/api")
		}, map[string]string{"Mono": "", "Mono/api": "api", "web": "web"}},
		"the known one in it": {func(l *loseRig) {
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "api")
			l.d.mv("mono/api", "mono/API")
			l.look("mono")
			l.edits("one", "mono/API")
		}, map[string]string{"mono": "", "mono/API": "api", "web": "web"}},
		"another takes the place": {func(l *loseRig) {
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.d.mv("web", "API")
			l.look("mono", "api", "web", "API")
			l.edits("one", "mono/api")
			l.edits("two", "API")
		}, map[string]string{"mono": "", "mono/api": "api", "API": "web"}},
		"at the place of a new one": {func(l *loseRig) {
			l.d.project("mono", gb, 0)
			l.look("mono")
			l.d.remove("mono")
			l.d.mv("api", "MONO")
			l.d.mv("web", "api")
			l.look("mono", "api", "web", "MONO")
			l.edits("one", "MONO")
		}, map[string]string{"MONO": "api", "api": "web"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLoseRig(t)
			tc.steps(l)
			l.edits("last", "shop")
			l.d.restart()
			l.e = l.d.s.engine(testNS)
			l.edits("after a restart", "shop")
			l.state("before the room")
			tc.now["shop"], tc.now["all/one"] = "shop", "all/one"
			l.room(tc.now)
		})
	}
}

// The other computer sees the bare folder of the new project with the known one in it. It takes that one out and deletes the rest.
func TestLoseF7TheOtherComputerDeletesTheBareFolder(t *testing.T) {
	for _, how := range []string{"moves it out", "deletes all", "renames the folder"} {
		t.Run(how, func(t *testing.T) {
			l := newLoseRig(t)
			b := l.c.device("Beta", contract.DeviceLaptop, withClock(l.clk))
			l.router.listen(b)
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "api")
			b.apply()
			t.Logf("the other computer has %q", b.names("mono"))
			now := map[string]string{"mono": "", "web": "web", "shop": "shop", "all/one": "all/one"}
			switch how {
			case "moves it out":
				b.mv("mono/api", "api9")
				b.remove("mono")
				now["api9"] = "api"
			case "deletes all":
				b.remove("mono")
			default:
				b.mv("mono", "other")
				now["other/api"] = "api"
			}
			b.flush()
			l.d.apply()
			l.look("mono")
			for _, p := range []string{"mono/a.txt", "mono/src/b.txt", "mono/.git/HEAD"} {
				if !l.d.exists(p) {
					t.Errorf("%s is gone here", p)
				}
			}
			t.Logf("here is %q", l.d.names("mono"))
			l.edits("one", "shop")
			l.room(now)
			b.apply()
			for _, p := range []string{"mono/a.txt", "mono/src/b.txt", "mono/.git/HEAD"} {
				if !b.exists(p) {
					t.Errorf("%s is not on the other computer", p)
				}
			}
		})
	}
}

// The new project moves into another new one, and one that the router has takes its old place.
func TestLoseF8TheNewOneMovesIntoAnotherNewOne(t *testing.T) {
	for _, how := range []string{"restart", "rescan", "out again"} {
		t.Run(how, func(t *testing.T) {
			l := newLoseRig(t)
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "api")
			l.d.project("big", gb, 1)
			l.d.mv("mono", "big/mono")
			l.d.mv("web", "mono")
			l.look("mono", "big", "web")
			l.state("mono in big")
			l.edits("one", "shop")
			now := map[string]string{"big": "", "big/mono": "", "big/mono/api": "api", "mono": "web", "shop": "shop", "all/one": "all/one"}
			switch how {
			case "restart":
				l.d.restart()
				l.e = l.d.s.engine(testNS)
			case "rescan":
				l.advance(61*time.Minute, 10*time.Second)
			default:
				l.d.mv("big/mono", "mono3")
				l.look("big", "mono3")
				now = map[string]string{"big": "", "mono3": "", "mono3/api": "api", "mono": "web", "shop": "shop", "all/one": "all/one"}
			}
			l.state("after it")
			l.edits("two", "shop")
			l.room(now)
		})
	}
}

// As F8, but the known project is out of the new one again: the hub has only the bare folder of the new one, and nothing in
// it tells the move.
func TestLoseF9TheNewOneWithABareFolderMovesIntoAnotherNewOne(t *testing.T) {
	for _, how := range []string{"restart", "rescan", "out again", "with the folder around it"} {
		t.Run(how, func(t *testing.T) {
			l := newLoseRig(t)
			l.d.project("mono", gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "api")
			l.d.mv("mono/api", "api")
			l.look("mono", "api")
			l.d.project("big", gb, 1)
			l.d.mv("mono", "big/mono")
			l.d.mv("web", "mono")
			l.look("mono", "big", "web")
			l.state("mono in big")
			l.edits("one", "shop")
			now := map[string]string{"big": "", "big/mono": "", "api": "api", "mono": "web", "shop": "shop", "all/one": "all/one"}
			switch how {
			case "restart":
				l.d.restart()
				l.e = l.d.s.engine(testNS)
			case "rescan":
				l.advance(61*time.Minute, 10*time.Second)
			case "out again":
				l.d.mv("big/mono", "mono3")
				l.look("big", "mono3")
				delete(now, "big/mono")
				now["mono3"] = ""
			default:
				l.d.mv("big", "big2")
				l.look("big", "big2")
				delete(now, "big")
				delete(now, "big/mono")
				now["big2"], now["big2/mono"] = "", ""
			}
			l.state("after it")
			l.edits("two", "shop")
			l.room(now)
		})
	}
}

// A first copy waits at its new place, and a project that the router has moves into another folder at its old place. The
// name of the first move goes up later: it must not take the other project along.
func TestLoseF10AWaitingMoveTakesNobodyAlong(t *testing.T) {
	for _, what := range []string{"bare", "bare, a look between", "cut", "cut, a look between"} {
		t.Run(what, func(t *testing.T) {
			l := newLoseRig(t)
			at := "mono"
			if what[0] == 'b' {
				l.d.project("mono", gb, 0)
				l.d.mv("api", "mono/api")
				l.look("mono", "api")
				l.d.mv("mono/api", "api")
				l.look("mono", "api")
			} else {
				at = "begun"
				l.h.change(func() { l.h.budget = l.h.used + 10*gb })
				halfCopy(t, l.retryRig, l.h)
				l.d.write("begun/more.bin", text("more", gb))
				l.look("begun")
				l.h.change(func() { l.h.budget = l.h.used + gb/4 })
				l.advance(5*time.Minute, time.Second)
			}
			l.d.mv(at, "x")
			if len(what) > 6 {
				l.look(at, "x")
			}
			l.d.mkdir(at)
			l.d.mv("web", at+"/web")
			l.look(at, "x", "web")
			l.state("web in the old place")
			l.edits("one", "shop")
			l.room(map[string]string{"x": "", "api": "api", at + "/web": "web", "shop": "shop", "all/one": "all/one"})
		})
	}
}

// The known project leaves the new one that waits, and another new one that waits takes its place in there. Both wait, the
// known one does not: it is told at once, before anything else can count as the folder that was there.
func TestLoseF11AnotherNewOneTakesThePlaceInside(t *testing.T) {
	for _, what := range []string{"nothing of it told", "its bare folder told", "they swap", "they swap, its bare folder told"} {
		t.Run(what, func(t *testing.T) {
			l := newLoseRig(t)
			l.d.project("mono", gb, 0)
			l.d.project("big", 2*gb, 0)
			l.d.mv("api", "mono/api")
			l.look("mono", "big", "api")
			if strings.HasSuffix(what, "told") && !strings.HasPrefix(what, "nothing") {
				l.d.mv("web", "big/web")
				l.look("big", "web")
				l.d.mv("big/web", "web")
				l.look("big", "web")
			}
			l.state("api in mono, big waits too")
			to := "api2"
			l.d.mv("mono/api", to)
			l.d.mv("big", "mono/api")
			if strings.HasPrefix(what, "they swap") {
				l.d.mv(to, "big")
				to = "big"
			}
			l.look("mono", "big", "api2")
			l.state("big at mono/api")
			l.edits("one", to)
			l.edits("two", "shop")
			l.room(map[string]string{to: "api", "mono": "", "mono/api": "", "web": "web", "shop": "shop", "all/one": "all/one"})
		})
	}
}
