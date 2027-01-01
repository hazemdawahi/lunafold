package cli

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

// data.md §6.3: `lunafold runner data-pipe` is a line to the running runner's socket and nothing else: what is not the
// runner's never gets into its output, and it is no command a person finds in the usage text.
func TestRunnerDataPipe(t *testing.T) {
	notOnAPC(t, runsOnAServer)
	r := newRig(t, false)
	e, out, errOut := r.env("", "runner", "data-pipe")
	e.Environ = append(e.Environ, "LUNAFOLD_DATA="+r.home)
	if code := Run(context.Background(), e); code != exitError || out.Len() != 0 || !strings.Contains(errOut.String(), "the runner does not serve the data pipe") {
		t.Errorf("without a runner: %d, %q, %q", code, out, errOut)
	}

	l, err := datapipe.Listen(filepath.Join(r.home, "state"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		b := make([]byte, 5)
		if _, err := io.ReadFull(c, b); err != nil {
			t.Error(err)
		}
		c.Write(append([]byte("got "), b...))
	}()
	in, laptop := io.Pipe()
	defer laptop.Close()
	go laptop.Write([]byte("\x00\x01\xff\r\n"))
	e.Stdin = in
	if code := Run(context.Background(), e); code != exitOK || out.String() != "got \x00\x01\xff\r\n" {
		t.Errorf("with a runner: %d, %q", code, out)
	}
	if _, usage, _ := r.run(t, "", "help", "--all"); strings.Contains(usage, "data-pipe") {
		t.Error("the usage text names data-pipe")
	}
}
