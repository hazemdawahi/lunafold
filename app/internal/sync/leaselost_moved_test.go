package sync

import (
	"cmp"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folders that move around a lost lease. What the lost run did is undone (state.md §8.2): a project it moved is back at
// its place, and the folder at the new one is another project. What a person moves once the run is over is an ordinary
// move, and the project goes along (§4.1).

// lose tells d that it lost the lease of a session in root, which another device had since, and waits until d knows.
func (d *device) lose(root string, lastAck, until time.Time) {
	d.t.Helper()
	d.lost(root, lastAck, until)
	d.onEngine(func(context.Context, *engine) error { return nil })
}

// twoProjects are a Mac and a server with the projects team/foo and team/ui; who.txt in each names it.
func twoProjects(t *testing.T) (mac, server *device, h *hub, before map[string]int) {
	t.Helper()
	c := newCluster(t)
	mac, server = c.device("Mac", contract.DeviceLaptop), c.device("Server", contract.DeviceMachine)
	h = newHub(mac, server)
	for _, p := range []string{"team/foo", "team/ui"} {
		mac.repo(p)
		mac.write(p+"/who.txt", p)
	}
	mac.write("team/foo/only.txt", "team/foo")
	for _, p := range c.remoteFiles(mac) {
		mac.setMtime(p, time.Now().Add(-time.Hour))
	}
	mac.flush()
	server.apply()
	before = h.ids()
	h.reset()
	return mac, server, h, before
}

// remoteFiles are the files that d has, by their path.
func (c *cluster) remoteFiles(d *device) []string {
	return slices.DeleteFunc(d.tree(), func(p string) bool { _, ok := d.read(p); return !ok })
}

func TestSyncMovesAroundALostRun(t *testing.T) {
	type names = map[string]string
	both := names{"team/foo": "team/foo", "team/ui": "team/ui"}
	for _, tc := range []struct {
		name  string
		do    func(d *device)
		made  string   // the new project when the run did it
		moves []string // when a person did it: what is named, and where each project is then
		now   names
		out   bool // the run does it outside of the folder of a session in team/foo, too
	}{
		{"renamed", func(d *device) { d.mv("team/foo", "team/bar") }, "team/bar",
			[]string{"team/bar <- team/foo"}, names{"team/bar": "team/foo", "team/ui": "team/ui"}, false},
		{"moved out of the folder above", func(d *device) { d.mv("team/foo", "foo") }, "foo",
			[]string{"foo <- team/foo"}, names{"foo": "team/foo", "team/ui": "team/ui"}, false},
		{"moved aside and made again", func(d *device) {
			d.mv("team/foo", "team/old")
			d.repo("team/foo")
			d.write("team/foo/who.txt", "another one")
		}, "team/old", []string{"team/old <- team/foo"}, names{"team/foo": "", "team/old": "team/foo", "team/ui": "team/ui"}, false},
		{"deleted and made again", func(d *device) {
			d.remove("team/foo")
			d.repo("team/foo")
			d.write("team/foo/who.txt", "another one")
		}, "", nil, both, false},
		{"two swap names", func(d *device) {
			d.mv("team/foo", "t")
			d.mv("team/ui", "team/foo")
			d.mv("t", "team/ui")
		}, "", []string{"team/foo <- team/ui", "team/ui <- team/foo"}, names{"team/foo": "team/ui", "team/ui": "team/foo"}, true},
		{"one takes the place of a deleted one", func(d *device) {
			d.remove("team/foo")
			d.mv("team/ui", "team/foo")
		}, "", []string{"team/foo <- team/ui"}, names{"team/foo": "team/ui"}, true},
	} {
		for _, root := range []string{"", "team", "team/foo"} {
			for _, who := range []string{"the run", "the run, seen while it may still write", "a person"} {
				if tc.out && root == "team/foo" && who != "a person" {
					continue
				}
				t.Run(tc.name+" by "+who+", session in "+cmp.Or(root, "the space root"), func(t *testing.T) {
					t.Parallel()
					mac, server, h, before := twoProjects(t)
					online, lastAck := offline(mac), tick()
					switch who {
					case "the run":
						tc.do(mac)
						mac.lose(root, lastAck, tick())
					case "a person":
						mac.lose(root, lastAck, tick())
						tick()
						tc.do(mac)
					default:
						online()
						mac.lose(root, lastAck, time.Time{})
						tc.do(mac)
						n := len(mac.st.requests())
						for range 3 {
							mac.flush()
						}
						h.want(t, before, nil, both)
						if sent := mac.st.requests()[n:]; len(sent) > 0 {
							t.Errorf("while the agent may still write %d commits went up, the first is %+v", len(sent), sent[0])
						}
						mac.lose(root, lastAck, tick())
					}
					online()
					for range 2 {
						mac.flush()
						server.flush()
					}
					if who == "a person" {
						h.want(t, before, tc.moves, tc.now)
						return
					}
					now := maps.Clone(both)
					if tc.made != "" {
						now[tc.made] = ""
					}
					h.want(t, before, nil, now)
					for _, d := range []*device{mac, server} {
						d.mustRead("team/foo/who.txt", "team/foo")
						d.mustRead("team/foo/only.txt", "team/foo")
						d.mustRead("team/ui/who.txt", "team/ui")
						for p := range both {
							index, _ := d.read(p + "/.git/index")
							if want := mac.c.remoteContent(p + "/.git/index"); index != want {
								t.Errorf("%s: the index of %s is %q, the router has %q", d.name, p, index, want)
							}
						}
					}
				})
			}
		}
	}
}

// A move under the lease is no work of the lost run, also when the engine looked for the folder while it was still on
// the move, and could send nothing of it.
func TestSyncAMoveUnderTheLeaseIsNotUndone(t *testing.T) {
	mac, server, h, before := twoProjects(t)
	outside, looks := filepath.Join(t.TempDir(), "foo"), 0
	mac.onLook = func() { // no two looks agree, and the last one does not see it
		from, to := outside, mac.abs("team/bar")
		if looks++; (contract.MovedLooksMax-looks)%2 == 0 {
			from, to = to, from
		}
		_ = os.Rename(from, to)
	}
	mac.away(true)
	mac.mv("team/foo", "team/bar")
	mac.s.engine(testNS).notify([]string{"team/foo"}, false)
	mac.flush() // goes through: it has nothing to send
	mac.onLook = nil
	if looks != contract.MovedLooksMax {
		t.Fatalf("%d looks, want %d", looks, contract.MovedLooksMax)
	}
	mac.lose("", tick(), tick())
	if err := os.Rename(outside, mac.abs("team/bar")); err != nil {
		t.Fatal(err)
	}
	mac.away(false)
	mac.flush()
	server.flush()
	h.want(t, before, []string{"team/bar <- team/foo"}, map[string]string{"team/bar": "team/foo", "team/ui": "team/ui"})
	server.mustRead("team/bar/who.txt", "team/foo")
	mac.c.noEntry("team/foo")
}

// Nor is another folder that came to its place under the lease.
func TestSyncAFolderReplacedUnderTheLeaseIsNotUndone(t *testing.T) {
	mac, server, h, before := twoProjects(t)
	mac.away(true)
	mac.remove("team/foo")
	mac.repo("team/foo")
	mac.write("team/foo/who.txt", "another one")
	mac.touched("team/foo", "team/foo/only.txt")
	mac.lose("", tick(), tick())
	mac.away(false)
	mac.flush()
	server.flush()
	h.want(t, before, nil, map[string]string{"team/foo": "team/foo", "team/ui": "team/ui"})
	server.mustRead("team/foo/who.txt", "another one")
	if got := server.names("team/foo"); !slices.Equal(got, []string{".git", "README.md", "src", "who.txt"}) {
		t.Errorf("team/foo has %q on the server", got)
	}
}

// A person's move to the place of a project that the lost run took away or replaced is his: the project he moved goes
// along, and nothing of the one before it comes back in between its files.
func TestSyncAPersonMovesAProjectToWhereALostRunLeftNone(t *testing.T) {
	moves, now := []string{"team/foo <- team/ui"}, map[string]string{"team/foo": "team/ui"}
	for _, tc := range []struct {
		name  string
		run   func(d *device)
		moves []string
		now   map[string]string
	}{
		{"a file in it deleted", func(d *device) { d.remove("team/foo/only.txt") }, moves, now},
		{"deleted", func(d *device) { d.remove("team/foo") }, moves, now},
		{"replaced", func(d *device) {
			d.remove("team/foo")
			d.write("team/foo/who.txt", "another one")
		}, moves, now},
		{"renamed", func(d *device) { d.mv("team/foo", "team/bar") }, // it cannot come back, so its project goes along
			[]string{"team/bar <- team/foo", "team/foo <- team/ui"}, map[string]string{"team/foo": "team/ui", "team/bar": "team/foo"}},
	} {
		for _, root := range []string{"", "team", "team/foo"} {
			t.Run(tc.name+", session in "+cmp.Or(root, "the space root"), func(t *testing.T) {
				t.Parallel()
				mac, server, h, before := twoProjects(t)
				ui := mac.names("team/ui")
				online, lastAck := offline(mac), tick()
				tc.run(mac)
				mac.lose(root, lastAck, tick())
				tick()
				mac.remove("team/foo")
				mac.mv("team/ui", "team/foo")
				online()
				for range 2 {
					mac.flush()
					server.flush()
				}
				h.want(t, before, tc.moves, tc.now)
				for _, d := range []*device{mac, server} {
					d.mustRead("team/foo/who.txt", "team/ui")
					if got := d.names("team/foo"); !slices.Equal(got, ui) {
						t.Errorf("%s: team/foo has %q, want %q", d.name, got, ui)
					}
				}
			})
		}
	}
}

// What moves into the folder of a lost run from outside is no change in it: the project goes along, with the names of
// its files, however long the folder is left alone. What the run writes in it after that is the run's.
func TestSyncAMoveIntoTheFolderOfALostRun(t *testing.T) {
	for _, who := range []string{"the run", "a person"} {
		t.Run(who, func(t *testing.T) {
			mac, server, h, before := twoProjects(t)
			lastAck := tick()
			mac.lose("team/foo", lastAck, time.Time{})
			do := func() {
				mac.mv("team/ui", "team/foo/ui")
				mac.write("team/foo/ui/late.txt", who)
			}
			if who == "the run" {
				do()
				for range 3 {
					mac.flush()
				}
			}
			mac.lose("team/foo", lastAck, tick())
			if who != "the run" {
				tick()
				do()
			}
			for range 2 {
				mac.flush()
				server.flush()
			}
			h.want(t, before, []string{"team/foo/ui <- team/ui"}, map[string]string{"team/foo": "team/foo", "team/foo/ui": "team/ui"})
			server.mustRead("team/foo/ui/who.txt", "team/ui")
			if _, ok := server.read("team/foo/ui/late.txt"); ok != (who != "the run") {
				t.Errorf("late.txt is on the server: %v", ok)
			}
			if copies := strings.Count(strings.Join(mac.c.remotePaths("team/foo/ui"), "\n"), "(conflict"); copies > 1 {
				t.Errorf("%d conflict copies, want none but late.txt: %q", copies, mac.c.remotePaths("team/foo/ui"))
			}
		})
	}
}

// The lost run renames a repository, or puts another one in its place, and a person goes on with git there: that one is
// his as a whole, with nothing that undoes his commit. The first place keeps the project, and what the run deleted there
// is back.
func TestSyncAPersonGoesOnInARepositoryOfALostRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(d *device)
		his  string            // where the person commits
		logs map[string]string // the commits of each repository
		back string            // what git says of the files that are back there
	}{
		{"moved", func(d *device) {
			d.commitIn("foo", "agent")
			d.mv("foo", "bar")
		}, "bar", map[string]string{"foo": "server\nfirst", "bar": "person\nagent\nfirst"}, ""},
		{"another one in its place", func(d *device) {
			d.mv("foo", "bar")
			d.mkdir("foo")
			d.gitIn("foo", "init", "-q", "-b", "main")
			d.commitIn("foo", "agent")
		}, "foo", map[string]string{"foo": "person\nagent", "bar": "first"}, "?? README.md\n?? first.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCluster(t)
			mac, server := c.device("Mac", contract.DeviceLaptop), c.device("Server", contract.DeviceMachine)
			h := newHub(mac, server)
			mac.mkdir("foo")
			if out, err := mac.tryGit("foo", "init", "-q", "-b", "main"); err != nil {
				t.Skip("no git: " + out)
			}
			mac.write("foo/README.md", "read me")
			mac.commitIn("foo", "first")
			mac.flush()
			server.apply()
			before := h.ids()
			h.reset()
			online, lastAck := offline(mac), tick()
			tc.do(mac)
			mac.lose("", lastAck, tick())
			tick()
			mac.commitIn(tc.his, "person")
			if tc.his != "foo" {
				server.commitIn("foo", "server")
				server.flush()
			}
			online()
			for range 2 {
				mac.flush()
				server.flush()
			}
			h.want(t, before, nil, map[string]string{"foo": "foo", "bar": ""})
			for _, d := range []*device{mac, server} {
				for dir, log := range tc.logs {
					if got := d.gitIn(dir, "log", "--format=%s"); got != log {
						t.Errorf("%s: %s has the commits %q, want %q", d.name, dir, got, log)
					}
				}
				for _, dir := range []string{"foo", tc.his} {
					if st := d.gitIn(dir, "status", "--short"); st != tc.back {
						t.Errorf("%s: git status in %s says %q, want %q", d.name, dir, st, tc.back)
					}
				}
			}
		})
	}
}
