package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/firstlook"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/joining"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/sync"
)

// exitSignedOut is the answer of `first-look --signed-in` for an agent that is signed out, and of `first-look --hub` when the
// router does not take this computer's token any more: it was removed, or a recovery signed it out (auth.md §4.7). Also when
// the hub has another list of machines than this computer.
const exitSignedOut = 3

// exitNoToken is the answer of `first-look --hub` where the token cannot be read, or a new one cannot be kept: over SSH a Mac's
// Keychain is locked. It is no lost token, so nothing is made anew.
const exitNoToken = 4

// exitCopy is the answer of `first-look --hub` on a copy of another computer that goes on beside this one (trust.md §1).
const exitCopy = 5

// exitHubGone is the answer of `first-look --hub` when nobody has been at the hub's address for hubGoneAfterMs.
const exitHubGone = 6

// runFirstLook is `lunafold first-look`, which only setup calls (architecture.md §4.2). It prints one JSON document or
// nothing, and writes nothing but a new token in the place of a lost one.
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
		return e.lookAtHub(ctx)
	case form == "program signed-in":
		return e.agentSignedIn(ctx, f["signed-in"], f["program"])
	}
	return usageError{"expected --cwd, --projects, --room, --size with --max-bytes, or --hub"}
}

// lookAtHub is `first-look --hub`: what the hub says of this computer, or in the exit status what a person has to do. A lost
// token is no word to him: this computer signs for a new one, as the background program does (trust.md §10.2).
func (e *Env) lookAtHub(ctx context.Context) error {
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	api, d := e.hubAt(cfg), signing.Open(e.paths().StateDir)
	d.Hub = api
	unread := func(err error) error {
		fmt.Fprintf(e.Stderr, "lunafold: %s\n", err)
		return exitStatus(exitNoToken)
	}
	_, err = e.Secrets.Get(ctx, contract.KeychainDeviceToken)
	lost := errors.Is(err, contract.ErrSecretNotFound)
	if err != nil && !lost {
		return unread(err)
	}
	of := d.CopyOf()
	copied := func() error {
		if err := e.printJSON(map[string]string{"copyOf": of.Name}); err != nil {
			return err
		}
		return exitStatus(exitCopy)
	}
	if of.ID != "" && (lost || d.Me() == "") { // without a key the join of this copy was cut
		return copied()
	}
	refused := func(err error) bool {
		no, ok := errors.AsType[*contract.Error](err)
		return ok && no.Status == http.StatusUnauthorized
	}
	var status json.RawMessage
	ask := func() error {
		_, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/status", Retry: true}, &status)
		return err
	}
	if !lost {
		err = ask()
	}
	if (lost || refused(err)) && of.ID == "" { // the two copies would take the token from each other
		if d.Me() == "" {
			return exitStatus(exitSignedOut)
		}
		var kept error
		err = signing.Renew(ctx, api, d, joining.HostOf(cfg.RouterURL), e.Now().UnixMilli(), func(ctx context.Context, token string) error {
			kept = e.Secrets.Set(ctx, contract.KeychainDeviceToken, token)
			return kept
		})
		if kept != nil {
			return unread(kept)
		}
		if err == nil {
			err = ask()
		}
	}
	if refused(err) {
		return exitStatus(exitSignedOut)
	} else if err != nil {
		if e.hubGone(ctx) {
			return exitStatus(exitHubGone)
		}
		return err
	}
	if of.ID != "" {
		var hub contract.DeploymentStatus
		if err := json.Unmarshal(status, &hub); err != nil {
			return err
		}
		// The other one may be gone, such as an old Mac that was given away: then this one simply is the machine.
		if slices.ContainsFunc(hub.Devices, func(m contract.Device) bool {
			return m.DeviceID == of.ID && (m.Presence == contract.PresenceOnline || m.Asleep)
		}) {
			return copied()
		}
	}
	// One that lost its key or its list, or whose hub has another list, joins again, as one that the hub does not know
	// (trust.md §10.1, §11.5). Without any list at the hub its first setup is not over.
	if d.Me() == "" {
		if lists, _, err := api.Lists(ctx, 0); err == nil && len(lists) > 0 { // an older hub has no lists
			return exitStatus(exitSignedOut)
		}
	} else if _ = d.Fresh(ctx); errors.Is(d.Problem(), signing.ErrTwoLists) {
		return exitStatus(exitSignedOut)
	}
	e.printf("%s\n", status)
	return nil
}

// hubGone asks the background program, which alone knows since when nobody is at the hub's address.
func (e *Env) hubGone(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, contract.SetupHttpTimeoutMs*time.Millisecond)
	defer cancel()
	st, err := e.client().Status(ctx)
	return err == nil && statustext.HubGone(st.Router.LastError)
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
	// Its numbers are its own count. Only a question for a blob shows that a bucket is still there, such as after the card is gone.
	ask := routerapi.Request{Method: http.MethodPost, Path: "/v1/blobs/missing", Body: contract.BlobsMissingRequest{SHA256s: []string{strings.Repeat("0", 64)}}, Retry: true}
	if _, err := api.Do(ctx, ask, nil); err != nil {
		return err
	}
	space := cfg.Spaces[i]
	c, err := sync.CheckRoom(ctx, space, hub, func(ctx context.Context) (map[string]contract.Entry, error) {
		there := map[string]contract.Entry{}
		for cursor := ""; ; {
			var page contract.IndexPage
			path := "/v1/ns/" + url.PathEscape(space.SpaceID) + "/index?cursor=" + url.QueryEscape(cursor)
			if _, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: path, Retry: true}, &page); err != nil {
				return nil, err
			}
			for _, entry := range page.Entries {
				if entry.Kind != contract.EntryDir {
					there[entry.Path] = entry
				}
			}
			if page.NextCursor == nil {
				return there, nil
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
