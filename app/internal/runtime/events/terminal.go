package events

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Live text of a message that a terminal's Claude shows (stream.md §8.6, D-145). Its chunks come
// from Claude Code's MessageDisplay hook, whose message id is not the transcript's: a viewer
// cannot tell which canonical message a live message became. The sink can: it keeps the text each
// live message showed, and when the tailer's canonical agent_message_chunk with that text goes
// out, it first sends terminal_message_end naming the canonical message, so the viewer drops the
// live copy as the canonical one arrives.

const (
	// termMsgsMax bounds the live terminal messages remembered per session (oldest dropped first).
	termMsgsMax = 32
	// termTextMax bounds the text kept per live message; a longer message is matched by this prefix.
	termTextMax = 64 << 10
	// termSessionsMax bounds the sessions whose live terminal messages are remembered. Nothing tells
	// the sink that a terminal session is over, so the one that showed text longest ago goes first.
	termSessionsMax = 32
)

type termMsg struct {
	id    string
	text  []byte
	ended bool // its canonical copy went out: later chunks are not sent
}

var termChunkKind = []byte(contract.TerminalMessageChunk)

// noteTerminal records the text of the terminal_message_chunk events in evs and returns evs
// without the chunks that are malformed or belong to a message whose canonical copy went out. It
// runs before any drop, so a chunk that is not sent still counts for the match.
func (s *Sink) noteTerminal(sid string, evs []contract.EphemeralEvent) []contract.EphemeralEvent {
	var keep []contract.EphemeralEvent
	for i, ev := range evs {
		ok := true
		if bytes.Contains(ev.Update, termChunkKind) && updateKind(ev.Update) == contract.TerminalMessageChunk {
			ok = s.noteTerminalChunk(sid, ev.Update)
		}
		if ok && keep == nil {
			continue // nothing removed so far
		}
		if keep == nil {
			keep = append(make([]contract.EphemeralEvent, 0, len(evs)), evs[:i]...)
		}
		if ok {
			keep = append(keep, ev)
		}
	}
	if keep == nil {
		return evs
	}
	return keep
}

func (s *Sink) noteTerminalChunk(sid string, update contract.AcpSessionUpdate) bool {
	var u contract.TerminalLiveUpdate
	if json.Unmarshal(update, &u) != nil || u.MessageID == "" || u.Content == nil || u.Content.Type != "text" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.term[sid]; !known && len(s.term) >= termSessionsMax {
		oldest := ""
		for id := range s.term {
			if oldest == "" || s.termAt[id] < s.termAt[oldest] {
				oldest = id
			}
		}
		delete(s.term, oldest)
		delete(s.termAt, oldest)
	}
	s.termSeq++
	s.termAt[sid] = s.termSeq
	var m *termMsg
	for _, x := range s.term[sid] {
		if x.id == u.MessageID {
			m = x
		}
	}
	if m == nil {
		m = &termMsg{id: u.MessageID}
		list := append(s.term[sid], m)
		if len(list) > termMsgsMax {
			list = list[len(list)-termMsgsMax:]
		}
		s.term[sid] = list
	}
	if m.ended {
		return false
	}
	if room := termTextMax - len(m.text); room > 0 {
		m.text = append(m.text, u.Content.Text[:min(room, len(u.Content.Text))]...)
	}
	return true
}

// endTerminal sends terminal_message_end for the live terminal messages that the canonical events
// evs carry, ahead of those events: a transcript agent_message_chunk ends the oldest live message
// whose text it starts with (or that starts with its text, for a message of several text blocks).
func (s *Sink) endTerminal(sid string, epoch int64, evs []contract.CanonicalEventInput) {
	s.mu.Lock()
	live := len(s.term[sid]) > 0
	s.mu.Unlock()
	if !live {
		return
	}
	var ends []contract.EphemeralEvent
	for _, ev := range evs {
		if ev.Type != contract.EventACPUpdate {
			continue
		}
		var d struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				MessageID     string `json:"messageId"`
				Content       struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"update"`
			Source string `json:"source"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.Source != "transcript" || d.Update.SessionUpdate != "agent_message_chunk" ||
			d.Update.MessageID == "" || d.Update.Content.Type != "text" {
			continue
		}
		id, ok := s.matchTerminal(sid, d.Update.Content.Text)
		if !ok {
			continue
		}
		u, err := contract.Marshal(contract.TerminalLiveUpdate{SessionUpdate: contract.TerminalMessageEnd, MessageID: id, CanonicalMessageID: d.Update.MessageID})
		if err == nil {
			ends = append(ends, contract.EphemeralEvent{TS: s.cfg.Clock.Now().UnixMilli(), Update: u})
		}
	}
	if len(ends) == 0 {
		return
	}
	s.Ephemeral(sid, epoch, ends)
	s.Flush()
}

// matchTerminal marks the oldest live terminal message that carries text as ended and returns its id.
func (s *Sink) matchTerminal(sid, text string) (string, bool) {
	const space = " \t\r\n"
	text = strings.TrimRight(text, space)
	if text == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.term[sid] {
		shown := strings.TrimRight(string(m.text), space)
		if m.ended || shown == "" {
			continue
		}
		if strings.HasPrefix(text, shown) || strings.HasPrefix(shown, text) {
			m.ended, m.text = true, nil
			return m.id, true
		}
	}
	return "", false
}
