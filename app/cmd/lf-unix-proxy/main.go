// lf-unix-proxy does two things for the end to end run on a Windows PC (e2e/windows) that Node.js cannot do there itself.
// It is a tool of the tests and in no release.
//
//	lf-unix-proxy socket <port> <path>        carries 127.0.0.1:<port> to the Unix socket at path (the daemon's control API)
//	lf-unix-proxy terminal <program> [args]   runs a program in a terminal: what is typed comes on stdin, what it shows goes to
//	                                          stdout. The end of stdin closes the window; the exit status is the program's
package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
)

// The size of the terminal.
const cols, rows = 120, 40

func main() {
	args := os.Args[1:]
	switch {
	case len(args) == 3 && args[0] == "socket":
		l, err := listen(args[1])
		if err != nil {
			fail(err)
		}
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		go func() { <-stop; l.Close() }()
		fmt.Println("ready")
		carry(l, args[2])
	case len(args) >= 2 && args[0] == "terminal":
		code, err := terminal(args[1:], os.Stdin, os.Stdout)
		if err != nil {
			fail(err)
		}
		os.Exit(code)
	default:
		fail(fmt.Errorf("usage: lf-unix-proxy socket <port> <path> | terminal <program> [args]"))
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "lf-unix-proxy:", err)
	os.Exit(2)
}

// listen takes a port of this computer alone.
func listen(port string) (net.Listener, error) {
	if n, err := strconv.ParseUint(port, 10, 16); err != nil {
		return nil, fmt.Errorf("no port: %q (%d)", port, n)
	}
	return net.Listen("tcp4", net.JoinHostPort("127.0.0.1", port))
}

// carry gives each connection to l one of its own to the socket at path, until l is closed. When nobody listens there, the
// connection ends at once, as the socket's own would.
func carry(l net.Listener, path string) {
	for {
		from, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer from.Close()
			to, err := net.Dial("unix", path)
			if err != nil {
				return
			}
			defer to.Close()
			go func() {
				_, _ = io.Copy(to, from)
				_ = to.(*net.UnixConn).CloseWrite()
			}()
			_, _ = io.Copy(from, to)
		}()
	}
}
