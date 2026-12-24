package agentstate

import "regexp"

// The keys in a text that a person looks at, such as the changes of a session (D-828). They are found as ReplaceKeysText
// finds them, and a password in an address always counts, however short it is.

var secretTokenRe = regexp.MustCompile(regexp.QuoteMeta(secretTokenPre) + `[0-9a-f]+@@`)

// HasKeyShape reports whether a line holds something shaped like a key.
func HasKeyShape(line string) bool {
	_, n := withoutKeys(line)
	return n > 0 || urlUserinfoRe.MatchString(line)
}

// HideKeys returns text with "..." in the place of every key. The text keeps its number of lines: a private key has "..." in
// each line that it is on.
func HideKeys(text string) string {
	out, n := withoutKeys(text)
	if n > 0 {
		out = secretTokenRe.ReplaceAllString(out, "...")
	}
	return urlUserinfoRe.ReplaceAllString(out, "://...@")
}

// withoutKeys is ReplaceKeysText for a text in which each line keeps its place.
func withoutKeys(s string) (string, int) {
	for n := 0; ; {
		var known []string
		next, k := replaceKeys(s, "", true, &known)
		if len(known) > 0 {
			var more int
			next, more = knownReplacer(known)(next)
			k += more
		}
		if k == 0 {
			return s, n
		}
		s, n = next, n+k
	}
}
