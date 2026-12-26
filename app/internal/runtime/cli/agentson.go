package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
)

// onServer reports whether a command of an agent is for a server that this computer reaches over SSH.
func (e *Env) onServer(f map[string]string) bool {
	_, on := f["on"]
	return on && e.getenv(runner.EnvProvider) == ""
}

var agentKind = regexp.MustCompile(`^[a-z][a-z0-9]{1,31}$`)

// agentOn runs `lunafold agent <verb> <kind>` in the container of an own server, on the owner's terminal: what he types or
// pastes goes there over his SSH connection and nowhere else. While a sign-in runs, the one port of this computer that the
// maker's page sends the browser back to leads to the agent over the same connection.
func (e *Env) agentOn(ctx context.Context, f map[string]string, verb, kind string) error {
	dest, dir, with := f["on"], f["dir"], f["with"]
	if !sshDestRE.MatchString(dest) {
		return usageError{"--on takes the server as ssh does: [user@]host"}
	}
	if err := checkRemoteDir(dir); err != nil {
		return err
	}
	p, known := manager.ProfileHere(manager.Folders{}, kind)
	if !known || !agentKind.MatchString(kind) {
		return usageError{fmt.Sprintf("Lunafold has no agent %q for a server", kind)}
	}
	if strings.ContainsAny(with, "'\\!\n") {
		return usageError{"--with names one way to sign in"}
	}
	host := strings.Trim(dest[strings.LastIndex(dest, "@")+1:], "[]")
	here := *e
	if here.getenv(envSSHSocket) == "" && verb == "login" {
		// The way back goes through the sign-in's own connection. The folder's name is short: a socket's path has a limit.
		if socket, err := os.MkdirTemp("/tmp", "lunafold-"); err == nil {
			defer os.RemoveAll(socket)
			here.master = filepath.Join(socket, "s")
		}
	}
	s, err := here.lookAt(ctx, dest, dir)
	if err != nil {
		return err
	}
	older := fmt.Errorf("Lunafold on %s does not know this yet, or not %s. Run %s on this computer to update it, then run this again", host, p.Name, contract.SetupCommand("init"))
	if !s.homes && verb == "login" {
		return older // a login there would end with the container
	}
	cmd := " lunafold agent " + verb + " " + kind
	if verb != "logout" {
		cmd += " --as '" + host + "'"
	}
	if with != "" {
		cmd += " '--with=" + with + "'"
	}
	out := e.Stdout
	if verb == "login" {
		back := &wayBack{e: &here, dest: dest, server: s, out: e.Stdout}
		defer back.close()
		out = back
		paths := e.paths()
		mark := manager.MarkPath(manager.OnComputer(paths.Root, paths.StateDir).State, kind, dest)
		_ = manager.WriteMark(mark, manager.MarkRunning, e.Now()) // for a Cancel in the app
		defer os.Remove(mark)
	}
	err = here.ssh(ctx, true, dest, s.docker+" exec -it "+s.name+cmd, e.Stdin, out)
	if exitCode(err) == exitUsage {
		return older
	}
	return err
}

// wayBack passes on what a sign-in on a server shows. Once a link in it sends the browser back to a port of localhost, that
// port of this computer leads to the same one in the server's container.
type wayBack struct {
	e      *Env
	dest   string
	server ownServer
	out    io.Writer

	mu      sync.Mutex
	seen    []byte
	port    int
	listen  []net.Listener
	streams sync.WaitGroup
	stop    context.CancelFunc
}

// backTo is the address in a sign-in link to which the maker's page sends the browser at the end.
var (
	backTo = regexp.MustCompile(`(?i)redirect_ur[il]=http(?::|%3A)(?:/|%2F){2}(?:localhost|127\.0\.0\.1|(?:\[|%5B)(?::|%3A){2}1(?:\]|%5D))(?::|%3A)([0-9]{4,5})[^0-9]`)
	// shownOnly breaks up a link that a terminal shows over several lines: colours, moves of the cursor, ends of lines.
	shownOnly = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]|[\r\n]")
)

func (w *wayBack) Write(b []byte) (int, error) {
	w.look(b)
	return w.out.Write(b)
}

func (w *wayBack) look(b []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.port != 0 || len(b) == 0 {
		return
	}
	if w.seen = append(w.seen, b...); len(w.seen) > contract.AgentHelloNoiseMaxBytes { // more than any sign-in link has
		w.seen = w.seen[len(w.seen)-contract.AgentHelloNoiseMaxBytes:]
	}
	text := shownOnly.ReplaceAll(w.seen, nil)
	if end := w.seen[len(w.seen)-1:]; end[0] < '0' || end[0] > '9' {
		text = append(text, ' ') // the port can be the last word of a line, and is whole then
	}
	m := backTo.FindSubmatch(text)
	if m == nil {
		return
	}
	port, _ := strconv.Atoi(string(m[1]))
	if port < firstOpenPort || port > 65535 {
		return
	}
	w.port, w.seen = port, nil
	if w.server.docker == "sudo docker" || w.server.docker == "sudo docker"+ownDocker {
		fmt.Fprintf(w.e.Stderr, "\r\nlunafold: the page cannot come back to this server by itself, because docker there asks for a password.\r\n")
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	w.stop = stop
	var failed error
	for _, at := range []string{"127.0.0.1", "::1"} { // a browser takes localhost for either; nobody else reaches them
		l, err := net.Listen("tcp", net.JoinHostPort(at, strconv.Itoa(port)))
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		w.listen = append(w.listen, l)
		w.streams.Go(func() { w.serve(ctx, l) })
	}
	if len(w.listen) == 0 {
		fmt.Fprintf(w.e.Stderr, "\r\nlunafold: the page cannot come back by itself, because port %d of this computer is in use: %v\r\n", port, failed)
	}
}

func (w *wayBack) serve(ctx context.Context, l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		w.streams.Go(func() {
			defer c.Close() // it also ends the copy below
			// A real file, since a run waits for everything else that it reads from: here that is the browser.
			in, typed, err := os.Pipe()
			if err != nil {
				return
			}
			defer in.Close()
			go func() {
				defer typed.Close()
				_, _ = io.Copy(typed, c)
			}()
			quiet := *w.e
			quiet.Stderr = io.Discard
			_ = quiet.ssh(ctx, false, w.dest, w.server.docker+" exec -i "+w.server.name+" lunafold agent port "+strconv.Itoa(w.port), in, c)
		})
	}
}

// close ends the way back with the sign-in.
func (w *wayBack) close() {
	w.mu.Lock()
	listen, stop := w.listen, w.stop
	w.port = max(w.port, 1)
	w.mu.Unlock()
	for _, l := range listen {
		_ = l.Close()
	}
	if stop != nil {
		stop()
	}
	w.streams.Wait()
}
