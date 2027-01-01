package store

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
)

// What leaves a job's folder is clean first, then masked, and only then searched (jobs.md §6): a colour in the middle of
// a key would hide it, and a search in the raw text would give a secret away letter by letter. Neither step adds or takes
// a line, so that a line keeps its number.

// codes are the sequences with which a program steers a terminal: colours, the cursor, the title of its window.
var codes = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b\n]*(?:\x07|\x1b\\)|[ -/]*[0-~])`)

// clean takes the control codes out of a text. A line that rewrites itself is its last state (jobs.md §6.4).
func clean(b []byte) string {
	var out strings.Builder
	for line := range bytes.Lines(b) {
		line, ended := bytes.CutSuffix(line, []byte("\n"))
		out.WriteString(cleanLine(line))
		if ended {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func cleanLine(b []byte) string {
	if !slices.ContainsFunc(b, func(c byte) bool { return c < ' ' || c > '~' }) {
		return string(b) // as most lines are
	}
	b = bytes.TrimRight(b, "\r")
	return uncoded(b[bytes.LastIndexByte(b, '\r')+1:])
}

// uncoded takes the control codes out of a text in which the lines still have all their states: a key that stands behind an
// earlier one is known only as long as that one is there.
func uncoded(b []byte) string {
	s := strings.ToValidUTF8(string(b), "?")
	if strings.IndexByte(s, '\x1b') >= 0 {
		s = codes.ReplaceAllString(s, "")
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return -1
		}
		return r
	}, s)
}

// masker replaces what is secret in a text: these values, the longest first, and what the detectors of state.md §14.3 know.
type masker []string

// hidden stands for a value while the detectors look. They would take a piece out of it, and nobody would know the rest again;
// or it is a piece of what they know, and that is one word still.
const hidden = "_lunafold_hidden_"

// hide is what stands in the place of a value, or of a piece of one: it has as many lines.
func hide(v string) string { return hidden + strings.Repeat("\n", strings.Count(v, "\n")) }

func (m masker) mask(text string) string {
	for _, v := range m {
		text = strings.ReplaceAll(text, v, hide(v))
	}
	var out strings.Builder
	for line := range strings.Lines(maskKeys(text)) {
		line, _ = agentstate.RedactText(line)
		out.WriteString(line)
	}
	return strings.ReplaceAll(out.String(), hidden, "[redacted]")
}

// maskEdges hides the longest piece of a value with which a text ends, or begins: the other piece was not printed yet, or is there
// no more. Less than half of what a value has at least can be anything. A character of which only a part is there reads as "?".
func (m masker) maskEdges(text string, begins, ends bool) string {
	from, to := 0, len(text)
	for _, v := range m {
		for n := contract.JobMaskMinChars / 2; n <= min(len(v), len(text)); n++ {
			if begins && strings.HasSuffix(v, strings.TrimPrefix(text[:n], "?")) {
				from = max(from, n)
			}
			if ends && strings.HasPrefix(v, strings.TrimSuffix(text[len(text)-n:], "?")) {
				to = min(to, len(text)-n)
			}
		}
	}
	if to < len(text) {
		text = text[:to] + hide(text[to:])
	}
	if from > 0 {
		text = hide(text[:min(from, len(text))]) + text[min(from, len(text)):]
	}
	return text
}

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY-----`)
	// keyRest is what belongs to a key without an end: the rest of its first line, and lines as long as a key's.
	keyRest = regexp.MustCompile(`^[^\n]*(?:\n[^\n]*[A-Za-z0-9+/=]{40}[^\n]*)*`)
)

// maskKeys replaces private keys, the only secrets that run over several lines. The detectors would take everything behind
// a key without an end, also behind a line that only speaks of one.
func maskKeys(s string) string {
	var out strings.Builder
	for {
		begin := keyBegin.FindStringIndex(s)
		if begin == nil {
			out.WriteString(s)
			return out.String()
		}
		key := s[begin[1]:min(len(s), begin[1]+contract.JobMaskMarginBytes)]
		if end := keyEnd.FindStringIndex(key); end != nil {
			key = key[:end[1]]
		} else {
			key = keyRest.FindString(key)
		}
		out.WriteString(s[:begin[0]] + "[redacted:private_key]" + strings.Repeat("\n", strings.Count(key, "\n")))
		s = s[begin[1]+len(key):]
	}
}

// EnvSecrets are the values of an environment, NAME=value each, that nobody but its program should see: those with a
// secret name (state.md §14.3, and a few more that environment files have) or a secret form, from JobMaskMinChars characters on.
func EnvSecrets(environ []string) []string {
	var out []string
	for _, kv := range environ {
		name, v, _ := strings.Cut(kv, "=")
		secret := agentstate.IsSecretName(name) || moreNames.MatchString(name) && !openKeys.MatchString(name)
		if len(v) >= contract.JobMaskMinChars && (agentstate.DetectSecret(v) != "" || secret && !plain(v)) {
			out = append(out, v)
		}
	}
	return out
}

var (
	// SMTP_PASS, MYSQL_PWD, APP_KEY, ENCRYPTION_KEY, SENTRY_DSN; but not CACHE_KEY, and not PWD, the working folder.
	moreNames = regexp.MustCompile(`(?i)(?:^|_)(?:pass|pw|dsn|creds)\d*$|_(?:pwd|key)\d*$|passphrase|mnemonic`)
	openKeys  = regexp.MustCompile(`(?i)(?:public|primary|foreign|cache|sort|partition|index|routing)_key\d*$`)

	word    = regexp.MustCompile(`^[a-z]+$`)
	address = regexp.MustCompile(`^(?:\.\.?|~)/|^[a-z][a-z0-9+.-]*://[\w.:\[\]-]+(?:/(?:v?\d{1,3}|[a-z._-]*))*$`)
)

// plain reports whether a value is no secret although its name says so: DB_PASSWORD=postgres, AUTH_URL=http://localhost:3000,
// CREDENTIALS=/home/me/key.json. Such a value stands everywhere, and an output without it says nothing.
func plain(v string) bool {
	if filepath.IsAbs(v) { // a key can begin with a slash too
		_, err := os.Lstat(v)
		return err == nil
	}
	return address.MatchString(v) || len(v) < 2*contract.JobMaskMinChars && word.MatchString(v)
}

// assignment is a line NAME=value of an environment file, its value in quotes or up to a comment.
var assignment = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?([\w.-]+)[ \t]*=[ \t]*(?:"([^"]*)"|'([^']*)'|([^\n]*))`)

// fileSecrets are the secrets in the environment files from a folder up to its space, or up to its project when it is in
// none of the spaces. A file that is a link, as in a second checkout of a repository, counts when it does not lead out of there.
func fileSecrets(dir string, spaces []string) []string {
	dir = resolved(dir)
	if _, err := os.Lstat(dir); errors.Is(err, syscall.ENAMETOOLONG) {
		return nil // no command ran in there. A program of the user can have written that record, with a folder of any depth
	}
	top := ""
	for _, space := range spaces {
		if space = resolved(space); len(space) > len(top) && Within(space, dir) {
			top = space
		}
	}
	if top == "" {
		top = Project(dir, "")
	}
	var out []string
	for {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), ".env") && !strings.HasSuffix(e.Name(), ".env") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			if e.Type()&os.ModeSymlink != 0 {
				if path = resolved(path); !Within(top, path) {
					continue
				}
			}
			f, err := openPlain(path, os.O_RDONLY)
			if err != nil {
				continue
			}
			b, _ := io.ReadAll(io.LimitReader(f, contract.JobRecordMaxBytes))
			f.Close()
			for _, m := range assignment.FindAllStringSubmatch(string(b), -1) {
				bare, _, _ := strings.Cut(m[4], " #")
				out = append(out, EnvSecrets([]string{m[1] + "=" + m[2] + m[3] + strings.TrimSpace(bare)})...)
			}
		}
		if dir == top || !Within(top, filepath.Dir(dir)) { // the second: Windows has more than one way to write a folder
			return out
		}
		dir = filepath.Dir(dir)
	}
}

// masking is the masker of a job: what is secret now, and what its record knows from when its command began.
type masking struct {
	masker
	was *contract.JobMasked
}

func (m masking) mask(text string) string {
	if was := secretThen(m.was, text); len(was) > 0 {
		m.masker = longestFirst(append(was, m.masker...))
	}
	return m.masker.mask(text)
}

func longestFirst(m masker) masker {
	slices.SortFunc(m, func(a, b string) int { return len(b) - len(a) })
	return m
}

// secretThen are the pieces of a text that were secret when the command began. Few pieces of a length have the sum of a value.
func secretThen(was *contract.JobMasked, text string) (found masker) {
	if was == nil {
		return nil
	}
	for _, v := range was.Values {
		if v.Bytes < contract.JobMaskMinChars { // no value is so short: somebody else wrote it
			continue
		}
		for sum, i := 0, 0; i < len(text); i++ {
			sum += int(text[i])
			from := i + 1 - v.Bytes
			if from > 0 {
				sum -= int(text[from-1])
			}
			if from >= 0 && sum == v.Sum && !slices.Contains(found, text[from:i+1]) && hmac.Equal(v.MAC, macOf(was.Key, text[from:i+1])) {
				found = append(found, text[from:i+1])
			}
		}
	}
	return found
}

func macOf(key []byte, v string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(v))
	return h.Sum(nil)
}

// Remember is JobRecord.Masked for a command that begins now, nil without a secret: its environment files can say something else later, or
// be gone with their project, and its output is there still. The values themselves are not written to the disk a second time.
func (s *Store) Remember(j contract.Job) *contract.JobMasked {
	m := s.masker(j).masker
	if len(m) == 0 {
		return nil
	}
	was := &contract.JobMasked{Key: make([]byte, sha256.Size)}
	_, _ = rand.Read(was.Key)
	for _, v := range m[:min(len(m), contract.JobRecordMaxBytes/256)] { // a record has an end
		sum := 0
		for _, b := range []byte(v) {
			sum += int(b)
		}
		was.Values = append(was.Values, contract.JobMaskedValue{Bytes: len(v), Sum: sum, MAC: macOf(was.Key, v)})
	}
	return was
}

// masker is what is masked in the text of a job: the secrets of the folder it was started in and of the one that a
// `cd <folder> &&` in front of its command names (jobs.md §3.1), as of a package in a repository, and the store's own.
func (s *Store) masker(j contract.Job) masking {
	secrets, spaces := s.o.fresh()
	m := masker(fileSecrets(j.Cwd, spaces))
	if to, _ := cutFolder(jobs.Words(j.Command)); to != "" {
		dir := strings.Trim(to, `"'`)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(j.Cwd, dir)
		}
		m = append(m, fileSecrets(dir, spaces)...)
	}
	for _, v := range secrets {
		if len(v) >= contract.JobMaskMinChars {
			m = append(m, v)
		}
	}
	was := j.Masked
	if was == nil && contract.IsJobID(j.JobID) { // a job of a list, which comes without it
		if f, err := jobs.Open(s.jobs, j.JobID); err == nil {
			if of, err := f.Look(); err == nil {
				was = of.Masked
			}
			f.Close()
		}
	}
	return masking{longestFirst(m), was}
}

// Within reports whether a folder is another one or below it. Names that lead to the same folder count as the same.
func Within(parent, dir string) bool {
	in := func(parent, dir string) bool {
		rel, err := filepath.Rel(parent, dir)
		return err == nil && filepath.IsLocal(rel)
	}
	return in(parent, dir) || in(resolved(parent), resolved(dir))
}

// resolved is a path without links, the path itself when it leads nowhere.
func resolved(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return filepath.Clean(path)
}
