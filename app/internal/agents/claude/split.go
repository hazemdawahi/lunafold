package claude

import (
	"bytes"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var _ contract.SessionSplitter = (*Adapter)(nil)

// toolResultPlace is where the text of a tool's result stands in a line.
var toolResultPlace = regexp.MustCompile(`^/(?:toolUseResult|message/content/\d+/content)(?:/|$)`)

// Split implements contract.SessionSplitter: the id at the top of each line, and in tool results the paths of the files
// that the new session gets too. No other byte of a line changes: thinking is signed. The title comes last.
func (a *Adapter) Split(sessionID string, text []byte, seed [16]byte, suffix string) (string, []byte, error) {
	if !SessionIDRe.MatchString(sessionID) || len(text) == 0 {
		return "", nil, contract.NewError(contract.CodeNotSupported, "this session cannot be split")
	}
	seed[6], seed[8] = seed[6]&0x0f|0x40, seed[8]&0x3f|0x80 // version 4, as Claude's own
	h := hex.EncodeToString(seed[:])
	newID := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]

	own := regexp.MustCompile(`(?:/|\\\\)file-history(?:/|\\\\)` + sessionID + `(?:/|\\\\)|(?:/|\\\\)` + sessionID + `(?:/|\\\\)(?:tool-results|mcp-tasks)\b`)
	out := slices.Clone(text)
	m := &transcriptMeta{historyPaths: map[string]bool{}}
	for line := range bytes.Lines(out) {
		agentstate.StringsWith(line, []byte(sessionID), func(at string, raw []byte) {
			switch {
			case at == "/sessionId" && string(raw) == `"`+sessionID+`"`:
				copy(raw[1:], newID)
			case toolResultPlace.MatchString(at):
				for _, span := range own.FindAllIndex(raw, -1) {
					path := raw[span[0]:span[1]]
					copy(path[bytes.Index(path, []byte(sessionID)):], newID)
				}
			}
		})
		m.observe(bytes.TrimSuffix(line, []byte("\n")), 0)
	}
	if out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	title := strings.Join(strings.Fields(m.title()), " ")
	if name := "(" + suffix + ")"; !strings.HasSuffix(title, name) {
		title = strings.TrimSpace(title + " " + name)
	}
	last, err := contract.Marshal(struct {
		Type  string `json:"type"`
		Title string `json:"customTitle"`
		ID    string `json:"sessionId"`
	}{"custom-title", title, newID})
	if err != nil {
		return "", nil, err
	}
	return newID, append(append(out, last...), '\n'), nil
}
