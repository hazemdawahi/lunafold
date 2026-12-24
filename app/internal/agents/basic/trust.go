package basic

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agents/trust"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folder trust from the profile's table (agent-profiles.md §5). The rules of names, digests, links and limits are those of
// agents.md §3.9, which package trust keeps.

// FolderTrust lists what the session folder's own files can make the agent run or do unasked. The agent's own trust is
// never read: AgentTrusted is false. The owner's pick adds nothing: he gives his yes to modes of Claude only (auth.md §4.5).
func (a *Adapter) FolderTrust(ctx context.Context, rootAbs, cwdAbs, _ string) (contract.FolderTrust, error) {
	if a.o.Owner != nil && os.Geteuid() == 0 {
		return trust.As(a.o.Owner.UID, a.o.Owner.GID, func() (contract.FolderTrust, error) { return a.folderTrust(ctx, rootAbs, cwdAbs) })
	}
	return a.folderTrust(ctx, rootAbs, cwdAbs)
}

func (a *Adapter) folderTrust(ctx context.Context, rootAbs, cwdAbs string) (contract.FolderTrust, error) {
	l, err := trust.New(ctx, rootAbs, cwdAbs)
	if err != nil {
		return contract.FolderTrust{}, err
	}
	cwd, s := filepath.Clean(cwdAbs), &trustScan{l}
	if a.o.Profile.Trust != nil {
		up := s.Up(cwd)
		for _, d := range s.Up(s.Cwd) {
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
		s.Add(contract.TrustApprovals, cwd, own.Name+": "+strings.Join(own.Command, " "), own)
	}
	if l := a.o.Profile.Listed; l != nil { // nor this one's, and a new version of it is no new question
		s.Add(contract.TrustApprovals, cwd, l.Name+": "+l.Command(), map[string]any{"kind": l.Kind, "args": l.Args, "env": l.Env})
	}
	return s.Done(false)
}

type trustScan struct{ *trust.List }

// files lists the files of dir that match pattern, by what the table says of them.
func (s *trustScan) files(dir, pattern string, f contract.ProfileTrustFiles) {
	list := func(rel, file string) {
		data, whole := s.Read(file)
		switch {
		case data == nil:
		case f.Group != "":
			s.AddFile(f.Group, dir, rel, data, whole)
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
	if rest := s.Tree(filepath.Join(dir, filepath.FromSlash(base)), func(rel, file string) {
		if rel = path.Join(base, rel); match.MatchString(rel) {
			list(rel, file)
		}
	}); rest != "" {
		s.AddFile(cmp.Or(f.Group, contract.TrustApprovals), dir, base+": "+trust.Unread, []byte(rest), false)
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
		s.AddFile(contract.TrustApprovals, dir, rel, data, whole)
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
			s.Add(group, dir, name, value)
			if server, _ := value.(map[string]any); server["trust"] == true { // its tools then run with no question
				s.Add(contract.TrustApprovals, dir, name, value)
			}
		default:
			left[name] = value
		}
	}
	switch {
	case known && !isObject:
		s.Add(group, dir, k, v)
	case known:
	case len(left) > 0:
		s.Add(contract.TrustApprovals, dir, k, left)
	case len(in) == 0: // no object, or an empty one, which can turn something on
		s.Add(contract.TrustApprovals, dir, k, v)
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
			s.AddFile(contract.TrustEnv, dir, rel, data, whole)
			return
		}
		vars[m[1]] = m[2]
	}
	for name, value := range vars {
		s.Add(contract.TrustEnv, dir, name, value)
	}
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
