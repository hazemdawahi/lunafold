package envfile

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	// secretNameRE is a name that says that its value is a secret.
	secretNameRE = regexp.MustCompile(`(?i)key|token|secret|pass|pw|cred|private|salt|jwt|bearer|dsn|auth$`)
	numberRE     = regexp.MustCompile(`^[+-]?[0-9]*\.?[0-9]+$`)
	wordRE       = regexp.MustCompile(`^[a-z]+$`)
	base64RE     = regexp.MustCompile(`^[A-Za-z0-9+/=]+$`)
	addressRE    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	// pathRE is how a path starts, on a Windows PC too. A single "\" is no start of one: a password can have it.
	pathRE = regexp.MustCompile(`^(?:/|\.\.?[/\\]|~/|[A-Za-z]:[/\\]|\\\\)`)
	// hostRE is a host with a dot or a port. A single label without a port may be a key.
	hostRE = regexp.MustCompile(`^(?:[a-z0-9_-]{1,63}(?:\.[a-z0-9_-]{1,63})*:[0-9]{1,5}|(?:[a-z0-9_-]{1,63}\.)+[a-z]{2,24}|localhost)$`)
	// runRE is a run of letters and digits, or of base64, that is long enough for a part of a key.
	runRE = regexp.MustCompile(fmt.Sprintf(`[A-Za-z0-9+/=]{%d,}`, contract.ValueSecretMinBytes))
)

// SecretValues are the values of an environment file that stay out of chats, events and logs (values.md §6.7), sorted,
// each once: as the tools read them and as they stand in the file, which is what `cat` shows. file is where it lies: a value
// that is part of its path, such as the project's name, is none.
func SecretValues(file string, text []byte) []string {
	var out []string
	for _, p := range Parse(text).pieces {
		if p.name == "" {
			continue
		}
		written := p.text[p.from:p.to]
		if n := len(written); n > 1 && written[0] == written[n-1] && strings.IndexByte("'\"`", written[0]) >= 0 {
			written = written[1 : n-1]
		}
		if !strings.HasPrefix(p.value, keyBegin) || strings.Contains(p.value, "\n") { // else only the first line of a key
			out = addSecrets(out, p.name, p.value)
		}
		out = addSecrets(out, p.name, written)
	}
	slices.Sort(out)
	return slices.DeleteFunc(slices.Compact(out), func(v string) bool { return strings.Contains(file, v) })
}

// addSecrets adds what is secret in the value of a name: the value, or parts of an address, and the long lines of a key.
func addSecrets(out []string, name, v string) []string {
	add := func(name, v string) {
		if isSecret(name, v) {
			out = append(out, v)
		}
	}
	at := addressRE.FindString(v)
	if at == "" {
		add(name, v)
		if strings.Contains(v, "\n") { // an agent's own file tool puts a number before each line
			for line := range strings.Lines(v) {
				if line = strings.TrimSpace(line); len(line) >= contract.ValueSecretLineMinBytes && base64RE.MatchString(line) {
					out = append(out, line)
				}
			}
		}
		return out
	}
	decoded := func(name, v string) {
		add(name, v)
		if plain, err := url.PathUnescape(v); err == nil && plain != v {
			add(name, plain)
		}
	}
	who, rest := splitAddress(v[len(at):])
	if _, pass, ok := strings.Cut(who, ":"); ok {
		decoded("pass", pass)
	} else {
		decoded("", who)
	}
	path, query, _ := strings.Cut(rest, "?")
	for part := range strings.FieldsFuncSeq(path, func(r rune) bool { return r == '/' || r == '#' }) {
		decoded("", part)
	}
	for field := range strings.FieldsFuncSeq(query, func(r rune) bool { return r == '&' || r == ';' || r == '#' }) {
		if name, v, ok := strings.Cut(field, "="); ok {
			decoded(name, v)
		} else {
			decoded("", field)
		}
	}
	return out
}

// splitAddress takes an address without its scheme apart: who signs in, as it is written there, and what follows the host.
func splitAddress(s string) (who, rest string) {
	end := func(s string) int {
		if i := strings.IndexAny(s, "/?#"); i >= 0 {
			return i
		}
		return len(s)
	}
	host := s[:end(s)]
	if _, port, colon := strings.Cut(host, ":"); !strings.Contains(host, "@") && colon && !numberRE.MatchString(port) {
		host = s // no port: a password with one of these signs in it, as people write them
	}
	i := strings.LastIndexByte(host, '@')
	if i >= 0 {
		who = host[:i]
	}
	s = s[i+1:]
	return who, s[end(s):]
}

// isSecret reports whether a value counts: a short one, a number, a path or a host never does. A name that says so makes it
// one, but for a short word, which stands in many texts for something else. Under any other name it has to look like a key.
func isSecret(name, v string) bool {
	path := pathRE.MatchString(v)
	if path && len(v) >= contract.ValueSecretLineMinBytes && base64RE.MatchString(v) && strings.ContainsAny(v, "+=") {
		path = false
	}
	if len(v) < contract.ValueSecretMinBytes || path || numberRE.MatchString(v) || hostRE.MatchString(v) {
		return false
	}
	if _, err := netip.ParseAddr(v); err == nil {
		return false
	}
	if _, err := netip.ParseAddrPort(v); err == nil {
		return false
	}
	if secretNameRE.MatchString(name) {
		return len(v) >= contract.ValueSecretPlainMinBytes || !wordRE.MatchString(v)
	}
	return len(v) >= contract.ValueSecretPlainMinBytes && looksLikeKey(v)
}

// looksLikeKey reports whether v has such a run with letters and digits in it.
func looksLikeKey(v string) bool {
	return slices.ContainsFunc(runRE.FindAllString(v, -1), func(run string) bool {
		return strings.ContainsAny(run, "0123456789") && strings.Trim(run, "0123456789+/=") != ""
	})
}
