package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/joining"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/owner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// `lunafold trust` is what setup calls to bring a machine into the list (trust.md §14 to §17). It reads one JSON object and
// answers with one line of JSON on stdout. What only the person may see goes to the local page or his terminal.

const trustUsage = "trust first|join|code|server|new (one JSON object on stdin)"

func init() { yesSources[contract.WaitsJoin], yesSources[contract.WaitsAgain] = letIn, removeAgain }

func runTrust(ctx context.Context, e *Env, args []string) error {
	if len(args) != 1 {
		return usageError{"expected: " + trustUsage}
	}
	calls := map[string]func(context.Context, *Env, []byte) (any, error){
		"first": trustFirst, "new": trustFirst, "server": trustServer,
		"join": func(ctx context.Context, e *Env, in []byte) (any, error) { return trustJoin(ctx, e, in, false) },
		"code": func(ctx context.Context, e *Env, in []byte) (any, error) { return trustJoin(ctx, e, in, true) },
	}
	call, ok := calls[args[0]]
	if !ok {
		return usageError{"expected: " + trustUsage}
	}
	in, err := io.ReadAll(io.LimitReader(e.Stdin, contract.TrustListMaxBytes))
	if err != nil {
		return err
	}
	out, err := call(ctx, e, in)
	if ctx.Err() != nil {
		return exitStatus(130) // Ctrl-C: the person knows why
	}
	if err != nil {
		stop := &joining.Stop{Code: "failed", What: message(err), Fix: "run " + contract.SetupCommand("") + " again"}
		errors.As(err, &stop)
		if err := e.printLine(map[string]any{"ok": false, "code": stop.Code, "what": stop.What, "fix": stop.Fix}); err != nil {
			return err
		}
		return exitStatus(exitError)
	}
	return e.printLine(out)
}

// newComputer is this computer for a call that has no list yet, or a new one.
func (e *Env) newComputer(api *routerapi.Client) (*joining.Computer, *yes.Asker) {
	state := e.paths().StateDir
	d := signing.Open(state)
	d.Hub = api
	a := yes.Open(yes.Config{Dir: signing.Dir(state), Page: true, Getenv: e.getenv})
	return e.computer(api, d, a), a
}

func (e *Env) computer(api *routerapi.Client, d *signing.Disk, a *yes.Asker) *joining.Computer {
	if cfg, err := e.loadConfig(); err == nil && d.Folders == nil { // a computer that joins has no folder yet
		d.Folders = map[string]string{}
		for _, s := range cfg.Spaces {
			d.Folders[s.SpaceID] = s.Path
		}
	}
	say := func(text string) { fmt.Fprintln(e.Stderr, text) }
	return &joining.Computer{API: api, Dir: e.paths().StateDir, Disk: d, Ask: a, Say: say,
		KeepToken: func(ctx context.Context, token string) error {
			api.Token = api.WithToken(token).Token // for the questions that this very call has after it
			return e.keepDeviceToken(ctx, token)
		},
		Apart: func(ctx context.Context) string { return string(e.apart()(ctx)) },
		Pull:  func(ctx context.Context) error { return e.client().SyncControl(ctx, "read", nil) },
		Values: func(ctx context.Context, private string) error {
			c := e.valuesOf(api, d)
			came, err := c.Recover(ctx, private)
			for _, line := range recoveredLines(came, e.waiting(ctx, c), d.Since(0, ""), e.Now()) {
				say(line)
			}
			return err
		}}
}

// valuesOf is this computer's half of .env values as its list has it: one that joins has no settings file yet.
func (e *Env) valuesOf(api *routerapi.Client, d *signing.Disk) *values.Computer {
	return &values.Computer{API: api, Dir: e.paths().Root, DeploymentID: d.Workspace(), DeviceID: d.Me(), Now: e.Now, Book: d}
}

// waiting says what becomes of the values that the recovery code opened and that are in no file yet; "" without one.
func (e *Env) waiting(ctx context.Context, c *values.Computer) string {
	switch {
	case c.Opened() == 0:
		return ""
	case !c.Wanted() && e.apart()(ctx) != "":
		return "They stay sealed here, since others can read what is on this computer. To bring them all the same: lunafold values bring"
	}
	return "Each comes into its folder as soon as that is here."
}

// recoveredLines say what the recovery code brought back (values.md §12.3). waits is about what is in no file yet, and lists are all
// that this computer follows.
func recoveredLines(r values.Recovered, waits string, lists []contract.TakenList, now time.Time) (lines []string) {
	place := func(f contract.ValuesFileRef) string { return restore.Clean(path.Join(f.Root, f.Name)) }
	if r.Files > 0 {
		of := "The .env values of " + count(r.Projects, "project") + " came back."
		if waits != "" {
			of = "Your code opened the .env values of " + count(r.Projects, "project") + "."
		}
		lines = append(lines, of+" The newest edit among them is from "+
			time.UnixMilli(r.Newest).In(now.Location()).Format("January 2, 2006, 15:04")+". Is that too old? Then your cloud account may hold a newer one back: compare them.")
	}
	if r.Files > 0 && waits != "" {
		lines = append(lines, waits)
	}
	for _, id := range r.Removed {
		name, day := "", ""
		for _, l := range lists {
			if m, on := machineOf(l.MachineList, id); on {
				name, day = m.Name, ""
			} else if name != "" && day == "" {
				day = " on " + time.UnixMilli(l.At).In(now.Location()).Format("January 2")
			}
		}
		if day != "" { // one that is still on the list was kept after all
			lines = append(lines, "Some are from "+restore.Clean(name)+", which you removed"+day+".")
		}
	}
	for _, f := range r.Failed {
		lines = append(lines, place(f.ValuesFileRef)+" did not come back: "+f.Why+".")
	}
	if r.Unsigned > 0 {
		lines = append(lines, "No computer of yours signed "+count(r.Unsigned, "file")+" that your cloud account gave for the code, so nothing of it was used.")
	}
	if len(r.Failed) > 0 {
		lines = append(lines, "To try again: lunafold yes --code")
	}
	return lines
}

// keepDeviceToken is what `lunafold keychain set device-token` does.
func (e *Env) keepDeviceToken(ctx context.Context, token string) error {
	if err := secrets.ValidateDeviceToken(token); err != nil {
		return err
	}
	if err := owner.Reset(e.paths().StateDir); err != nil {
		return err
	}
	return e.Secrets.Set(ctx, contract.KeychainDeviceToken, token)
}

// trustFirst is `trust first`, and `trust new` where the input has the admin token of a recovery.
func trustFirst(ctx context.Context, e *Env, in []byte) (any, error) {
	var asks struct {
		AdminToken string `json:"adminToken"`
	}
	if err := json.Unmarshal(in, &asks); err != nil {
		return nil, errInput
	}
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	b := joining.Beginning{Workspace: cfg.DeploymentID, DeviceID: cfg.DeviceID, Name: cfg.DeviceName, Folders: map[string]string{}}
	for _, s := range cfg.Spaces {
		b.Spaces = append(b.Spaces, contract.ListSpace{ID: s.SpaceID, Name: s.Name})
		b.Folders[s.SpaceID] = s.Path
	}
	c, a := e.newComputer(api)
	defer a.Close()
	if asks.AdminToken != "" {
		err = c.New(ctx, b, api.WithToken(asks.AdminToken))
	} else {
		err = c.First(ctx, b)
	}
	return map[string]any{"ok": true}, err
}

var errInput = errors.New("expected one JSON object on stdin")

func trustJoin(ctx context.Context, e *Env, in []byte, withCode bool) (any, error) {
	var asks struct {
		Host string `json:"host"`
		joining.Wanted
	}
	if err := json.Unmarshal(in, &asks); err != nil || asks.Host == "" {
		return nil, errInput
	}
	if err := os.MkdirAll(e.paths().StateDir, 0o700); err != nil {
		return nil, err
	}
	api := &routerapi.Client{BaseURL: "https://" + asks.Host, HTTP: e.HTTPClient,
		UserAgent: contract.UserAgent(e.Version, contract.HostOS(), hostArch(), contract.DeviceLaptop)}
	c, a := e.newComputer(api)
	defer a.Close()
	came, err := c.Join(ctx, asks.Wanted, withCode)
	if err != nil {
		return nil, err
	}
	var place *string
	if came.Place != "" {
		place = &came.Place
	}
	return map[string]any{"ok": true, "deploymentId": came.DeploymentID,
		"device": map[string]any{"deviceId": came.DeviceID, "name": came.Name},
		"space":  map[string]any{"spaceId": came.Space.ID, "name": came.Space.Name, "totalBytes": came.TotalBytes},
		"plan":   came.Plan, "place": place, "madeOn": came.MadeOn, "madeAt": came.MadeAt}, nil
}

func trustServer(ctx context.Context, e *Env, in []byte) (any, error) {
	var asks struct {
		Server    contract.RunnerKeys `json:"server"`
		Name      string              `json:"name"`
		FreeBytes *int64              `json:"freeBytes"`
	}
	if err := json.Unmarshal(in, &asks); err != nil {
		return nil, errInput
	}
	d, a, err := e.openYes(ctx, false)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	api, _, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	var need int64
	if spaces, err := hubSpaces(ctx, api); err == nil { // only for the words of the question
		for _, s := range spaces {
			need += s.TotalBytes
		}
	}
	s, err := e.computer(api, d, a).AddServer(ctx, asks.Server, asks.Name, asks.FreeBytes, need)
	if stop := (*joining.Stop)(nil); errors.As(err, &stop) && stop.Code == joining.CodeScreen {
		return nil, &joining.Stop{Code: stop.Code, What: stop.What, Fix: "run the same command in a terminal of your own"}
	}
	if err != nil {
		return nil, err
	}
	return struct {
		OK bool `json:"ok"`
		joining.Server
	}{true, s}, nil
}

// letIn asks about the computers that want to join now (trust.md §15.3), for `lunafold yes`.
func letIn(ctx context.Context, e *Env, d *signing.Disk, a *yes.Asker) (asked bool, err error) {
	api, _, err := e.api(ctx)
	if err != nil {
		return false, err
	}
	c := e.computer(api, d, a)
	waits, err := c.Waiting(ctx)
	if err != nil {
		return false, err
	}
	for _, j := range waits {
		asked = true
		err := c.LetIn(ctx, j.RequestID)
		var stop *joining.Stop
		if errors.As(err, &stop) {
			text := stop.What
			if stop.Fix != "" {
				text += " Next: " + stop.Fix + "."
			}
			a.Tell(text)
			return asked, nil // one try for each run (trust.md §4.2): the next request comes when the person asks again
		} else if err != nil {
			return asked, err
		}
	}
	return asked, nil
}

const removeUsage = "remove <name>"

// runRemove is `lunafold remove`: a machine gets nothing more, and nothing of it counts (trust.md §18).
func runRemove(ctx context.Context, e *Env, args []string) error {
	if len(args) != 1 {
		return usageError{"expected: " + removeUsage}
	}
	d, a, err := e.openYes(ctx, false)
	if err != nil {
		return err
	}
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	err = e.computer(api, d, a).Remove(ctx, args[0], e.removal(api, d))
	var stop *joining.Stop
	if errors.As(err, &stop) {
		if stop.Code == joining.CodeScreen {
			return yesFailed(e, yes.ErrNoTerminal, "remove", args[0])
		}
		a.End(stop.What)
		fmt.Fprintf(e.Stderr, "lunafold: %s\n", stop.What)
		if stop.Fix != "" {
			fmt.Fprintf(e.Stderr, "Next: %s\n", stop.Fix)
		}
		return exitStatus(exitError)
	}
	return err
}

func (e *Env) removal(api *routerapi.Client, d *signing.Disk) joining.Removal {
	return joining.Removal{
		Projects: func(ctx context.Context, m contract.Machine) []string { return projectsWithValues(ctx, api, m) },
		Keep:     func(ctx context.Context, id string) ([]string, error) { return e.valuesOf(api, d).KeepOf(ctx, id) },
	}
}

// removeAgain asks about the machines that were removed here and stand on the newest list all the same (trust.md §12), for
// `lunafold yes`.
func removeAgain(ctx context.Context, e *Env, d *signing.Disk, a *yes.Asker) (asked bool, err error) {
	still := d.StillListed()
	if len(still) == 0 {
		return false, nil
	}
	api, _, err := e.api(ctx)
	if err != nil {
		return false, err
	}
	for _, m := range still {
		var stop *joining.Stop
		if err := e.computer(api, d, a).Remove(ctx, m.ID, e.removal(api, d)); errors.As(err, &stop) {
			a.Tell(stop.What)
		} else if err != nil {
			return true, err
		}
	}
	return true, nil
}

// projectsWithValues are the names of the projects whose .env values m may have: only to show.
func projectsWithValues(ctx context.Context, api *routerapi.Client, m contract.Machine) (out []string) {
	if !m.Values.All {
		for _, p := range m.Values.Only {
			out = append(out, p.Root)
		}
		return out
	}
	view, err := api.Values(ctx)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, f := range view.Files {
		if !seen[f.Root] {
			seen[f.Root] = true
			out = append(out, f.Root)
		}
	}
	return out
}

func hubSpaces(ctx context.Context, api *routerapi.Client) ([]contract.Space, error) {
	var out contract.SpacesResponse
	_, err := api.Do(ctx, routerapi.Request{Method: http.MethodGet, Path: "/v1/spaces", Retry: true}, &out)
	return out.Spaces, err
}
