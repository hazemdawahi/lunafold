//go:build unix

package profiles

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// installMarker is written last into a copy and names what it was made from: a copy without it is not complete.
const installMarker = ".lunafold-install"

// Install puts a machine's pinned copy of p at dir/<kind> and returns the start of its command line. The pin is an archive
// whose SHA-256 is checked before it is unpacked, or an npm package by its committed lockfile, a folder in lockfiles; no
// install script runs. A complete copy of the same pin is kept, and one of another pin stays until the new one is complete.
// Installs of one agent wait for each other, also those of two runners on one volume; ctx ends the wait and the install.
func Install(ctx context.Context, p contract.AgentProfile, dir, lockfiles string) ([]string, error) {
	argv, err := install(ctx, p, dir, lockfiles)
	switch {
	case err == nil:
		return argv, nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		err = errors.New("it took too long")
	case ctx.Err() != nil:
		err = errors.New("it was stopped")
	}
	return nil, contract.Errorf(contract.CodeInstallFailed, "%s could not be installed: %v", p.Name, cause(err))
}

func install(ctx context.Context, p contract.AgentProfile, dir, lockfiles string) ([]string, error) {
	var key, entry string
	var fill func(tree string) error
	switch pins := p.Install.Machine; {
	case pins.Version != "pinned":
		return nil, errors.New("its own adapter installs it")
	case pins.Archives != nil:
		pin, ok := map[string]contract.ProfileArchivePin{"amd64": pins.Archives.AMD64, "arm64": pins.Archives.ARM64}[runtime.GOARCH]
		if !ok {
			return nil, errors.New("there is none for the processor " + runtime.GOARCH)
		}
		key, entry = "archive sha256:"+pin.SHA256, pin.Entry
		fill = func(tree string) error { return fetch(ctx, pin, tree) }
	case pins.Npm != nil && pins.Npm.Lockfile != "":
		from := filepath.Join(lockfiles, path.Base(pins.Npm.Lockfile))
		lockfile, err := os.ReadFile(filepath.Join(from, "package-lock.json"))
		if err != nil {
			return nil, fmt.Errorf("its lockfile: %w", cause(err))
		}
		sum := sha256.Sum256(lockfile)
		key, entry = "lockfile sha256:"+hex.EncodeToString(sum[:]), path.Join("node_modules", pins.Npm.Package, pins.Npm.Entry)
		fill = func(tree string) error { return npmCI(ctx, from, tree) }
	default:
		return nil, errors.New("nothing is pinned")
	}
	tree := filepath.Join(dir, p.Kind)
	argv := []string{filepath.Join(tree, entry)}
	if path.Ext(entry) == ".js" {
		node, err := exec.LookPath("node")
		if err != nil {
			return nil, errors.New("there is no Node.js")
		}
		argv = []string{node, argv[0]}
	}
	return argv, keepOrReplace(ctx, tree, key+"\n", entry, fill)
}

// keepOrReplace makes tree the complete copy for key. It is built beside it and takes its name last.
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
	if made, _ := os.ReadFile(filepath.Join(tree, installMarker)); string(made) == key && hasFile(tree, entry) == nil {
		return nil
	}
	next, old := filepath.Join(dir, "."+name+".partial"), filepath.Join(dir, "."+name+".old")
	defer os.RemoveAll(next)
	if err := errors.Join(os.RemoveAll(next), os.RemoveAll(old)); err != nil { // what a kill left
		return err
	}
	if err := os.Mkdir(next, 0o755); err != nil {
		return err
	}
	if err := fill(next); err != nil {
		return err
	}
	if err := hasFile(next, entry); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(next, installMarker), []byte(key), 0o644); err != nil {
		return err
	}
	syscall.Sync() // on disk before it counts as complete
	if err := os.Rename(tree, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(next, tree); err != nil {
		return err
	}
	_ = os.RemoveAll(old) // else the next install does it
	return nil
}

func hasFile(tree, entry string) error {
	if st, err := os.Stat(filepath.Join(tree, entry)); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return errors.New("its program is missing")
	}
	return nil
}

// lock takes the file's exclusive lock, tried every 100 ms until ctx ends. It belongs to the open file, so it orders the
// goroutines of one runner too, and no child keeps it.
func lock(ctx context.Context, file string) (unlock func(), err error) {
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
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

// fetch downloads the archive into tree, checks it and unpacks it there.
func fetch(ctx context.Context, pin contract.ProfileArchivePin, tree string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pin.URL, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("the download answered " + res.Status)
	}
	f, err := os.Create(filepath.Join(tree, ".download"))
	if err != nil {
		return err
	}
	defer f.Close()
	defer os.Remove(f.Name())
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, sum), res.Body); err != nil {
		return err
	}
	if hex.EncodeToString(sum.Sum(nil)) != pin.SHA256 {
		return errors.New("the download is not the pinned archive (its SHA-256 is another)")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return unpack(f, tree)
}

// unpack writes the files of a .tar.gz into tree. An archive with anything but files and folders in tree is refused.
func unpack(archive io.Reader, tree string) error {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(tree)
	if err != nil {
		return err
	}
	defer root.Close()
	for files := tar.NewReader(gz); ; {
		h, err := files.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(h.Name, 0o755)
		case tar.TypeReg:
			err = writeFile(root, h.Name, files)
		default:
			err = errors.New("the archive holds more than files and folders")
		}
		if err != nil {
			return err
		}
	}
}

func writeFile(root *os.Root, name string, from io.Reader) error {
	if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Close())
}

var npmCode = regexp.MustCompile(`(?m)^npm (?:error|ERR!) code (\S+)$`)

// npmCI installs the lockfile's packages into tree, as machine.md §1.7 installs the ACP adapter: npm checks each one
// against its integrity hash, no script runs, optional packages stay out, and npm sees no secret and no npm settings.
func npmCI(ctx context.Context, from, tree string) error {
	for _, name := range []string{"package.json", "package-lock.json"} {
		b, err := os.ReadFile(filepath.Join(from, name))
		if err == nil {
			err = os.WriteFile(filepath.Join(tree, name), b, 0o644)
		}
		if err != nil {
			return err
		}
	}
	cache := filepath.Join(tree, ".npm") // goes once the packages are there
	args := append([]string{"ci", "--omit=dev", "--omit=optional", "--ignore-scripts", "--no-audit", "--no-fund"}, contract.MachineNpmConfigArgs()...)
	cmd := exec.CommandContext(ctx, "npm", append(args, "--prefix", tree)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + cache, "npm_config_cache=" + cache}, contract.NpmPassthroughEnv(os.Environ())...)
	inOwnGroup(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		if code := npmCode.FindSubmatch(out); code != nil {
			return fmt.Errorf("npm failed with %s", strings.TrimSpace(string(code[1])))
		}
		return fmt.Errorf("npm: %w", cause(err))
	}
	return os.RemoveAll(cache)
}
