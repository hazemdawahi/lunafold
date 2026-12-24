//go:build !windows

package cli

import (
	"errors"
	"io"
	"testing"
)

// What it writes is tested in package winstart, on Windows with places of the test's own: this command would change the
// tester's own start.
func TestStartupIsForWindows(t *testing.T) {
	e := &Env{Home: t.TempDir(), Stdout: io.Discard, Stderr: io.Discard}
	for _, args := range [][]string{{"add"}, {"add", "--no-modify-path"}, {"remove"}} {
		var usage usageError
		if err := runStartup(t.Context(), e, args); err == nil || errors.As(err, &usage) {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{nil, {"list"}, {"add", "--path"}, {"remove", "--no-modify-path"}} {
		var usage usageError
		if err := runStartup(t.Context(), e, args); !errors.As(err, &usage) {
			t.Errorf("%v: %v", args, err)
		}
	}
}
