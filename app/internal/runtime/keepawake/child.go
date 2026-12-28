//go:build darwin || linux

package keepawake

import "os/exec"

// again: this system ends no lock in a sleep.
func again() {}

// start runs a program that holds the computer awake for as long as it runs, with an input that ends with this process.
// release ends it and waits for it.
func start(cmd *exec.Cmd) (release func(), over <-chan struct{}, err error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = cmd.Wait()
	}()
	return func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		<-ended
	}, ended, nil
}
