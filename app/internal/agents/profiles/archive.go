package profiles

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// download is one pinned file from its maker, and what may come out of it.
type download struct {
	url, sha256 string
	entry       string // the agent's program, with slashes
	links       bool   // whether an archive may hold links
	windows     bool   // whether its names must be ones that Windows takes
	limits      limits
}

type limits struct{ download, unpacked, files int64 }

func agentLimits() limits {
	return limits{contract.AgentDownloadMaxBytes, contract.AgentUnpackedMaxBytes, contract.AgentFilesMax}
}

// fetch downloads d into tree, checks it and unpacks it there. Nothing of it is read before its SHA-256 is right, and
// nothing written before all its names and sizes are.
func fetch(ctx context.Context, d download, tree string) error {
	file := filepath.Join(tree, ".download")
	if err := d.get(ctx, file); err != nil {
		return err
	}
	at, err := url.Parse(d.url)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(tree)
	if err != nil {
		return err
	}
	defer root.Close()
	each := eachInTar
	var plain func(io.Reader) (io.Reader, error)
	switch name := strings.ToLower(at.Path); {
	case strings.HasSuffix(name, ".tar.gz"), strings.HasSuffix(name, ".tgz"):
		plain = func(r io.Reader) (io.Reader, error) { return gzip.NewReader(r) }
	case strings.HasSuffix(name, ".tar.bz2"), strings.HasSuffix(name, ".tbz2"):
		plain = func(r io.Reader) (io.Reader, error) { return bzip2.NewReader(r), nil }
	case strings.HasSuffix(name, ".zip"):
		each = eachInZip
	default: // the program itself
		if err := root.MkdirAll(path.Dir(d.entry), 0o755); err != nil {
			return err
		}
		if err := root.Rename(".download", d.entry); err != nil {
			return err
		}
		return root.Chmod(d.entry, 0o755)
	}
	if err := d.unpack(ctx, file, tree, root, func(f *os.File, visit visitor) error { return each(ctx, f, plain, visit) }); err != nil {
		return err
	}
	return os.Remove(file)
}

// get saves the download as file, which must not be there, when it is the pinned one.
func (d download) get(ctx context.Context, file string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept-Encoding", "identity") // else Go unpacks a .gz whose server calls it an encoding, and the hash is another
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("the download answered " + res.Status)
	}
	tooLarge := fmt.Errorf("the download is larger than %s", size(d.limits.download))
	if res.ContentLength > d.limits.download {
		return tooLarge
	}
	if err := room(filepath.Dir(file), res.ContentLength); err != nil { // unpacked it is not smaller
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(res.Body, d.limits.download+1))
	if err := errors.Join(err, f.Close()); err != nil {
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("the download stopped before its end")
		}
		return err
	}
	if n > d.limits.download {
		return tooLarge
	}
	if hex.EncodeToString(sum.Sum(nil)) != d.sha256 {
		return errors.New("the download is not the pinned archive (its SHA-256 is another)")
	}
	return nil
}

// member is one entry of an archive.
type member struct {
	name   string
	what   memberKind
	exec   bool
	target string // of a link
}

type memberKind int

const (
	aFile memberKind = iota
	aFolder
	aSymlink
	aHardLink // to a file of the same archive, by its name in it
	aStranger // a device, a pipe
)

type visitor func(m member, body io.Reader) error

// unpack reads the archive twice: first what it holds, then to write it. Links are made last, so nothing is written through
// one, and each must lead to something in tree.
func (d download) unpack(ctx context.Context, file, tree string, root *os.Root, each func(*os.File, visitor) error) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var files, bytes int64
	var links []member
	err = each(f, func(m member, body io.Reader) error {
		if files++; files > d.limits.files {
			return fmt.Errorf("the archive holds more than %d files", d.limits.files)
		}
		if m.what == aStranger || !d.links && (m.what == aSymlink || m.what == aHardLink) {
			return errors.New("the archive holds more than files and folders")
		}
		if m.name == "." { // the folder of all
			return nil
		}
		if err := d.checkName(m.name); err != nil {
			return err
		}
		switch m.what {
		case aSymlink:
			if path.IsAbs(m.target) || leadsOut(path.Join(path.Dir(m.name), m.target)) {
				return errLinkOut
			}
			links = append(links, m)
		case aHardLink:
			if err := d.checkName(m.target); err != nil {
				return err
			}
			links = append(links, m)
		}
		n, err := io.Copy(io.Discard, io.LimitReader(body, d.limits.unpacked-bytes+1))
		if bytes += n; bytes > d.limits.unpacked {
			return fmt.Errorf("the archive holds more than %s", size(d.limits.unpacked))
		}
		return err
	})
	if err != nil {
		return err
	}
	if err := room(tree, bytes); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	err = each(f, func(m member, body io.Reader) error {
		switch m.what {
		case aFolder:
			return root.MkdirAll(m.name, 0o755)
		case aFile:
			return writeFile(root, m, body)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, l := range links {
		err := root.MkdirAll(path.Dir(l.name), 0o755)
		if err == nil && l.what == aHardLink {
			err = root.Link(l.target, l.name)
		} else if err == nil {
			err = root.Symlink(filepath.FromSlash(l.target), l.name)
		}
		if err != nil {
			return twice(err)
		}
	}
	for _, l := range links { // a link can lead out through another one, which its own text does not show
		if _, err := root.Stat(l.name); err != nil {
			return errLinkOut
		}
	}
	if err := root.Chmod(d.entry, 0o755); err != nil && !errors.Is(err, fs.ErrNotExist) { // the installer says that it is missing
		return err
	}
	return nil
}

var errLinkOut = errors.New("the archive holds a link to something outside of it")

func writeFile(root *os.Root, m member, from io.Reader) error {
	if err := root.MkdirAll(path.Dir(m.name), 0o755); err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if m.exec {
		mode = 0o755
	}
	f, err := root.OpenFile(m.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return twice(err)
	}
	_, err = io.Copy(f, from)
	return errors.Join(err, f.Close())
}

// twice explains a name that is there already: on many disks README and readme are one file.
func twice(err error) error {
	if errors.Is(err, fs.ErrExist) {
		return errors.New("the archive holds two files that have one name on this disk")
	}
	return err
}

// forWindows matches a part of a path that Windows refuses, or takes for a device, another stream or another name.
var forWindows = regexp.MustCompile(`(?i)[<>:"|?*\\\x00-\x1f]|[. ]$|^(?:con|prn|aux|nul|conin\$|conout\$|(?:com|lpt)[0-9¹²³]) *(?:\.|$)`)

// checkName refuses a name that leads out of the archive or that this system cannot hold. It judges by the text alone, the
// same on every computer. name is path.Clean's.
func (d download) checkName(name string) error {
	if leadsOut(name) {
		return errors.New("path escapes from parent")
	}
	for part := range strings.SplitSeq(name, "/") {
		if d.windows && forWindows.MatchString(part) {
			return errors.New("the archive holds a name that Windows does not take")
		}
	}
	return nil
}

func leadsOut(name string) bool {
	return path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../")
}

func eachInTar(ctx context.Context, f *os.File, plain func(io.Reader) (io.Reader, error), visit visitor) error {
	r, err := plain(untilDone{ctx, f})
	if err != nil {
		return err
	}
	for files := tar.NewReader(r); ; {
		h, err := files.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		m := member{name: path.Clean(h.Name), exec: h.Mode&0o111 != 0, target: h.Linkname}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader: // a comment, such as git's
			continue
		case tar.TypeReg:
		case tar.TypeDir:
			m.what = aFolder
		case tar.TypeSymlink:
			m.what = aSymlink
		case tar.TypeLink:
			m.what, m.target = aHardLink, path.Clean(h.Linkname)
		default:
			m.what = aStranger
		}
		if err := visit(m, files); err != nil {
			return err
		}
	}
}

func eachInZip(ctx context.Context, f *os.File, _ func(io.Reader) (io.Reader, error), visit visitor) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	r, err := zip.NewReader(f, st.Size())
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // checkName says that
		return err
	}
	one := func(z *zip.File) error {
		// Some Windows programs write backslashes, against the format.
		m := member{name: path.Clean(strings.ReplaceAll(z.Name, `\`, "/")), exec: z.Mode()&0o111 != 0}
		body, err := z.Open()
		if err != nil {
			return err
		}
		defer body.Close()
		switch mode := z.Mode(); {
		case mode.IsDir() || strings.HasSuffix(z.Name, `\`):
			m.what = aFolder
		case mode&fs.ModeSymlink != 0:
			target, err := io.ReadAll(io.LimitReader(body, 4096))
			if err != nil {
				return err
			}
			m.what, m.target = aSymlink, string(target)
		case !mode.IsRegular():
			m.what = aStranger
		}
		return visit(m, untilDone{ctx, body})
	}
	for _, z := range r.File {
		if err := one(z); err != nil {
			return err
		}
	}
	return nil
}

// untilDone reads from r until ctx ends.
type untilDone struct {
	ctx context.Context
	r   io.Reader
}

func (u untilDone) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.r.Read(p)
}

// freeBytes is what this user can still write on dir's disk.
var freeBytes = diskFree

// room refuses an install on a disk without twice its size: beside the old copy the new one must fit, and the person's own
// work must go on.
func room(dir string, unpacked int64) error {
	free, err := freeBytes(dir)
	if err != nil { // then the disk itself says it when it is full
		return nil
	}
	if missing := 2*unpacked - free; missing > 0 {
		return failure{contract.ProblemDiskFull, fmt.Sprintf("the disk needs %s more free space", size(missing))}
	}
	return nil
}

// size is n for a person, never less than it is.
func size(n int64) string {
	const mb, gb = 1_000_000, 1_000_000_000
	if n > gb {
		return fmt.Sprintf("%.1f GB", float64((n+gb/10-1)/(gb/10))/10)
	}
	return fmt.Sprintf("%d MB", (n+mb-1)/mb)
}
