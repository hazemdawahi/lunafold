package claude

import (
	"runtime"
	"strings"
	"testing"
)

func TestTmpRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("TestWindowsTmpRoot has it")
	}
	got := TmpRoot([]string{"CLAUDE_CODE_TMPDIR=/var/tmp/x/"}, 501)
	if got != "/var/tmp/x/claude-501" {
		t.Fatalf("custom: %s", got)
	}
	if got := TmpRoot([]string{"CLAUDE_CODE_TMPDIR=relative"}, 7); !strings.HasSuffix(got, "/tmp/claude-7") {
		t.Fatalf("default: %s", got)
	}
}
