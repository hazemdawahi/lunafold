//go:build darwin || linux

package runner

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
)

// The projects in which a program goes on that an agent left. What belongs to an agent does not count, nor do the databases that
// Lunafold started, nor what works outside the workspace.
func TestWhereProgramsGoOn(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proc, space, link := filepath.Join(dir, "proc"), filepath.Join(dir, "work"), filepath.Join(dir, "link")
	writeTestFile(t, filepath.Join(proc, "uptime"), "5000.00 1.00\n")
	writeTestFile(t, filepath.Join(space, ".hidden", "a"), "")
	if err := os.Symlink(space, link); err != nil {
		t.Fatal(err)
	}
	for pid, p := range map[int]struct {
		parent int
		cwd    string
		age    time.Duration
	}{
		40: {1, space + "/shop", time.Hour},           // the agent
		41: {40, space + "/shop", 59 * time.Minute},   // a part of it
		42: {40, space + "/shop/my run", time.Minute}, // what it left
		43: {1, space, time.Minute},
		44: {1, space + "/.hidden", time.Minute},
		45: {1, space + "-2", time.Minute},
		46: {1, space + "/db", time.Minute},
	} {
		at := filepath.Join(proc, strconv.Itoa(pid))
		writeTestFile(t, filepath.Join(at, "stat"), fmt.Sprintf("%d (x) S %d 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 %d 0 0\n", pid, p.parent, int64((5000*time.Second-p.age)/programTick)))
		if err := os.Symlink(p.cwd, filepath.Join(at, "cwd")); err != nil {
			t.Fatal(err)
		}
	}
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	p := &projects{proc: proc, clock: clock, ctx: t.Context(),
		agentsIn: func(string, string) []engine.AgentIn {
			return []engine.AgentIn{{SessionID: "a", PID: 40, Told: clock.Now().Add(-30 * time.Minute).UnixMilli()}}
		},
		machine: func() projectenv.Machine { // the agents' user looks: `find` of a server's image
			return projectenv.Machine{Run: func(_ context.Context, c machine.Command) error {
				if c.Args[0] != "find" || c.Args[1] != proc || c.Args[len(c.Args)-1] != `%h %l\0` {
					t.Errorf("it runs %q", c.Args)
				}
				for pid := 40; pid < 47; pid++ {
					at := filepath.Join(proc, strconv.Itoa(pid))
					cwd, _ := os.Readlink(filepath.Join(at, "cwd"))
					fmt.Fprintf(c.Stdout, "%s %s\x00", at, cwd)
				}
				return os.ErrPermission // it could not read those of other users
			}}
		}}
	want := []contract.DataProject{{SpaceID: "spc_1", Root: ""}, {SpaceID: "spc_1", Root: ".hidden"}, {SpaceID: "spc_1", Root: "shop/my run"}}
	for _, mine := range []bool{true, false} {
		got := p.goOn([]contract.LocalSpace{{SpaceID: "spc_1", Path: link}}, map[int]string{46: "postgres"}, mine)
		slices.SortFunc(got, func(a, b contract.DataProject) int { return strings.Compare(a.Root, b.Root) })
		if !slices.Equal(got, want) {
			t.Errorf("mine %v: %q", mine, got)
		}
	}
}

// The socket of the data pipe comes back when it could not be opened, with one line in the log and no path in it.
func TestTheDataSocketComesBack(t *testing.T) {
	data, err := os.MkdirTemp("", "lfr") // a socket's path must be short
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(data)
	var logs lockedBuffer
	clock := fakes.NewClock(time.Unix(1_800_000_000, 0))
	r := &runner{data: data, clock: clock, log: slog.New(slog.NewTextHandler(&logs, nil))}
	socket := filepath.Join(r.stateDir(), "data.sock")
	writeTestFile(t, filepath.Join(socket, "in the way"), "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		r.serveData(ctx, "dev_1", nil, func(string) (contract.DataTransfer, bool) { return contract.DataTransfer{}, false })
	}()
	eventually(t, "the log says so", func() bool { return strings.Contains(logs.String(), "level=WARN") })
	if strings.Contains(logs.String(), data) {
		t.Errorf("it logs a path: %s", logs.String())
	}
	if err := os.RemoveAll(socket); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the socket", func() bool {
		clock.Advance(time.Minute)
		c, err := net.Dial("unix", socket)
		if err == nil {
			c.Close()
		}
		return err == nil
	})
	cancel()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("it does not end")
	}
}

// A server that is not root, with the real file sync: it says a big file, serves the pipe, and both go on in the workspace's new
// folder after a move. A router without big files gets nothing of it, and no file is made.
func TestARunnerWithBigFiles(t *testing.T) {
	t.Setenv(control.TestHooksEnv, "1")
	t.Setenv(datasync.TestQuietEnv, "20")
	for _, keeps := range []bool{true, false} {
		t.Run(fmt.Sprint(keeps), func(t *testing.T) {
			data, err := os.MkdirTemp("", "lfr")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(data) })
			m := newDataRig(t, data, keeps)
			if !slices.Contains(m.g.router.Hellos()[0].Capabilities, contract.CapabilityData) {
				t.Skip("big files are not switched on here")
			}
			state := filepath.Join(data, "state")
			said := func(path string) bool {
				return slices.ContainsFunc(m.g.router.Received(), func(msg contract.Message) bool {
					s, ok := msg.(*contract.DataSayMsg)
					return ok && slices.ContainsFunc(s.Changes, func(c contract.DataChange) bool { return c.Path == path && c.Op == contract.DataPut })
				})
			}
			dial := func() bool {
				c, err := net.Dial("unix", filepath.Join(state, "data.sock"))
				if err == nil {
					c.Close()
				}
				return err == nil
			}
			big := func(dir, name string) {
				p, then := filepath.Join(dir, "data", name), time.Now().Add(-time.Hour)
				writeTestFile(t, filepath.Join(dir, ".gitignore"), "data/\n")
				writeTestFile(t, p, string(bytes.Repeat([]byte(name), 1000)))
				if err := os.Chtimes(p, then, then); err != nil {
					t.Fatal(err)
				}
			}
			if !keeps {
				big(m.oldDir, "a.bin")
				time.Sleep(200 * time.Millisecond)
				for _, name := range []string{"data.db", "data.sock", "data"} {
					if _, err := os.Lstat(filepath.Join(state, name)); !os.IsNotExist(err) {
						t.Errorf("%s is there: %v", name, err)
					}
				}
				return
			}
			eventually(t, "the socket", dial)
			m.move()
			m.released(20 * time.Second)
			m.moved()
			eventually(t, "the socket after the move", dial)
			big(m.newDir, "b.bin")
			for end := time.Now().Add(time.Minute); !said("data/b.bin"); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("the router never heard of it")
				}
			}
		})
	}
}

// newDataRig is newMoveRig with its data in a folder with a short name, and a router that keeps big files or not.
func newDataRig(t *testing.T, data string, keeps bool) *moveRig {
	return newMoveRigWith(t, nil, func(g *rig) {
		g.data, g.opts.Env.Data = data, data
		answers := func(msg contract.Message) (any, error) {
			var said contract.DataSaid
			for _, c := range msg.(*contract.DataSayMsg).Changes {
				set := contract.DataSet{SpaceID: c.SpaceID, Path: c.Path, Kind: c.Kind, Version: c.Base + 1, ManifestID: c.ManifestID, Origin: "dev_01test", Home: "dev_01test", ChangedAt: 1, GoneIn: 1}
				if c.Size != nil {
					set.Size, set.Files = *c.Size, *c.Files
				}
				said.Answers = append(said.Answers, contract.DataAnswer{Set: &set})
			}
			return said, nil
		}
		g.router.On(contract.DataMsgSay, answers)
		g.router.On(contract.DataMsgHold, func(contract.Message) (any, error) { return contract.DataHoldResult{}, nil })
	}, func(w *contract.DeviceWelcomeMsg) { w.Data = keeps })
}
