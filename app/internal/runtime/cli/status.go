package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/daemon"
)

// requestTimeout bounds one control-socket request of an interactive command.
const requestTimeout = 30 * time.Second

func runStatus(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "watch", "json"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	_, asJSON := f["json"]
	show := func(st contract.DaemonStatus) error {
		if asJSON {
			return e.printJSON(st)
		}
		printStatus(e, st)
		return nil
	}
	if _, watch := f["watch"]; watch {
		return e.client().Stream(ctx, "/v1/events", func(event string, data []byte) error {
			if event != "status" {
				return nil
			}
			var st contract.DaemonStatus
			if err := decodeJSON(data, &st); err != nil {
				return err
			}
			return show(st)
		})
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	st, err := e.client().Status(rctx)
	if err != nil {
		return err
	}
	return show(st)
}

func printStatus(e *Env, st contract.DaemonStatus) {
	e.printf("lunafold %s  device %s\n", st.Version, st.DeviceID)
	router := "connected"
	if !st.Router.Connected {
		router = "not connected"
		if st.Router.LastError != nil {
			router += ": " + st.Router.LastError.Message + " (" + string(st.Router.LastError.Code) + ")"
		}
	}
	e.printf("router: %s\n", router)
	presence := "awake"
	if !st.Awake {
		presence = "asleep"
	}
	e.printf("presence: %s\n", presence)
	for _, s := range st.Spaces {
		e.printf("space %s: %s (%d up, %d down)\n", s.SpaceID, s.State, s.PendingUploads, s.PendingDownloads)
	}
	for _, l := range st.Leases {
		e.printf("lease %s epoch %d\n", l.SessionID, l.Epoch)
	}
	for _, g := range st.Guards {
		e.printf("guard %s: %s, %d deletes held\n", g.SpaceID, g.Reason, g.DeleteCount)
		if g.ConfirmationID != nil {
			id := *g.ConfirmationID
			e.printf("  confirmation %s: `lunafold sync confirm %s` applies the held changes, `lunafold sync reject %s` drops them\n", id, id, id)
		}
	}
}

// modeNote follows every answer of `lunafold mode`: on stderr, so that a script reads only the value (D-451).
const modeNote = "You pick the machine of each session. This only says where a new one starts when you pick none."

func runMode(ctx context.Context, e *Env, args []string) error {
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	c := e.client()
	switch len(args) {
	case 0:
		st, err := c.Status(rctx)
		if err != nil {
			return err
		}
		if st.Mode == nil {
			e.printf("unknown (not connected yet)\n")
			return nil
		}
		e.printf("%s\n", *st.Mode)
	case 1:
		m := contract.Mode(args[0])
		if m != contract.ModeAuto && m != contract.ModeLaptop && m != contract.ModeCloud {
			return usageError{"mode must be laptop or cloud"}
		}
		res, err := c.SetMode(rctx, m)
		if err != nil {
			return err
		}
		e.printf("mode: %s\n", res.Mode)
	default:
		return usageError{"too many arguments"}
	}
	fmt.Fprintln(e.Stderr, modeNote)
	return nil
}

func runSessions(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "json"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	list, err := e.client().Sessions(rctx)
	if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		return e.printJSON(contract.LocalSessionsResponse{Sessions: list})
	}
	for _, s := range list {
		title := ""
		if s.Title != nil {
			title = *s.Title
		}
		where := string(s.Where)
		if s.Attached != nil {
			where += ", open in a terminal here"
		}
		e.printf("%s  %-27s %-10s %s\n", s.SessionID, stateText(s), where, title)
	}
	if len(list) == 0 {
		e.printf("no sessions\n")
	}
	return nil
}

// stateText is a session's state as the web app says it: `handoff` is a move only while the old holder still has the
// session (modes.md §3.1), and one that waits for a machine names it.
func stateText(s contract.SessionSummary) string {
	switch {
	case s.State == contract.StateHandoff && s.Lease != nil && s.Lease.Status == contract.LeaseRevoking:
		return "moving"
	case s.State == contract.StateHandoff:
		return "starting"
	case s.PausedReason != nil && *s.PausedReason == contract.PausedLaptopAway:
		return "waits for the laptop"
	case s.PausedReason != nil && *s.PausedReason == contract.PausedMachineOffline:
		return "waits for the cloud machine"
	}
	return string(s.State)
}

func runDoctor(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "json"); err != nil {
		return err
	}
	if len(pos) != 0 {
		return usageError{"unexpected arguments"}
	}
	rctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	checks, err := e.client().Doctor(rctx)
	if errors.Is(err, control.ErrDaemonDown) {
		checks = e.localDoctor(ctx)
	} else if err != nil {
		return err
	}
	if _, ok := f["json"]; ok {
		if err := e.printJSON(contract.DoctorResponse{Checks: checks}); err != nil {
			return err
		}
	} else {
		for _, c := range checks {
			mark := "ok  "
			if !c.OK {
				mark = strings.ToUpper(c.Severity)
			}
			e.printf("%-5s %-18s %s\n", mark, c.ID, c.Message)
			if !c.OK && c.Fix != nil {
				e.printf("      fix: %s\n", *c.Fix)
			}
		}
	}
	for _, c := range checks {
		if !c.OK && c.Severity == "error" {
			return errSilent
		}
	}
	return nil
}

// localDoctor runs the checks from disk when the daemon is down.
func (e *Env) localDoctor(ctx context.Context) []contract.DoctorCheck {
	in := daemon.DoctorInput{Secrets: e.Secrets, Probes: daemon.DoctorProbes{Command: e.Command}}
	cfg, err := e.loadConfig()
	in.ConfigErr = err
	if err == nil {
		in.SpaceFS = daemon.SpaceRefusals(cfg.Spaces)
		in.SpaceWarn = daemon.SpaceWarnings(cfg.Spaces, nil)
		in.Adapter, in.AdapterErr = e.adapter(cfg)
		if api, _, aerr := e.api(ctx); aerr == nil {
			pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, in.RouterErr = api.GetMode(pctx)
			cancel()
		} else {
			in.RouterErr = aerr
		}
	} else {
		in.AdapterErr, in.RouterErr = err, fmt.Errorf("no router URL: %w", err)
	}
	return daemon.Doctor(ctx, in)
}
