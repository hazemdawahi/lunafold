package claude

import (
	"runtime"
	"strings"
)

// What Claude Code does differently on a PC, as plain functions that run on every system.

// foldsVars: this system tells the names of two variables apart by more than the case of their letters. A test changes it.
var foldsVars = runtime.GOOS == "windows"

// varName is the name of a variable as it is compared here. Every name that Lunafold asks for is in capitals.
func varName(name string) string {
	if foldsVars {
		return strings.ToUpper(name)
	}
	return name
}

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
