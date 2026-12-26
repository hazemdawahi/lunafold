package agentstate

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// MacTokenizer is NewTokenizer as a Mac and a server have it, on every system that runs the test: the paths of the
// profile start with a slash.
func MacTokenizer(profile contract.PathProfile, secrets ...string) (*Tokenizer, error) {
	if runtime.GOOS != "windows" {
		return NewTokenizer(profile, secrets...)
	}
	tok, err := NewTokenizer(contract.PathProfile{}, secrets...)
	if err == nil {
		posix := posixTokenizer(profile)
		tok.profile, tok.paths, tok.prefixes, tok.win = profile, posix.paths, posix.prefixes, nil
	}
	return tok, err
}

// MakeSymlink is os.Symlink; a Windows user without the right to make links skips the test.
func MakeSymlink(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	if errors.Is(err, syscall.Errno(1314)) { // ERROR_PRIVILEGE_NOT_HELD
		t.Skip("this user may not make symlinks (Developer Mode is off)")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TraceDisk calls f at each step of diskTrace until the test ends.
func TraceDisk(t *testing.T, f func(op, path string)) {
	diskTrace = f
	t.Cleanup(func() { diskTrace = nil })
}

// NoSpread takes this device's own part of the time after a used-up day away, so that tests know the second.
func (s *Sync) NoSpread() { s.spread = 0 }

// DevRewrite is devRewrite.
func (s *Sync) DevRewrite(dp string, data []byte, cause error) error {
	return s.devRewrite(dp, data, cause)
}

// HoldWork takes the lock of a pass until release.
func (s *Sync) HoldWork() (release func()) {
	s.work.Lock()
	return s.work.Unlock
}

// OlderDayMax sets how much of its older sessions this device sends a day.
func (s *Sync) OlderDayMax(n int64) { s.older.dayMax = n }

// ShowDisk makes diskRoom say free and whole until the test ends.
func ShowDisk(t *testing.T, free, whole int64) {
	before := diskRoom
	diskRoom = func(string) (int64, int64, error) { return free, whole, nil }
	t.Cleanup(func() { diskRoom = before })
}
