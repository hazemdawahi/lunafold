package codex

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// receivedSettings is the event with which Codex writes down a session's settings.
const receivedSettings = "thread_settings_applied"

// CheckTranscript says why a session's file from another device must not be put on this one (contract.TranscriptChecker,
// agents.md §8.5, D-583). Codex takes more from it than the conversation: it starts the servers in the folders that the file
// selects, and "codex resume" in a terminal, which names no limits of its own, goes on with those of the file. So a session
// that cannot move is put nowhere, and one that a server wrote comes to a computer only while Codex asks there.
//
// A hostile server may have written it, so every line counts that a version of Codex can take these from: one that it cannot
// read makes it look at the next, and which one is the last is not the same in each version.
func (a *Adapter) CheckTranscript(sessionID string, transcript []byte, fromServer bool) error {
	first, _, _ := bytes.Cut(transcript, []byte("\n"))
	m := rolloutMetaOf(first)
	if m == nil || m.ID != sessionID {
		return contract.Errorf(contract.CodeInvalidState, "The stored file of the session %s is not one of Codex's.", sessionID)
	}
	c, asks, own, turn := chat{Parent: m.helperOf()}, true, false, false
	for rest := transcript; len(rest) > 0; { // from the end, where the settings are that count
		at := bytes.LastIndexByte(bytes.TrimSuffix(rest, []byte("\n")), '\n') + 1
		kind, owner, what := receivedLine(rest[at:])
		rest = rest[:at]
		switch kind {
		case rolloutMetaLine:
			has := rolloutFields([]byte(what))
			c.Chain = c.Chain || !contract.RawIsNull(has["history_base"])
			c.Starts = c.Starts || has["selected_capability_roots"] != nil
			var set receivedLimits
			asks = asks && json.Unmarshal(what, &set) == nil && receivedInside(set.Roots, m.Cwd)
		case rolloutTurnLine, receivedSettings:
			if !own || !turn {
				var set receivedLimits
				asks = asks && json.Unmarshal(what, &set) == nil && set.ask(m.Cwd)
			}
			turn = turn || kind == rolloutTurnLine
			own = own || kind == receivedSettings && owner == sessionID
		}
	}
	if why := c.stays(); why != "" {
		return contract.NewError(contract.CodeInvalidState, why)
	}
	if fromServer && a.o.Role == contract.DeviceLaptop && !asks {
		return contract.NewError(contract.CodeInvalidState, "On its server this session may act without asking, so it does not come to this "+
			"computer like that. Send it one message from the app: after that it asks again, and you can move it.")
	}
	return nil
}

// receivedLine returns the type of a line that settings can be in, or of its event, with the settings and the session that
// the event names; "" for any other line.
func receivedLine(line []byte) (kind, owner string, settings jsontext.Value) {
	if !rolloutHas(line, rolloutMetaLine) && !rolloutHas(line, rolloutTurnLine) && !rolloutHas(line, receivedSettings) && !receivedHidden(line) {
		return "", "", nil
	}
	var l struct {
		Type    string         `json:"type"`
		Payload jsontext.Value `json:"payload"`
	}
	var event struct {
		Type     string         `json:"type"`
		Owner    string         `json:"thread_id"`
		Settings jsontext.Value `json:"thread_settings"`
	}
	lastWins := jsontext.AllowDuplicateNames(true) // as in Codex
	if json.Unmarshal(line, &l, lastWins) != nil || l.Type != rolloutEventLine {
		return l.Type, "", l.Payload
	}
	_ = json.Unmarshal(l.Payload, &event, lastWins)
	return event.Type, event.Owner, event.Settings
}

// receivedHidden reports whether a line spells a character with an escape that needs none, which can hide a word. Codex writes
// escapes only for control characters.
func receivedHidden(line []byte) bool {
	for {
		_, after, ok := bytes.Cut(line, []byte(`\u00`))
		if !ok {
			return false
		}
		if len(after) > 0 && after[0] >= '2' && after[0] <= '7' {
			return true
		}
		line = after
	}
}

// receivedLimits are what Codex may do, as it writes them down.
type receivedLimits struct {
	Asks    string   `json:"approval_policy"`
	Whom    string   `json:"approvals_reviewer"`
	Wanted  string   `json:"requested_approvals_reviewer"`
	Roots   []string `json:"runtime_workspace_roots"`
	Sandbox *struct {
		Type    string   `json:"type"`
		Network bool     `json:"network_access"`
		Roots   []string `json:"writable_roots"`
	} `json:"sandbox_policy"`
	Named *struct {
		ID string `json:"id"`
	} `json:"active_permission_profile"`
	Profile *struct {
		Type    string `json:"type"`
		Network string `json:"network"`
		Files   struct {
			Type    string `json:"type"`
			Entries []struct {
				Access string `json:"access"`
				Path   struct {
					Type  string `json:"type"`
					Path  string `json:"path"`
					Value struct {
						Kind  string `json:"kind"`
						Below string `json:"subpath"`
					} `json:"value"`
				} `json:"path"`
			} `json:"entries"`
		} `json:"file_system"`
	} `json:"permission_profile"`
}

// ask reports whether a command needs a yes to write outside of the session's folder and the temp folders, or to use the
// network. What it does not know counts as a no.
func (l *receivedLimits) ask(folder string) bool {
	switch l.Asks {
	case "on-request", "untrusted", "on-failure":
	default:
		return false
	}
	if cmp.Or(l.Whom, "user") != "user" || cmp.Or(l.Wanted, "user") != "user" || !receivedInside(l.Roots, folder) {
		return false
	}
	if s := l.Sandbox; s != nil && (s.Type != "read-only" && s.Type != "workspace-write" || s.Network || !receivedInside(s.Roots, folder)) {
		return false
	}
	if n := l.Named; n != nil && n.ID != ":read-only" && n.ID != ":workspace" {
		return false
	}
	if p := l.Profile; p != nil {
		if p.Type != "managed" || p.Network != "restricted" || p.Files.Type != "restricted" {
			return false
		}
		for _, e := range p.Files.Entries {
			switch to := e.Path; {
			case e.Access == "read", e.Access == "deny", e.Access == "none":
			case e.Access == "write" && to.Type == "path" && receivedInside([]string{to.Path}, folder):
			case e.Access == "write" && to.Type == "special" && to.Value.Below == "" &&
				(to.Value.Kind == "project_roots" || to.Value.Kind == "slash_tmp" || to.Value.Kind == "tmpdir"):
			default:
				return false
			}
		}
	}
	return l.Sandbox != nil || l.Profile != nil || l.Named != nil
}

// receivedInside reports whether each of the paths is the session's folder. One below it does not count: it can be a link.
func receivedInside(paths []string, folder string) bool {
	for _, p := range paths {
		if filepath.Clean(p) != filepath.Clean(folder) {
			return false
		}
	}
	return true
}
