package agentstate

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// exampleRe is what a text about keys writes in the place of one: your-key-here, AKIAIOSFODNN7EXAMPLE.
var (
	exampleRe      = regexp.MustCompile(`(?i)example`)
	exampleWordsRe = regexp.MustCompile(`(?i)your|here|placeholder|change|replace|insert|dummy|fake|sample|todo`)
)

// HoldsKey reports whether the text of a file has a key in it: one that ReplaceKeysText finds and that is no example. A .md file is
// written to be read, so there only a long value counts that is no words. It is contract.SyncDeps.HoldsKey.
func HoldsKey(name, text string) bool {
	var known []string
	c := keyCutter{s: text, known: &known}
	c.run()
	found := c.cuts
	if strings.EqualFold(path.Ext(name), ".md") {
		found = known
	}
	return slices.ContainsFunc(found, func(v string) bool {
		return !exampleRe.MatchString(v) && !(exampleWordsRe.MatchString(v) && isWords(v))
	})
}
