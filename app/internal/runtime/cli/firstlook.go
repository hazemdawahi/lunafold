package cli

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/firstlook"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/sync"
)

// exitSignedOut is the answer of `first-look --signed-in` for an agent that is signed out, and of `first-look --hub` when the
// router does not take this computer's token any more: it was removed, or a recovery signed it out (auth.md §4.7). Also when
// the hub has another list of machines than this computer.
const exitSignedOut = 3

// exitNoToken is the answer of `first-look --hub` on a computer that holds no token for its hub or cannot read it, as over
// SSH, where a Mac's Keychain is locked. Nobody knows then whether the router would take it.
const exitNoToken = 4

// runFirstLook is `lunafold first-look`, which only setup calls (architecture.md §4.2). It writes nothing, and prints one
// JSON document or nothing.
func runFirstLook(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args, "cwd", "folder", "size", "max-bytes", "signed-in", "program", "projects", "room")
	if err != nil {
		return err
	}
	for _, name := range []string{"cwd", "folder", "size", "program", "projects", "room"} {
		if p, ok := f[name]; ok && !filepath.IsAbs(p) {
			return usageError{"--" + name + " needs an absolute path"}
		}
	}
	form := strings.Join(slices.Sorted(maps.Keys(f)), " ")
	switch {
	case len(pos) > 0:
	case form == "cwd", form == "cwd folder":
		return e.firstLook(ctx, f["cwd"], f["folder"])
	case form == "projects":
		if !filepath.IsAbs(e.Home) {
			return errNoHome
		}
		list, err := firstlook.Projects(ctx, e.lookOptions(f["projects"]))
		if err != nil {
			return err
		}
		return e.printJSON(list)
	case form == "max-bytes size":
		most, err := strconv.ParseInt(f["max-bytes"], 10, 64)
		if err != nil || most < 0 {
			return usageError{"--max-bytes needs a number"}
		}
		size, err := sync.Measure(ctx, f["size"], most)
		if err != nil {
			return err
		}
		return e.printJSON(size)
	case form == "room":
		return e.checkRoom(ctx, f["room"])
	case form == "hub":
		api, _, err := e.api(ctx)
		if errors.Is(err, errNoToken) {
			return exitStatus(exitNoToken)
		} else if err != nil {
			return err
		}
		var status json.RawMessage
		if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/status", Retry: true}, &status); err != nil {
			if refused, ok := errors.AsType[*contract.Error](err); ok && refused.Status == http.StatusUnauthorized {
				return exitStatus(exitSignedOut)
			}
			return err
		}
		// One whose hub has another list of machines joins again, as one that the hub does not know (trust.md §11.5).
		if d := signing.Open(e.paths().StateDir); d.Me() != "" {
			d.Hub = api
			if _ = d.Fresh(ctx); errors.Is(d.Problem(), signing.ErrTwoLists) {
				return exitStatus(exitSignedOut)
			}
		}
		e.printf("%s\n", status)
		return nil
	case form == "program signed-in":
		return e.agentSignedIn(ctx, f["signed-in"], f["program"])
	}
	return usageError{"expected --cwd, --projects, --room, --size with --max-bytes, or --hub"}
}

// checkRoom is what of the linked folder goes up, and whether it has room at the hub (state.md §2.6).
func (e *Env) checkRoom(ctx context.Context, folder string) error {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(cfg.Spaces, func(s contract.LocalSpace) bool { return filepath.Clean(s.Path) == filepath.Clean(folder) })
	if i < 0 {
		return usageError{"--room needs the linked folder"}
	}
	hub, err := api.Status(ctx)
	if err != nil {
		return err
	}
	space := cfg.Spaces[i]
	c, err := sync.CheckRoom(ctx, space, hub, func(ctx context.Context) (map[string]int64, error) {
		sizes := map[string]int64{}
		for cursor := ""; ; {
			var page contract.IndexPage
			path := "/v1/ns/" + url.PathEscape(space.SpaceID) + "/index?cursor=" + url.QueryEscape(cursor)
			if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: path, Retry: true}, &page); err != nil {
				return nil, err
			}
			for _, entry := range page.Entries {
				if entry.Kind != contract.EntryDir {
					sizes[entry.Path] = entry.Size
				}
			}
			if page.NextCursor == nil {
				return sizes, nil
			}
			cursor = *page.NextCursor
		}
	})
	if err != nil {
		return err
	}
	return e.printJSON(c)
}

// agentProfiles are the shipped agents and the person's own.
func (e *Env) agentProfiles() []contract.AgentProfile {
	ps, _ := profiles.Load(filepath.Join(e.paths().Root, "agents"), agentstate.DetectSecret)
	return ps
}

var errNoHome = errors.New("HOME is not an absolute path")

func (e *Env) lookOptions(folder string) firstlook.Options {
	return firstlook.Options{NoSessions: !e.sleeping().Awake(contract.FeatureAgentState), Folder: folder, Home: e.Home, Environ: e.Environ, Goos: runtime.GOOS, Profiles: e.agentProfiles(),
		Disk: func(folder string) bool { return len(daemon.SpaceRefusals([]contract.LocalSpace{{Path: folder}})) > 0 }}
}

func (e *Env) firstLook(ctx context.Context, cwd, folder string) error {
	if !filepath.IsAbs(e.Home) {
		return errNoHome
	}
	// In a process of its own, which goes on when this one ends: an agent that is stopped while it renews its sign-in can lose
	// it (agent-profiles.md §2.2). It ends by itself after agentProbeTimeoutMs.
	signedIn := func(p contract.AgentProfile, program string) (bool, error) {
		cmd := exec.Command(e.Executable, "first-look", "--signed-in", p.Kind, "--program", program)
		cmd.Env = e.Environ
		cmd.SysProcAttr = detached()
		err := cmd.Run()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == exitSignedOut {
			return false, nil
		}
		return err == nil, err
	}
	if e.backgroundOnly() {
		signedIn = nil // Lunafold starts no agent, so it asks none
	}
	o := e.lookOptions(folder)
	o.Cwd, o.SignedIn = cwd, signedIn
	l, err := firstlook.Look(ctx, o)
	if err != nil {
		return err
	}
	return e.printJSON(l)
}

// agentSignedIn asks one agent, and answers with its exit status alone: 0 is signed in.
func (e *Env) agentSignedIn(ctx context.Context, kind, program string) error {
	for _, p := range e.agentProfiles() {
		if p.Kind != kind {
			continue
		}
		st, err := profiles.SignedIn(ctx, p, []string{program}, e.Environ)
		if err == nil && !st.OK {
			return exitStatus(exitSignedOut)
		}
		return err
	}
	return usageError{"there is no agent " + strconv.Quote(kind)}
}
