package events

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// maxBuffered bounds the ephemeral buffer of one session; older events are dropped first.
const maxBuffered = 2000

type ephBuf struct {
	epoch  int64
	events []contract.EphemeralEvent
}

// Ephemeral implements contract.EventSink: never blocks; dropped while offline, suspended or
// fenced; sent coalesced by Run.
func (s *Sink) Ephemeral(sid string, epoch int64, evs []contract.EphemeralEvent) {
	if s.cfg.Router == nil || s.cfg.Router.State() != contract.ConnReady {
		return
	}
	if lv := s.cfg.Leases; lv != nil && (lv.Suspended(sid) || lv.Fenced(sid)) {
		return
	}
	var keep []contract.EphemeralEvent
	for _, ev := range evs {
		kind := updateKind(ev.Update)
		if !slices.Contains(contract.EphemeralSessionUpdates, kind) {
			continue
		}
		if s.cfg.Redact != nil && (kind == "tool_call" || kind == "tool_call_update") {
			if u, ok := s.cfg.Redact.ToolCall(json.RawMessage(ev.Update)); ok {
				ev.Update = contract.AcpSessionUpdate(u)
			}
		}
		ev.Update = s.redactUpdate(ev.Update)
		keep = append(keep, ev)
	}
	if len(keep) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.eph[sid]
	if b == nil || b.epoch != epoch {
		b = &ephBuf{epoch: epoch}
		s.eph[sid] = b
	}
	b.events = append(b.events, keep...)
	if over := len(b.events) - maxBuffered; over > 0 {
		b.events = b.events[over:]
	}
}

// DropEphemeral discards buffered ephemeral events of sid (turn end, handoff).
func (s *Sink) DropEphemeral(sid string) {
	s.mu.Lock()
	delete(s.eph, sid)
	s.mu.Unlock()
}

func (s *Sink) resetCounters() {
	s.mu.Lock()
	s.n = map[string]int64{}
	s.mu.Unlock()
}

// Run flushes ephemeral events every FlushEvery until ctx ends.
func (s *Sink) Run(ctx context.Context) {
	t := s.cfg.Clock.NewTicker(s.cfg.FlushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			s.Flush()
		}
	}
}

// ephemeralEventOverhead bounds the JSON around one update in a session.ephemeral frame.
const ephemeralEventOverhead = 64

// Flush sends at most one session.ephemeral per session: up to eventsPageMax coalesced events
// within MaxFrameBytes, the rest waits for the next tick. An event too large for any frame is
// dropped (live display copies only; the canonical event carries it, offloaded).
func (s *Sink) Flush() {
	type out struct {
		sid string
		msg *contract.SessionEphemeralMsg
	}
	var sends []out
	s.mu.Lock()
	sids := make([]string, 0, len(s.eph))
	for sid := range s.eph {
		sids = append(sids, sid)
	}
	slices.Sort(sids)
	for _, sid := range sids {
		b := s.eph[sid]
		evs := coalesce(b.events)
		base := 256 + len(sid)
		size, i := base, 0
		var batch []contract.EphemeralEvent
		for ; i < len(evs) && len(batch) < contract.EventsPageMax; i++ {
			n := len(evs[i].Update) + ephemeralEventOverhead
			if base+n > s.cfg.MaxFrameBytes {
				s.cfg.Logger.Debug("ephemeral event too large; dropped", "sessionId", sid, "bytes", len(evs[i].Update))
				continue
			}
			if size+n > s.cfg.MaxFrameBytes {
				break
			}
			size += n
			s.n[sid]++
			ev := evs[i]
			ev.N = s.n[sid]
			batch = append(batch, ev)
		}
		if rest := evs[i:]; len(rest) == 0 {
			delete(s.eph, sid)
		} else {
			b.events = rest
		}
		if len(batch) > 0 {
			sends = append(sends, out{sid, &contract.SessionEphemeralMsg{SessionID: sid, Epoch: b.epoch, Events: batch}})
		}
	}
	s.mu.Unlock()
	for _, o := range sends {
		if err := s.cfg.Router.Send(o.msg); err != nil {
			s.cfg.Logger.Debug("ephemeral dropped", "sessionId", o.sid)
		}
	}
}

// redactUpdate applies the text redaction (SEC-2) to every string of an ephemeral update.
func (s *Sink) redactUpdate(u contract.AcpSessionUpdate) contract.AcpSessionUpdate {
	r := s.cfg.Redact
	if r == nil || r.Text == nil {
		return u
	}
	var v any
	if json.Unmarshal(u, &v) != nil {
		return u
	}
	nv, changed := mapStrings(v, r.Text)
	if !changed {
		return u
	}
	out, err := contract.Marshal(nv)
	if err != nil {
		return u
	}
	return out
}

func updateKind(u contract.AcpSessionUpdate) string {
	var v struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	_ = json.Unmarshal(u, &v)
	return v.SessionUpdate
}

type chunk struct {
	SessionUpdate string `json:"sessionUpdate"`
	MessageID     string `json:"messageId"`
	Content       struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// coalesce merges consecutive text chunks of the same variant and messageId.
func coalesce(in []contract.EphemeralEvent) []contract.EphemeralEvent {
	out := make([]contract.EphemeralEvent, 0, len(in))
	var prev *chunk
	for _, ev := range in {
		var c chunk
		isText := json.Unmarshal(ev.Update, &c) == nil && c.Content.Type == "text" &&
			(c.SessionUpdate == "agent_message_chunk" || c.SessionUpdate == "agent_thought_chunk" || c.SessionUpdate == "compaction_summary_chunk")
		if isText && prev != nil && prev.SessionUpdate == c.SessionUpdate && prev.MessageID == c.MessageID {
			last := &out[len(out)-1]
			if merged, ok := appendText(last.Update, c.Content.Text); ok {
				last.Update = merged
				last.TS = ev.TS
				prev.Content.Text += c.Content.Text
				continue
			}
		}
		out = append(out, ev)
		if isText {
			cc := c
			prev = &cc
		} else {
			prev = nil
		}
	}
	return out
}

func appendText(u contract.AcpSessionUpdate, more string) (contract.AcpSessionUpdate, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(u, &m) != nil {
		return nil, false
	}
	var content map[string]json.RawMessage
	if json.Unmarshal(m["content"], &content) != nil {
		return nil, false
	}
	var text string
	if json.Unmarshal(content["text"], &text) != nil {
		return nil, false
	}
	raw, err := contract.Marshal(text + more)
	if err != nil {
		return nil, false
	}
	content["text"] = raw
	if m["content"], err = contract.Marshal(content); err != nil {
		return nil, false
	}
	out, err := contract.Marshal(m)
	if err != nil {
		return nil, false
	}
	return contract.AcpSessionUpdate(out), true
}
