package profiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// installMarker is written last into a copy and names what it was made from: a copy without it is not complete.
const installMarker = ".lunafold-install"

// Install puts a machine's pinned copy of p at dir/<kind> and returns the start of its command line. The pin is an archive
// whose SHA-256 is checked before it is unpacked, or an npm package by its committed lockfile, a folder in lockfiles; no
// install script runs. A complete copy of the same pin is kept, and one of another pin stays until the new one is complete.
// Installs of one agent wait for each other, also those of two runners on one volume; ctx ends the wait and the install.
// Before a copy is replaced, this waits for whoever holds it (HoldListed).
func Install(ctx context.Context, p contract.AgentProfile, dir, lockfiles string) ([]string, error) {
	return installed(ctx, p.Name, func() ([]string, error) {
		return install(ctx, p, dir, contract.AgentSystem("linux", runtime.GOARCH), pinSource{paths: os.Getenv("PATH"), lockfiles: os.DirFS(lockfiles)})
	})
}

// computerLocks are the lockfiles of the image, for Lunafold's own copy on a computer (a test keeps them equal).
//
//go:embed locks
var computerLocks embed.FS

// InstallPinned is Install on a computer: the archive for its system, or the lockfile that this program holds. Node.js and
// npm are looked for only in the folders of the PATH that count.
func (s *Scanner) InstallPinned(ctx context.Context, p contract.AgentProfile, dir, system string) ([]string, error) {
	return installed(ctx, p.Name, func() ([]string, error) {
		lockfiles, err := fs.Sub(computerLocks, "locks")
		if err != nil {
			return nil, err
		}
		return install(ctx, p, dir, system, pinSource{paths: s.safePath(), lockfiles: lockfiles, checkNode: true})
	})
}

func installed(ctx context.Context, name string, install func() ([]string, error)) ([]string, error) {
	argv, err := install()
	if err != nil {
		return nil, installError(ctx, name, err)
	}
	return argv, nil
}

// failure is an install that failed for a reason the person can act on.
type failure struct {
	problem contract.AgentProblem
	why     string
}

func (f failure) Error() string { return f.why }

// installError says why an install failed. Its detail "problem" is the same as a code (agents.md §3.12).
func installError(ctx context.Context, name string, err error) error {
	problem := contract.ProblemDownloadFailed
	var known failure
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = errors.New("it took too long")
	case ctx.Err() != nil:
		err = errors.New("it was stopped")
	case errors.Is(err, errDiskFull):
		err, problem = errors.New("the disk is full"), contract.ProblemDiskFull
	case errors.As(err, &known):
		problem = known.problem
	}
	return contract.Errorf(contract.CodeInstallFailed, "%s could not be installed: %v", name, cause(err)).WithDetails(map[string]any{"problem": string(problem)})
}

// pinSource is where the parts of a pinned copy come from that the profile does not hold.
type pinSource struct {
	paths     string // where Node.js and npm are
	lockfiles fs.FS
	checkNode bool // the image has the right Node.js, a computer may have any
}

func install(ctx context.Context, p contract.AgentProfile, dir, system string, from pinSource) ([]string, error) {
	var key, entry, node string
	var fill func(tree string) error
	switch pins := p.Install.Machine; {
	case pins.Version != "pinned":
		return nil, failure{contract.ProblemOther, "its own adapter installs it"}
	case pins.Archives != nil:
		pin, ok := p.Install.Laptop.Archives[system]
		if !ok {
			pin, ok = map[string]contract.ProfileArchivePin{"linux-x64": pins.Archives.AMD64, "linux-arm64": pins.Archives.ARM64}[system]
		}
		if !ok {
			return nil, failure{contract.ProblemNoBuild, "there is none for " + system}
		}
		key, entry = "archive sha256:"+pin.SHA256, pin.Entry
		d := download{url: pin.URL, sha256: pin.SHA256, entry: pin.Entry, windows: strings.HasPrefix(system, "windows-"), limits: agentLimits()}
		fill = func(tree string) error { return fetch(ctx, d, tree) }
	case pins.Npm != nil && pins.Npm.Lockfile != "":
		at := path.Base(pins.Npm.Lockfile)
		lockfile, err := fs.ReadFile(from.lockfiles, path.Join(at, "package-lock.json"))
		if err != nil {
			return nil, failure{contract.ProblemOther, fmt.Sprintf("its lockfile: %v", cause(err))}
		}
		pkg, err := fs.ReadFile(from.lockfiles, path.Join(at, "package.json"))
		if err != nil {
			return nil, failure{contract.ProblemOther, fmt.Sprintf("its package.json: %v", cause(err))}
		}
		if node, err = programIn(from.paths, "node"); err != nil {
			return nil, failure{contract.ProblemNodeMissing, "there is no Node.js"}
		}
		if from.checkNode {
			lock, err := readNpmLock(lockfile)
			if err != nil {
				return nil, err
			}
			found, err := nodeFor(ctx, from.paths, &contract.ListedNode{Min: lock.packages[path.Join("node_modules", pins.Npm.Package)].needsNode()})
			if err != nil {
				return nil, err
			}
			node = found.path
		}
		sum := sha256.Sum256(lockfile)
		key, entry = "lockfile sha256:"+hex.EncodeToString(sum[:]), path.Join("node_modules", pins.Npm.Package, pins.Npm.Entry)
		fill = func(tree string) error {
			return npmCI(ctx, from.paths, pkg, lockfile, tree, "--omit=optional")
		}
	default:
		return nil, failure{contract.ProblemOther, "nothing is pinned"}
	}
	tree := filepath.Join(dir, p.Kind)
	argv := []string{filepath.Join(tree, filepath.FromSlash(entry))}
	if path.Ext(entry) == ".js" {
		argv = []string{node, argv[0]}
	}
	return argv, keepOrReplace(ctx, tree, key+"\n", entry, fill)
}

// keepOrReplace makes tree the complete copy for key. It is built beside it and takes its name last. Who holds the old one
// keeps it until then.
func keepOrReplace(ctx context.Context, tree, key, entry string, fill func(tree string) error) error {
	dir, name := filepath.Split(tree)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	unlock, err := lock(ctx, filepath.Join(dir, "."+name+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	next, old := filepath.Join(dir, "."+name+".partial"), filepath.Join(dir, "."+name+".old")
	if _, err := os.Lstat(tree); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(filepath.Join(old, installMarker)); err == nil { // a kill came between the two renames below
			_ = os.Rename(old, tree)
		}
	}
	if err := errors.Join(os.RemoveAll(next), discard(old)); err != nil { // what a kill left
		return err
	}
	if complete(tree, key) && hasFile(tree, entry) == nil {
		return nil
	}
	free, err := lockAs(ctx, useFile(dir, name), false) // no download for a copy that cannot be replaced yet
	if err != nil {
		return err
	}
	free() // sessions start from the old copy during the download
	defer os.RemoveAll(next)
	if err := os.Mkdir(next, 0o755); err != nil {
		return err
	}
	if err := fill(next); err != nil {
		return err
	}
	if err := hasFile(next, entry); err != nil {
		return err
	}
	if err := forEveryUser(next); err != nil {
		return err
	}
	if err := writeMarker(next, key); err != nil {
		return err
	}
	if err := toDisk(filepath.Join(next, entry)); err != nil { // before it counts as complete
		return err
	}
	if free, err = lockAs(ctx, useFile(dir, name), false); err != nil {
		return err
	}
	defer free()
	if err := rename(ctx, tree, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := rename(ctx, next, tree); err != nil {
		_ = os.Rename(old, tree)
		return err
	}
	_ = discard(old) // else the next install does it
	return nil
}

// complete reports whether tree is a whole copy for key. A link is none: what it leads to is not ours.
func complete(tree, key string) bool {
	st, err := os.Lstat(tree)
	made, _ := os.ReadFile(filepath.Join(tree, installMarker))
	return err == nil && st.IsDir() && string(made) == key
}

func writeMarker(tree, key string) error {
	f, err := os.OpenFile(filepath.Join(tree, installMarker), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil { // also when the agent brought a file of that name
		return err
	}
	_, err = f.WriteString(key)
	return errors.Join(err, f.Sync(), f.Close())
}

// discard deletes a copy, its marker first: what a kill leaves of it is not complete.
func discard(tree string) error {
	if st, err := os.Lstat(tree); err == nil && st.IsDir() {
		if err := os.Remove(filepath.Join(tree, installMarker)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(tree)
}

// forEveryUser lets everybody read and run the copy, and only its owner change it, whatever the archive and this process's
// umask say: a machine's runner is root and its agents are not. So no file keeps the bit that starts it as its owner either:
// npm keeps that of a package.
func forEveryUser(tree string) error {
	if runtime.GOOS == "windows" { // a file has the rights of its folder there
		return nil
	}
	return filepath.WalkDir(tree, func(file string, e fs.DirEntry, err error) error {
		if err != nil || e.Type()&fs.ModeSymlink != 0 {
			return err
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		mode := st.Mode().Perm()&0o755 | 0o644
		if mode&0o100 != 0 || e.IsDir() {
			mode = 0o755
		}
		if st.Mode().Perm() == mode && st.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) == 0 {
			return nil
		}
		return os.Chmod(file, mode)
	})
}

// lock takes the file's lock for itself, tried every 100 ms until ctx ends.
func lock(ctx context.Context, file string) (unlock func(), err error) {
	return lockAs(ctx, file, false)
}

func lockAs(ctx context.Context, file string, shared bool) (unlock func(), err error) {
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600) // no child gets it
	if err != nil {
		return nil, err
	}
	for {
		taken, err := tryLock(f, shared)
		if taken {
			return func() { _ = f.Close() }, nil
		}
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func hasFile(tree, entry string) error {
	if st, err := os.Stat(filepath.Join(tree, entry)); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return errors.New("its program is missing")
	}
	return nil
}

var npmCode = regexp.MustCompile(`(?m)^npm (?:error|ERR!) code (\S+?)\r?$`)

// npmCI installs the lockfile's packages into tree, as machine.md §1.7 installs the ACP adapter: npm checks each one
// against its integrity hash, no script runs, and npm sees no secret and no npm settings. optional is its argument for them.
// npm and the Node.js that it runs with come from the folders of paths.
func npmCI(ctx context.Context, paths string, pkg, lockfile []byte, tree, optional string) error {
	// From 11.14 on npm takes a folder behind a link, such as /var on a Mac or a home folder that lies elsewhere, for another package.
	if real, err := filepath.EvalSymlinks(tree); err == nil {
		tree = real
	}
	for name, b := range map[string][]byte{"package.json": pkg, "package-lock.json": lockfile} {
		if err := os.WriteFile(filepath.Join(tree, name), b, 0o644); err != nil {
			return err
		}
	}
	npm, err := npmCommand(paths)
	if err != nil {
		return err
	}
	cache := filepath.Join(tree, ".npm") // goes once the packages are there
	if err := os.Mkdir(cache, 0o755); err != nil {
		return err
	}
	argv := slices.Concat(npm, []string{"ci", "--omit=dev", optional, "--ignore-scripts", "--no-audit", "--no-fund"}, npmConfigArgs(cache), []string{"--prefix", tree})
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = tree
	cmd.Env = slices.Concat([]string{"PATH=" + paths, "npm_config_cache=" + cache}, npmHome(cache), contract.NpmPassthroughEnv(os.Environ()))
	cmd.WaitDelay = contract.AgentExitWaitMs * time.Millisecond
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	end, err := startOwned(cmd)
	if err != nil {
		return err
	}
	err = cmd.Wait()
	end()
	if err != nil {
		code := npmCode.FindSubmatch(out.Bytes())
		switch {
		case code == nil:
			return fmt.Errorf("npm: %w", cause(err))
		case string(code[1]) == "ENOSPC":
			return errDiskFull
		}
		return fmt.Errorf("npm failed with %s", code[1])
	}
	return os.RemoveAll(cache)
}
