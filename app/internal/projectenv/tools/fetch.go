package tools

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto"
	_ "crypto/sha1"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// sum is what an archive must hash to.
type sum struct {
	hash crypto.Hash
	want string // hex
}

var hashes = map[string]crypto.Hash{"sha1": crypto.SHA1, "sha224": crypto.SHA224, "sha256": crypto.SHA256, "sha384": crypto.SHA384, "sha512": crypto.SHA512}

func (s sum) holds(r io.Reader) error {
	h := s.hash.New()
	if _, err := io.Copy(h, r); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(s.want) {
		return errWrongSum
	}
	return nil
}

var errWrongSum = errors.New("the download has the wrong checksum, so it is not used")

// integritySum reads the registry's integrity: "sha512-<base64>", the strongest of several.
func integritySum(text string) (sum, error) {
	best := sum{}
	for _, one := range strings.Fields(text) {
		name, b64, _ := strings.Cut(one, "-")
		b64, _, _ = strings.Cut(b64, "?")
		raw, err := base64.StdEncoding.DecodeString(b64)
		if h := hashes[name]; h != 0 && err == nil && len(raw) == h.Size() && h >= best.hash {
			best = sum{h, hex.EncodeToString(raw)}
		}
	}
	if best.hash == 0 {
		return sum{}, errors.New("the registry gives no checksum")
	}
	return best, nil
}

// getJSON reads a maker's list.
func getJSON(ctx context.Context, m machine.Machine, address string, into any) error {
	b, err := getText(ctx, m, address)
	if err == nil {
		err = json.Unmarshal(b, into)
	}
	return err
}

func getText(ctx context.Context, m machine.Machine, address string) ([]byte, error) {
	var b []byte
	err := again(ctx, func() (bool, error) {
		body, _, err := open(ctx, m, address, 0)
		if err != nil {
			return false, err
		}
		defer body.Close()
		b, err = io.ReadAll(io.LimitReader(body, machine.ProjectListMaxBytes+1))
		if err == nil && len(b) > machine.ProjectListMaxBytes {
			err = final{fmt.Errorf("%s sent a list that is too long", hostOf(address))}
		}
		return false, err
	})
	return b, err
}

// final is an error that another try would not change.
type final struct{ error }

// again tries until it is done, the error is final or ProjectFetchTries tries in a row got nothing.
func again(ctx context.Context, try func() (got bool, err error)) error {
	for n := 1; ; n++ {
		got, err := try()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if f := (final{}); errors.As(err, &f) {
			return f.error
		}
		if got {
			n = 0
		}
		if n >= machine.ProjectFetchTries {
			return err
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(time.Duration(n) * 500 * time.Millisecond):
		}
	}
}

func hostOf(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "the server"
	}
	return u.Host
}

// open asks for address from the byte at on. whole says that the answer begins at 0 all the same, or that the server refused.
func open(ctx context.Context, m machine.Machine, address string, at int64) (body io.ReadCloser, whole bool, err error) {
	ctx, stop := context.WithCancelCause(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		stop(nil)
		return nil, false, final{err}
	}
	req.Header.Set("Accept-Encoding", "identity")                              // the sum is of the bytes as they lie there
	req.Header.Set("Accept", "application/vnd.npm.install-v1+json, */*;q=0.8") // the short one of the registry's two lists
	if at > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", at))
	}
	idle := time.AfterFunc(machine.ProjectFetchIdleMs*time.Millisecond, func() { stop(errors.New("nothing came for a while")) })
	res, err := m.HTTP.Do(req)
	if err != nil {
		idle.Stop()
		stop(nil)
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return nil, false, fmt.Errorf("%s cannot be reached: %w", hostOf(address), err)
	}
	body = &patient{ReadCloser: res.Body, ctx: ctx, idle: idle, stop: stop}
	switch {
	case res.StatusCode == http.StatusOK:
		return body, true, nil
	case res.StatusCode == http.StatusPartialContent && at > 0 &&
		strings.HasPrefix(res.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", at)):
		return body, false, nil
	}
	_ = body.Close()
	err = fmt.Errorf("%s answered %d %s", hostOf(address), res.StatusCode, http.StatusText(res.StatusCode))
	if res.StatusCode < 500 && res.StatusCode != http.StatusTooManyRequests && res.StatusCode != http.StatusRequestTimeout && at == 0 {
		err = final{err}
	}
	return nil, true, err
}

// patient is a body that ends when nothing comes for ProjectFetchIdleMs.
type patient struct {
	io.ReadCloser
	ctx  context.Context
	idle *time.Timer
	stop context.CancelCauseFunc
}

func (p *patient) Read(b []byte) (int, error) {
	n, err := p.ReadCloser.Read(b)
	if n > 0 {
		p.idle.Reset(machine.ProjectFetchIdleMs * time.Millisecond)
	}
	if err != nil && err != io.EOF && p.ctx.Err() != nil {
		err = context.Cause(p.ctx)
	}
	return n, err
}

func (p *patient) Close() error {
	p.idle.Stop()
	p.stop(nil)
	return p.ReadCloser.Close()
}

// fetch gets an archive and checks it. A download that is cut goes on where it stopped. The file has no name any more when it
// is returned or this process ends, so nothing is left of it. The caller holds the lock of the tool name.
func fetch(ctx context.Context, m machine.Machine, name, address string, sums ...sum) (*os.File, error) {
	dir, err := m.State()
	if err != nil {
		return nil, err
	}
	if err := m.MakeRoom(ctx, machine.ProjectToolRoomBytes, dir); err != nil {
		return nil, err
	}
	at := filepath.Join(dir, "fetch-"+name)
	f, err := os.OpenFile(at, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	if err = os.Remove(at); err == nil {
		err = download(ctx, m, f, address, sums)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func download(ctx context.Context, m machine.Machine, f *os.File, address string, sums []sum) error {
	joined := false
	for {
		size, pieces := int64(0), 0
		err := again(ctx, func() (bool, error) {
			body, whole, err := open(ctx, m, address, size)
			if err != nil {
				if whole {
					size = 0 // it cannot go on from there: the next try starts at the beginning
				}
				return false, err
			}
			defer body.Close()
			if whole {
				size, pieces = 0, 0
			}
			if err := f.Truncate(size); err != nil {
				return false, final{err}
			}
			if _, err := f.Seek(size, io.SeekStart); err != nil {
				return false, final{err}
			}
			n, err := io.Copy(f, io.LimitReader(body, machine.ProjectArchiveMaxBytes+1-size))
			size += n
			pieces++
			var disk *os.PathError
			switch {
			case errors.As(err, &disk):
				return false, final{err}
			case err != nil:
				return n >= 1<<20, fmt.Errorf("the download from %s was cut: %w", hostOf(address), err)
			case size > machine.ProjectArchiveMaxBytes:
				return false, final{fmt.Errorf("%s sent more than a tool can have", hostOf(address))}
			}
			return true, nil
		})
		if err != nil {
			return err
		}
		for _, s := range sums {
			if _, err = f.Seek(0, io.SeekStart); err == nil {
				err = s.holds(f)
			}
			if err != nil {
				break
			}
		}
		if errors.Is(err, errWrongSum) && pieces > 1 && !joined {
			joined = true // the pieces may be of two versions of the file: once more in one piece
			continue
		}
		return err
	}
}

// look reads an archive before the user unpacks it: every name lies in its one folder, every link stays inside it, and
// nothing goes through a link. of is called with each file's name below the folder; it may read the file.
func look(f *os.File, of func(name string, r io.Reader) error) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	bad := func(name string) error {
		return fmt.Errorf("the archive has a name or link that leaves its folder (%.80q)", name)
	}
	links := map[string]bool{}
	total := int64(0)
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if total += h.Size; h.Size < 0 || total > machine.ProjectArchiveUnpackedBytes {
			return errors.New("the archive is too big")
		}
		name, ok := inside(h.Name)
		if !ok {
			return bad(h.Name)
		}
		for up := path.Dir(name); up != "."; up = path.Dir(up) {
			if links[up] {
				return bad(h.Name)
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if links[name] {
				return bad(h.Name)
			}
		case tar.TypeReg:
			if of != nil {
				if err := of(name, t); err != nil {
					return err
				}
			}
		case tar.TypeLink:
			if _, ok := inside(h.Linkname); !ok {
				return bad(h.Name)
			}
		case tar.TypeSymlink:
			// "..", then a way down: a ".." after a name could go through another link.
			down := h.Linkname
			for strings.HasPrefix(down, "../") {
				down = down[3:]
			}
			if down == "" || path.IsAbs(h.Linkname) || strings.Contains("/"+down+"/", "/../") || !filepath.IsLocal(path.Join(path.Dir(name), h.Linkname)) {
				return bad(h.Name)
			}
			links[name] = true
		default:
			return fmt.Errorf("the archive has something that is no file, folder or link (%.80q)", h.Name)
		}
	}
	_, err = f.Seek(0, io.SeekStart)
	return err
}

// inside is a name of an archive without its first folder, "." for that folder.
func inside(name string) (string, bool) {
	if path.IsAbs(name) || strings.Contains("/"+name+"/", "/../") || strings.ContainsRune(name, 0) {
		return "", false
	}
	_, below, _ := strings.Cut(path.Clean(name), "/")
	return path.Clean(below), true
}

const unpack = `set -e
place=$1 new=$2; shift 2
rm -rf "$new"
mkdir -p "$new/.bin"
tar -xzf - -C "$new" --strip-components=1
while [ $# -gt 0 ]; do
  chmod +x "$new/$1"
  ln -s "../$1" "$new/.bin/$2"
  shift 2
done`

// settle puts the new folder on its disk, then it gets its name.
const settle = `
sync -f "$new" 2>/dev/null || sync
rm -rf "$place"
mv "$new" "$place"`

// settleOnAMac does the same there, where sync(8) has no -f: it flushes every volume, and nothing can end it while one of them, such as a
// network drive, does not answer.
func settleOnAMac(ctx context.Context, tmp, at string) error {
	err := filepath.WalkDir(tmp, func(path string, d fs.DirEntry, err error) error {
		if err == nil {
			err = context.Cause(ctx)
		}
		if err != nil || !d.IsDir() && !d.Type().IsRegular() {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		return errors.Join(machine.Flush(f), f.Close())
	})
	if err == nil {
		err = os.RemoveAll(at)
	}
	if err == nil {
		err = os.Rename(tmp, at)
	}
	return err
}

// place unpacks a checked archive to <Data>/tools/<name>/<version> as the agents' user: to a name beside it, which is then
// renamed. bins are the archive's programs, as pairs of the file and the name to call it by, for the folder .bin.
func place(ctx context.Context, m machine.Machine, f *os.File, name, version string, bins ...string) error {
	dir, err := m.UserFolder("tools", 0o755)
	if err != nil {
		return err
	}
	at, tmp := filepath.Join(dir, name, version), filepath.Join(dir, name, ".new-"+version)
	script, mac := unpack, runtime.GOOS == "darwin"
	if !mac {
		script += settle
	}
	c := machine.Command{Name: "tools", Dir: dir, Args: append([]string{"sh", "-c", script, "sh", at, tmp}, bins...),
		Input: f, Limit: machine.ProjectToolLimitMs * time.Millisecond, Room: machine.ProjectToolRoomBytes}
	err = m.Do(ctx, c)
	if err == nil && mac {
		err = settleOnAMac(ctx, tmp, at)
	}
	if err != nil {
		c.Args, c.Input, c.Room = []string{"rm", "-rf", tmp}, nil, 0
		return errors.Join(err, m.Clean(ctx, c))
	}
	return nil
}
