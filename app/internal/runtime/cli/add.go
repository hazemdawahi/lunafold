package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// runAdd is `lunafold add <[user@]host>`, which starts the package's `add`, and the four answers that the package asks
// this program for (machine.md §6.7).
func runAdd(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 && slices.Contains([]string{"--hub", "--code", "--whole-folder", "--stopped"}, args[0]) {
		return e.answerAdd(ctx, args)
	}
	return e.runPackage(ctx, "add", "add", args)
}

// runPackage is `lunafold <name>`: the package's <command> of this very version (`npx --yes lunafold@<version> <command>`)
// on this terminal; its exit code is ours.
func (e *Env) runPackage(ctx context.Context, name, command string, args []string) error {
	if e.Version == devVersion {
		fmt.Fprintf(e.Stderr, "lunafold %s: development build; run %s from the repository (setup/)\n", name, name)
		return exitStatus(exitUsage)
	}
	if e.RunInput == nil {
		return errors.New("cannot run npx")
	}
	err := e.RunInput(ctx, e.Stdin, e.Stdout, e.Stderr, "npx", append([]string{"--yes", "lunafold@" + e.Version, command}, args...)...)
	if code := exitCode(err); code > 0 {
		return exitStatus(code)
	}
	return err
}

var (
	addNameRE = regexp.MustCompile(fmt.Sprintf(`^[A-Za-z0-9 _-]{1,%d}$`, contract.DeviceNameMaxChars))
	addIDRE   = regexp.MustCompile("^" + contract.IDPrefixServerAdd + "[0-9a-z]{26}$")
	deviceRE  = regexp.MustCompile("^" + contract.IDPrefixDevice + "[0-9a-z]{26}$")
)

// answerAdd is `lunafold add --hub`, `lunafold add --code --name <name> --address <address> [--agreed]`, `lunafold add
// --whole-folder <deviceId>` and `lunafold add --stopped <addId>`: one JSON object on stdout, also when it is a failure. The
// second holds a code, so a terminal gets none. --agreed and --whole-folder: the owner said yes to the whole folder there.
func (e *Env) answerAdd(ctx context.Context, args []string) error {
	f, rest, _ := flags(args, "name", "address", "stopped", "whole-folder") // after an error f is empty, so it is not right either
	_, hub := f["hub"]
	_, code := f["code"]
	_, agreed := f["agreed"]
	right := len(f) == 1 && (hub || addIDRE.MatchString(f["stopped"]) || deviceRE.MatchString(f["whole-folder"])) ||
		(len(f) == 3 || len(f) == 4 && agreed) && code && addNameRE.MatchString(f["name"]) && sshDestRE.MatchString(f["address"])
	wrong := ""
	if out, ok := e.Stdout.(*os.File); ok && term.IsTerminal(int(out.Fd())) {
		wrong = "add --hub, add --code, add --whole-folder and add --stopped answer a program, never a terminal"
	} else if len(rest) > 0 || !right {
		wrong = "expected add --hub, add --code --name <name> --address <[user@]host> [--agreed], add --whole-folder <id>, or add --stopped <id>"
	}
	if wrong != "" {
		fmt.Fprintln(e.Stderr, "lunafold: "+wrong)
		return exitStatus(exitUsage)
	}
	ctx, cancel := context.WithTimeout(ctx, contract.SetupHttpTimeoutMs*time.Millisecond)
	defer cancel()
	answer, failure := e.addAnswer(ctx, f, agreed)
	if failure != nil {
		if err := e.printJSON(contract.AddFailure{Error: *failure}); err != nil {
			return err
		}
		return errSilent
	}
	return e.printJSON(answer)
}

// addAnswer is a code for the server at an address, nothing once the hub knows of a yes or of an add that has ended, or without
// any of them what the hub has.
func (e *Env) addAnswer(ctx context.Context, f map[string]string, agreed bool) (any, *contract.AddFailureError) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, &contract.AddFailureError{Code: contract.AddErrNotSetUp, Message: err.Error()}
	}
	if address := f["address"]; address != "" {
		code, err := api.NewServerCode(ctx, f["name"], address, agreed)
		return code, e.addFailure(err)
	}
	if id := f["whole-folder"]; id != "" {
		return struct{}{}, e.addFailure(api.WholeFolder(ctx, id))
	}
	if stopped := f["stopped"]; stopped != "" {
		return struct{}{}, e.addFailure(api.AddStopped(ctx, stopped))
	}
	st, err := api.Status(ctx)
	if err != nil {
		return nil, e.addFailure(err)
	}
	// No provider runs a machine there and it has none, so a hub that knows how to take a server would take one.
	takesNone := st.Machine.DeviceID == nil && slices.Contains([]string{"own", "none"}, st.Machine.Provider) && !slices.Contains(st.Connects, "server")
	if st.Connects == nil || st.Folder == nil || takesNone {
		return nil, &contract.AddFailureError{Code: contract.AddErrHubTooOld, Message: "this hub does not say that it takes a server"}
	}
	answer := contract.AddHubAnswer{Hub: cfg.RouterURL, Connects: st.Connects, Folder: st.Folder, Server: addServer(&st, &st.Machine)}
	for i := range st.Machines {
		if s := addServer(&st, &st.Machines[i]); s != nil {
			answer.Servers = append(answer.Servers, *s)
		}
	}
	return answer, nil
}

// addServer is what the package reads of a server of the hub; nil when no device of st is m.
func addServer(st *contract.DeploymentStatus, m *contract.MachineStatus) *contract.AddHubServer {
	i := slices.IndexFunc(st.Devices, func(d contract.Device) bool { return m.DeviceID != nil && d.DeviceID == *m.DeviceID })
	if i < 0 {
		return nil
	}
	d := &st.Devices[i]
	s := &contract.AddHubServer{DeviceID: d.DeviceID, Name: d.Name, State: m.State, SignedIn: []string{}, WaitsForYes: d.WaitsForYes != nil, GPU: contract.TakeGPU(d.GPU)}
	for _, a := range d.Agents {
		if a.OK {
			s.SignedIn = append(s.SignedIn, a.Agent)
		}
	}
	if m.Power != nil {
		s.NoPlan = m.Power.NoPlan
	}
	return s
}

// addFailure says in the codes of an AddFailure why the hub gave no answer; nil for nil.
func (e *Env) addFailure(err error) *contract.AddFailureError {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return &contract.AddFailureError{Code: contract.AddErrNoHub, Message: err.Error()}
	}
	f := &contract.AddFailureError{Code: string(ce.Code), Message: statustext.Safe(ce.Message)}
	switch ce.Code {
	case contract.CodeUnauthorized: // the owner removed this computer
		f.Code = contract.AddErrNotSetUp
	case contract.CodeForbidden: // a hub from before gives no code to a computer
		f.Code = contract.AddErrHubTooOld
	case contract.CodeInvalidState:
		if ce.Details["state"] == "too_many" {
			f.Message = fmt.Sprintf("it has %d servers. Remove one first", contract.MachinesMax)
		}
	case contract.CodePlatformQuotaExceeded: // setup puts it behind "Your hub did not take this server:"
		body := ce.Body()
		f.Message = strings.TrimSuffix(e.words().Limit(&body), onItsOwn)
	}
	return f
}
