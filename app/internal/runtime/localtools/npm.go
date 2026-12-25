package localtools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Npm is the owner's own npm on this computer.
type Npm struct {
	Path     string            // the program by its real path
	Folder   string            // npm root -g
	List     List              // what is here, linked packages too
	Scopes   map[string]string // scopes with a registry of their own; "" is every name without one
	Env      []string          // what npm gets: no credential, no LUNAFOLD_*
	Registry string            // Registry; a test sets its own on 127.0.0.1
	HTTP     *http.Client

	called string    // the path that the PATH has: a version manager's program tells by it what it is
	path   []string  // every folder of the owner's PATH, also those that npm does not get
	before time.Time // the owner's own `before`, when it is stricter than his days
	days   float64   // his min-release-age, when this npm knows it

	knowsDays bool
}

var (
	// ErrNoNpm: this computer has no npm, so there is nothing to do.
	ErrNoNpm = errors.New("npm is not on this computer")
	// ErrRoot: npm runs a package's files with the rights of who starts it.
	ErrRoot = errors.New("Lunafold does not run npm as the administrator")
)

// AdminFix is npm's own advice for a folder that needs an administrator.
const AdminFix = "npm's advice: install Node.js with a version manager, such as nvm."

// lockName is a file in npm's folder while Lunafold installs there. It names the tool, and its lock lives as long as npm.
const lockName = ".lunafold-install"

// noProgram stands in for a program that npm must not start. A system without this file gives npm an error as well.
const noProgram = "/usr/bin/false"

var (
	geteuid = os.Geteuid
	now     = time.Now
	limit   = contract.NpmInstallTimeoutMs * time.Millisecond
)

// Find finds the owner's npm on the PATH of env, without folders that others may write, and reads what is here. A tool that
// a killed install left half done is taken away first.
func Find(ctx context.Context, env []string) (*Npm, error) {
	if geteuid() == 0 {
		return nil, ErrRoot
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	n := &Npm{Registry: Registry, path: filepath.SplitList(value(env, "PATH"))}
	var safe []string
	for _, dir := range n.path {
		if !safeFolder(dir) {
			continue
		}
		safe = append(safe, dir)
		file := filepath.Join(dir, "npm")
		if n.Path != "" || !isProgram(file) {
			continue
		}
		real, err := filepath.EvalSymlinks(file)
		if err != nil || !safeFolder(filepath.Dir(real)) {
			continue
		}
		n.called, n.Path = file, real
	}
	if n.Path == "" {
		return nil, ErrNoNpm
	}
	n.Env = npmEnv(env, safe)

	root, err := n.ask(ctx, "root", "-g", "--no-update-notifier")
	if err != nil {
		return nil, err
	}
	if n.Folder = strings.TrimSpace(string(root)); !filepath.IsAbs(n.Folder) {
		return nil, errors.New("npm does not say where its folder is")
	}
	asked := now()
	settings, err := n.ask(ctx, "config", "list", "-g", "--json", "--no-update-notifier")
	if err != nil {
		return nil, err
	}
	var set map[string]any
	if err := json.Unmarshal(settings, &set); err != nil {
		return nil, errors.New("npm does not say what its settings are")
	}
	n.take(set)
	// npm 11.10 to 11.14 make a date from the owner's min-release-age, and refuse --before then. Some say both, some the date
	// alone. A date of his own that is no stricter than his days counts for nothing either.
	if n.days > 0 && !n.before.Before(daysBefore(asked, n.days)) {
		n.before = time.Time{}
	}
	if !n.before.IsZero() && n.days == 0 && n.knowsDays {
		if _, err := n.ask(ctx, "root", "-g", "--no-update-notifier", n.age()); err != nil && ctx.Err() == nil {
			n.days, n.before = math.Round(now().Sub(n.before).Hours()/24*1000)/1000, time.Time{}
		}
	}
	if n.HTTP, err = client(env, set); err != nil {
		return nil, err
	}
	n.List.Tools = installed(n.Folder, n.tidy())
	return n, nil
}

// take reads the owner's npm settings that count here.
func (n *Npm) take(set map[string]any) {
	n.Scopes = map[string]string{}
	for key, v := range set {
		scope, ok := strings.CutSuffix(key, ":registry")
		if key == "registry" {
			scope, ok = "", true
		} else if !strings.HasPrefix(scope, "@") {
			ok = false
		}
		if url, _ := v.(string); ok && url != "" && strings.TrimSuffix(url, "/") != strings.TrimSuffix(Registry, "/") {
			n.Scopes[scope] = url
		}
	}
	// With a `scope`, npm asks that one's registry for every name that has none of its own.
	if scope, _ := set["scope"].(string); scope != "" {
		if url, ok := n.Scopes["@"+strings.TrimPrefix(scope, "@")]; ok {
			n.Scopes[""] = url
		}
	}
	if s, _ := set["before"].(string); s != "" {
		n.before, _ = time.Parse(time.RFC3339, s)
	}
	// npm knows min-release-age since 11.10. An older one ignores it.
	version, _ := set["npm-version"].(string)
	if n.knowsDays = semver.Compare("v"+version, "v11.10.0") >= 0; n.knowsDays {
		n.days, _ = set["min-release-age"].(float64)
	}
}

func daysBefore(t time.Time, days float64) time.Time {
	return t.Add(-time.Duration(days * 24 * float64(time.Hour)))
}

// age is the option that lets npm take only what is npmMinReleaseAgeDays old, or older when the owner's settings say so.
func (n *Npm) age() string {
	if n.days > 0 && n.before.IsZero() {
		return fmt.Sprintf("--min-release-age=%v", max(n.days, contract.NpmMinReleaseAgeDays))
	}
	before := daysBefore(now(), contract.NpmMinReleaseAgeDays)
	if !n.before.IsZero() && n.before.Before(before) {
		before = n.before
	}
	return "--before=" + before.UTC().Format(time.RFC3339)
}

// command is npm with args, in a folder that holds no settings of others.
func (n *Npm) command(ctx context.Context, lock *os.File, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, n.Path, args...)
	cmd.Args[0], cmd.Dir, cmd.Env = n.called, "/", n.Env
	inOwnGroup(cmd, lock)
	return cmd
}

func (n *Npm) ask(ctx context.Context, args ...string) ([]byte, error) {
	cmd := n.command(ctx, nil, args...)
	defer endGroup(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("npm %s: %w", args[0], err)
	}
	return out, nil
}

// Result is what became of an install.
type Result struct {
	Step Step   // Done, Wait, Held or Cannot; still Install when ctx ended
	Fix  string // the one thing the owner can do, or ""
}

// blocked says why npm can install nothing here now, or "".
func (n *Npm) blocked() (kind Kind, why, fix string) {
	switch {
	case geteuid() == 0:
		return Cannot, ErrRoot.Error(), ""
	case !mayWrite(n.Folder) || !mayWrite(binFolder(n.Folder)):
		return Cannot, "npm's folder needs an administrator here", AdminFix
	case !diskHasRoom(n.Folder):
		return Wait, NoRoom, ""
	}
	return "", "", ""
}

// NoRoom is the reason of a tool that waits until diskReservePercent of the disk is free again.
const NoRoom = "the disk is nearly full"

var errDisk = errors.New(NoRoom)

// Run installs the tool of a checked step, and only that. log gets npm's output without tokens.
func (n *Npm) Run(ctx context.Context, s Step, log io.Writer) (r Result) {
	end := func(kind Kind, why string, wait time.Duration) Result {
		s.Kind, s.Why, s.At = kind, why, time.Time{}
		if wait > 0 {
			s.At = now().Add(wait)
		}
		return Result{Step: s}
	}
	if s.Kind != Install || ctx.Err() != nil {
		return Result{Step: s}
	}
	if why := refuse(s.Tool); why != "" {
		return end(Cannot, why, 0)
	}
	if kind, why, fix := n.blocked(); kind != "" {
		r := end(kind, why, hours(0))
		if kind == Cannot {
			r = end(kind, why, aDay())
		}
		r.Fix = fix
		return r
	}
	if err := os.MkdirAll(n.Folder, 0o755); err != nil {
		return end(Wait, "npm's folder cannot be made", 0)
	}
	lock, err := takeLock(filepath.Join(n.Folder, lockName))
	if errors.Is(err, errBusy) {
		return end(Wait, "another Lunafold installs a tool here now", hours(0))
	} else if err != nil {
		return end(Wait, "npm's folder cannot be written", 0)
	}
	defer func() {
		_ = os.Remove(lock.Name())
		_ = lock.Close()
	}()
	n.sweep(lock) // what a kill left since Find
	if v := versionIn(n.Folder, s.Name); v != "" {
		s.Version = v
		return end(Done, "", 0) // it came meanwhile
	}
	if err := errors.Join(lock.Truncate(0), writeAt(lock, s.Name), lock.Sync()); err != nil {
		return end(Wait, "npm's folder cannot be written", 0)
	}

	limited, cancelLimit := context.WithTimeout(ctx, limit)
	defer cancelLimit()
	run, stop := context.WithCancelCause(limited)
	watched := make(chan struct{})
	defer func() {
		stop(nil)
		<-watched
	}()
	go func() {
		defer close(watched)
		for tick := time.NewTicker(time.Second); ; {
			select {
			case <-run.Done():
				tick.Stop()
				return
			case <-tick.C:
				if !diskHasRoom(n.Folder) {
					stop(errDisk)
				}
			}
		}
	}()
	out := &logWriter{to: log}
	fmt.Fprintf(log, "=== %s npm install -g %s@%s\n", now().UTC().Format(time.RFC3339), s.Name, s.Version)
	// npm 10 runs a git dependency's scripts in spite of --ignore-scripts, and links its commands. So npm says first what
	// it would take, in an empty folder, and it gets neither git nor a shell.
	plan, err := os.MkdirTemp("", "lunafold-npm-")
	if err != nil {
		return end(Wait, "a temporary folder cannot be made", 0)
	}
	defer os.RemoveAll(plan)
	age := n.age() // one date, so that both take the same
	install := func(dir string, args ...string) error {
		cmd := n.command(run, lock, append(args, "--ignore-scripts", "--git="+noProgram, "--script-shell="+noProgram,
			"--registry="+n.Registry, age, "--no-update-notifier", s.Name+"@"+s.Version)...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, out, out
		defer out.flush()
		defer endGroup(cmd)
		return cmd.Run()
	}
	if err = os.WriteFile(filepath.Join(plan, "package.json"), []byte("{}"), 0o600); err == nil {
		// The rest of them is there against settings that keep npm from writing it all down: the owner's, and npm 12's own, with
		// which it does not even open a package that brings others in its file. refusePlan looks at every address.
		err = install(plan, "install", "--package-lock-only", "--lockfile-version=3", "--no-global", "--location=project", "--save",
			"--no-omit-lockfile-registry-resolved", "--allow-remote=all")
	}
	if err == nil {
		if why := n.refusePlan(plan); why != "" {
			return end(Cannot, why, aDay())
		}
		if err = install("/", "install", "-g"); err == nil && versionIn(n.Folder, s.Name) == s.Version {
			return end(Done, "", 0)
		}
	}
	n.sweep(lock)
	switch {
	case ctx.Err() != nil:
		return Result{Step: s}
	case errors.Is(context.Cause(run), errDisk):
		return end(Wait, errDisk.Error(), hours(0))
	case limited.Err() != nil:
		return end(Wait, "npm took too long", 0)
	case err == nil:
		return end(Wait, "npm did not put it into its folder", 0)
	case out.refused:
		return end(Cannot, elsewhere, aDay())
	}
	return n.failed(end, out.code)
}

// refusePlan says why npm's plan in folder is not carried out, or "". Each package must come from the registry itself: not from
// git, from another address or from a folder.
func (n *Npm) refusePlan(folder string) string {
	var plan struct {
		Packages map[string]struct {
			Resolved string `json:"resolved"`
			InBundle bool   `json:"inBundle"`
		} `json:"packages"`
	}
	data, err := os.ReadFile(filepath.Join(folder, "package-lock.json"))
	if err != nil || json.Unmarshal(data, &plan) != nil || len(plan.Packages) < 2 { // npm 6, for one
		return "this computer's npm does not say what it would install"
	}
	for place, p := range plan.Packages {
		// One that is in the file of another has no address. npm says inBundle of some that have one too.
		if place != "" && !(p.InBundle && p.Resolved == "") && !strings.HasPrefix(p.Resolved, n.Registry) {
			return elsewhere
		}
	}
	return ""
}

// failed says what npm's error code means.
func (n *Npm) failed(end func(Kind, string, time.Duration) Result, code string) Result {
	switch code {
	case "ETARGET":
		return end(Wait, "it, or something it needs, is too new", aDay())
	case "E404":
		return end(Cannot, "npm's public registry does not have it, or something it needs", aDay())
	case "EBADPLATFORM":
		return end(Cannot, "it is not made for this computer", aDay())
	case "EBADENGINE":
		return end(Cannot, "it needs another version of Node.js", aDay())
	case "EEXIST":
		return end(Held, "it adds a command that this computer has already", aDay())
	case "EALLOWGIT", "EALLOWREMOTE", "EALLOWFILE", "EALLOWDIRECTORY": // npm 12
		return end(Cannot, elsewhere, aDay())
	case "ENOSPC":
		return end(Wait, "the disk is full", 0)
	case "ENOTFOUND", "EAI_AGAIN", "ECONNREFUSED", "ECONNRESET", "ETIMEDOUT", "ERR_SOCKET_TIMEOUT", "ENETUNREACH", "EHOSTUNREACH",
		"E429", "E500", "E502", "E503", "E504":
		return end(Wait, noAnswer, 0)
	case "":
		return end(Wait, "npm could not install it", 0)
	}
	return end(Wait, "npm could not install it ("+code+")", 0)
}

// tidy takes away what a killed install left, and returns the name of a tool that is on its way now, or "".
func (n *Npm) tidy() (busy string) {
	file := filepath.Join(n.Folder, lockName)
	if _, err := os.Lstat(file); err != nil {
		return ""
	}
	lock, err := takeLock(file)
	if errors.Is(err, errBusy) {
		name, _ := os.ReadFile(file)
		return string(name)
	} else if err != nil {
		return ""
	}
	n.sweep(lock)
	_ = os.Remove(file)
	_ = lock.Close()
	return ""
}

// sweep takes away the tool that lock names, when it is not complete: npm links its commands last.
func (n *Npm) sweep(lock *os.File) {
	text := make([]byte, 512)
	size, _ := lock.ReadAt(text, 0)
	name := string(text[:size])
	if !nameRe.MatchString(name) {
		return
	}
	dir := filepath.Join(n.Folder, filepath.FromSlash(name))
	st, err := os.Lstat(dir)
	if err == nil && !st.IsDir() || err == nil && n.complete(dir) {
		return
	}
	bin := binFolder(n.Folder)
	links, _ := os.ReadDir(bin)
	for _, l := range links {
		file := filepath.Join(bin, l.Name())
		if inside(target(file), dir) {
			_ = os.Remove(file)
		}
	}
	_ = os.RemoveAll(dir)
	if strings.Contains(name, "/") {
		_ = os.Remove(filepath.Dir(dir)) // only when it is empty
	}
}

func (n *Npm) complete(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return false
	}
	var p manifest
	if json.Unmarshal(data, &p) != nil {
		return false
	}
	bins, _ := p.bins(nil)
	for name := range bins {
		file := filepath.Join(binFolder(n.Folder), name)
		if !inside(target(file), dir) || !isProgram(file) {
			return false
		}
	}
	return len(bins) > 0
}

// target is where a link leads, or "".
func target(link string) string {
	to, err := os.Readlink(link)
	if err == nil && !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(link), to)
	}
	return to
}

func inside(file, dir string) bool {
	return strings.HasPrefix(filepath.Clean(file), filepath.Clean(dir)+string(filepath.Separator))
}

// installed reads npm's folder. A package that is on its way counts as missing.
func installed(folder, busy string) (tools []Tool) {
	names := func(dir string) (out []string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), ".") {
				out = append(out, e.Name())
			}
		}
		return out
	}
	for _, name := range names(folder) {
		all := []string{name}
		if strings.HasPrefix(name, "@") {
			all = nil
			for _, sub := range names(filepath.Join(folder, name)) {
				all = append(all, name+"/"+sub)
			}
		}
		for _, name := range all {
			if v := versionIn(folder, name); v != "" && name != busy {
				tools = append(tools, Tool{Name: name, Version: v})
			}
		}
	}
	return tools
}

// versionIn is the version of a package in npm's folder: "" for none, "0.0.0" for one that does not say.
func versionIn(folder, name string) string {
	dir := filepath.Join(folder, filepath.FromSlash(name))
	if _, err := os.Lstat(dir); err != nil {
		return ""
	}
	data, _ := os.ReadFile(filepath.Join(dir, "package.json"))
	var p struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &p) != nil || p.Version == "" {
		return "0.0.0"
	}
	return p.Version
}

func writeAt(f *os.File, text string) error {
	_, err := f.WriteAt([]byte(text), 0)
	return err
}

// safeFolder reports whether a folder of the PATH counts: not a relative one, not one that everyone may write or put another
// one in the place of, not a project's node_modules/.bin, and not one of Windows inside WSL. Whose it is does not count, and
// one that a group may write does: Homebrew's belongs to the user who installed it, and to the administrators.
func safeFolder(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	st, err := os.Stat(real)
	return err == nil && st.IsDir() && st.Mode().Perm()&0o002 == 0 && !projectBin(real) && !(inWSL() && drivesRe.MatchString(real)) &&
		!swappable(dir) && !swappable(real)
}

// swappable reports whether everyone may rename a folder on the way to file. In a sticky one, such as /tmp, only its owner may.
func swappable(file string) bool {
	for dir := filepath.Dir(filepath.Clean(file)); ; dir = filepath.Dir(dir) {
		if st, err := os.Stat(dir); err != nil || st.Mode().Perm()&0o002 != 0 && st.Mode()&os.ModeSticky == 0 {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

func projectBin(dir string) bool {
	return filepath.Base(dir) == ".bin" && filepath.Base(filepath.Dir(dir)) == "node_modules"
}

var drivesRe = regexp.MustCompile(`^/mnt/[a-z](/|$)`)

func inWSL() bool {
	release, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return bytes.Contains(bytes.ToLower(release), []byte("microsoft"))
}

func isProgram(file string) bool {
	st, err := os.Stat(file)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 && st.Mode().Perm()&0o002 == 0
}

func value(env []string, name string) (v string) {
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val // the last one counts, as for a program that exec starts
		}
	}
	return v
}

// npmEnv is what npm gets of env: where it is, the proxy, the owner's npm settings and those of his version manager. No
// key and no token: nobody started this npm.
func npmEnv(env, path []string) []string {
	out := []string{"PATH=" + strings.Join(path, string(filepath.ListSeparator))}
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		switch {
		case agentstate.IsSecretName(name) || contract.HoldsAgentCredential(name) || strings.Contains(name, "//"):
		case slices.Contains([]string{"HOME", "USER", "LOGNAME", "LANG", "TMPDIR", "N_PREFIX"}, name),
			slices.ContainsFunc([]string{"LC_", "XDG_", "NPM_CONFIG_", "NVM_", "FNM_", "VOLTA_", "ASDF_", "MISE_"},
				func(p string) bool { return strings.HasPrefix(upper, p) }):
			out = append(out, kv)
		}
	}
	return append(out, contract.NpmPassthroughEnv(env)...)
}

var (
	npmCodeRe = regexp.MustCompile(`^npm (?:error|ERR!) code ([A-Z0-9_]+)`)
	authRe    = regexp.MustCompile(`(?i)((?:_authToken|_auth|_password|bearer)["']?[ =:]+)\S+`)
)

// logWriter writes npm's output line by line without tokens, and keeps npm's error code. refused: npm wanted git or a shell.
type logWriter struct {
	to      io.Writer
	rest    []byte
	code    string
	refused bool
}

func (w *logWriter) Write(p []byte) (int, error) {
	w.rest = append(w.rest, p...)
	for {
		line, rest, ok := bytes.Cut(w.rest, []byte("\n"))
		if !ok {
			break
		}
		w.line(string(line))
		w.rest = rest
	}
	if len(w.rest) > contract.JsonBodyMaxBytes { // no line of a log
		w.rest = nil
	}
	return len(p), nil
}

func (w *logWriter) flush() {
	if len(w.rest) > 0 {
		w.line(string(w.rest))
		w.rest = nil
	}
}

func (w *logWriter) line(s string) {
	if m := npmCodeRe.FindStringSubmatch(s); m != nil && w.code == "" {
		w.code = m[1]
	}
	w.refused = w.refused || strings.Contains(s, noProgram)
	s, _ = agentstate.StripURLCredentials(s)
	s = authRe.ReplaceAllString(s, "${1}[redacted]")
	s, _ = agentstate.RedactText(s)
	fmt.Fprintln(w.to, s)
}
