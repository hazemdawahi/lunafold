package keeper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The last lines of an output that is emptied: whole ones, and all of it where that is less than they may take.
func TestTheLastLinesOfAnOutput(t *testing.T) {
	long := strings.Repeat("0123456789abcde\n", 5000)
	for text, want := range map[string]string{
		"":                       "",
		"the end\n":              "the end\n",
		"one\nthe end":           "one\nthe end",
		long + "the end\n":       (long + "the end\n")[len(long)-(64<<10-len("the end\n"))/16*16:],
		strings.Repeat("a", 1e5): strings.Repeat("a", 64<<10),
	} {
		at := filepath.Join(t.TempDir(), "out.log")
		if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := string(lines(at)); got != want {
			t.Errorf("of %d bytes: %d bytes, want %d", len(text), len(got), len(want))
		}
	}
}
