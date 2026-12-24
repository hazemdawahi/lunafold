package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"golang.org/x/term"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// runAdd is `lunafold add <[user@]host>`, which starts the package's `add`, and the two answers that the package asks this
// program for (machine.md §6.7).
func runAdd(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 && (args[0] == "--hub" || args[0] == "--code") {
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

var addNameRE = regexp.MustCompile(fmt.Sprintf(`^[A-Za-z0-9 _-]{1,%d}$`, contract.DeviceNameMaxChars))

// answerAdd is `lunafold add --hub` and `lunafold add --code --name <name> --address <address>`: one JSON object on stdout,
// also when it is a failure. The second holds a code, so a terminal gets neither.
func (e *Env) answerAdd(ctx context.Context, args []string) error {
	f, rest, _ := flags(args, "name", "address") // after an error f is empty, so it is not right either
	_, hub := f["hub"]
	right := hub && len(f) == 1 || !hub && len(f) == 3 && addNameRE.MatchString(f["name"]) && sshDestRE.MatchString(f["address"])
	wrong := ""
	if out, ok := e.Stdout.(*os.File); ok && term.IsTerminal(int(out.Fd())) {
		wrong = "add --hub and add --code answer a program, never a terminal"
	} else if len(rest) > 0 || !right {
		wrong = "expected add --hub, or add --code --name <name> --address <[user@]host>"
	}
	if wrong != "" {
		fmt.Fprintln(e.Stderr, "lunafold: "+wrong)
		return exitStatus(exitUsage)
	}
	ctx, cancel := context.WithTimeout(ctx, contract.SetupHttpTimeoutMs*time.Millisecond)
	defer cancel()
	answer, failure := e.addAnswer(ctx, f["name"], f["address"])
	if failure != nil {
		if err := e.printJSON(contract.AddFailure{Error: *failure}); err != nil {
			return err
		}
		return errSilent
	}
	return e.printJSON(answer)
}

// addAnswer is a code for the server at address, or without one what the hub has.
func (e *Env) addAnswer(ctx context.Context, name, address string) (any, *contract.AddFailureError) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, &contract.AddFailureError{Code: contract.AddErrNotSetUp, Message: err.Error()}
	}
	if address != "" {
		code, err := api.NewServerCode(ctx, name, address)
		return code, addFailure(err)
	}
	st, err := api.Status(ctx)
	if err != nil {
		return nil, addFailure(err)
	}
	if st.Connects == nil {
		return nil, &contract.AddFailureError{Code: contract.AddErrHubTooOld, Message: "this hub does not say what it can connect"}
	}
	answer := contract.AddHubAnswer{Hub: cfg.RouterURL, Connects: st.Connects}
	for _, d := range st.Devices {
		if id := st.Machine.DeviceID; id != nil && d.DeviceID == *id {
			answer.Server = &contract.AddHubServer{DeviceID: d.DeviceID, Name: d.Name, State: st.Machine.State}
		}
	}
	return answer, nil
}

// addFailure says in the codes of an AddFailure why the hub gave no answer; nil for nil.
func addFailure(err error) *contract.AddFailureError {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return &contract.AddFailureError{Code: contract.AddErrNoHub, Message: err.Error()}
	}
	f := &contract.AddFailureError{Code: string(ce.Code), Message: ce.Message}
	switch ce.Code {
	case contract.CodeUnauthorized: // the owner removed this computer
		f.Code = contract.AddErrNotSetUp
	case contract.CodeForbidden: // a hub from before gives no code to a computer
		f.Code = contract.AddErrHubTooOld
	case contract.CodeAlreadyExists:
		f.Code = contract.AddErrServerThere
		f.Server, _ = ce.Details["name"].(string)
	}
	return f
}
