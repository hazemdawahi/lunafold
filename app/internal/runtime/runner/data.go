//go:build darwin || linux

package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/data/inuse"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datasync"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/engine"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
)

// bigFiles is this server's data layer; nil without the capability for it.
func (r *runner) bigFiles(caps []contract.Capability) node.BigFiles {
	if !slices.Contains(caps, contract.CapabilityData) {
		return nil
	}
	uid, gid := -1, -1
	if r.chown() {
		uid, gid = LunaUID, LunaGID
	}
	o := datasync.DeviceOptions{Role: contract.DeviceMachine, StateDir: r.stateDir(), Owner: r.fileOwner(), Use: inuse.Look(uid, gid),
		Serve: r.serveData, Working: r.working, Clock: r.clock, Logger: r.log}
	if os.Getenv(control.TestHooksEnv) == "1" {
		o = o.ForTests()
	}
	return datasync.NewDevice(o)
}

// serveData is this server's end of the data pipe, for the laptops with a key. It begins again when the socket breaks.
func (r *runner) serveData(ctx context.Context, self string, s contract.DataStore, transfer func(id string) (contract.DataTransfer, bool)) {
	log := r.log.With("component", "data")
	server := &datapipe.Server{Self: self, Store: s, Transfer: transfer, Clock: r.clock, Logger: log}
	for {
		l, err := datapipe.Listen(r.stateDir())
		if err == nil {
			err = server.Serve(ctx, l)
			l.Close()
		}
		if ctx.Err() != nil {
			return
		}
		log.Warn("no laptop can bring or take big files now; this server tries again", "code", string(contract.CodeOf(err)))
		t := r.clock.NewTimer(contract.DataRetryMs * time.Millisecond)
		select {
		case <-t.C():
		case <-ctx.Done():
		}
		t.Stop()
	}
}

// working are the folders in which a reply runs, a command waits or runs, or a program that an agent left (data-moves.md §3.4).
func (r *runner) working() []contract.DataProject {
	n := r.node()
	in := append(n.Engine.Working(), r.commands.folders()...)
	if len(r.left(n)) == 0 {
		return in
	}
	return append(in, r.projects.goOn(r.spaces(), projectenv.Databases(r.data), !r.chown())...)
}

// goOn are the working folders in the spaces of the programs that go on by themselves: a part of an agent is none, nor is one of
// own, which are Lunafold's databases.
func (p *projects) goOn(spaces []contract.LocalSpace, own map[int]string, mine bool) (in []contract.DataProject) {
	agents := map[string][]engine.AgentIn{}
	for _, sp := range spaces {
		agents[sp.SpaceID] = p.agentsIn(sp.SpaceID, "")
	}
	for pid, dir := range p.folders(mine) {
		if own[pid] != "" {
			continue
		}
		for _, sp := range spaces {
			if at, ok := below(sp.Path, dir); ok && !p.partOf(pid, agents[sp.SpaceID]) {
				in = append(in, contract.DataProject{SpaceID: sp.SpaceID, Root: at})
			}
		}
	}
	return in
}

// below is the path of dir from the folder root, whose links are followed, on.
func below(root, dir string) (string, bool) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(real, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	if rel == "." {
		return "", true
	}
	return filepath.ToSlash(rel), true
}

// folders has the working folder of each program of the agents' user. That user looks: this one is root, and still may not read
// them in a container. mine: this process is no root, and they are its own user's.
func (p *projects) folders(mine bool) map[int]string {
	in := map[int]string{}
	if mine {
		all, _ := os.ReadDir(p.proc)
		for _, e := range all {
			if pid, err := strconv.Atoi(e.Name()); err == nil && pid != os.Getpid() {
				if dir, err := os.Readlink(filepath.Join(p.proc, e.Name(), "cwd")); err == nil {
					in[pid] = dir
				}
			}
		}
		return in
	}
	out, _ := p.machine().Ask(p.ctx, machine.Command{Name: "programs", Dir: "/", // it fails for the programs of other users
		Args: []string{"find", p.proc, "-maxdepth", "2", "-path", p.proc + "/[0-9]*/cwd", "-printf", `%h %l\0`}})
	for _, line := range strings.Split(out, "\x00") {
		at, dir, ok := strings.Cut(line, " ")
		if pid, err := strconv.Atoi(filepath.Base(at)); ok && err == nil {
			in[pid] = dir
		}
	}
	return in
}
