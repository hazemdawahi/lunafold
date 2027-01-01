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
)

// HoldsKey reports whether the text of a file has a key in it: one that ReplaceKeysText finds and that is no example. A .md file is
// written to be read, so there only a long value counts that is no words. It is contract.SyncDeps.HoldsKey.
//
// A key of Google has 39 characters. A longer or a shorter one is a piece of base64, such as a hash in a lockfile, that has its four
// first letters by chance.
func HoldsKey(name, text string) bool {
	var known []string
	c := keyCutter{s: text, known: &known}
	c.run()
	found := c.cuts
	if strings.EqualFold(path.Ext(name), ".md") {
		found = known
	}
	return slices.ContainsFunc(found, func(v string) bool {
		return (!strings.HasPrefix(v, "AIza") || len(v) == 39) && !exampleRe.MatchString(v) && !(exampleWordsRe.MatchString(v) && isWords(v))
	})
}
