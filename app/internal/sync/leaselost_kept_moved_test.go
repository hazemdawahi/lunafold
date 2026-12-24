package sync

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What a run did to a project after its lease was lost is an ordinary move when the session stayed here (state.md §4.1,
// §8.2, D-450): the project goes along, also when several rounds found it at its new place while the loss still waited,
// or after a restart of the program.
func TestSyncAKeptRunTakesItsProjectsAlong(t *testing.T) {
	type names = map[string]string
	for _, tc := range []struct {
		name  string
		do    func(d *device)
		moves []string
		now   names
	}{
		{"renamed", func(d *device) { d.mv("team/foo", "team/bar") }, []string{"team/bar <- team/foo"}, names{"team/bar": "team/foo", "team/ui": "team/ui"}},
		{"moved aside and made again", func(d *device) {
			d.mv("team/foo", "team/old")
			d.repo("team/foo")
			d.write("team/foo/who.txt", "another one")
		}, []string{"team/old <- team/foo"}, names{"team/foo": "", "team/old": "team/foo", "team/ui": "team/ui"}},
		{"two swap names", func(d *device) {
			d.mv("team/foo", "team/t")
			d.mv("team/ui", "team/foo")
			d.mv("team/t", "team/ui")
		}, []string{"team/foo <- team/ui", "team/ui <- team/foo"}, names{"team/foo": "team/ui", "team/ui": "team/foo"}},
	} {
		for _, root := range []string{"", "team"} {
			for _, when := range []string{"at once", "after some rounds", "after a restart"} {
				t.Run(tc.name+", session in "+cmp.Or(root, "the space root")+", known "+when, func(t *testing.T) {
					t.Parallel()
					mac, server, h, before := twoProjects(t)
					l := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: root, LastAck: tick()}
					mac.s.OnLeaseLost(l)
					tc.do(mac)
					l.Until = tick()
					mac.s.OnLeaseLost(l)
					mac.onEngine(func(context.Context, *engine) error { return nil })
					if when != "at once" {
						for range 3 {
							mac.flush()
						}
						h.want(t, before, nil, names{"team/foo": "team/foo", "team/ui": "team/ui"})
					}
					if when == "after a restart" {
						mac.restart()
						mac.flush()
					}
					mac.s.SettleLoss("s1", 4, true)
					for range 2 {
						mac.flush()
						server.flush()
					}
					h.want(t, before, tc.moves, tc.now)
					for p, was := range tc.now {
						want := cmp.Or(was, "another one")
						mac.mustRead(p+"/who.txt", want)
						server.mustRead(p+"/who.txt", want)
						if a, b := mac.names(p), server.names(p); !slices.Equal(a, b) {
							t.Errorf("%s has %q on the Mac and %q on the server", p, a, b)
						}
					}
					if p := mac.c.remotePaths("team"); strings.Contains(strings.Join(p, "\n"), "(conflict from") || len(mac.report().Warnings) != 0 {
						t.Errorf("remote %v, warnings %+v; want no conflict copy", p, mac.report().Warnings)
					}
				})
			}
		}
	}
}

// A commit that such a run made is an ordinary one: once the session is known to have stayed here it is on the branch on
// both machines, with no branch beside it and nothing changed.
func TestSyncAKeptRunKeepsItsCommits(t *testing.T) {
	c := newCluster(t)
	mac, server := c.device("Mac", contract.DeviceLaptop), c.device("Server", contract.DeviceMachine)
	mac.mkdir("foo")
	if out, err := mac.tryGit("foo", "init", "-q", "-b", "main"); err != nil {
		t.Skip("no git: " + out)
	}
	mac.write("foo/README.md", "read me")
	mac.commitIn("foo", "first")
	mac.flush()
	server.apply()
	l := contract.LostLease{SessionID: "s1", Epoch: 4, SpaceID: testNS, Cwd: "foo", LastAck: tick()}
	mac.s.OnLeaseLost(l)
	mac.commitIn("foo", "agent")
	l.Until = tick()
	mac.s.OnLeaseLost(l)
	for range 2 {
		mac.flush()
		server.flush()
	}
	if got := server.gitIn("foo", "log", "--format=%s"); got != "first" {
		t.Fatalf("the server has the commits %q before it was known who had the session", got)
	}
	mac.s.SettleLoss("s1", 4, true)
	for range 2 {
		mac.flush()
		server.flush()
	}
	for _, d := range []*device{mac, server} {
		for _, tc := range [][2]string{{"log --format=%s", "agent\nfirst"}, {"branch --format=%(refname:short)", "main"}, {"status --short", ""}} {
			if got := d.gitIn("foo", strings.Fields(tc[0])...); got != tc[1] {
				t.Errorf("%s: git %s says %q, want %q", d.name, tc[0], got, tc[1])
			}
		}
	}
	if w := mac.report().Warnings; len(w) != 0 {
		t.Errorf("warnings %+v", w)
	}
}
