package logsafe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestErrNamesNoPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Users", "sam", "secret-project")
	_, openErr := os.Open(filepath.Join(dir, "missing.txt"))
	linkErr := os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "b"))
	var open *os.PathError
	var link *os.LinkError
	if !errors.As(openErr, &open) || !errors.As(linkErr, &link) {
		t.Fatalf("a file that is not there: %v, %v", openErr, linkErr)
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("runner: creating a mirror path: %w", openErr), "open: " + open.Err.Error()}, // in the words of the system
		{linkErr, "rename: " + link.Err.Error()},
		{os.NewSyscallError("prctl", os.ErrPermission), "prctl: permission denied"},
		{contract.NewError(contract.CodeUnavailable, "router at "+dir+" down"), "unavailable"},
		{fmt.Errorf("plain %s", dir), "internal"},
		{fmt.Errorf("storage GET %s: %w", dir, context.DeadlineExceeded), "deadline exceeded"},
		{fmt.Errorf("reading %s: %w", dir, context.Canceled), "canceled"},
		{nil, ""},
	} {
		got := Err(tc.err)
		if got != tc.want || strings.Contains(got, "secret-project") {
			t.Fatalf("Err(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
