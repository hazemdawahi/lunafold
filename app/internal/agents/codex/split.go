package codex

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strconv"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var _ contract.SessionSplitter = (*Adapter)(nil)

// splitPlaces are where a line of Codex's names the session that it is in.
var splitPlaces = map[string]bool{
	"/payload/id":                                      true, // of the first line; no item's id is a session's
	"/payload/session_id":                              true,
	"/payload/thread_id":                               true,
	"/payload/item/sender_thread_id":                   true,
	"/payload/latest_token_usage_record/session_id":    true,
	"/payload/latest_token_usage_record/thread_id":     true,
	"/payload/resume_metadata/dynamic_tools/thread_id": true,
}

// Split implements contract.SessionSplitter. The new id is a UUIDv7, since placeName makes the file's name of its time: the
// time in the old id, else that of the first line. Codex keeps the name of a session in session_index.jsonl, a file that
// only Codex writes, so the second session has no title with suffix: Codex shows its first prompt.
func (a *Adapter) Split(sessionID string, text []byte, seed [16]byte, _ string) (string, []byte, error) {
	first, _, _ := bytes.Cut(text, []byte("\n"))
	m := rolloutMetaOf(first)
	if !rolloutID.MatchString(sessionID) || m == nil || m.ID != sessionID {
		return "", nil, contract.NewError(contract.CodeNotSupported, "this is no session of Codex's")
	}
	c := chat{Parent: m.helperOf(), Chain: !contract.RawIsNull(m.Base), Starts: m.Starts}
	if here, ok := a.look(sessionID, true, false); ok && c.moves() {
		c = here // a second file can be beside this one
	}
	if why := c.stays(); why != "" {
		return "", nil, contract.NewError(contract.CodeNotSupported, why)
	}
	ms := uint64(max(0, rolloutTime(m.Timestamp)))
	if at, err := strconv.ParseUint(sessionID[:8]+sessionID[9:13], 16, 64); err == nil && sessionID[14] == '7' {
		ms = at
	}
	binary.BigEndian.PutUint64(seed[:8], ms<<16|uint64(binary.BigEndian.Uint16(seed[6:8])))
	seed[6], seed[8] = seed[6]&0x0f|0x70, seed[8]&0x3f|0x80
	h := hex.EncodeToString(seed[:])
	newID := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]

	out := slices.Clone(text)
	for line := range bytes.Lines(out) {
		agentstate.StringsWith(line, []byte(sessionID), func(at string, raw []byte) {
			if splitPlaces[at] && string(raw) == `"`+sessionID+`"` {
				copy(raw[1:], newID)
			}
		})
	}
	if out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return newID, out, nil
}
