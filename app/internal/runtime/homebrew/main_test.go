package homebrew

import (
	"os"
	"testing"
)

// No test meets the Homebrew of the computer that it runs on.
func TestMain(m *testing.M) {
	Places = nil
	os.Exit(m.Run())
}
