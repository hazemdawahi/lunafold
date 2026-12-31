package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agents/toolentry"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// claudeFiles is Claude Code's adapter with a settings file.
type claudeFiles struct {
	*fakes.Adapter
	file string
}

func (c claudeFiles) ToolFile() string   { return c.file }
func (c claudeFiles) ToolFileHeld() bool { return false }

// `lunafold hooks install` and `uninstall` with the agents that are there. An agent's file that cannot be changed is a line on
// stderr, and the hooks are installed all the same.
func TestHooksInstallWritesTheTools(t *testing.T) {
	was := toolentry.Asked
	t.Cleanup(func() { toolentry.Asked = was })
	r := newRig(t, true)
	claude, codex := filepath.Join(r.home, ".claude.json"), filepath.Join(r.home, ".codex", "config.toml")
	hooks := func(verb string, more ...string) (string, string) {
		t.Helper()
		e, out, errOut := r.env("", "hooks", verb)
		e.Environ = append(e.Environ, more...)
		e.Components.Adapter = func(contract.DeviceKind, string, string) (contract.AgentAdapter, error) {
			return claudeFiles{r.adapter, claude}, nil
		}
		if code := Run(context.Background(), e); code != exitOK {
			t.Fatalf("%s: %d %s", verb, code, errOut)
		}
		return out.String(), errOut.String()
	}
	text := func(path string) string {
		raw, _ := os.ReadFile(path)
		return string(raw)
	}
	put := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// The list as it ships: not a word, and not a file.
	put(filepath.Join(r.home, ".claude", "settings.json"), "{}")
	put(codex, "# mine\n")
	for _, verb := range []string{"install", "uninstall"} {
		if out, errOut := hooks(verb); strings.Contains(out, "tools") || errOut != "" || text(claude) != "" || text(codex) != "# mine\n" {
			t.Fatalf("%s with an empty list: %q %q", verb, out, errOut)
		}
	}

	toolentry.Asked = []string{"claude", "codex"}
	program := filepath.Join(r.home, ".lunafold", "bin", "lunafold")
	if runtime.GOOS == "windows" {
		program = strings.ReplaceAll(program+".exe", `\`, `\\`)
	}
	if out, errOut := hooks("install"); !strings.HasSuffix(out, "Lunafold's tools are in Claude Code and Codex\n") || errOut != "" {
		t.Fatalf("install: %q %q", out, errOut)
	}
	if !strings.Contains(text(claude), program) || !strings.Contains(text(codex), program) {
		t.Fatalf("%s\n%s", text(claude), text(codex))
	}
	// Without config.json, which a cut setup leaves behind, the book still knows them.
	if err := os.Rename(filepath.Join(r.home, ".lunafold", "config.json"), filepath.Join(r.home, "config.json")); err != nil {
		t.Fatal(err)
	}
	e, out, _ := r.env("", "hooks", "uninstall")
	if code := Run(context.Background(), e); code == exitOK || !strings.Contains(out.String(), "Lunafold's tools are out of ") {
		t.Fatalf("uninstall without settings: %d %q", code, out)
	}
	if text(claude) != "" || text(codex) != "# mine\n" {
		t.Fatalf("left: %s\n%s", text(claude), text(codex))
	}
	if err := os.Rename(filepath.Join(r.home, "config.json"), filepath.Join(r.home, ".lunafold", "config.json")); err != nil {
		t.Fatal(err)
	}

	// CODEX_HOME, and a Claude that has only its program so far.
	if err := os.RemoveAll(filepath.Join(r.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	name := "claude"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	put(filepath.Join(r.home, "programs", name), "#!/bin/sh\n")
	put(filepath.Join(r.home, "own", "config.toml"), "broken")
	out2, errOut := hooks("install", "CODEX_HOME="+filepath.Join(r.home, "own"), "PATH="+filepath.Join(r.home, "programs"))
	if !strings.HasSuffix(out2, "Lunafold's tools are in Claude Code\n") || !strings.HasPrefix(errOut, "Codex did not get Lunafold's tools: ") || strings.Count(errOut, "\n") != 1 {
		t.Fatalf("install: %q %q", out2, errOut)
	}
	if text(codex) != "# mine\n" {
		t.Fatal("the other folder of Codex changed")
	}
}

// `lunafold help` names the line for each agent whose command is on the PATH, and only where the program that the line names is
// there. A folder of the PATH that is not absolute does not count, and nothing is started or written.
func TestHelpNamesTheLineOfEachAgent(t *testing.T) {
	r := newRig(t, true)
	bin := filepath.Join(r.home, "tools")
	put := func(dir, name string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("no program"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	help := func(path string) string {
		t.Helper()
		e, _, errOut := r.env("", "help")
		e.Environ = append(e.Environ, "PATH="+path, "PATHEXT=.EXE")
		if code := Run(t.Context(), e); code != exitOK {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		return errOut.String()
	}
	typed := "~/.lunafold/bin/lunafold"
	if runtime.GOOS == "windows" {
		if typed = filepath.Join(r.home, ".lunafold", "bin", "lunafold.exe"); strings.ContainsAny(typed, " ~()") {
			typed = `"` + typed + `"`
		}
	}
	claude := "Let Claude Code use your other machines: claude mcp add --scope user lunafold -- " + typed + " mcp\n"
	codex := "Let Codex use your other machines: codex mcp add lunafold -- " + typed + " mcp\n"

	put(bin, "claude")
	if got := help(bin); strings.Contains(got, "mcp add") {
		t.Errorf("without the program:\n%s", got)
	}
	put(filepath.Join(r.home, ".lunafold", "bin"), "lunafold")
	if got := help(bin); !strings.HasSuffix(got, claude) || strings.Contains(got, "codex") {
		t.Errorf("with Claude Code:\n%s", got)
	}
	put(bin, "codex")
	if got := help(bin); !strings.HasSuffix(got, claude+codex) {
		t.Errorf("with both:\n%s", got)
	}
	t.Chdir(r.home)
	if got := help("tools"); strings.Contains(got, "mcp add") {
		t.Errorf("a folder of the PATH that is not absolute:\n%s", got)
	}
	for _, name := range []string{".claude.json", ".claude", ".codex"} {
		if _, err := os.Lstat(filepath.Join(r.home, name)); err == nil {
			t.Errorf("%s was made", name)
		}
	}
}

// In WSL2 the PATH ends with the folders of Windows. An agent there has its settings in Windows, where the line's path leads nowhere.
func TestAnAgentOfWindowsIsNotOnThePathOfWSL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no WSL2 inside of it")
	}
	got := toolFolders("/usr/bin:tools::/mnt/c/Users/ana/AppData/Roaming/npm:/mnt/d:/mnt/data/bin")
	if want := []string{"/usr/bin", "/mnt/data/bin"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
