package basic

import (
	"encoding/json"
	"slices"
	"strings"
)

// What only OpenCode does, as version 2.6.6 did it.

// noProvider reports OpenCode's answer to session/new when no provider has a key: an internal error with a name of its own.
func noProvider(err *rpcError) bool {
	var data struct{ ErrorName string }
	_ = json.Unmarshal(err.Data, &data)
	return data.ErrorName == "CatalogNotReady"
}

type rule struct{ Action, Resource, Effect string }

type agentRules struct {
	ID          string
	Permissions []rule
}

// bait is a project's settings file with an agent of its own, in the folder where a version is checked. OpenCode prints that
// agent as long as it reads the settings of its folder.
const (
	baitFile  = "opencode.json"
	baitAgent = "lunafold-check"
	bait      = `{"agents":{"` + baitAgent + `":{"mode":"primary"}}}`
)

func tookBait(printed []byte) bool {
	var inForce []agentRules
	_ = json.Unmarshal(printed, &inForce) // otherRules says when it is no JSON
	return slices.ContainsFunc(inForce, func(a agentRules) bool { return a.ID == baitAgent })
}

// otherRules compares what `opencode debug agents` prints with Lunafold's settings: OpenCode takes the last rule that
// matches, so the list of each agent the settings name must end with theirs, and after them only refusals may stand. It
// returns the first agent where that is not so.
func otherRules(settings, printed []byte) string {
	var ours struct {
		Agents map[string]struct{ Permissions []rule }
	}
	var inForce []agentRules
	if json.Unmarshal(settings, &ours) != nil || json.Unmarshal(printed, &inForce) != nil || len(ours.Agents) == 0 {
		return "every agent"
	}
	var other []string
	for id, want := range ours.Agents {
		i := slices.IndexFunc(inForce, func(a agentRules) bool { return a.ID == id })
		if i < 0 || !endsWith(inForce[i].Permissions, want.Permissions) {
			other = append(other, id)
		}
	}
	slices.Sort(other)
	return strings.Join(other, ", ")
}

func endsWith(got, want []rule) bool {
	for end := len(got); end >= len(want) && len(want) > 0; end-- {
		if slices.Equal(got[end-len(want):end], want) {
			return true
		}
		if got[end-1].Effect != "deny" {
			return false
		}
	}
	return false
}

// waiting is a notice for what OpenCode says only in the _meta of an empty update: a request failed, and it tries again by
// itself, up to an hour without a network. One notice for each cause until the reply goes on; nil for none.
func (s *session) waiting(meta json.RawMessage) map[string]json.RawMessage {
	var m struct {
		Retry struct{ Error struct{ Message string } } `json:"opencode/retry"`
	}
	_ = json.Unmarshal(meta, &m)
	cause := m.Retry.Error.Message
	if cause == "" || cause == s.cause { // null: the next try began
		return nil
	}
	s.cause = cause
	return map[string]json.RawMessage{"sessionUpdate": quote("notice"), "severity": quote("warning"),
		"title": quote(s.a.o.Profile.Name + " waits: " + cause), "description": quote("It tries again by itself.")}
}
