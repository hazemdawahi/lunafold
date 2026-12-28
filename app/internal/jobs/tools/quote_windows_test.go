package tools

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// sayArgs makes this test program one that prints its arguments and does nothing else.
const sayArgs = "LUNAFOLD_TEST_SAY_ARGS"

func init() {
	if os.Getenv(sayArgs) == "1" {
		if err := json.NewEncoder(os.Stdout).Encode(os.Args[1:]); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}
}

// Each line of the table through a real cmd.exe: the program gets the word that the person typed, straight and also through a
// .cmd that hands its line on, as npm does.
func TestWindowsQuoteThroughCmd(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The program is this one, so nothing is copied: only the .cmd lies in a folder whose name needs quotes.
	dir := filepath.Join(t.TempDir(), "my tools (x86)")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(dir, "say.cmd")
	if err := os.WriteFile(through, []byte("@\""+self+"\" %*\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gets := func(program string, words []string) {
		t.Helper()
		line, err := Quote(string(contract.OSWindows), append([]string{filepath.ToSlash(program)}, words...))
		if err != nil {
			t.Errorf("%q: %v", words, err)
			return
		}
		out, err := inCmd(dir, line)
		var got []string
		if err != nil || json.Unmarshal(out, &got) != nil || !slices.Equal(got, words) {
			t.Errorf("%s\ngave %q, want %q (%v)\n%s", line, got, words, err, out)
		}
	}
	for _, program := range []string{self, through} {
		all := []string{}
		for _, q := range quotedForPC {
			if q.line == "" {
				continue
			}
			gets(program, []string{"before", q.word, "behind"}) // what a word does to the next one is seen too
			gets(program, []string{q.word})
			all = append(all, q.word)
		}
		gets(program, all)
	}
	// A .cmd that hands on only its first word: a = or a , would end that one, were it not in quotes.
	if err := os.WriteFile(through, []byte("@\""+self+"\" %1\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"KEY=value", "1,2,3", "data/raw", "/c"} {
		gets(through, []string{word})
	}
}

// The commands of cmd.exe itself take what follows a / for a switch, also in the middle of a word: without quotes the first line
// fails, and the second deletes all of runs.
func TestWindowsQuoteForTheCommandsOfCmd(t *testing.T) {
	dir := t.TempDir()
	run := func(words ...string) {
		t.Helper()
		line, err := Quote(string(contract.OSWindows), words)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := inCmd(dir, line); err != nil {
			t.Fatalf("%s: %v\n%s", line, err, out)
		}
	}
	there := func(p string) bool {
		_, err := os.Stat(filepath.Join(dir, p))
		return err == nil
	}
	run("mkdir", "runs/s/deep", "runs/keep")
	if !there("runs/s/deep") || !there("runs/keep") {
		t.Fatal("mkdir made other folders")
	}
	run("rd", "/s", "/q", "runs/s")
	if there("runs/s") || !there("runs/keep") {
		t.Error("rd deleted another folder")
	}
}

// inCmd runs line in dir as a job's keeper does, and gives what it printed.
func inCmd(dir, line string) ([]byte, error) {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + line + `"`}
	cmd.Dir, cmd.Env = dir, append(os.Environ(), sayArgs+"=1")
	return cmd.Output()
}
