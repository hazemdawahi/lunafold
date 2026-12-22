package machinepower

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// passed are the variables of its own environment that the daemon hands to a tool, beside a proxy's and PATH. files name a
// program or a file of the tool's, and one in a linked folder is left out: other machines write there. fixed are set for
// every tool: no question, no pager, no colour, plain messages, no upgrade and no log of its own (power.md §5.3, rule 4).
var (
	passed = []string{"HOME", "USER", "LOGNAME", "TMPDIR", "LANG", "LC_ALL"}
	files  = []string{
		"AWS_CA_BUNDLE", "REQUESTS_CA_BUNDLE", "SSL_CERT_FILE", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
		"CLOUDSDK_CONFIG", "CLOUDSDK_PYTHON", "AZURE_CONFIG_DIR", "HCLOUD_CONFIG",
	}
	fixed = []string{
		"NO_COLOR=1", "AWS_PAGER=", "AWS_CLI_AUTO_PROMPT=off", "AWS_CLI_ERROR_FORMAT=legacy", "CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		"CLOUDSDK_COMPONENT_MANAGER_DISABLE_UPDATE_CHECK=1", "AZURE_CORE_ONLY_SHOW_ERRORS=true", "AZURE_CORE_NO_COLOR=true",
		"AZURE_CORE_SURVEY_MESSAGE=false", "AZURE_AUTO-UPGRADE_ENABLE=false", "AZURE_LOGGING_ENABLE_LOG_FILE=false",
	}
)

func (r *Runner) environment(a contract.PowerAction) []string {
	out := append(contract.NpmPassthroughEnv(r.o.Environ), fixed...)
	for _, name := range slices.Concat(passed, files) {
		v := r.getenv(name)
		if v == "" || slices.Contains(files, name) && strings.Contains(v, "/") && r.follow(v) == "" {
			continue
		}
		out = append(out, name+"="+v)
	}
	if a == makeKey {
		// The owner can have aws keep each answer in a file, and the new key is in one. aws cannot open a folder as that
		// file, says so and goes on.
		out = append(out, "AWS_CLI_HISTORY_FILE=/")
	}
	return append(out, "PATH="+strings.Join(r.folders(), string(filepath.ListSeparator)))
}

func (r *Runner) getenv(name string) string {
	for _, kv := range r.o.Environ {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// folders are the absolute folders of PATH outside the linked ones. Tools are looked for there, and get them as their
// own PATH, because what they start must not come from another machine either.
func (r *Runner) folders() []string {
	return slices.DeleteFunc(filepath.SplitList(r.getenv("PATH")), func(dir string) bool { return r.follow(dir) == "" })
}

// look finds a provider's tool, the first of its name in the folders of PATH that may run.
func (r *Runner) look(p contract.HostProvider) (string, error) {
	row, _ := contract.PowerProviderOf(p)
	for _, dir := range r.folders() {
		tool := filepath.Join(dir, row.Tool)
		if _, err := r.program(tool); err == nil {
			return tool, nil
		}
	}
	return "", contract.PowerError{Class: contract.PowerNoTool, Message: row.Tool}
}

// program returns the file that a tool's path leads to when it is a program that may run (power.md §5.3, rule 1). A script
// runs through the program that its first line names, so that one may not lie in a linked folder either.
func (r *Runner) program(tool string) (string, error) {
	file := r.follow(tool)
	st, err := os.Stat(file)
	if err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
		if by := interpreter(file); by == "" || r.follow(by) != "" {
			return file, nil
		}
	}
	return "", contract.PowerError{Class: contract.PowerNoTool, Message: filepath.Base(tool)}
}

// interpreter is the program in the first line of a script ("#!/usr/bin/python3 -I"), "" for a file that is no script.
func interpreter(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	start := make([]byte, 512)
	n, _ := io.ReadFull(f, start)
	line, _, _ := strings.Cut(string(start[:n]), "\n")
	if words := strings.Fields(strings.TrimPrefix(line, "#!")); strings.HasPrefix(line, "#!") && len(words) > 0 {
		return words[0]
	}
	return ""
}

// follow walks an absolute path one step at a time, through every link, and returns where it ends: "" when a step is
// in a linked folder, where other machines write, or does not exist. It compares the folders themselves and not their
// names, because a Mac's disk takes a name in upper or lower case.
func (r *Runner) follow(path string) string {
	var linked []os.FileInfo
	for _, dir := range r.o.Linked() {
		if st, err := os.Stat(dir); err == nil {
			linked = append(linked, st)
		}
	}
	const separator = string(filepath.Separator)
	at, steps := separator, strings.Split(path, separator)
	for links := 0; filepath.IsAbs(path) && links < 40; {
		if len(steps) == 0 {
			return at
		}
		step := filepath.Join(at, steps[0]) // also "", "." and ".."
		steps = steps[1:]
		st, err := os.Lstat(step)
		if err != nil || slices.ContainsFunc(linked, func(l os.FileInfo) bool { return os.SameFile(l, st) }) {
			return ""
		}
		if st.Mode()&os.ModeSymlink == 0 {
			at = step
			continue
		}
		links++
		target, err := os.Readlink(step)
		if err != nil {
			return ""
		}
		if filepath.IsAbs(target) {
			at = separator
		}
		steps = append(strings.Split(target, separator), steps...)
	}
	return ""
}
