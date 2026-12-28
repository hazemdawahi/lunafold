//go:build !windows

package keeper

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// begin starts the keeper of a command that no agent waits for, and says on out whether the command began, or why not. It says
// neither word when the keeper went away in between: then nobody knows.
func begin(dir string, onMachine bool, in io.Reader, out io.Writer) int {
	dir = hide(dir)
	not := func(err error) int {
		fmt.Fprintf(out, "%s\n%s\n", NotStarted, strings.ReplaceAll(err.Error(), "\n", " "))
		return 1
	}
	var b Begin
	if err := json.NewDecoder(in).Decode(&b); err != nil {
		return not(fmt.Errorf("no start on the input: %w", err))
	}
	os.Clearenv()
	for _, kv := range b.Env {
		if name, value, ok := strings.Cut(kv, "="); ok {
			_ = os.Setenv(name, value) // a name that the system does not take is not in the command's environment either
		}
	}
	if b.Record.Shell == "" {
		b.Record.Shell = shellOf(b.Record.Line)
	}
	renameSelf("job-reader")
	if err := threads(); err != nil {
		return not(err)
	}
	job, err := jobs.Create(dir, b.Record)
	if err != nil {
		return not(err)
	}
	r := &reader{signals: make(chan os.Signal), begins: true, rec: b.Record, job: job}
	if b.First != "" {
		err = r.first(b.First)
	}
	if err == nil {
		err = r.launch(dir, onMachine)
	}
	if err != nil {
		_ = job.Remove()
		return not(err)
	}
	switch said := <-r.says; said {
	case began:
		fmt.Fprintln(out, Began)
		return 0
	case notStarted:
		return not(errors.New(cmp.Or(<-r.says, "the system refused it"))) // the keeper's next line says why
	}
	return failed(errors.New("the keeper went away, and nobody knows whether the command began"))
}

// first writes a line of Lunafold's own to the output before the command has it.
func (r *reader) first(line string) error {
	f, err := r.job.AppendOutput()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Close())
}
