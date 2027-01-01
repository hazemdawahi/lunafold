package sync

import (
	"os"
	"regexp"
	"testing"
)

// The page has a sentence for each rule in the list of the contract (router/web/test/warnings.test.ts), so a rule that is not in it would
// have none.
func TestEveryRuleIsInTheContract(t *testing.T) {
	b, err := os.ReadFile("../../../contracts/ts/src/index.ts")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)UNSAFE_PATH_RULES = \[(.*?)\]`).FindSubmatch(b)
	if list == nil {
		t.Fatal("contracts/ts has no UNSAFE_PATH_RULES")
	}
	known := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z_]+)"`).FindAllSubmatch(list[1], -1) {
		known[string(m[1])] = true
	}
	for _, rules := range []map[string]string{keepMessages, skipMessages, {ruleNewerElsewhere: "", ruleHalf: "", ruleInUse: ""}} {
		for rule := range rules {
			if !known[rule] {
				t.Errorf("the rule %q is not in UNSAFE_PATH_RULES", rule)
			}
		}
	}
}
