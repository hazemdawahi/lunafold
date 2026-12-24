package claude

import (
	"io"
	"os"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// What Claude Code does differently on a PC, as plain functions that run on every system. Nothing calls them yet.

// WindowsTmpRoot is Claude Code's temp root there: <CLAUDE_CODE_TMPDIR>\claude, else \claude in the folder that Node.js
// takes (os.tmpdir). There is no user id in it. "" when env names no folder.
func WindowsTmpRoot(env []string) string {
	base := lookupEnvFold(env, "CLAUDE_CODE_TMPDIR")
	if !onDrive(base) {
		base = lookupEnvFold(env, "TEMP")
	}
	if base == "" {
		base = lookupEnvFold(env, "TMP")
	}
	if base == "" {
		root := lookupEnvFold(env, "SystemRoot")
		if root == "" {
			root = lookupEnvFold(env, "windir")
		}
		if root == "" {
			return ""
		}
		base = root + `\temp`
	}
	return strings.TrimRight(strings.ReplaceAll(base, "/", `\`), `\`) + `\claude`
}

func onDrive(p string) bool {
	return len(p) > 2 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// FindOnWindows finds the claude.exe to run, folder by folder of env's PATH: the one in it, else the one in the npm package
// behind a claude.cmd there. The .cmd itself is never run: cmd.exe would read the arguments again. Last comes the folder
// of Claude Code's own installer, which does not add it to PATH. What isProgram (IsWindowsProgram) refuses is passed over:
// an old Claude Desktop puts a Claude.exe first on PATH that no program can open.
func FindOnWindows(env []string, isProgram func(path string) bool) (string, error) {
	const inPackage = `@anthropic-ai\claude-code\bin\claude.exe`
	for _, dir := range strings.Split(lookupEnvFold(env, "PATH"), ";") {
		dir = strings.TrimRight(strings.Trim(strings.TrimSpace(dir), `"`), `\/`) + `\`
		if !onDrive(dir) && !strings.HasPrefix(dir, `\\`) {
			continue // it depends on the folder that a program stands in
		}
		for _, in := range []string{`claude.exe`, `node_modules\` + inPackage, `..\` + inPackage} { // a project's node_modules\.bin
			if isProgram(dir + in) {
				return dir + in, nil
			}
		}
	}
	if home := lookupEnvFold(env, "USERPROFILE"); home != "" && isProgram(home+`\.local\bin\claude.exe`) {
		return home + `\.local\bin\claude.exe`, nil
	}
	return "", contract.Errorf(contract.CodeAgentStartFailed, "claude.exe not found on PATH")
}

// IsWindowsProgram: the file begins as every .exe does. npm 12 leaves a text file of that name where the package's
// install script did not run.
func IsWindowsProgram(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [2]byte
	_, err = io.ReadFull(f, b[:])
	return err == nil && string(b[:]) == "MZ"
}

// windowsManagedSettings is the settings file of a PC's administrator.
func windowsManagedSettings(env []string) string {
	dir := lookupEnvFold(env, "ProgramFiles")
	if dir == "" {
		dir = `C:\Program Files`
	}
	return dir + `\ClaudeCode\managed-settings.json`
}

// isLunafoldProgram: path names the lunafold program of any system. Settings go from one system to another, so every
// device knows both forms.
func isLunafoldProgram(path string) bool {
	name := path[strings.LastIndexAny(path, `\/`)+1:]
	return strings.EqualFold(name, "lunafold") || strings.EqualFold(name, "lunafold.exe")
}

// sameProjectDir is the folder in names, those of <config dir>\projects, that is want on a disk without regard to case;
// want when there is none. Claude Code keeps the letters that the working folder was typed with.
func sameProjectDir(names []string, want string) string {
	found := want
	for _, n := range names {
		if n == want {
			return want
		}
		if found == want && strings.EqualFold(n, want) {
			found = n
		}
	}
	return found
}

// lookupEnvFold is lookupEnv without regard to the name's case, as Windows looks a variable up. The last one counts, as in
// os/exec.
func lookupEnvFold(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}
