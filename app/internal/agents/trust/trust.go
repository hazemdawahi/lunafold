// Package trust reads a session folder's own files for the trust lists of the agents (agents.md §3.9), and finds them as an
// agent that starts in that folder does. So a folder cannot show Lunafold one file and the agent another, and what a list
// cannot read or find out is an item of it, never nothing.
package trust

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// Unread is the name of an item for what a list does not read, after the folder's name for a tree with too many files.
const Unread = "files that Lunafold did not read"

// List is the trust list of a session folder while it is made.
type List struct {
	Space string // the space's folder, its real path
	Cwd   string // the session folder's real path: where the agent starts
	Items []contract.TrustItem

	MaxEntries int // trustTreeMaxEntries; a test lowers it

	ctx     context.Context
	err     error
	left    int64             // of trustReadMaxBytes
	counted map[string]bool   // the files that it was taken from
	unread  []string          // the files that no longer fitted, and the paths too long to open
	places  map[string]string // Place, by folder
	strange bool              // Real followed a link that Claude Code does not follow to a .git
}

// New begins the list of the session folder cwdAbs in the space's folder rootAbs.
func New(ctx context.Context, rootAbs, cwdAbs string) (*List, error) {
	if !filepath.IsAbs(rootAbs) || !filepath.IsAbs(cwdAbs) {
		return nil, contract.Errorf(contract.CodeInvalidRequest, "folder trust: %q and %q must be absolute", rootAbs, cwdAbs)
	}
	real := func(p string) string { // as this process sees it, which starts the agent there
		if real, err := filepath.EvalSymlinks(p); err == nil {
			return real
		}
		return filepath.Clean(p)
	}
	return &List{Space: real(rootAbs), Cwd: real(cwdAbs), ctx: ctx, MaxEntries: contract.TrustTreeMaxEntries, left: contract.TrustReadMaxBytes,
		counted: map[string]bool{}, places: map[string]string{}}, nil
}

// Add lists an item of a file in folder (the one that holds .claude or .mcp.json).
func (l *List) Add(g contract.TrustGroup, folder, name string, value any) {
	l.Items = append(l.Items, contract.TrustItem{Group: g, Name: name, Digest: contract.TrustDigest(g, l.Place(folder), name, value)})
}

// AddFile lists a whole file by what Read gave for it, and the rest that Tree gave. What is not a file's own text has digests
// of another kind: no text or setting in a small file can have the digest that a large one has.
func (l *List) AddFile(g contract.TrustGroup, folder, name string, data []byte, whole bool) {
	if whole || string(data) == device {
		l.Add(g, folder, name, string(data))
		return
	}
	l.Items = append(l.Items, contract.TrustItem{Group: g, Name: name, Digest: contract.TrustDigest(g+" file", l.Place(folder), name, string(data))})
}

// Ended reports whether nothing more need be read: the list failed, or its time is up.
func (l *List) Ended() bool { return l.err != nil || l.ctx.Err() != nil }

// Done is the whole list, or why there is none: nothing starts on one that may be short.
func (l *List) Done(agentTrusted bool) (contract.FolderTrust, error) {
	if l.err == nil {
		l.err = l.ctx.Err()
	}
	if l.err != nil {
		return contract.FolderTrust{}, l.err
	}
	if l.unread != nil {
		l.AddFile(contract.TrustHelpers, l.Cwd, Unread, fmt.Appendf(nil, "%q", l.unread), false)
	}
	return contract.NewFolderTrust(l.Items, agentTrusted), nil
}

func (l *List) fail(err error) {
	if l.err == nil {
		l.err = contract.Errorf(contract.CodeCreateFailed, "folder trust: %v", err)
	}
}

// ---- where a path leads ----

var (
	// elsewhere is a path that leads into the folder, the root or an open file of a process, another place for each one.
	// Files 0 to 2 are the streams that Lunafold gives the agent: a link to /dev/stdout leads to nothing of a folder.
	elsewhere = regexp.MustCompile(`(?i)^(/proc/thread-self|/proc/[^/]+(/task/[^/]+)?/(cwd|root|fd/([3-9]|\d\d+))|/dev/fd/([3-9]|\d\d+))$`)
	// process is a link of the system that names the process which asks, this one here, or what that one has open.
	process = regexp.MustCompile(`^/proc/(self$|(self|\d+)/)`)
	// share is what Claude Code takes for a place on another computer, and does not follow a .git link to.
	share = regexp.MustCompile(`(?i)^(//|\\|/net(work)?(/|$))`)
)

// Real is the path of what an agent that starts in the session folder opens as p, an absolute path. It follows each link
// itself, since /proc/self/cwd is the session folder for that agent and another one for this process. A link to a place
// that only the running agent could tell is an item by itself. It leads to "", where nothing is, and so do a circle and a
// chain of more than 255 links, which no system opens.
func (l *List) Real(p string) string {
	const sep = string(filepath.Separator)
	base, rest, link, way := "", p, p, ""
	for links := 0; links <= 255; {
		if vol := filepath.VolumeName(rest); vol != "" || strings.HasPrefix(rest, sep) {
			base, rest = cmp.Or(vol, filepath.VolumeName(base))+sep, rest[len(vol):] // \dir on Windows is of the same drive
		}
		if rest = strings.TrimLeft(rest, sep); rest == "" {
			return base
		}
		name, after, _ := strings.Cut(rest, sep)
		next := filepath.Join(base, name)
		switch {
		case next == "/proc/self/cwd":
			next = l.Cwd
		case next == "/proc/self/root":
			next = sep
		case elsewhere.MatchString(next):
			l.Items = append(l.Items, contract.TrustItem{Group: contract.TrustHelpers, Name: rel(l.Cwd, link),
				Digest: contract.TrustDigest(contract.TrustHelpers+" link", rel(l.Space, link), "", way)})
			return ""
		}
		to, err := os.Readlink(next)
		if l.nothing(err) || process.MatchString(next) { // no link, or one to go on from by its name
			base, rest = next, strings.TrimLeft(after, sep)
			continue
		}
		if links++; !strings.HasPrefix(rel(l.Space, next), "..") {
			link = next // the item names the last one that is the folder's own, and its digest has where each one leads
		}
		l.strange = l.strange || share.MatchString(to) || share.MatchString(filepath.Join(base, to)) || !utf8.ValidString(to)
		way += to + "\n"
		rest = filepath.FromSlash(to) + sep + after
	}
	return ""
}

// Stat is what p leads to, nil where the agent finds nothing.
func (l *List) Stat(p string) fs.FileInfo {
	st, err := os.Stat(l.Real(p))
	if l.nothing(err) {
		return nil
	}
	return st
}

// Finds reports whether every program finds p, and the same file there. Real finds more than the system does: past the links
// that it follows, up again from a folder that is not there, and in the agent's folder behind /proc. Claude Code finds less.
// For what a list reads that is right. But a .git that ends a look hides what is above it, so such a thing has to be sure.
func (l *List) Finds(p string) bool {
	there, err := os.Stat(p)
	if err != nil {
		return false
	}
	l.strange = false
	st := l.Stat(p)
	return st != nil && !l.strange && os.SameFile(st, there)
}

// Has reports whether something is at p, whose folder is a real path. The disk decides on the name: HFS+ leaves some letters out.
func (l *List) Has(p string) bool {
	_, err := os.Lstat(p)
	return !l.nothing(err)
}

// ReadDir are the entries of the folder at real, a path that Real gave; none for one that this user may not read, since the
// agent cannot either. When he may enter it all the same it is unread: what it holds opens by its name.
func (l *List) ReadDir(real string) []fs.DirEntry {
	entries, err := os.ReadDir(real)
	if l.nothing(err); errors.Is(err, syscall.EACCES) && l.Finds(real+string(filepath.Separator)+".") {
		l.unread = append(l.unread, rel(l.Space, real))
	}
	return entries
}

// nothing reports an error of a path where the agent finds nothing either. Two stand in the way of this process alone: a
// path that is too long in one piece, though not by its links, is unread, and too many open files fail the list.
func (l *List) nothing(err error) bool {
	var at *fs.PathError
	switch {
	case errors.Is(err, syscall.ENAMETOOLONG) && errors.As(err, &at):
		l.unread = append(l.unread, rel(l.Space, at.Path))
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		l.fail(err)
	}
	return err != nil
}

// Tree calls fn for every file below dir, links followed, each real folder once. Past trustTreeMaxEntries it calls fn no
// more: rest then stands for the other files, by their names, sizes and times. Three times as many fail the list, as the
// whole disk behind a link does.
func (l *List) Tree(dir string, fn func(rel, file string)) (rest string) {
	seen, n, others := map[string]bool{}, 0, sha256.New()
	var walk func(dir, rel string)
	walk = func(dir, rel string) {
		if seen[dir] {
			return
		}
		seen[dir] = true
		for _, e := range l.ReadDir(dir) {
			if n++; n > 3*l.MaxEntries {
				l.fail(fmt.Errorf("%s holds more files than a list can cover", dir))
			}
			if l.Ended() {
				return
			}
			p, r := filepath.Join(dir, e.Name()), path.Join(rel, e.Name())
			if e.Type()&fs.ModeSymlink != 0 {
				p = l.Real(p)
			}
			st, err := os.Stat(p)
			switch {
			case l.nothing(err):
			case st.IsDir():
				walk(p, r)
			case n <= l.MaxEntries:
				fn(r, p)
			default:
				fmt.Fprintf(others, "%q %d %d\n", r, st.Size(), st.ModTime().UnixMilli()) // the sync keeps milliseconds
			}
		}
	}
	if walk(l.Real(dir), ""); n > l.MaxEntries {
		rest = fmt.Sprintf("%d entries, %x", n, others.Sum(nil))
	}
	return rest
}

// Read returns a file's bytes; nil for one that is missing or that this user may not read (nor can the agent). whole is
// false for one that is listed by its name, with data as its value: no regular file, one larger than trustFileMaxBytes, by
// its size and digest, or one that no longer fits into trustReadMaxBytes. Any other error fails the list.
func (l *List) Read(file string) (data []byte, whole bool) {
	data, whole, err := l.read(l.Real(file))
	switch {
	case err == nil:
		return data, whole
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EISDIR), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP):
	case errors.Is(err, syscall.ENAMETOOLONG):
		l.nothing(err)
	default:
		l.fail(err)
	}
	return nil, true
}

// device and pipe stand for files that a read could wait at for ever. Nothing of a folder comes out of a device, but any program
// can write settings into a pipe.
const device, pipe = "not a regular file", "a pipe"

func (l *List) read(file string) (data []byte, whole bool, err error) {
	st, err := os.Stat(file)
	switch {
	case err != nil:
		return nil, false, err
	case st.IsDir():
		return nil, false, syscall.EISDIR
	case st.Mode()&fs.ModeNamedPipe != 0:
		return []byte(pipe), false, nil
	case !st.Mode().IsRegular():
		return []byte(device), false, nil
	case l.counted[file]:
	case st.Size() > l.left:
		l.unread = append(l.unread, fmt.Sprintf("%s %d %d", rel(l.Space, file), st.Size(), st.ModTime().UnixMilli()))
		return []byte("not read"), false, nil
	default:
		l.counted[file], l.left = true, l.left-st.Size()
	}
	f, err := ownfile.Open(file, syscall.O_NONBLOCK) // a pipe put there meanwhile does not block the open
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		return []byte(pipe), false, nil
	}
	data, err = io.ReadAll(io.LimitReader(f, contract.TrustFileMaxBytes+1))
	if err != nil || len(data) <= contract.TrustFileMaxBytes {
		return data, true, err
	}
	sum := sha256.New()
	sum.Write(data)
	more, err := io.Copy(sum, io.LimitReader(f, contract.TrustReadMaxBytes)) // it may still grow
	return fmt.Appendf(nil, "%d bytes, %x", int64(len(data))+more, sum.Sum(nil)), false, err
}

// ---- where a folder stands ----

// Place names a folder the same way on every device and from every session folder: relative to the space's folder. A folder
// of a worktree is its main checkout's, whose trust covers it too: a copy with the same files asks nothing.
func (l *List) Place(dir string) string {
	if p, ok := l.places[dir]; ok {
		return p
	}
	real := l.Real(dir)
	repos, _ := l.Repos(real)
	for _, r := range repos {
		if r.Main != r.Root {
			real = filepath.Join(l.Real(r.Main), rel(r.Root, real))
			break
		}
	}
	l.places[dir] = rel(l.Space, real)
	return l.places[dir]
}

// Repo is a folder that holds a .git.
type Repo struct {
	Root string
	Git  string // its git folder: .git itself, or the one that a .git file names; "" where git may find none, or fail
	Main string // the main checkout of a linked worktree, else Root
	Bare string // the bare repository that Root is a worktree of, whose folder Claude Code takes for the main checkout
	Sure bool   // every program finds the .git (Finds)
}

// Repos are the folders at or above dir that hold a .git, the nearest first, up to git, where git itself ends its look (nil for
// nowhere): at the one that it takes for a repository, or at a .git file, where it fails if that leads to none. The agent may end
// its look at the nearest. Git goes on past a .git folder that is no repository, such as the empty one that a killed program
// leaves, so what stands above can run too.
func (l *List) Repos(dir string) (repos []Repo, git *Repo) {
	up, fails := Parents(dir), false
	for i, d := range up {
		if d = l.Real(d); !filepath.IsAbs(d) {
			continue
		}
		file := filepath.Join(d, ".git")
		r, real := Repo{Root: d, Git: file, Main: d, Sure: l.Finds(file)}, l.Real(file)
		st, err := os.Stat(real)
		// Real gives "" for a link that only the agent could follow. Claude Code goes past a pipe or a device. So do older versions
		// of git; newer ones fail there, and at a .git that they may not open.
		if l.nothing(err) && real != "" || err == nil && !st.IsDir() && !st.Mode().IsRegular() {
			fails = fails || !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR)
			continue
		}
		isFile := err == nil && !st.IsDir()
		if isFile {
			r.Git = l.pointer(file, "gitdir: ", lineEnd)
			if entry := l.pointer(file, "gitdir:", blanks); entry != "" {
				r.Main, r.Bare = l.mainCheckout(d, filepath.Clean(entry))
			}
		}
		good := l.isGit(r.Git)
		fails = fails || !r.Sure || !good && l.Has(file+"/commondir") // it fails at one that names no folder, too
		if !good || fails || slices.ContainsFunc(up[:i], l.isGit) {   // in a folder that is a bare repository itself git has no work tree
			r.Git = ""
		}
		if repos = append(repos, r); r.Sure && (good || isFile) {
			return repos, &r
		}
	}
	return repos, nil
}

// MainCheckout is the folder of the repository that dir lies in: the main checkout when it is a linked worktree, "" outside of
// one. It is for who needs no list, such as the folders in which sessions ran.
func MainCheckout(ctx context.Context, dir string) string {
	l, err := New(ctx, dir, dir)
	if err != nil {
		return ""
	}
	repos, _ := l.Repos(l.Cwd)
	if len(repos) == 0 {
		return ""
	}
	return repos[0].Main
}

// gitHead is what git takes for a HEAD: the name of a ref, or a commit.
var gitHead = regexp.MustCompile(`^(ref:[ \t\r\n]*refs/|[0-9a-fA-F]{40})`)

// isGit reports whether git takes dir for a git folder, by git's own rule.
func (l *List) isGit(dir string) bool {
	if dir == "" {
		return false
	}
	head, common := dir+"/HEAD", dir
	if to, err := os.Readlink(head); err == nil { // git reads such a link and does not follow it
		if !strings.HasPrefix(to, "refs/") {
			return false
		}
	} else if data, _ := l.Read(head); !gitHead.Match(data[:min(len(data), 255)]) || !l.Finds(head) { // it reads no more
		return false
	}
	if file := dir + "/commondir"; l.Has(file) { // a worktree's
		common = l.pointer(file, "", lineEnd)
	}
	return common != "" && l.Finds(common+"/objects/.") && l.Finds(common+"/refs/.") // folders that it may enter
}

// mainCheckout follows entry, the folder that the .git file of root names, and its commondir to the main checkout, or to the
// folder of a bare repository. An archive can hold a .git file that names another repository, whose trust would then count for
// it. So, by Claude Code's own rule, a worktree counts only when its entry is a direct child of <main>/.git/worktrees and that
// entry's gitdir file points back.
func (l *List) mainCheckout(root, entry string) (main, bare string) {
	common, back := filepath.Clean(l.pointer(entry+"/commondir", "", blanks)), l.pointer(entry+"/gitdir", "", blanks)
	switch {
	case filepath.Dir(entry) != filepath.Join(common, "worktrees") || back == "" || l.Real(back) != filepath.Join(l.Real(root), ".git"):
	case filepath.Base(common) == ".git":
		return filepath.Dir(common), ""
	case l.Stat(filepath.Join(common, ".git")) == nil:
		return root, common
	}
	return root, ""
}

// pointer is the path that a file of git holds after prefix, relative ones from that file's folder; "" for none. cut takes off
// what the reader leaves out.
func (l *List) pointer(file, prefix string, cut func(string) string) string {
	data, _ := l.Read(file)
	p, ok := strings.CutPrefix(cut(string(data)), prefix)
	if p = cut(p); !ok || p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Dir(file) + string(filepath.Separator) + p
	}
	return p
}

// lineEnd is all that git leaves out of such a file. blanks is JavaScript's trim, for what Claude Code reads there.
func lineEnd(s string) string { return strings.TrimRight(s, "\r\n") }

func blanks(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r == '\ufeff' || unicode.IsSpace(r) })
}

// Up are the real paths of dir and of every folder above it, as dir is written.
func (l *List) Up(dir string) (up []string) {
	for _, d := range Parents(dir) {
		if d = l.Real(d); d != "" && !slices.Contains(up, d) {
			up = append(up, d)
		}
	}
	return up
}

// Parents is dir and every folder above it.
func Parents(dir string) []string {
	out := []string{dir}
	for d := dir; filepath.Dir(d) != d; {
		d = filepath.Dir(d)
		out = append(out, d)
	}
	return out
}

// rel is p seen from dir, with "/", or p itself.
func rel(dir, p string) string {
	if r, err := filepath.Rel(dir, p); err == nil {
		p = r
	}
	return filepath.ToSlash(p)
}
