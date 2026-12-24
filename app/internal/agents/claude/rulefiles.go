package claude

import (
	"bytes"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var _ contract.RuleFiles = (*Adapter)(nil)

// ruleLists are the lists of rules in the settings files of a project: those of permissions, and Claude's answers for the
// servers of .mcp.json.
var ruleLists = []string{"allow", "deny", "ask", "additionalDirectories", "enabledMcpjsonServers", "disabledMcpjsonServers"}

// HasRules: the settings files of a project. Claude Code keeps "Yes, and don't ask again" for a command in the local one
// (code.claude.com/docs/en/permissions).
func (a *Adapter) HasRules(path string) bool {
	return strings.HasSuffix("/"+path, "/.claude/settings.json") || strings.HasSuffix("/"+path, "/.claude/settings.local.json")
}

// TakesBack: a list of rules in now lacks an entry that it has in before. A file that is gone or no JSON has none.
func (a *Adapter) TakesBack(before, now []byte) bool {
	lacks := func(was, is *jvalue) bool {
		for _, k := range ruleLists {
			has := map[string]bool{}
			for _, el := range is.get(k).entries() {
				has[ruleKey(el)] = true
			}
			if slices.ContainsFunc(was.get(k).entries(), func(el *jvalue) bool { return !has[ruleKey(el)] }) {
				return true
			}
		}
		return false
	}
	was, is := parseObject(before), parseObject(now)
	return lacks(was, is) || lacks(was.get("permissions"), is.get("permissions"))
}

// PutBack brings what own changed since base into taken: its own entries of the lists of rules (joinList), and every other
// key that taken left as it was in base. nil: nothing, as when own or base says nothing.
func (a *Adapter) PutBack(taken, own, base []byte) ([]byte, error) {
	root, mine, was := parseObject(taken), parseObject(own), parseObject(base)
	if root == nil {
		return nil, contract.NewError(contract.CodeInvalidRequest, "the laptop's settings are not a JSON object")
	}
	if mine == nil || was == nil {
		return nil, nil
	}
	before := root.encode()
	putBack(root, mine, was)
	if out := root.encode(); !bytes.Equal(out, before) {
		return out, nil
	}
	return nil, nil
}

func putBack(v, own, base *jvalue) {
	for _, f := range append(slices.Clone(own.fields()), base.fields()...) {
		cur, mine, was := v.get(f.key), own.get(f.key), base.get(f.key)
		switch {
		case slices.Contains(ruleLists, f.key):
			mine = joinList(cur, mine, was, true, true)
			if len(mine.entries()) == len(joinList(cur, nil, was, true, true).entries()) {
				continue // nothing of its own
			}
		case f.key == "permissions" && mine.isObj():
			perms := cur.clone()
			if !cur.isObj() {
				perms = jobj()
			}
			putBack(perms, mine, was)
			if len(perms.obj) == 0 {
				continue
			}
			mine = perms
		case !sameValue(cur, was):
			continue // the laptop changed it
		}
		if mine == nil {
			v.del(f.key)
		} else {
			v.set(f.key, mine.clone())
		}
	}
}

func sameValue(a, b *jvalue) bool {
	return a == nil && b == nil || a != nil && b != nil && bytes.Equal(a.encode(), b.encode())
}
