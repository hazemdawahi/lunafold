package portpicture

import (
	"archive/zip"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"syscall"
)

// Release is one version of the browser for one kind of machine, a zip.
type Release struct {
	Version string
	URL     string
	SHA256  string
	Bytes   int64
	Program string // its path in the zip
}

// Pinned is the browser of this Lunafold for a machine (D-855). A new version changes all of it together.
func Pinned(goos, goarch string) (Release, bool) {
	const version = "160.0.8195.19"
	pin, ok := map[string]struct {
		name, sha256 string
		bytes        int64
	}{
		"linux/amd64": {"linux64", "0809928b7d89fff5fbb0f135afd93b950be8d4260631eda83f9ab7bda23e5e2b", 137509322},
		"linux/arm64": {"linux-arm64", "ed459b696ed0f854e19facbd7f231b2282f1d707fe0c48d153e8ba4e872c846b", 134384021},
	}[goos+"/"+goarch]
	if !ok {
		return Release{}, false
	}
	folder := "chrome-headless-shell-" + pin.name
	return Release{
		Version: version,
		URL:     "https://storage.googleapis.com/chrome-for-testing-public/" + version + "/" + pin.name + "/" + folder + ".zip",
		SHA256:  pin.sha256,
		Bytes:   pin.bytes,
		Program: folder + "/chrome-headless-shell",
	}, true
}

// fetch is one download that every caller of its time waits for.
type fetch struct {
	done chan struct{}
	err  error // once done is closed
}

func (t *Taker) fetched() string {
	return filepath.Join(t.o.Dir, t.o.Release.Version, filepath.FromSlash(t.o.Release.Program))
}

// Ready reports whether the browser is there, so that the next picture needs no fetch.
func (t *Taker) Ready() bool {
	if t.o.Browser != "" {
		return true
	}
	if t.o.Release.Version == "" {
		return false
	}
	st, err := os.Lstat(t.fetched())
	return err == nil && st.Mode().IsRegular()
}

// program returns the browser's path. It fetches the browser when it is not there, and the fetch goes on when ctx ends.
func (t *Taker) program(ctx context.Context) (string, error) {
	if t.o.Browser != "" {
		return t.o.Browser, nil
	}
	if t.o.Release.Version == "" {
		return "", ErrUnsupported
	}
	t.mu.Lock()
	f := t.fetch
	if f == nil {
		if t.Ready() {
			t.mu.Unlock()
			return t.fetched(), nil
		}
		f = &fetch{done: make(chan struct{})}
		t.fetch = f
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), t.o.FetchTimeout)
			defer cancel()
			f.err = t.get(ctx)
			t.mu.Lock()
			t.fetch = nil
			t.mu.Unlock()
			close(f.done)
		}()
	}
	t.mu.Unlock()
	select {
	case <-f.done:
		return t.fetched(), f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// get fetches the browser into a folder beside its place and moves the whole folder there last.
func (t *Taker) get(ctx context.Context) error {
	r := t.o.Release
	err := t.fill(ctx)
	switch {
	case errors.Is(err, syscall.ENOSPC):
		err = ErrNoRoom
	case err != nil:
		t.o.Log.Warn("picture: the browser was not fetched", "version", r.Version, "error", err)
		return ErrFetch
	default:
		t.o.Log.Info("picture: the browser is there", "version", r.Version, "bytes", r.Bytes)
	}
	return err
}

func (t *Taker) fill(ctx context.Context) error {
	r := t.o.Release
	if err := os.MkdirAll(t.o.Dir, 0o755); err != nil {
		return err
	}
	left, err := filepath.Glob(filepath.Join(t.o.Dir, ".partial-*")) // of a process that was killed
	if err != nil {
		return err
	}
	for _, dir := range left {
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	if free, err := freeBytes(t.o.Dir); err != nil {
		return err
	} else if free < 4*uint64(r.Bytes) { // the zip and what it holds, a bit more than twice its size
		return syscall.ENOSPC
	}
	tree, err := os.MkdirTemp(t.o.Dir, ".partial-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tree)
	file := filepath.Join(tree, "download")
	if err := t.download(ctx, file); err != nil {
		return err
	}
	if err := unpack(file, tree); err != nil {
		return err
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	if st, err := os.Lstat(filepath.Join(tree, filepath.FromSlash(r.Program))); err != nil || !st.Mode().IsRegular() {
		return errors.New("the zip does not hold " + r.Program)
	}
	if err := os.Chmod(tree, 0o755); err != nil {
		return err
	}
	place := filepath.Join(t.o.Dir, r.Version)
	if err := os.RemoveAll(place); err != nil { // there without its program
		return err
	}
	return os.Rename(tree, place)
}

// download saves the zip as file and fails when it is not the pinned one.
func (t *Taker) download(ctx context.Context, file string) error {
	r := t.o.Release
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.URL, nil)
	if err != nil {
		return err
	}
	res, err := t.o.Client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("the download answered " + res.Status)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(res.Body, r.Bytes+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n != r.Bytes {
		return fmt.Errorf("the download has not the pinned size of %d bytes", r.Bytes)
	}
	if hex.EncodeToString(sum.Sum(nil)) != r.SHA256 {
		return errors.New("the download has not the pinned SHA-256")
	}
	return nil
}

// unpack writes the zip's files into tree. Everybody may read and run them, only their owner may change them.
func unpack(file, tree string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	root, err := os.OpenRoot(tree) // no name leads out of it
	if err != nil {
		return err
	}
	defer root.Close()
	for _, member := range z.File {
		if member.Mode().IsDir() {
			continue
		}
		if !member.Mode().IsRegular() {
			return errors.New("the zip holds more than files and folders")
		}
		if err := unpackFile(root, member); err != nil {
			return err
		}
	}
	return filepath.WalkDir(tree, func(name string, e os.DirEntry, err error) error {
		if err != nil || !e.IsDir() || name == tree {
			return err
		}
		return os.Chmod(name, 0o755) // whatever this process's umask says
	})
}

func unpackFile(root *os.Root, member *zip.File) error {
	if err := root.MkdirAll(path.Dir(member.Name), 0o755); err != nil {
		return err
	}
	from, err := member.Open()
	if err != nil {
		return err
	}
	defer from.Close()
	to, err := root.OpenFile(member.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, from)
	mode := os.FileMode(0o644)
	if member.Mode()&0o100 != 0 {
		mode = 0o755
	}
	// On the disk before the folder gets its name, or a power cut leaves a browser of empty files.
	return errors.Join(err, to.Chmod(mode), to.Sync(), to.Close())
}

var versionName = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)

// dropOlder removes the other versions, once this one took a picture, and the folders of pictures that a killed process left.
func (t *Taker) dropOlder() {
	all, _ := os.ReadDir(t.o.Dir)
	for _, e := range all {
		if e.Name() != t.o.Release.Version && versionName.MatchString(e.Name()) {
			t.remove(filepath.Join(t.o.Dir, e.Name()))
		}
	}
	left, _ := filepath.Glob(filepath.Join(cmp.Or(t.o.TempDir, os.TempDir()), pictureFolder+"*"))
	for _, dir := range left {
		t.remove(dir)
	}
}
