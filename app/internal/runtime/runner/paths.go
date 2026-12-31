package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/manager"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// The agent user and the machine's fixed paths (machine.md §1.2–§1.3).
const (
	LunaUID      = 1000
	LunaGID      = 1000
	lunaHome     = "/home/luna"
	workRoot     = "/work"
	mirrorTmpDir = "/private/tmp"
	// loginFile is Claude Code's own login in a home. The runner looks at it (lstat) and never opens it.
	loginFile = ".claude/.credentials.json"
)

// welcomeState is /data/state/welcome.json: what the last welcome said about paths (stream.md §5,
// IM-11), so the next start's first hello already carries the mirror profile; and which device of which deployment this
// is, for environment values (values.md §6.4).
type welcomeState struct {
	LaptopPaths  *contract.PathProfile `json:"laptopPaths"`
	Spaces       []contract.Space      `json:"spaces"`
	PathMode     contract.PathMode     `json:"pathMode,omitempty"`
	DeploymentID string                `json:"deploymentId,omitempty"`
	DeviceID     string                `json:"deviceId,omitempty"`
}

func loadWelcome(path string) (welcomeState, bool, error) {
	var w welcomeState
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return w, false, nil
	}
	if err != nil {
		return w, false, fmt.Errorf("runner: %w", err)
	}
	if err := json.Unmarshal(data, &w); err != nil {
		// A damaged cache file is dropped; the next welcome rewrites it.
		return welcomeState{}, false, nil
	}
	return w, true, nil
}

func saveWelcome(path string, w welcomeState) error {
	data, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, data, 0o600)
}

// base are the rewrite-mode locations: /home/luna, /work and uid 1000 on a machine; the local
// test provider (machine.md §5) runs unprivileged with its own HOME and LUNAFOLD_DATA/work.
type base struct {
	Home string
	Work string
	UID  int64
	// Tmp is the agents' CLAUDE_CODE_TMPDIR in rewrite mode; "" is Claude's default /tmp.
	Tmp string
}

func machineBase() base { return base{Home: lunaHome, Work: workRoot, UID: LunaUID} }

// localBase is the rewrite layout of LUNAFOLD_PROVIDER=local (contract issue: machine.md §5 names
// the runner's own HOME and space paths but defines no variables for them). Its Claude temp root
// is never the owner's own /tmp/claude-<uid>: tmp (the runner's CLAUDE_CODE_TMPDIR) or
// LUNAFOLD_DATA/tmp (harness.md N4).
func localBase(home, data string, uid int, tmp string) base {
	if !filepath.IsAbs(tmp) {
		tmp = filepath.Join(data, "tmp")
	}
	return base{Home: filepath.Clean(home), Work: filepath.Join(data, "work"), UID: int64(uid), Tmp: filepath.Clean(tmp)}
}

// layout is the machine's paths in one path mode.
type layout struct {
	Profile  contract.PathProfile
	Spaces   []contract.LocalSpace
	Warnings []contract.Warning
}

func (l layout) equal(o layout) bool {
	return reflect.DeepEqual(l.Profile, o.Profile) && reflect.DeepEqual(l.Spaces, o.Spaces)
}

// computeLayout maps the laptop's profile and the deployment's spaces to this machine
// (machine.md §1.3). Mirror recreates only paths under /Users/; any other path gets its rewrite
// location, and warning mirror_unavailable unless it is a PC's, which no server can have. A space with no safe location is
// left out.
func computeLayout(mode contract.PathMode, laptop *contract.PathProfile, spaces []contract.Space, b base) layout {
	uid := strconv.FormatInt(b.UID, 10)
	tmp := b.Tmp
	if tmp == "" {
		tmp = "/tmp"
	}
	l := layout{Profile: contract.PathProfile{Home: b.Home, Spaces: map[string]string{}, TmpRoot: tmp + "/claude-" + uid,
		ClaudeConfigDir: filepath.Join(b.Home, ".claude"), UID: b.UID}, Spaces: []contract.LocalSpace{}, Warnings: []contract.Warning{}}
	mirror := mode == contract.PathModeMirror && laptop != nil
	elsewhere := func(p string) {
		if !onDrive(p) {
			l.Warnings = append(l.Warnings, mirrorUnavailable(p))
		}
	}
	if mirror {
		l.Profile.TmpRoot = mirrorTmpDir + "/claude-" + uid
		if underUsers(laptop.Home) {
			l.Profile.Home = filepath.Clean(laptop.Home)
		} else {
			elsewhere(laptop.Home)
		}
		l.Profile.ClaudeConfigDir = l.Profile.Home + "/.claude"
	}
	for _, s := range spaces {
		root := ""
		if d := workDir(s); d != "" {
			root = filepath.Join(b.Work, d)
		}
		if mirror {
			if p, ok := laptop.Spaces[s.SpaceID]; ok && underUsers(p) {
				root = filepath.Clean(p)
			} else if ok {
				elsewhere(p)
			}
		}
		if root == "" {
			continue
		}
		l.Profile.Spaces[s.SpaceID] = root
		l.Spaces = append(l.Spaces, contract.LocalSpace{SpaceID: s.SpaceID, Path: root, Name: s.Name})
	}
	return l
}

// layoutFor is the layout of this server, whose spaces and profile know the folders that a computer keeps for itself.
func (r *runner) layoutFor(mode contract.PathMode, laptop *contract.PathProfile, spaces []contract.Space) layout {
	l := r.keepHome(computeLayout(mode, laptop, spaces, r.base))
	l.Profile.Kept = r.kept
	for i := range l.Spaces {
		l.Spaces[i].Kept = r.kept
	}
	return l
}

// keepHome keeps the agents' home of the run before this one while Claude's login is there and not in the home of l, or
// while an added agent works there (machine.md §1.3, D-356, D-985): nothing moves or copies a login, so a home that moved
// away from it would sign the agent out. The local runner has one home only.
func (r *runner) keepHome(l layout) layout {
	last, home := r.lastHome, l.Profile.Home
	if r.env.Provider == "local" || last == "" || last == home {
		return l
	}
	if claude := r.holdsLogin(last) && !r.holdsLogin(home); !claude && !manager.SignedIn(manager.OnMachine(r.data)) {
		return l
	}
	l.Profile.Home, l.Profile.ClaudeConfigDir = last, filepath.Join(last, ".claude")
	l.Warnings = append(l.Warnings, contract.Warning{Code: contract.WarnMirrorUnavailable,
		Message: "the agents keep the home they had on this machine, because one of them is signed in there", Details: map[string]any{"path": home}})
	return l
}

func (r *runner) holdsLogin(home string) bool {
	_, err := os.Lstat(filepath.Join(r.pathRoot(), home, loginFile))
	return err == nil
}

func underUsers(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	c := filepath.Clean(p)
	return strings.HasPrefix(c, "/Users/") && !strings.Contains(c, "/../")
}

// onDrive reports whether p is a path of a Windows PC, C:\Users\alice.
func onDrive(p string) bool {
	return len(p) > 2 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

// workDir is the space's directory under /work: its davName, else its id, whichever is one safe path element, and ""
// when neither is. Both come from the router, and the runner writes there as root: "../data/state" would put a file of
// the router's in the place of owner.json.
func workDir(s contract.Space) string {
	for _, d := range []string{s.DavName, s.SpaceID} {
		if d != "" && d != "." && d != ".." && !strings.ContainsAny(d, "/\\\x00") {
			return d
		}
	}
	return ""
}

func mirrorUnavailable(path string) contract.Warning {
	return contract.Warning{Code: contract.WarnMirrorUnavailable, Message: "this path cannot be mirrored on the machine; its rewrite location is used",
		Details: map[string]any{"path": path}}
}

// makeDirs makes the folders of the layout. Without anything of an agent (launch.md) its config folder is not among them.
func (r *runner) makeDirs() error {
	l := r.layoutNow()
	if r.o.BackgroundOnly && !r.o.Sleeping.Awake(contract.FeatureAgentState) {
		l.Profile = contract.PathProfile{Home: l.Profile.Home}
	}
	return makeDirs(l, r.pathRoot(), r.owner())
}

// makeDirs creates HOME, the Claude config dir and the space roots under root ("/" on a machine;
// tests pass a temporary directory). With chown (the runner runs as root) those new directories
// belong to luna, the parents it creates stay root's, so luna cannot swap a space root for a
// symlink from its parent (security-device F1), and a symlink on the way is an error (machine.md
// §1.3: trees never live behind a symlink).
func makeDirs(l layout, root string, chown func(path string, uid, gid int) error) error {
	dirs := []string{l.Profile.Home, l.Profile.ClaudeConfigDir}
	for _, s := range l.Spaces {
		dirs = append(dirs, s.Path)
	}
	lunas := map[string]bool{}
	for _, d := range dirs {
		lunas[filepath.Clean(d)] = true
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	for _, d := range dirs {
		if err := mkdirOwned(root, d, lunas, chown); err != nil {
			return err
		}
	}
	return nil
}

func mkdirOwned(root, dir string, lunas map[string]bool, chown func(string, int, int) error) error {
	rel := "/"
	for _, el := range strings.Split(filepath.Clean(dir), "/") {
		if el == "" {
			continue
		}
		rel = filepath.Join(rel, el)
		p := filepath.Join(root, rel)
		st, err := os.Lstat(p)
		if err == nil {
			if chown != nil && st.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("runner: %s is a symlink", rel)
			}
			// The last one can be root's: it was only on the way to another folder so far (~/dev, when ~/dev/app was the space).
			if rel != filepath.Clean(dir) || !ofRoot(st) {
				continue
			}
		} else if err := os.Mkdir(p, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("runner: creating a mirror path: %w", err)
		}
		if chown != nil && lunas[rel] {
			if err := chown(p, LunaUID, LunaGID); err != nil {
				return fmt.Errorf("runner: chown: %w", err)
			}
		}
	}
	return nil
}
