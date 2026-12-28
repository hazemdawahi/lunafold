package agentstate

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// An agent reads the environment files of any project, not only of the one its conversation runs in. So before text of a typed
// conversation goes up, the files are read that it names, and those in the folders in which it was at work, and their values
// stay out (values.md §6.7, D-1106). With sessions of our own only those of its project do (keepOut).

// envPathMax is how far in front of the name of an environment file its folder is looked for.
const envPathMax = 4 << 10

// keepOutNamed has the values of the environment files around lines of a conversation replaced from now on, before the lines
// go up; cwd is its folder, "" when nobody knows it. The caller holds work.
func (s *Sync) keepOutNamed(ctx context.Context, cwd string, lines []byte) {
	if len(lines) > 0 {
		s.keepOutAround(ctx)
		s.keepOutIn(ctx, cwd, lines, true)
	}
}

// keepOutAround has the values of every project kept out, also of one that is new: typed conversations go to every computer.
// It looks once for all that a conversation sends at a time (keepOut). The caller holds work.
func (s *Sync) keepOutAround(ctx context.Context) {
	if s.typed() && s.deps.KeepOut != nil && !s.keptAll {
		s.keptAll = true
		s.deps.KeepOut(ctx, "")
	}
}

// keepOutIn is keepOutNamed without a look at the projects around, for lines of a conversation or for one text. Any
// goroutine may call it.
func (s *Sync) keepOutIn(ctx context.Context, cwd string, text []byte, lines bool) {
	if !s.typed() || s.deps.KeepOut == nil {
		return
	}
	k := &keeping{s: s, ctx: ctx, stats: map[string]fs.FileInfo{}, learned: map[string]bool{}, cwds: map[string]bool{}}
	k.workedIn(cwd)
	if !lines {
		k.take(cwd, []string{string(text)}, nil)
		return
	}
	for line := range bytes.Lines(text) {
		var v any
		if k.tells(line) && json.Unmarshal(line, &v) == nil {
			var texts, folders []string
			jsonTexts(v, "", &texts, &folders)
			k.take(cwd, texts, folders)
		}
	}
}

// keeping is one run of keepOutIn.
type keeping struct {
	s       *Sync
	ctx     context.Context
	stats   map[string]fs.FileInfo // by path: what stands there, nil for nothing and outside of every space
	learned map[string]bool        // the folders whose files were read
	cwds    map[string]bool        // the folders that lines had, as they stand there
}

// tells reports whether a line can say where an environment file lies, and is worth a closer look: nearly all of a long
// conversation says nothing new.
func (k *keeping) tells(line []byte) bool {
	if len(envNamesIn(line)) > 0 || bytes.Contains(line, []byte("workdir")) || len(cdsIn(line)) > 0 {
		return true
	}
	fresh := false
	for {
		_, rest, ok := bytes.Cut(line, []byte("cwd"))
		if !ok {
			return fresh
		}
		rest = bytes.TrimLeft(rest, `\": `)
		dir, _, _ := bytes.Cut(rest[:min(len(rest), envPathMax)], []byte{'"'})
		if line = rest; !k.cwds[string(dir)] {
			k.cwds[string(dir)], fresh = true, true
		}
	}
}

// take looks at the texts of a line, and at the folders that it has as those where it was at work.
func (k *keeping) take(cwd string, texts, folders []string) {
	at := []string{cwd}
	for _, dir := range folders {
		at = append(at, k.s.foldersOf(dir, at[:1])...)
	}
	for _, dir := range at {
		k.workedIn(dir)
	}
	for _, text := range texts {
		for _, p := range k.s.envPaths(text, slices.Concat(at, k.cds(text, at))) {
			if st := k.stat(p); st != nil && st.Mode().IsRegular() {
				k.learn(filepath.Dir(p))
			}
		}
	}
}

// cds are the folders that the commands in text go to with cd, each from one of folders or from where the one before it led.
func (k *keeping) cds(text string, folders []string) (out []string) {
	var last []string
	for _, i := range cdsIn([]byte(text)) {
		var next []string
		for _, dir := range k.s.foldersOf(argument(text[i:]), slices.Concat(folders, last)) {
			if !slices.Contains(next, dir) && k.workedIn(dir) {
				next = append(next, dir)
			}
		}
		if next != nil {
			out, last = append(out, next...), next
		}
	}
	return out
}

// workedIn has the values right in dir kept out, when that is a folder of a space.
func (k *keeping) workedIn(dir string) bool {
	if st := k.stat(dir); st == nil || !st.IsDir() {
		return false
	}
	k.learn(dir)
	return true
}

func (k *keeping) learn(dir string) {
	if !k.learned[dir] {
		k.learned[dir] = true
		k.s.deps.KeepOut(k.ctx, dir)
	}
}

// stat is what stands at p in a space, or behind a link there. It asks the disk once.
func (k *keeping) stat(p string) fs.FileInfo {
	st, known := k.stats[p]
	if !known {
		if _, _, in := LinkedOf(k.s.tok.Profile().Spaces, p); in { // also in a folder that is kept on one computer
			st, _ = os.Stat(p)
		}
		k.stats[p] = st
	}
	return st
}

// envNamesIn is where in b, in order, a name begins that can be one of an environment file (contract.IsValuesFile). It
// passes over process.env and the like, which stand everywhere in code.
func envNamesIn(b []byte) []int { return wordsIn(b, ".env", ".dev.vars") }

// cdsIn is where in b, in order, a command begins that goes to another folder.
func cdsIn(b []byte) []int { return wordsIn(b, "cd ", "pushd ", "Set-Location ") }

// wordsIn is where in b, in order, one of words begins, and not inside another name.
func wordsIn(b []byte, words ...string) (at []int) {
	for _, word := range words {
		for from := 0; ; from += len(word) {
			i := bytes.Index(b[from:], []byte(word))
			if i < 0 {
				break
			}
			from += i
			if from == 0 || !inName(b[from-1]) || from > 1 && b[from-2] == '\\' { // in JSON \n is the end of a line
				at = append(at, from)
			}
		}
	}
	slices.Sort(at)
	return at
}

// inName reports whether c belongs to a name, so that what follows it is no name of its own.
func inName(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || c >= 0x80 || strings.IndexByte("_-.)]", c) >= 0
}

// jsonTexts collects the texts of v that can name an environment file or go to another folder, and the folders that it was at
// work in. JSON can stand in a text: Codex writes the input of a tool so.
func jsonTexts(v any, key string, texts, folders *[]string) {
	switch v := v.(type) {
	case string:
		if key == "cwd" || key == "workdir" {
			*folders = append(*folders, v)
		}
		if strings.HasPrefix(v, "{") {
			var input map[string]any
			if json.Unmarshal([]byte(v), &input) == nil {
				jsonTexts(input, "", texts, folders)
				return
			}
		}
		if strings.Contains(v, ".env") || strings.Contains(v, ".dev.vars") || len(cdsIn([]byte(v))) > 0 {
			*texts = append(*texts, v)
		}
	case []any:
		for _, x := range v {
			jsonTexts(x, "", texts, folders)
		}
	case map[string]any:
		for k, x := range v {
			jsonTexts(x, k, texts, folders)
		}
	}
}

// envPaths are the files that text can mean with the names of environment files in it, folders those that a relative path
// can start in. Where a path begins is not always clear in a command or a sentence, so one name can give several.
func (s *Sync) envPaths(text string, folders []string) (out []string) {
	spaces := s.tok.Profile().Spaces
	add := func(dir, name string) {
		for _, dir := range s.foldersOf(dir, folders) {
			out = append(out, filepath.Join(dir, name))
		}
	}
	for _, i := range envNamesIn([]byte(text)) {
		end := i
		for end < len(text) && inName(text[end]) && text[end] != ')' && text[end] != ']' {
			end++
		}
		name := strings.TrimRight(text[i:end], ".")
		if !contract.IsValuesFile(name) {
			continue
		}
		before := text[max(0, i-envPathMax):i]
		before = before[strings.LastIndexAny(before, "\r\n")+1:]
		word := before[wordStart(before):]
		add(word, name)
		if quoted := before[strings.LastIndexAny(before, "\"'`")+1:]; quoted != word { // a folder with a space in its name
			add(quoted, name)
		}
		for _, root := range spaces {
			if at := strings.LastIndex(before, root); at >= 0 && before[at:] != word {
				add(before[at:], name)
			}
		}
	}
	return out
}

// foldersOf are the folders that dir can mean, as a command or a line has it: a relative one starts in one of folders.
func (s *Sync) foldersOf(dir string, folders []string) (out []string) {
	if runtime.GOOS != "windows" {
		dir = strings.ReplaceAll(dir, `\ `, " ")
	} else if len(dir) > 2 && dir[0] == '/' && isLetter(dir[1]) && dir[2] == '/' { // Git Bash
		dir = dir[1:2] + ":" + dir[2:]
	}
	for _, home := range []string{"~", "$HOME", "${HOME}", "%USERPROFILE%"} {
		if rest, ok := strings.CutPrefix(dir, home); ok && (rest == "" || isWinSep(rest[0])) {
			dir = s.tok.Profile().Home + rest
			break
		}
	}
	if filepath.IsAbs(dir) {
		return []string{filepath.Clean(dir)}
	}
	for _, f := range folders {
		if f != "" {
			out = append(out, filepath.Join(f, dir))
		}
	}
	return out
}

// argument is the first argument of the command that s begins with, behind its options.
func argument(s string) string {
	for {
		_, s, _ = strings.Cut(s, " ")
		if s = strings.TrimLeft(s, " "); !strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "/d ") {
			break
		}
	}
	if s != "" && (s[0] == '"' || s[0] == '\'') {
		quoted, _, _ := strings.Cut(s[1:], s[:1])
		return quoted
	}
	for i := range len(s) {
		if s[i] <= ' ' && (i == 0 || s[i-1] != '\\' || runtime.GOOS == "windows") || strings.IndexByte("\"'`<>|;&()", s[i]) >= 0 {
			return s[:i]
		}
	}
	return s
}

// wordStart is where the word at the end of s begins, as the folder of a file: behind a space, a quote or a sign of the
// shell. A drive and its colon belong to it, and so does a space behind a \.
func wordStart(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		switch c := s[i]; {
		case c == ' ' && i > 0 && s[i-1] == '\\' && runtime.GOOS != "windows":
		case c == ':' && i > 0 && isLetter(s[i-1]) && i+1 < len(s) && isWinSep(s[i+1]) && (i == 1 || !inName(s[i-2])):
		case c == '@' && i > 0 && s[i-1] > ' ': // as in packages/@acme/api
		case c <= ' ' || strings.IndexByte("\"'`<>|;&()[],=:@", c) >= 0:
			return i + 1
		}
	}
	return 0
}
