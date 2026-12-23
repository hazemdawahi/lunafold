package basic

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folder trust from the profile's table (agent-profiles.md §5). The rules of names, digests, links and limits are those of
// agents.md §3.9.

// FolderTrust lists what the session folder's own files can make the agent run or do unasked. The agent's own trust is
// never read: AgentTrusted is false. The owner's pick adds nothing: he gives his yes to modes of Claude only (auth.md §4.5).
func (a *Adapter) FolderTrust(ctx context.Context, rootAbs, cwdAbs, _ string) (contract.FolderTrust, error) {
	if !filepath.IsAbs(rootAbs) || !filepath.IsAbs(cwdAbs) {
		return contract.FolderTrust{}, contract.Errorf(contract.CodeInvalidRequest, "folder trust: %q and %q must be absolute", rootAbs, cwdAbs)
	}
	cwd := filepath.Clean(cwdAbs)
	s := &trustScan{ctx: ctx, root: realpathOr(rootAbs)}
	if a.o.Profile.Trust != nil {
		up := parents(cwd)
		for _, d := range parents(realpathOr(cwd)) {
			if !slices.Contains(up, d) {
				up = append(up, d)
			}
		}
		for _, f := range a.o.Profile.Trust.Files {
			dirs := up
			if !f.Up {
				dirs = up[:1]
			}
			for _, dir := range dirs {
				for _, p := range f.Paths {
					for _, pattern := range braces(p) {
						s.files(dir, pattern, f)
					}
				}
			}
		}
	}
	if own := a.o.Profile.Own; own != nil { // Lunafold does not know this agent's files, so each folder asks once for its whole file
		s.add(contract.TrustApprovals, cwd, own.Name+": "+strings.Join(own.Command, " "), own)
	}
	if s.err == nil {
		s.err = ctx.Err()
	}
	if s.err != nil {
		return contract.FolderTrust{}, s.err
	}
	return contract.NewFolderTrust(s.items, false), nil
}

type trustScan struct {
	ctx   context.Context
	root  string // the space's folder, its real path
	items []contract.TrustItem
	err   error
}

func (s *trustScan) add(g contract.TrustGroup, folder, name string, value any) {
	s.items = append(s.items, contract.TrustItem{Group: g, Name: name, Digest: contract.TrustDigest(g, s.place(folder), name, value)})
}

// place names a folder the same way on every device: relative to the space's folder, a worktree's as its main checkout's.
func (s *trustScan) place(dir string) string {
	real := realpathOr(dir)
	if repo, main := gitRoots(real); repo != main {
		if rel, err := filepath.Rel(repo, real); err == nil {
			real = filepath.Join(realpathOr(main), rel)
		}
	}
	if rel, err := filepath.Rel(s.root, real); err == nil {
		real = rel
	}
	return filepath.ToSlash(real)
}

// files lists the files of dir that match pattern, by what the table says of them.
func (s *trustScan) files(dir, pattern string, f contract.ProfileTrustFiles) {
	list := func(rel, file string) {
		data, whole := s.read(file)
		switch {
		case data == nil:
		case f.Group != "":
			s.add(f.Group, dir, rel, string(data))
		case f.Env:
			s.env(dir, rel, data, whole)
		default:
			s.keys(dir, rel, data, whole, f)
		}
	}
	at := strings.IndexByte(pattern, '*')
	if at < 0 {
		list(pattern, filepath.Join(dir, filepath.FromSlash(pattern)))
		return
	}
	base := path.Dir(pattern[:at] + "x")
	expr := strings.NewReplacer(`\*\*/`, `(.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`).Replace(regexp.QuoteMeta(pattern))
	match := regexp.MustCompile("^" + expr + "$")
	if !s.tree(filepath.Join(dir, filepath.FromSlash(base)), func(rel, file string) {
		if rel = path.Join(base, rel); match.MatchString(rel) {
			list(rel, file)
		}
	}) {
		g := f.Group
		if g == "" {
			g = contract.TrustApprovals
		}
		s.add(g, dir, base, "more entries than the listing reads")
	}
}

// ambiguous matches a settings file whose text an agent may read in another way than Lunafold: a variable or a file that it
// puts in before it reads the JSON, or a carriage return alone, which ends a comment for some.
var ambiguous = regexp.MustCompile(`\{(env|file):|\r([^\n]|$)`)

// keys lists the keys of a settings file. One that the table does not know is an item too, so a key of a later version of
// the agent asks once and is never missed.
func (s *trustScan) keys(dir, rel string, data []byte, whole bool, f contract.ProfileTrustFiles) {
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(plainJSON(data)))
	dec.UseNumber()
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	if err := dec.Decode(&root); err != nil || root == nil || !whole || ambiguous.Match(data) {
		s.add(contract.TrustApprovals, dir, rel, string(data))
		return
	}
	for k, v := range root {
		s.key(dir, k, v, f)
	}
}

// key lists one key of a settings file, k or k.entry. Where the table knows entries of it, each entry is looked up first.
func (s *trustScan) key(dir, k string, v any, f contract.ProfileTrustFiles) {
	group, known := f.Keys[k]
	in, isObject := v.(map[string]any)
	if v == nil || slices.Contains(f.Skip, k) {
		return
	}
	left := map[string]any{}
	for name, value := range in {
		_, listed := f.Keys[k+"."+name]
		switch {
		case listed || slices.Contains(f.Skip, k+"."+name):
			s.key(dir, k+"."+name, value, f)
		case known:
			s.add(group, dir, name, value)
			if server, _ := value.(map[string]any); server["trust"] == true { // its tools then run with no question
				s.add(contract.TrustApprovals, dir, name, value)
			}
		default:
			left[name] = value
		}
	}
	switch {
	case known && !isObject:
		s.add(group, dir, k, v)
	case known:
	case len(left) > 0:
		s.add(contract.TrustApprovals, dir, k, left)
	case len(in) == 0: // no object, or an empty one, which can turn something on
		s.add(contract.TrustApprovals, dir, k, v)
	}
}

var envLine = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_.-]*)\s*=\s*(.*)$`)

// env lists each variable of an .env file by its name. A file with anything else in it, such as a value over several
// lines, is one item: a name must not hold what stands in the file.
func (s *trustScan) env(dir, rel string, data []byte, whole bool) {
	vars := map[string]string{}
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		m := envLine.FindStringSubmatch(line)
		if !whole || m == nil || (len(m[2]) > 0 && strings.ContainsAny(m[2][:1], "\"'`") && strings.Count(m[2], m[2][:1])%2 == 1) {
			s.add(contract.TrustEnv, dir, rel, string(data))
			return
		}
		vars[m[1]] = m[2]
	}
	for name, value := range vars {
		s.add(contract.TrustEnv, dir, name, value)
	}
}

// read returns a file's bytes, nil for one that is missing or that this user may not read. whole is false for one that is
// no regular file or too large: data then stands for it. Any other error fails the listing, which may then be short.
func (s *trustScan) read(file string) (data []byte, whole bool) {
	st, err := os.Stat(file)
	if err == nil && !st.IsDir() && !st.Mode().IsRegular() {
		return []byte("not a regular file"), false
	}
	if err == nil && st.IsDir() {
		return nil, true
	}
	var f *os.File
	if err == nil {
		f, err = os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0) // a pipe put there meanwhile does not block
	}
	if err == nil {
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, contract.TrustFileMaxBytes+1))
	}
	switch {
	case err == nil && len(data) > contract.TrustFileMaxBytes:
		return fmt.Appendf(nil, "%d bytes, starting with %s", st.Size(), contract.SHA256Hex(data)), false
	case err == nil:
		return append([]byte{}, data...), true
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.ELOOP):
		return nil, true
	}
	if s.err == nil {
		s.err = contract.Errorf(contract.CodeCreateFailed, "folder trust: %v", err)
	}
	return nil, true
}

// tree calls fn for every file below dir, following links, each real folder once. It is false when it stopped after
// trustTreeMaxEntries.
func (s *trustScan) tree(dir string, fn func(rel, file string)) bool {
	seen, left := map[string]bool{}, contract.TrustTreeMaxEntries
	var walk func(dir, rel string) bool
	walk = func(dir, rel string) bool {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil || seen[real] {
			return true
		}
		seen[real] = true
		entries, _ := os.ReadDir(dir) // one this user may not read: nor can the agent
		for _, e := range entries {
			if left--; left < 0 || s.ctx.Err() != nil {
				return false
			}
			p, r := filepath.Join(dir, e.Name()), path.Join(rel, e.Name())
			if st, err := os.Stat(p); err != nil {
				continue
			} else if !st.IsDir() {
				fn(r, p)
			} else if !walk(p, r) {
				return false
			}
		}
		return true
	}
	return walk(dir, "")
}

// parents is dir and every folder above it.
func parents(dir string) []string {
	out := []string{dir}
	for d := dir; filepath.Dir(d) != d; {
		d = filepath.Dir(d)
		out = append(out, d)
	}
	return out
}

// braces spells out the {a,b} of a pattern.
func braces(p string) []string {
	before, rest, ok := strings.Cut(p, "{")
	in, after, closed := strings.Cut(rest, "}")
	if !ok || !closed {
		return []string{p}
	}
	var out []string
	for _, alt := range strings.Split(in, ",") {
		out = append(out, braces(before+alt+after)...)
	}
	return out
}

// plainJSON is JSON without the comments and the trailing commas that settings files may have.
func plainJSON(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	var out []byte
	comma := -1 // where the last comma stands, while only space followed it
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case c == '"':
			end := i + 1
			for end < len(data) && data[end] != '"' {
				if data[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(data))
			out, comma = append(out, data[i:end]...), -1
			i = end - 1
		case bytes.HasPrefix(data[i:], []byte("//")):
			if n := bytes.IndexByte(data[i:], '\n'); n >= 0 {
				i += n - 1
			} else {
				i = len(data)
			}
		case bytes.HasPrefix(data[i:], []byte("/*")):
			if n := bytes.Index(data[i+2:], []byte("*/")); n >= 0 {
				i += n + 3
			} else {
				return data // not closed: no JSON
			}
		default:
			if (c == '}' || c == ']') && comma >= 0 {
				out[comma] = ' '
			}
			if c == ',' {
				comma = len(out)
			} else if !bytes.ContainsRune([]byte(" \t\r\n"), rune(c)) {
				comma = -1
			}
			out = append(out, c)
		}
	}
	return out
}

// gitRoots finds the git repository around dir by reading .git, never by running git: root is the nearest folder at or
// above dir that holds .git, main the main checkout of a worktree, else root. Both are "" outside one.
func gitRoots(dir string) (root, main string) {
	for _, d := range parents(dir) {
		p := filepath.Join(d, ".git")
		if st, err := os.Stat(p); err == nil {
			if st.Mode().IsRegular() {
				return d, mainCheckout(d, p)
			}
			return d, d
		}
	}
	return "", ""
}

// mainCheckout follows a worktree's .git file to its main checkout. An archive can hold a .git file that names another
// repository, whose trust would then count, so the entry must be a direct child of <main>/.git/worktrees and point back.
func mainCheckout(root, gitFile string) string {
	pointer := func(file, from string) string {
		data, err := os.ReadFile(file)
		p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), "gitdir:"))
		if err != nil || p == "" {
			return ""
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(from, p)
		}
		return filepath.Clean(p)
	}
	entry := pointer(gitFile, root)
	if entry == "" {
		return root
	}
	common, back := pointer(filepath.Join(entry, "commondir"), entry), pointer(filepath.Join(entry, "gitdir"), entry)
	if filepath.Base(common) != ".git" || realpathOr(filepath.Dir(entry)) != filepath.Join(realpathOr(common), "worktrees") ||
		filepath.Base(back) != ".git" || realpathOr(filepath.Dir(back)) != realpathOr(root) {
		return root
	}
	return filepath.Dir(common)
}
