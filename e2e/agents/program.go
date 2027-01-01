// The program that an agent finds in ~/.lunafold/bin of its home folder: it starts the lunafold under test with the
// variables of its computer in the harness. An agent hands on only few variables of its own (Codex), so they stand in a file
// beside this one: {"program": "...", "env": ["NAME=value", ...]}. The harness builds it (e2e/agents/tools.test.ts).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
)

func main() {
	var real struct {
		Program string
		Env     []string
	}
	self, err := os.Executable()
	if err == nil {
		var raw []byte
		if raw, err = os.ReadFile(self + ".json"); err == nil {
			err = json.Unmarshal(raw, &real)
		}
	}
	if err == nil {
		cmd := exec.Command(real.Program, os.Args[1:]...)
		cmd.Env = append(os.Environ(), real.Env...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		err = cmd.Run()
	}
	var ended *exec.ExitError
	if errors.As(err, &ended) {
		os.Exit(ended.ExitCode())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
