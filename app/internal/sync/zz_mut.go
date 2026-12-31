package sync

import (
	"os"
	"strings"
)

// zzMuts takes parts of a repair out: 1 the full look, 2 the rules for what comes, 3 the kept fetch.
var zzMuts = os.Getenv("ZZ_MUT")

func zzMut(n string) bool { return strings.Contains(zzMuts, n) }

// zzFix: what counts as left out only because a rule file is on its way keeps its record.
var zzFix = os.Getenv("ZZ_FIX") != ""

func (e *engine) zzRulesCome() bool {
	for p := range e.deferred {
		if isRuleFile(p) && e.held(p) != nil {
			return true
		}
	}
	for p, l := range e.ruleLooks {
		if string(l.was) == unknownRules && string(l.now) != unknownRules {
			if st, err := e.lstatPath(parentOf(p)); err != nil || st.Kind != kindNone {
				return true
			}
		}
	}
	return false
}
