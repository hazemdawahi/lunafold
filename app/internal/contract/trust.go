package contract

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Folder trust (agents.md §3.9, D-344 to D-346): a session folder's own files can make the agent run commands or reach
// servers. The device lists those items by group, name and digest; the router keeps the owner's trust per (space,
// folder, agent kind) and shows names and counts, never contents or digests.

// TrustGroup is the kind of a TrustItem (stream.json TrustGroup).
type TrustGroup string

const (
	// TrustHooks is a hook handler of a settings file; its name is the hook's event.
	TrustHooks TrustGroup = "hooks"
	// TrustMCP is a server of .mcp.json; its name is the server's name.
	TrustMCP TrustGroup = "mcp"
	// TrustHelpers is a helper command of a settings file, such as apiKeyHelper; its name is the settings key.
	TrustHelpers TrustGroup = "helpers"
	// TrustEnv is a key of a settings file's env block; its name is the key, never the value.
	TrustEnv TrustGroup = "env"
	// TrustSkills is a skill or command whose front matter has hooks or allowed-tools; its name is the skill's.
	TrustSkills TrustGroup = "skills"
	// TrustAgents is a subagent whose front matter has hooks, mcpServers or a permissionMode that does not ask.
	TrustAgents TrustGroup = "agents"
	// TrustPlugins is an enabledPlugins entry, an extra marketplace or a skill folder's plugin.
	TrustPlugins TrustGroup = "plugins"
	// TrustApprovals is what lets Claude act without a question: a permissions.allow rule (name: its tool), an
	// additional folder ("folder"), a sandbox that skips questions ("sandbox") or autoMemoryDirectory (its key).
	TrustApprovals TrustGroup = "approvals"
	// TrustInstructions is a file of standing instructions, such as CLAUDE.md, which the second model of Auto mode reads as
	// the owner's word: listed only for a session picked for that mode; its name is the file's.
	TrustInstructions TrustGroup = "instructions"
	// TrustValues is the values of the project's environment files that this machine could have and the owner has not
	// decided (values.md §5.6); its name says how many, such as "6 values in 2 files". Only a machine lists it.
	TrustValues TrustGroup = "values"
	// TrustSetup is that a machine makes the folder's project ready, which runs code from it: the install scripts of its
	// packages and .lunafold/setup.sh (environment.md §10.4). Its name says with what, such as "npm, uv". Only a machine
	// lists it, one item for each project.
	TrustSetup TrustGroup = "setup"
	// TrustMore is the items past TrustItemsMax, folded into one; its name is their count.
	TrustMore TrustGroup = "more"
)

// TrustGroups are the groups in the order a card names them (stream.json TrustGroup).
var TrustGroups = []TrustGroup{TrustHooks, TrustMCP, TrustHelpers, TrustEnv, TrustSkills, TrustAgents, TrustPlugins, TrustApprovals, TrustInstructions, TrustSetup, TrustValues, TrustMore}

// TrustNoticeTitle is the title of the canonical notice a holder sends when a reply it continues after a move runs
// commands of its folder that the router's records do not hold (stream.md §8.4, D-345).
const TrustNoticeTitle = "New in this folder"

// TrustItem is one thing in a session folder's own files that can run a command or reach a server.
type TrustItem struct {
	Group TrustGroup `json:"group"`
	Name  string     `json:"name"`
	// Digest is SHA-256 of the group, the folder that holds it, the full name and the item's value (TrustDigest), in
	// lowercase hex.
	Digest string `json:"digest"`
	// Root is the project's folder in the space, "" for the space's own, of an item of group values; nil for every other.
	Root *string `json:"root,omitempty"`
}

// FolderTrust is what a device lists for a session folder (AgentAdapter.FolderTrust): the items, and whether the agent
// itself trusts the folder on this device. It is the details of session.create_failed trust_required, the trust of
// session.trust_needed and of a registration (stream.md §5, §7.5).
type FolderTrust struct {
	Items        []TrustItem `json:"items"`
	AgentTrusted bool        `json:"agentTrusted"`
}

// TrustGrant is what the router's records hold for a device: the trust of session.create and lease.granted (stream.md
// §5). Items are the digests trusted anywhere in the space (a digest names its folder), Known whether the session's
// folder or a parent has a record. Absent, from a router older than folder trust, it means neither.
type TrustGrant struct {
	Items []string `json:"items"`
	Known bool     `json:"known"`
}

// TrustCard is SessionRequest.trust and SessionDetail.trust: what a folder that waits for trust can run and nobody
// trusted yet, by name, and what of it is new since the folder was trusted (files-api.md §10.3). ListedAt is when the
// device made the list: the owner's answer names it, so a tap never trusts a list that was not shown. It never holds a
// digest or a file's contents.
type TrustCard struct {
	SpaceID  string            `json:"spaceId"`
	Cwd      string            `json:"cwd"`
	ListedAt int64             `json:"listedAt"`
	Groups   []TrustCardGroup  `json:"groups"`
	Changes  []TrustCardChange `json:"changes"`
	// Values is what a yes to the project's values is about, while the list has an item of group values (values.md §5.6).
	Values *TrustCardValues `json:"values,omitempty"`
}

// TrustCardValues are the project and the machine of a yes to values, and what the card says about it.
type TrustCardValues struct {
	DeviceID string `json:"deviceId"`
	Root     string `json:"root"`
	Files    int64  `json:"files"`
	Names    int64  `json:"names"`
	// Ready: each file has a copy for the machine's present key, or the computer that sent its names is connected and can
	// seal one now. False: the values come once that computer is awake.
	Ready bool `json:"ready"`
	// SignIns are the names in the files that the session's agent itself signs in with (secretEnv of its profile): the
	// agent could use such a key, and somebody pays for it.
	SignIns []string `json:"signIns"`
}

// TrustFolderRequest is POST /v1/session-requests/{requestId}/trust and POST /v1/sessions/{id}/trust.
type TrustFolderRequest struct {
	ListedAt int64 `json:"listedAt"`
}

// TrustCardGroup is one group of a card: how many items and their names.
type TrustCardGroup struct {
	Group TrustGroup `json:"group"`
	Count int64      `json:"count"`
	Names []string   `json:"names"`
}

// TrustCardChange is an item that is new ("added") or whose value differs ("changed") from the one the record holds.
type TrustCardChange struct {
	Group  TrustGroup `json:"group"`
	Name   string     `json:"name"`
	Change string     `json:"change"`
}

// TrustDigest is an item's digest: SHA-256 of [group, folder, name, value] as JSON with sorted keys and no spaces.
// folder is the folder that holds the item's file, relative to the space's folder with "/" ("." for the space's own),
// so the same text in another folder is another item. value is a decoded JSON value (decode with UseNumber), or a string
// such as a front matter's lines.
func TrustDigest(group TrustGroup, folder, name string, value any) string {
	raw, err := Marshal([]any{string(group), folder, name, value})
	if err != nil {
		raw = fmt.Appendf(nil, "%q %q %q %#v", group, folder, name, value)
	}
	return SHA256Hex(raw)
}

// NewFolderTrust is the list a device reports: items sorted by group (TrustGroups), name and digest, repeats dropped,
// names as cutName shows them, and at most TrustItemsMax items: those past it are folded into one item of group
// more, whose digest covers each of them.
func NewFolderTrust(items []TrustItem, agentTrusted bool) FolderTrust {
	out := make([]TrustItem, 0, len(items))
	for _, it := range items {
		it.Name = cutName(it.Name)
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b TrustItem) int {
		if c := slices.Index(TrustGroups, a.Group) - slices.Index(TrustGroups, b.Group); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Digest, b.Digest)
	})
	out = slices.CompactFunc(out, func(a, b TrustItem) bool { return a.Digest == b.Digest })
	if len(out) > TrustItemsMax {
		rest := out[TrustItemsMax-1:]
		digests := make([]string, len(rest))
		for i, it := range rest {
			digests[i] = it.Digest
		}
		n := fmt.Sprint(len(rest))
		out = append(out[:TrustItemsMax-1:TrustItemsMax-1], TrustItem{Group: TrustMore, Name: n, Digest: TrustDigest(TrustMore, "", n, digests)})
	}
	return FolderTrust{Items: out, AgentTrusted: agentTrusted}
}

// With is the list with more items, for a list that a machine adds to (values.md §5.6): they come first. When that is over
// TrustItemsMax, the last ones and an item of group more become one again, since the router cuts what is past the limit.
func (ft FolderTrust) With(more ...TrustItem) FolderTrust {
	items := slices.Concat(more, ft.Items)
	if len(items) > TrustItemsMax {
		rest, n, digests := items[TrustItemsMax-1:], 0, []string{}
		for _, it := range rest {
			c := 1
			if it.Group == TrustMore {
				_, _ = fmt.Sscan(it.Name, &c)
			}
			n, digests = n+c, append(digests, it.Digest)
		}
		name := fmt.Sprint(n)
		items = append(items[:TrustItemsMax-1:TrustItemsMax-1], TrustItem{Group: TrustMore, Name: name, Digest: TrustDigest(TrustMore, "", name, digests)})
	}
	return FolderTrust{Items: items, AgentTrusted: ft.AgentTrusted}
}

// cutName is a name as it is shown. A folder's files choose it, and it stands between the words of Lunafold: one that could end
// them, such as "github), 1 skill (docs", or that holds what nobody sees is in quotes.
func cutName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	r := []rune(s)
	r = r[:min(len(r), TrustNameMaxChars)]
	if !strings.ContainsAny(s, `(),"`) && !strings.ContainsFunc(s, func(c rune) bool { return !unicode.IsPrint(c) }) {
		return string(r)
	}
	quoted := strconv.Quote(string(r))
	for ; utf8.RuneCountInString(quoted) > TrustNameMaxChars; quoted = strconv.Quote(string(r)) {
		r = r[:len(r)-1]
	}
	return quoted
}

// Uncovered returns the items whose digest g does not hold: every item when g is nil.
func (g *TrustGrant) Uncovered(items []TrustItem) []TrustItem {
	var out []TrustItem
	for _, it := range items {
		if g == nil || !slices.Contains(g.Items, it.Digest) {
			out = append(out, it)
		}
	}
	return out
}

var trustWords = map[TrustGroup][2]string{
	TrustHooks:        {"hook", "hooks"},
	TrustMCP:          {"MCP server", "MCP servers"},
	TrustHelpers:      {"helper command", "helper commands"},
	TrustEnv:          {"environment variable", "environment variables"},
	TrustSkills:       {"skill", "skills"},
	TrustAgents:       {"subagent", "subagents"},
	TrustPlugins:      {"plugin", "plugins"},
	TrustApprovals:    {"tool approval", "tool approvals"},
	TrustInstructions: {"instruction file", "instruction files"},
	TrustSetup:        {"package install", "package installs"},
}

// TrustSummary names items for the owner, per group in the order of TrustGroups, at most TrustNamesShown names each as
// the web app's card does: "2 hooks (PreToolUse, PostToolUse), 1 MCP server (github)". Names only, never values.
func TrustSummary(items []TrustItem) string {
	var parts []string
	for _, g := range TrustGroups {
		var names []string
		count := 0
		for _, it := range items {
			if it.Group != g {
				continue
			}
			if g == TrustMore {
				var n int
				_, _ = fmt.Sscan(it.Name, &n)
				count += n
				continue
			}
			count++
			if !slices.Contains(names, it.Name) {
				names = append(names, it.Name)
			}
		}
		if count == 0 {
			continue
		}
		if g == TrustMore {
			parts = append(parts, fmt.Sprintf("%d more", count))
			continue
		}
		if g == TrustValues { // the name has its own count
			parts = append(parts, names...)
			continue
		}
		word := trustWords[g][1]
		if count == 1 {
			word = trustWords[g][0]
		}
		shown := names
		if len(shown) > TrustNamesShown {
			shown = append(slices.Clone(shown[:TrustNamesShown]), "...")
		}
		parts = append(parts, fmt.Sprintf("%d %s (%s)", count, word, strings.Join(shown, ", ")))
	}
	return strings.Join(parts, ", ")
}
