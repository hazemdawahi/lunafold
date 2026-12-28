package profiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Found is an agent whose program is on this computer.
type Found struct {
	Kind string
	// Path is the program where the PATH has it. A link is not followed: a version manager's works only under its own name.
	Path string
	// Version is what the program says; "" for an agent of the person's, which is not asked, and with Err.
	Version string
	// TooOld: below find.minVersion, or the version is not known (Err says why). Such a program is not started.
	TooOld bool
	// TooNew: a later major version than find.testedUpTo. No web page starts it.
	TooNew bool
	Err    error
}

// Scanner finds the agents' programs on a laptop.
type Scanner struct {
	path  string
	home  string
	clock contract.Clock
	goos  string
	// spaces are the folders that Lunafold syncs: another device, or a web page, can put a program there.
	spaces func() []string
	// drives matches the folders of Windows' drives inside WSL, where a program is the Windows build; nil anywhere else.
	drives *regexp.Regexp

	mu    sync.Mutex
	looks map[string]look // the last one per kind
}

// look is one look for one agent.
type look struct {
	at    time.Time
	find  contract.ProfileFind
	stamp string // the file that said found.Version
	found Found  // no Path: this computer does not have it
}

// NewScanner returns a Scanner for the folders of path, the owner's own PATH, and after them those of the makers'
// installers. spaces returns the folders that Lunafold syncs, which hold no program that counts.
func NewScanner(path string, spaces func() []string, clock contract.Clock) *Scanner {
	home, _ := os.UserHomeDir()
	s := &Scanner{path: path, home: home, spaces: spaces, clock: clock, goos: runtime.GOOS, looks: map[string]look{}}
	if release, _ := os.ReadFile("/proc/sys/kernel/osrelease"); strings.Contains(strings.ToLower(string(release)), "microsoft") {
		s.drives = regexp.MustCompile(`^/mnt/[a-z](/|$)`)
	}
	return s
}

// Scan returns the agents of ps that this computer has, in the order of ps. It looks for each at most once per agentScanMs,
// and asks a program for its version again only when its file changed or the last answer did not do.
func (s *Scanner) Scan(ctx context.Context, ps []contract.AgentProfile) []Found {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	looks := make([]look, len(ps))
	var wg sync.WaitGroup
	for i, p := range ps {
		old, ok := s.looks[p.Kind]
		if ok && now.Sub(old.at) < contract.AgentScanMs*time.Millisecond && reflect.DeepEqual(old.find, p.Find) {
			looks[i] = old
			continue
		}
		wg.Go(func() { looks[i] = s.look(ctx, p, old, now) })
	}
	wg.Wait()
	var out []Found
	for i, l := range looks {
		if ctx.Err() == nil { // else a version may be missing only because the caller stopped waiting
			s.looks[ps[i].Kind] = l
		}
		if l.found.Path != "" {
			out = append(out, l.found)
		}
	}
	return out
}

var firstVersion = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

func (s *Scanner) look(ctx context.Context, p contract.AgentProfile, old look, now time.Time) look {
	l := look{at: now, find: p.Find, found: Found{Kind: p.Kind, Path: s.where(p)}}
	f := &l.found
	if f.Path == "" || len(p.Find.VersionArgs) == 0 {
		return l
	}
	if st, err := os.Stat(f.Path); err == nil {
		l.stamp = fmt.Sprintf("%s %d %d", f.Path, st.Size(), st.ModTime().UnixNano())
	}
	if l.stamp == old.stamp && !old.found.TooOld {
		l.found = old.found
		return l
	}
	var out bytes.Buffer
	if f.Err = run(ctx, append([]string{f.Path}, p.Find.VersionArgs...), s.env(), &out); f.Err == nil {
		if f.Version = firstVersion.FindString(out.String()); f.Version == "" {
			f.Err = errors.New("it printed no version")
		}
	}
	f.TooOld = semver.Compare("v"+f.Version, "v"+p.Find.MinVersion) < 0 // no version is below every version
	f.TooNew = semver.Compare(semver.Major("v"+f.Version), semver.Major("v"+p.Find.TestedUpTo)) > 0
	return l
}

// env is what a program gets that is asked for its version. Nobody started that program, so it sees no key and no token, and
// what it is written in, such as node, comes from the folders that count too.
func (s *Scanner) env() []string {
	needs := []string{"HOME", "USER", "LOGNAME", "LANG", "TMPDIR", // and what no program of Windows starts without
		"USERPROFILE", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT", "SYSTEMDRIVE", "COMSPEC", "PATHEXT", "TEMP", "TMP"}
	out := []string{"PATH=" + s.safePath()}
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); slices.Contains(needs, strings.ToUpper(name)) || strings.HasPrefix(name, "LC_") {
			out = append(out, kv)
		}
	}
	return out
}

// Program is the file to start for the agent kind on a PC: what a Scanner finds on path, the owner's PATH, but never a .cmd,
// since cmd.exe would read the arguments again (D-866). spaces are the folders that Lunafold syncs.
func Program(kind, path string, spaces []string) (string, error) {
	home, _ := os.UserHomeDir()
	return ProgramIn(home, kind, path, spaces)
}

// ProgramIn is Program for a person whose home folder is home, not that of this process.
func ProgramIn(home, kind, path string, spaces []string) (string, error) {
	s := NewScanner(path, func() []string { return spaces }, contract.SystemClock)
	s.home = home
	return s.program(kind)
}

// ShimIn is the .cmd that npm put in a folder of the PATH on a PC for the agent kind, "" for none. Nobody starts it (Program): the
// package beside it says its version.
func ShimIn(home, kind, path string, spaces []string) string {
	s := NewScanner(path, func() []string { return spaces }, contract.SystemClock)
	s.home = home
	p, _ := contract.AgentProfileOf(kind)
	if file := s.where(p); strings.EqualFold(filepath.Ext(file), ".cmd") {
		return file
	}
	return ""
}

func (s *Scanner) program(kind string) (string, error) {
	p, ok := contract.AgentProfileOf(kind)
	if !ok {
		return "", contract.Errorf(contract.CodeAgentStartFailed, "no agent has the name %q", kind)
	}
	started := func(file string) bool { return !strings.EqualFold(filepath.Ext(file), ".cmd") && s.runs(file) }
	if file := s.first(p, started); file != "" {
		return file, nil
	}
	if file := s.where(p); file != "" {
		return "", contract.Errorf(contract.CodeAgentStartFailed, "%s is not whole: there is only %s. Install it again", p.Name, file)
	}
	return "", contract.Errorf(contract.CodeAgentStartFailed, "%s.exe not found on PATH", p.Find.Commands[0])
}

// where returns the first program with one of the profile's names, on the PATH and then where the maker's installer puts it,
// "" for none.
func (s *Scanner) where(p contract.AgentProfile) string { return s.first(p, s.runs) }

// first is where for the programs that good takes.
func (s *Scanner) first(p contract.AgentProfile, good func(file string) bool) string {
	dirs := s.folders()
	for _, dir := range p.Find.Folders {
		if dir = filepath.Join(s.home, strings.TrimPrefix(dir, "~")); s.safe(dir) {
			dirs = append(dirs, dir)
		}
	}
	for _, name := range p.Find.Commands {
		if filepath.IsAbs(name) { // only an agent of the person's names the file itself
			if good(name) {
				return name
			}
			continue
		}
		for _, dir := range dirs {
			for _, file := range s.names(p, name) {
				if file = filepath.Join(dir, file); good(file) {
					return file
				}
			}
		}
	}
	return ""
}

// safePath is a PATH of the folders that count.
func (s *Scanner) safePath() string { return strings.Join(s.folders(), string(filepath.ListSeparator)) }

// folders are the folders of the PATH that count.
func (s *Scanner) folders() (out []string) {
	separator := ":"
	if s.goos == "windows" {
		separator = ";"
	}
	for _, dir := range strings.Split(s.path, separator) {
		if dir = strings.Trim(dir, `"`); s.safe(dir) {
			out = append(out, dir)
		}
	}
	return out
}

// safe reports whether a folder of the PATH counts. Not one with a relative path, which depends on where the daemon runs, not
// one in which everyone may put a program, and not one of Windows inside WSL. Not a project's node_modules/.bin, which npx and
// npm run put in front of the PATH that a daemon can have from its setup, nor any folder that Lunafold syncs: a dependency
// or another device could put a program there, and the daemon would run it by itself. One that a group may write does
// count: Homebrew's is one.
func (s *Scanner) safe(dir string) bool {
	if !filepath.IsAbs(dir) || s.drives != nil && s.drives.MatchString(dir) {
		return false
	}
	st, err := os.Stat(dir)
	if err != nil || s.goos != "windows" && st.Mode().Perm()&0o002 != 0 {
		return false
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if strings.EqualFold(filepath.Base(dir), ".bin") && strings.EqualFold(filepath.Base(filepath.Dir(dir)), "node_modules") {
		return false
	}
	return !slices.ContainsFunc(s.spaces(), func(space string) bool {
		if real, err := filepath.EvalSymlinks(space); err == nil {
			space = real
		}
		rel, err := filepath.Rel(space, dir)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	})
}

// names are the files that can be the program name in one folder. On Windows npm puts a .cmd there; where the package
// behind it is a program (its entry in the profile), that program is taken, since an adapter cannot start a .cmd.
func (s *Scanner) names(p contract.AgentProfile, name string) []string {
	if s.goos != "windows" || isWindowsProgram(name) {
		return []string{name}
	}
	files := []string{name + ".exe"}
	if npm := p.Install.Machine.Npm; npm != nil && isWindowsProgram(npm.Entry) {
		files = append(files, filepath.Join("node_modules", npm.Package, npm.Entry))
	}
	return append(files, name+".cmd")
}

func isWindowsProgram(file string) bool {
	ext := strings.ToLower(filepath.Ext(file))
	return ext == ".exe" || ext == ".cmd"
}

// runs reports whether this system can start file, and not everyone may change it.
func (s *Scanner) runs(file string) bool {
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	if s.goos != "windows" {
		return st.Mode()&0o111 != 0 && st.Mode().Perm()&0o002 == 0
	}
	if !strings.EqualFold(filepath.Ext(file), ".exe") {
		return isWindowsProgram(file)
	}
	// npm leaves a text file in the place of a program that it could not install.
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [2]byte
	_, err = io.ReadFull(f, magic[:])
	return err == nil && string(magic[:]) == "MZ"
}
