package agentstate

import (
	"net/url"
	"regexp"
	"strings"
)

// Secret detection (state.md §14.3, SEC-2). Detector names appear in "[redacted:<detector>]" markers
// of redacted event text (stream.md §8.7); the contract leaves the names to A2.

var secretNameRe = regexp.MustCompile(`(?i)(api[_-]?key|token|secret|passw(or)?d|credential|private[_-]?key|auth|cookie|session[_-]?key|access[_-]?key)`)

// IsSecretName reports whether a variable, header or key name looks secret.
func IsSecretName(name string) bool { return secretNameRe.MatchString(name) }

// detector matches at a boundary position; match returns the end of the secret (exclusive) or -1.
type detector struct {
	name  string
	first byte
	match func(s string, i int) int
}

// URLCredentialsDetector is the detector name of URL userinfo.
const URLCredentialsDetector = "url_credentials"

func prefixDetector(name, prefix string, extraBody string) detector {
	return detector{name: name, first: prefix[0], match: func(s string, i int) int {
		if !strings.HasPrefix(s[i:], prefix) {
			return -1
		}
		return secretBodyEnd(s, i+len(prefix), extraBody)
	}}
}

// wordDetector is prefixDetector for a prefix that ordinary names have too: npm_publish, hf_hub_download, sk-deploy. What
// follows it is a key only when it is as long as the maker's shortest one and has a digit or a capital letter, as every
// random one of that length has. Cut out of a rule that says no, such a name would turn the rule off.
func wordDetector(name, prefix string) detector {
	d := prefixDetector(name, prefix, "")
	match := d.match
	d.match = func(s string, i int) int {
		end := match(s, i)
		if end >= 0 {
			body := s[i+len(prefix) : end]
			if len(body) < wordKeyMin || !strings.ContainsFunc(body, func(r rune) bool { return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' }) {
				return -1
			}
		}
		return end
	}
	return d
}

// wordKeyMin is the least number of characters behind the prefix of a wordDetector's key.
const wordKeyMin = 20

func regexDetector(name string, first byte, re *regexp.Regexp) detector {
	return detector{name: name, first: first, match: func(s string, i int) int {
		loc := re.FindStringIndex(s[i:])
		if loc == nil || loc[0] != 0 {
			return -1
		}
		return secretBodyEnd(s, i+loc[1], "")
	}}
}

// secretBodyEnd extends a match over the characters a token can contain; a trailing "." ends a
// sentence, not the token.
func secretBodyEnd(s string, j int, extra string) int {
	for j < len(s) && (isTokenChar(s[j]) || strings.IndexByte("+/=.~"+extra, s[j]) >= 0) {
		j++
	}
	for j > 0 && s[j-1] == '.' {
		j--
	}
	return j
}

func isTokenChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

var (
	privateKeyBegin = regexp.MustCompile(`^-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	privateKeyEnd   = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY-----`)
	urlUserinfoRe   = regexp.MustCompile(`://([^/\s:@"'<>]+):([^/\s@"'<>]+)@`)

	// detectors in match priority: longer prefixes before shorter ones sharing a first byte.
	detectors = []detector{
		prefixDetector("anthropic_key", "sk-ant-", ""),
		prefixDetector("openai_key", "sk-proj-", ""),
		prefixDetector("stripe_key", "sk_live_", ""),
		wordDetector("secret_key", "sk-"),
		prefixDetector("stripe_key", "rk_live_", ""),
		prefixDetector("anthropic_oauth_token", "oat01-", ""),
		prefixDetector("anthropic_oauth_token", "oat02-", ""),
		regexDetector("aws_access_key", 'A', regexp.MustCompile(`^AKIA[0-9A-Z]{16}`)),
		regexDetector("aws_access_key", 'A', regexp.MustCompile(`^ASIA[0-9A-Z]{16}`)),
		regexDetector("google_api_key", 'A', regexp.MustCompile(`^AIza[0-9A-Za-z_-]{35}`)),
		prefixDetector("github_pat", "github_pat_", ""),
		regexDetector("github_token", 'g', regexp.MustCompile(`^gh[pousr]_[A-Za-z0-9]{30,}`)),
		prefixDetector("gitlab_token", "glpat-", ""),
		regexDetector("slack_token", 'x', regexp.MustCompile(`^xox[abprse]-`)),
		{name: "private_key", first: '-', match: func(s string, i int) int {
			loc := privateKeyBegin.FindStringIndex(s[i:])
			if loc == nil {
				return -1
			}
			if end := privateKeyEnd.FindStringIndex(s[i+loc[1]:]); end != nil {
				return i + loc[1] + end[1]
			}
			return len(s)
		}},
		prefixDetector("fly_token", "FlyV1 ", ","),
		prefixDetector("fly_token", "fm2_", ","),
		prefixDetector("lunafold_token", "lfd_", ""),
		prefixDetector("lunafold_token", "lfa_", ""),
		prefixDetector("lunafold_token", "lfp-", ""),
		regexDetector("jwt", 'e', regexp.MustCompile(`^eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.`)),
		wordDetector("npm_token", "npm_"),
		wordDetector("pypi_token", "pypi-"),
		wordDetector("huggingface_token", "hf_"),
		prefixDetector("google_oauth_token", "ya29.", ""),
		prefixDetector("google_client_secret", "GOCSPX-", ""),
		prefixDetector("sendgrid_key", "SG.", ""),
		prefixDetector("digitalocean_token", "dop_v1_", ""),
	}
	detectorsByFirst = func() map[byte][]detector {
		m := map[byte][]detector{}
		for _, d := range detectors {
			m[d.first] = append(m[d.first], d)
		}
		return m
	}()
)

// boundary: a value prefix matches at the start or after a character outside [A-Za-z0-9_-].
func boundary(s string, i int) bool { return i == 0 || !isTokenChar(s[i-1]) }

// findSecret returns the first detector match at or after from: start, end and detector name.
func findSecret(s string, from int) (int, int, string) {
	userinfo := urlUserinfoRe.FindStringSubmatchIndex(s[from:])
	uStart := -1
	if userinfo != nil {
		uStart = from + userinfo[2]
	}
	for i := from; i < len(s); i++ {
		if uStart >= 0 && i == uStart {
			return uStart, from + userinfo[5], URLCredentialsDetector
		}
		ds := detectorsByFirst[s[i]]
		if len(ds) == 0 || !boundary(s, i) {
			continue
		}
		for _, d := range ds {
			if end := d.match(s, i); end >= 0 {
				return i, end, d.name
			}
		}
	}
	return -1, -1, ""
}

// DetectSecret returns the name of the first value detector that matches s, or "".
func DetectSecret(s string) string {
	_, _, name := findSecret(s, 0)
	return name
}

// RedactText replaces every detector match in s with "[redacted:<detector>]" (stream.md §8.7).
func RedactText(s string) (string, bool) {
	var b strings.Builder
	pos, changed := 0, false
	for pos < len(s) {
		start, end, name := findSecret(s, pos)
		if start < 0 {
			break
		}
		b.WriteString(s[pos:start])
		b.WriteString("[redacted:" + name + "]")
		pos, changed = end, true
		if end <= start {
			pos = start + 1
		}
	}
	if !changed {
		return s, false
	}
	b.WriteString(s[pos:])
	return b.String(), true
}

// StripURLCredentials removes URL userinfo and secret-named query parameters from every URL in s
// (state.md §14.2, reason url_credentials).
func StripURLCredentials(s string) (string, bool) {
	out := urlUserinfoRe.ReplaceAllString(s, "://")
	changed := out != s
	if !strings.Contains(out, "?") {
		return out, changed
	}
	fields := strings.Fields(out)
	for _, f := range fields {
		u, err := url.Parse(f)
		if err != nil || u.Scheme == "" || u.RawQuery == "" {
			continue
		}
		q := u.Query()
		dropped := false
		for name := range q {
			if IsSecretName(name) || DetectSecret(strings.Join(q[name], " ")) != "" {
				q.Del(name)
				dropped = true
			}
		}
		if dropped {
			u.RawQuery = q.Encode()
			out = strings.Replace(out, f, u.String(), 1)
			changed = true
		}
	}
	return out, changed
}
