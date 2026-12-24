package codex

import (
	"strings"
	"testing"
)

// A command's title is the one codex-acp shows: without the shell around it, and without one more that it only starts.
func TestItemCommand(t *testing.T) {
	for _, c := range []struct {
		command       []string
		script, title string
	}{
		{[]string{"/bin/zsh", "-lc", "ls -la"}, "ls -la", "ls -la"},
		{[]string{"/bin/bash", "-c", "cat <<'E'\nx\nE"}, "cat <<'E'\nx\nE", "cat <<'E'\nx\nE"},
		{[]string{"bash", "-lc", "bash run.sh"}, "bash run.sh", "run.sh"},
		{[]string{"bash", "-lc", `/bin/sh -c 'echo hi'`}, `/bin/sh -c 'echo hi'`, "echo hi"},
		{[]string{"bash", "-lc", `sh -c "echo \"a\" \$HOME"`}, `sh -c "echo \"a\" \$HOME"`, `echo "a" $HOME`},
		{[]string{"bash", "-lc", "sh --version"}, "sh --version", "sh --version"},
		{[]string{"bash", "-lc", "shellcheck a.sh"}, "shellcheck a.sh", "shellcheck a.sh"},
		{[]string{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-Command", "dir"}, "dir", "dir"},
		{[]string{"git", "commit", "-c", "x"}, "git commit -c x", "git commit -c x"},
		{[]string{"zsh"}, "zsh", "zsh"},
		{nil, "", ""},
	} {
		if got := itemScript(c.command); got != c.script {
			t.Errorf("%q: %q, want %q", c.command, got, c.script)
		}
		if got := itemUnwrapped(c.script); got != c.title {
			t.Errorf("title of %q: %q, want %q", c.script, got, c.title)
		}
	}
	call, _, _ := itemTool(&rolloutItem{Type: "CommandExecution", Command: []string{"sh", "-c", strings.Repeat("ü", 300)}}, "c1")
	if call.Title != strings.Repeat("ü", 200) {
		t.Errorf("a long title has %d characters", len([]rune(call.Title)))
	}
}

// A path that a command names is seen from its folder, but never from above a token: what is there differs from device to
// device.
func TestItemPath(t *testing.T) {
	for _, c := range [][3]string{
		{"/w/app", "a.txt", "/w/app/a.txt"},
		{"/w/app", "../b/./a.txt", "/w/b/a.txt"},
		{"/w/app", "/etc/hosts", "/etc/hosts"},
		{"", "a.txt", "a.txt"},
		{"@@LF_SPACE:spc_1@@/app", "a.txt", "@@LF_SPACE:spc_1@@/app/a.txt"},
		{"@@LF_SPACE:spc_1@@/app", "../a.txt", "@@LF_SPACE:spc_1@@/a.txt"},
		{"@@LF_SPACE:spc_1@@/app", "../../a.txt", "../../a.txt"},
		{"@@LF_SPACE:spc_1@@/app", "../../../a.txt", "../../../a.txt"},
		{"@@LF_SPACE:spc_1@@/app", "@@LF_HOME@@/a.txt", "@@LF_HOME@@/a.txt"},
	} {
		if got := itemPath(c[0], c[1]); got != c[2] {
			t.Errorf("%s from %s: %s, want %s", c[1], c[0], got, c[2])
		}
	}
}

// What Codex says in front of a tool's output is no output, and a text that only looks like it stays whole.
func TestItemOlderOutput(t *testing.T) {
	for _, c := range []struct{ output, printed, status string }{
		{`"Chunk ID: 1a\nWall time: 0.0 seconds\nProcess exited with code 0\nOriginal token count: 2\nOutput:\nhello\n"`, "hello\n", ""},
		{`"Chunk ID: 1a\nWall time: 0.0 seconds\nProcess exited with code 127\nOutput:\nExit code: 0\n"`, "Exit code: 0\n", "failed"},
		{`"Chunk ID: 1a\nWall time: 5.0 seconds\nProcess running with session ID 7\nOutput:\nup"`, "up", ""},
		{`"Exit code: -1\nWall time: 0.2 seconds\nTotal output lines: 900\nOutput:\nx"`, "x", "failed"},
		{`"Exit code: 10\nWall time: 0 seconds\nOutput:"`, "", "failed"},
		{`"Wall time: 2.4 seconds\naborted by user"`, "aborted by user", "failed"},
		{`"The Process is slow.\nOutput:\nx"`, "The Process is slow.\nOutput:\nx", ""},
		{`"a\nExit code: 1\nOutput:\nx"`, "a\nExit code: 1\nOutput:\nx", ""},
		{`"{\"output\":\"x\",\"metadata\":{\"exit_code\":0}}"`, "x", ""},
		{`"{\"temperature\":7}"`, `{"temperature":7}`, ""},
		{`[{"type":"input_text","text":"Script completed\nWall time 0.1 seconds\nOutput:\n"},{"type":"input_text","text":"a"},{"type":"input_text","text":"b"}]`, "ab", ""},
		{`null`, "", ""},
		{``, "", ""},
	} {
		it := itemOlder(&rolloutPayload{Name: "exec_command"}, []byte(c.output))
		if it.Printed != c.printed || it.Status != c.status {
			t.Errorf("%s: %q %q, want %q %q", c.output, it.Printed, it.Status, c.printed, c.status)
		}
	}
}

// Each hunk of a change shows as it was and as it is.
func TestItemDiffs(t *testing.T) {
	for diff, want := range map[string][]string{
		"":                      nil,
		"no hunk":               nil,
		"@@ -1 +1 @@\n-a\n+b\n": {"a\n>b\n"},
		"@@ -1 +1 @@\n-a\n+b":   {"a\n>b\n"},
		"--- a\n+++ b\n@@ -1 +1 @@\n-a\n+b\n@@ -7,2 +7 @@\n x\n-@@ y\n": {"a\n>b\n", "x\n@@ y\n>x\n"},
		"@@ -1,3 +1,3 @@\n a\n\n-c\n+d\n":                               {"a\n\nc\n>a\n\nd\n"},
		"@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+b\n":           {"a>b\n"},
		"@@ -1 +1 @@\n-a\n+b\n\\ No newline at end of file\n":           {"a\n>b"},
		"@@ -1,2 +1 @@\n-a\n b\n\\ No newline at end of file\n":         {"a\nb>b"},
	} {
		var got []string
		for _, d := range itemDiffs("/w/a", rolloutChange{Type: "update", Diff: diff}) {
			got = append(got, *d.(itemDiff).OldText+">"+d.(itemDiff).NewText)
		}
		testFilesSame(t, diff, got, want)
	}
	// A change of megabytes takes no longer than it is long.
	big := "@@ -1,200000 +1,200000 @@\n" + strings.Repeat("-old line\n+new line\n", 200000)
	if d := itemDiffs("/w/a", rolloutChange{Type: "update", Diff: big}); len(d) != 1 || len(d[0].(itemDiff).NewText) != 9*200000 {
		t.Errorf("%d diffs", len(d))
	}
}
