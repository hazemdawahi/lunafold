package sync

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// git's own settings of one disk (D-859). `git init` and `git clone` try the disk and write core.filemode, core.symlinks
// and core.ignorecase into the repository's config. A PC keeps its own three in its copy and sends the ones that the
// stored file has. Every other byte stays as it is.

// gitOwn is these three as [core] has them, quotes and all; "" is not set.
type gitOwn struct {
	FileMode   string `json:"f,omitempty"`
	Symlinks   string `json:"s,omitempty"`
	IgnoreCase string `json:"i,omitempty"`
}

// isGitConfig reports whether p is the config of a repository or of a submodule, and not a branch of that name.
func isGitConfig(p string) bool {
	_, inner, _ := gitDirOf(p)
	return inner == "config" || strings.HasPrefix(inner, "modules/") && baseOf(inner) == "config" && !strings.Contains(inner, "/refs/")
}

// gitOwnOf reads the three; of a key that is there twice it is the last one, as for git. ok is false for a config that
// this code does not understand: withGitOwn and withAutocrlf leave that one as it is.
func gitOwnOf(config []byte) (own gitOwn, ok bool) {
	c, ok := readGitConfig(config)
	if !ok {
		return gitOwn{}, false
	}
	return gitOwn{FileMode: c.last("filemode"), Symlinks: c.last("symlinks"), IgnoreCase: c.last("ignorecase")}, true
}

// gitOwnOnWindows is what git finds out on a PC's disk; links says whether this user may make symlinks.
func gitOwnOnWindows(links bool) gitOwn {
	return gitOwn{FileMode: "false", Symlinks: strconv.FormatBool(links), IgnoreCase: "true"}
}

// withGitOwn is config with these three: a value from gitOwnOf or gitOwnOnWindows takes the place of the one that is
// there or gets a line of its own, and "" takes the key out. So withGitOwn(withGitOwn(s, mine), own of s) is s again. A
// config without [core] gets nothing.
func withGitOwn(config []byte, own gitOwn) []byte {
	// A new line comes right after [core], so the last one here is the first one there.
	config = withCoreKey(config, "ignorecase", own.IgnoreCase)
	config = withCoreKey(config, "symlinks", own.Symlinks)
	return withCoreKey(config, "filemode", own.FileMode)
}

// withAutocrlf adds core.autocrlf = input where config does not set the key. With it git no longer reads core.eol, so a
// config whose owner wants CRLF there stays as it is.
func withAutocrlf(config []byte) []byte {
	c, ok := readGitConfig(config)
	if !ok || slices.ContainsFunc(c.keys, func(k coreKey) bool { return k.name == "autocrlf" }) {
		return config
	}
	if eol := strings.Trim(c.last("eol"), `"`); eol != "" && !strings.EqualFold(eol, "lf") {
		return config
	}
	if with, ok := c.insert("autocrlf", "input"); ok {
		return with
	}
	eol, end := c.eol(), ""
	if n := len(c.lines); n > 0 && c.lines[n-1].end == len(config) {
		end = eol // the last line has no line break yet
	}
	return slices.Concat(config, []byte(end+"[core]"+eol+"\tautocrlf = input"+eol))
}

func withCoreKey(config []byte, name, value string) []byte {
	c, ok := readGitConfig(config)
	if !ok {
		return config
	}
	if value == "" {
		for _, k := range slices.Backward(c.keys) {
			if k.name == name {
				from, to := c.place(k)
				config = slices.Concat(config[:from], config[to:])
			}
		}
		return config
	}
	for _, k := range slices.Backward(c.keys) {
		if k.name == name {
			return slices.Concat(config[:k.value], []byte(value), config[k.valueEnd:])
		}
	}
	if with, ok := c.insert(name, value); ok {
		return with
	}
	return config
}

// gitConfig is a config file as git reads it (https://git-scm.com/docs/git-config, "Syntax"): where its lines end, and
// the keys of [core]. A value that goes on after a backslash belongs to one line here.
type gitConfig struct {
	data  []byte
	lines []configLine
	keys  []coreKey
}

type configLine struct {
	end  int  // before its line break, or the end of the file
	core bool // [core] starts on it, and a line after it is in that section
}

type coreKey struct {
	name            string // in small letters
	line            int
	start           int // of the name
	value, valueEnd int // the value as it is written; the same when there is none
	stop            int // where the line's comment starts, else its end
}

func (c *gitConfig) last(name string) string {
	for _, k := range slices.Backward(c.keys) {
		if k.name == name {
			return string(c.data[k.value:k.valueEnd])
		}
	}
	return ""
}

// eol is the line break of the first line.
func (c *gitConfig) eol() string {
	if i := bytes.IndexByte(c.data, '\n'); i > 0 && c.data[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
}

// insert puts a line behind the one of the first [core].
func (c *gitConfig) insert(name, value string) ([]byte, bool) {
	i := slices.IndexFunc(c.lines, func(l configLine) bool { return l.core })
	if i < 0 {
		return nil, false
	}
	at := c.lines[i].end
	return slices.Concat(c.data[:at], []byte(c.eol()+"\t"+name+" = "+value), c.data[at:]), true
}

// place is what goes with k: its line with the line break before it, or k alone when a comment or [core] is there too.
func (c *gitConfig) place(k coreKey) (from, to int) {
	if k.line > 0 && k.stop == c.lines[k.line].end {
		before := c.lines[k.line-1].end
		if len(bytes.TrimSpace(c.data[before:k.start])) == 0 {
			return before, k.stop
		}
	}
	return k.start, k.stop
}

// readGitConfig reads data by git's own rules. ok is false where git would refuse the file, and for what git never writes:
// a key before the first section, a line break without its \n, one of the three keys without a value.
func readGitConfig(data []byte) (c *gitConfig, ok bool) {
	c = &gitConfig{data: data}
	// atBreak is the length of the line break at i: 0 is none.
	atBreak := func(i int) int {
		if i < len(data) && data[i] == '\n' {
			return 1
		} else if i+1 < len(data) && data[i] == '\r' && data[i+1] == '\n' {
			return 2
		}
		return 0
	}
	ends := func(i int) bool { return i >= len(data) || atBreak(i) > 0 }
	blank := func(i int) bool { return i < len(data) && (data[i] == ' ' || data[i] == '\t') }
	comment := func(i int) bool { return i < len(data) && (data[i] == '#' || data[i] == ';') }
	lineEnd := func(i int) int {
		for !ends(i) {
			i++
		}
		return i
	}
	for i, b := range data {
		if b == 0 || b == '\r' && atBreak(i) == 0 {
			return nil, false
		}
	}

	section, i := "", 0
	if bytes.HasPrefix(data, []byte("\ufeff")) {
		i = 3
	}
	for i < len(data) {
		line := configLine{}
		for {
			for blank(i) {
				i++
			}
			if comment(i) {
				i = lineEnd(i)
			}
			if ends(i) {
				break
			}
			if data[i] == '[' {
				if section, i = configHeader(data, i+1); section == "" {
					return nil, false
				}
				line.core = section == "core"
				continue
			}
			if section == "" || !configLetter(data[i]) {
				return nil, false
			}
			k := coreKey{line: len(c.lines), start: i}
			for i < len(data) && configNameByte(data[i]) {
				i++
			}
			k.name = strings.ToLower(string(data[k.start:i]))
			for blank(i) {
				i++
			}
			k.value, k.valueEnd = i, i
			if !ends(i) {
				if data[i] != '=' {
					return nil, false
				}
				i++
				found, quoted := false, false
				for !ends(i) && (quoted || !comment(i)) {
					n := 1
					switch {
					case blank(i) && !quoted:
						i++
						continue
					case data[i] == '\\' && atBreak(i+1) > 0:
						i += 1 + atBreak(i+1)
						continue
					case data[i] == '\\':
						if i+1 == len(data) || !strings.ContainsRune(`tbn\"`, rune(data[i+1])) {
							return nil, false
						}
						n = 2
					case data[i] == '"':
						quoted = !quoted
					}
					if !found {
						k.value, found = i, true
					}
					i += n
					k.valueEnd = i
				}
				if quoted {
					return nil, false
				}
				if !found {
					k.value, k.valueEnd = i, i
				}
			}
			k.stop = i
			if section != "core" {
				continue
			}
			if slices.Contains([]string{"filemode", "symlinks", "ignorecase"}, k.name) && (k.value == k.valueEnd || !utf8.Valid(data[k.value:k.valueEnd])) {
				return nil, false
			}
			c.keys = append(c.keys, k)
		}
		line.end = i
		c.lines = append(c.lines, line)
		i += atBreak(i)
	}
	return c, true
}

// configHeader reads a section's header behind its `[`: its name in small letters, with a dot at its end when a
// subsection follows, and the place behind it. "" is none.
func configHeader(data []byte, i int) (section string, next int) {
	start := i
	for i < len(data) && (configNameByte(data[i]) || data[i] == '.') {
		i++
	}
	section = strings.ToLower(string(data[start:i]))
	if i < len(data) && data[i] == ']' {
		return section, i + 1
	}
	quote := i
	for i < len(data) && (data[i] == ' ' || data[i] == '\t') {
		i++
	}
	if i == quote || i == len(data) || data[i] != '"' {
		return "", i
	}
	for i++; i < len(data) && data[i] != '"' && data[i] != '\n'; i++ {
		if data[i] == '\\' {
			i++
			if i == len(data) || data[i] == '\n' {
				return "", i
			}
		}
	}
	if i+1 >= len(data) || data[i] != '"' || data[i+1] != ']' {
		return "", i
	}
	return section + ".", i + 2
}

func configLetter(b byte) bool { return 'a' <= b|0x20 && b|0x20 <= 'z' }

// configNameByte reports whether b can stand in the name of a section or a key.
func configNameByte(b byte) bool { return configLetter(b) || '0' <= b && b <= '9' || b == '-' }
