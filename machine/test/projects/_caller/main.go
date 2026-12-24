// Command caller stands for the runner in the bench of real projects: it looks at a project and makes it ready, as root,
// with the folders and the environment of the server image. run.sh builds it as if it lay in app/, since projectenv is
// internal there.
//
//	caller make <project>    prints what it did as JSON
//	caller stop              ends the databases
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/needs"
)

const (
	data = "/data"
	user = 1000
)

func main() {
	m := machine.Machine{Data: data, User: user, HTTP: http.DefaultClient, Free: free, Now: time.Now,
		Busy: func() bool { return false },
		Run: machine.Exec(user, user, []string{"PATH=" + os.Getenv("PATH"), "HOME=/home/luna", "LANG=C.UTF-8"},
			filepath.Join(data, "logs", "project"))}
	if err := run(m, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "caller:", err)
		os.Exit(1)
	}
}

func run(m machine.Machine, args []string) error {
	ctx := context.Background()
	switch {
	case len(args) == 1 && args[0] == "stop":
		return projectenv.Stop(ctx, m)
	case len(args) == 2 && args[0] == "make":
		root, err := os.OpenRoot(args[1])
		if err != nil {
			return err
		}
		defer root.Close()
		n, err := needs.Look(ctx, root, func(file, name string) (string, bool) { return value(root, file, name) })
		if err != nil {
			return err
		}
		r, err := projectenv.Make(ctx, m, n, func(s projectenv.Step) {
			fmt.Fprintf(os.Stderr, "%s %s %s %s\n", s.State, s.What, s.Folder, s.Why)
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"needs": n, "result": r})
	}
	return fmt.Errorf("usage: caller make <project> | caller stop")
}

// value is the smallest reader of an environment file: NAME=value, and quotes around a value.
func value(root *os.Root, file, name string) (string, bool) {
	text, err := needs.ReadFile(root, file)
	if err != nil {
		return "", false
	}
	for line := range strings.Lines(string(text)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), name+"="); ok {
			return strings.Trim(v, `"'`), true
		}
	}
	return "", false
}

func free(dir string) (int64, int64, error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, 0, err
	}
	return int64(s.Bavail) * s.Bsize, int64(s.Blocks) * s.Bsize, nil
}
