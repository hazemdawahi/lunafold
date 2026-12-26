package proc

import "syscall"

// WriteProgram runs write, which makes a file that is run right after it. No program of this process starts meanwhile: a new one
// holds copies of all open files until it has become itself, and Linux refuses to run a file that anybody has open for
// writing ("Text file busy"). write starts no program.
func WriteProgram(write func() error) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return write()
}
