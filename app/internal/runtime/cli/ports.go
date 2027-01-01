package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/forwards"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/portprobe"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
)

// runPorts is `lunafold ports [--json]`, `lunafold ports open <port>` and `lunafold ports close <port>` (files-api.md
// §13.1). The daemon answers them: the listeners are its own.
func runPorts(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	if len(pos) == 0 {
		if err := onlyFlags(f, "json"); err != nil {
			return err
		}
		_, asJSON := f["json"]
		return listPorts(ctx, e, asJSON)
	}
	if err := onlyFlags(f); err != nil {
		return err
	}
	if len(pos) != 2 || (pos[0] != "open" && pos[0] != "close") {
		return usageError{"expected open or close, and a port"}
	}
	port, err := strconv.Atoi(pos[1])
	if err != nil || port < 1 || port > 65535 {
		return usageError{"a port is a number from 1 to 65535"}
	}
	if pos[0] == "close" {
		return closePort(ctx, e, port)
	}
	return openPort(ctx, e, port)
}

// portsError is an error of the daemon in plain words: what is too old says itself what to do.
func portsError(err error) error {
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Code == contract.CodeNotSupported {
		return errors.New(statustext.Safe(ce.Message))
	}
	return err
}

func openPort(ctx context.Context, e *Env, port int) error {
	c := e.client()
	fw, err := c.OpenPort(ctx, port)
	if err != nil {
		return portsError(err)
	}
	at := fw.Port
	if fw.LocalPort != nil {
		at = *fw.LocalPort
	}
	// It is open: a list that does not come only leaves the machine without its name.
	st, _ := c.Ports(ctx)
	machine := contract.MachinePorts{Name: "the machine", Online: true}
	for _, m := range st.Machines {
		if m.DeviceID == fw.MachineID {
			machine = m
		}
	}
	where, taken := " at "+localURL(at), false
	if fw.State != contract.ForwardOpen && fw.State != contract.ForwardOpening && !forwards.Free(at) {
		where, taken = "", true
	}
	switch {
	case fw.State == contract.ForwardOpen:
		e.printf("%s\n", localURL(at))
		if at != port && port < 1024 {
			e.printf("Port %d is not free for you on this computer.\n", port)
		} else if at != port {
			e.printf("Port %d is in use on this computer.\n", port)
		}
	case fw.State == contract.ForwardOpening:
		e.printf("Port %d opens at %s in a moment.\n", port, localURL(at))
	case !machine.Online:
		e.printf("%s is offline. Port %d opens%s when a program listens there.\n", plain(machine.Name), port, where)
	default:
		e.printf("Nothing listens on port %d of %s yet. It opens%s when a program does.\n", port, plain(machine.Name), where)
	}
	if taken {
		e.printf("Port %d is in use on this computer: `lunafold ports` shows the address then.\n", at)
	}
	e.printPause(st)
	return nil
}

func closePort(ctx context.Context, e *Env, port int) error {
	err := e.client().ClosePort(ctx, port)
	if contract.IsCode(err, contract.CodeNotFound) {
		e.printf("Port %d is not open.\n", port)
		return errSilent
	}
	if err != nil {
		return portsError(err)
	}
	e.printf("Port %d is closed.\n", port)
	return nil
}

func listPorts(ctx context.Context, e *Env, asJSON bool) error {
	c := e.client()
	st, err := c.Ports(ctx)
	if err != nil {
		return portsError(err)
	}
	if asJSON {
		return e.printJSON(st)
	}
	d, err := c.Status(ctx)
	if err != nil {
		return err
	}
	for _, m := range st.Machines {
		open := map[int]contract.Forward{} // on this laptop, by the machine's port
		for _, f := range st.Forwards {
			if f.DeviceID == d.DeviceID && f.MachineID == m.DeviceID {
				open[f.Port] = f
			}
		}
		e.printMachine(m, open)
	}
	if len(st.Machines) == 0 {
		e.printf("no machine\n")
	}
	e.printPause(st)
	return nil
}

// printMachine prints a machine's ports, a line each with where to reach it here. What is most likely not the owner's app
// comes in one line at the end: programs outside his folder, and those that nobody asks for a page (D-856), such as a
// database, a debugger or a port that the system gave out.
func (e *Env) printMachine(m contract.MachinePorts, open map[int]contract.Forward) {
	switch {
	case !m.Online:
		e.printf("%s (offline)\n", plain(m.Name))
	case m.Ports == nil: // it started seconds ago, or it is too old
		e.printf("%s does not show its ports yet. If that stays, it needs an update.\n", plain(m.Name))
	default:
		e.printf("%s\n", plain(m.Name))
	}
	if m.Online && m.Ports != nil && len(m.Ports)+len(open) == 0 {
		e.printf("  nothing listens\n")
	}
	w := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	var others []string
	for _, p := range m.Ports {
		program, folder, where := "-", "-", "-"
		if contract.HostOS() != contract.OSWindows { // D-529
			where = fmt.Sprintf("lunafold ports open %d", p.Port)
		}
		if p.Program != nil {
			program = plain(*p.Program)
		}
		if p.Cwd != nil {
			folder = plain(*p.Cwd)
		}
		if folder == "" {
			folder = "."
		}
		f, ok := open[p.Port]
		delete(open, p.Port)
		if !ok && (p.Cwd == nil || portprobe.Skip(program, p.Port, contract.PortSystemFirst)) {
			others = append(others, strings.TrimSuffix(fmt.Sprintf("%d %s", p.Port, program), " -"))
			continue
		}
		if ok && f.LocalPort != nil {
			where = localURL(*f.LocalPort)
		}
		fmt.Fprintf(w, "  %d\t%s\t%s\t%s\n", p.Port, program, folder, where)
	}
	waiting := make([]int, 0, len(open))
	for port := range open {
		waiting = append(waiting, port)
	}
	slices.Sort(waiting)
	for _, port := range waiting {
		fmt.Fprintf(w, "  %d\tnot listening yet\n", port)
	}
	_ = w.Flush()
	if len(others) > 0 {
		e.printf("  also listening: %s\n", strings.Join(others, ", "))
	}
}

func (e *Env) printPause(st contract.PortsStatus) {
	if st.PausedUntil == nil {
		return
	}
	if until := time.UnixMilli(*st.PausedUntil); until.After(e.Now()) {
		e.printf("Paused until %s: the rest of today's free Cloudflare requests is for sync.\n", until.Local().Format("15:04"))
	}
}

func localURL(port int) string { return fmt.Sprintf("http://localhost:%d", port) }

// plain is a name from a machine without what a terminal would obey.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}
