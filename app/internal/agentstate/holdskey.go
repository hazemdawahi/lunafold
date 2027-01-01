package agentstate

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	// What a text about keys writes in the place of one: AKIAIOSFODNN7EXAMPLE, your-key-here.
	exampleRe      = regexp.MustCompile(`(?i)example`)
	exampleWordsRe = regexp.MustCompile(`(?i)your|here|placeholder|change|replace|insert|dummy|fake|sample|todo`)

	// The version of a package with a name such as js-tokens, in a lockfile: npm:^4.0.0, 4.0.23(@types/node@20.17.7).
	packageRe = regexp.MustCompile(`^(?:npm:)?[~^]?\d+\.\d+\.\d+[\w.+-]*(?:\(|$)`)

	// Key files that no conversation has: a private key of PuTTY and of OpenVPN, a private JWK (RFC 7517; d of a pair, k of a single
	// one) and a line of pgpass with the port of a database.
	keyFileRe = regexp.MustCompile(`PuTTY-User-Key-File-\d: \S+\s+Encryption: |-----BEGIN OpenVPN Static key V1-----\s+[0-9a-f]{16}`)
	jwkRe     = regexp.MustCompile(`"[dk]"\s*:\s*"[\w-]{40,}"`)
	pgpassRe  = regexp.MustCompile(`(?m)^[^:\s#]+:(?:5432|6432|\*):[^:\s]+:[A-Za-z_][^:\s]*:([^:\s]+)\r?$`)
)

// HoldsKey reports whether the text of a file has a key in it: one that ReplaceKeysText finds and that is no example, or that of a key
// file. A .md file is written to be read, so there only a long value counts that is no words. It is contract.SyncDeps.HoldsKey.
//
// A file with a zero byte is no text: a model, a picture, a database. Each short form comes there by chance, and whoever gets a model
// back without one of its files has nothing. So only a whole private key counts there.
//
// A key of Google has 39 characters. A longer or a shorter one is a piece of base64, such as a hash in a lockfile, that has its four
// first letters by chance.
func HoldsKey(name, text string) bool {
	const begin = "-----BEGIN "
	if (strings.Contains(text, "PuTTY-User-Key-File-") || strings.Contains(text, begin+"OpenVPN")) && keyFileRe.MatchString(text) {
		return true
	}
	var known []string
	c := keyCutter{s: text, known: &known}
	if strings.IndexByte(text, 0) >= 0 {
		for i := strings.Index(text, begin); i >= 0; {
			c.keyBlock(i, 0)
			next := strings.Index(text[i+1:], begin)
			if next < 0 {
				break
			}
			i += 1 + next
		}
		return len(c.cuts) > 0
	}
	if strings.Contains(text, `"kty"`) && jwkRe.MatchString(text) {
		return true
	}
	c.run()
	found := c.cuts
	if strings.EqualFold(path.Ext(name), ".md") {
		found = known
	} else if strings.Contains(text, ":5432:") || strings.Contains(text, ":6432:") || strings.Contains(text, ":*:") {
		for _, m := range pgpassRe.FindAllStringSubmatch(text, -1) {
			found = append(found, m[1])
		}
	}
	return slices.ContainsFunc(found, func(v string) bool {
		return (!strings.HasPrefix(v, "AIza") || len(v) == 39) && !exampleRe.MatchString(v) && !(exampleWordsRe.MatchString(v) && isWords(v)) && !packageRe.MatchString(v) && v != "password"
	})
}
