//go:build !windows

package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// What a window runs is one command, whatever is in its words.
func TestTheWindow(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	program := filepath.Join(dir, "it's lunafold")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > '"+args+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "sign-in.command")
	if err := os.WriteFile(script, windowScript([]string{program, "agent", "login", "x", "--with=a'b $(touch y); z"}), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if b, _ := os.ReadFile(args); string(b) != "agent\nlogin\nx\n--with=a'b $(touch y); z\n" {
		t.Fatalf("the program got %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "y")); err == nil {
		t.Fatal("a word ran as a command")
	}

	argv := []string{"/opt/lunafold", "agent", "login", "x"}
	screen := func(name string) string {
		if name == "DISPLAY" {
			return ":0"
		}
		return ""
	}
	only := func(names ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			if slices.Contains(names, name) {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		}
	}
	none := func(string) string { return "" }
	for _, c := range []struct {
		goos   string
		getenv func(string) string
		find   func(string) (string, error)
		want   []string
	}{
		{"darwin", none, only(), []string{"/usr/bin/open", "-a", "Terminal", script}},
		{"linux", none, only("xterm"), nil}, // nobody sits in front of it
		{"linux", screen, only(), nil},
		{"linux", screen, only("xterm", "gnome-terminal"), append([]string{"/usr/bin/gnome-terminal", "--"}, argv...)},
	} {
		if got := windowCommand(c.goos, c.getenv, c.find, script, argv); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.goos, got, c.want)
		}
	}
}
