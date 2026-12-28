package events

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// maxBuffered bounds the ephemeral buffer of one session; older events are dropped first.
const maxBuffered = 2000

// maxOpen bounds the messages of one session whose end waits (pieces): an older one is over.
const maxOpen = 8

type ephBuf struct {
	epoch  int64
	events []contract.EphemeralEvent
}

// Reasons a live update is dropped on this device (stream.md §8.6, D-144).
const (
	DropRouterNotReady = "router_not_ready"
	DropLeaseSuspended = "lease_suspended"
	DropLeaseFenced    = "lease_fenced"
	DropBufferFull     = "buffer_full"
	DropTooLarge       = "too_large"
	DropSendFailed     = "send_failed"
)

// dropped counts n live updates dropped for reason. Live updates are dropped without an answer,
// so a session that shows no live text could not be told from one that produces none: the debug
// log names the reason at the 1st, 10th, 100th... drop, with counts and ids only, never an
// update's content.
func (s *Sink) dropped(sid, reason string, n int) {
	if n <= 0 {
		return
	}
	s.dmu.Lock()
	before := s.drops[reason]
	total := before + int64(n)
	s.drops[reason] = total
	s.dmu.Unlock()
	for step := int64(1); step <= total; step *= 10 {
		if before < step {
			s.cfg.Logger.Debug("live updates dropped", "reason", reason, "count", total, "sessionId", sid)
			return
		}
	}
}

// EphemeralDrops returns how many live updates this process dropped, by reason.
func (s *Sink) EphemeralDrops() map[string]int64 {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	out := make(map[string]int64, len(s.drops))
	for k, v := range s.drops {
		out[k] = v
	}
	return out
}

// Ephemeral implements contract.EventSink: never blocks; dropped while offline, suspended or
// fenced (counted, see dropped); sent coalesced by Run.
func (s *Sink) Ephemeral(sid string, epoch int64, evs []contract.EphemeralEvent) {
	if s.cfg.BackgroundOnly {
		return
	}
	if evs = s.noteTerminal(sid, evs); len(evs) == 0 {
		return
	}
	if s.cfg.Router == nil || s.cfg.Router.State() != contract.ConnReady {
		s.dropped(sid, DropRouterNotReady, len(evs))
		return
	}
	if lv := s.cfg.Leases; lv != nil {
		if lv.Suspended(sid) {
			s.dropped(sid, DropLeaseSuspended, len(evs))
			return
		}
		if lv.Fenced(sid) {
			s.dropped(sid, DropLeaseFenced, len(evs))
			return
		}
	}
	var keep []contract.EphemeralEvent
	for _, ev := range evs {
		kind := updateKind(ev.Update)
		if !slices.Contains(contract.EphemeralSessionUpdates, kind) && !slices.Contains(contract.TerminalLiveUpdates, kind) {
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
		s.dropped(sid, DropBufferFull, over)
	}
}

// DropEphemeral discards buffered ephemeral events of sid (turn end, handoff).
func (s *Sink) DropEphemeral(sid string) {
	s.mu.Lock()
	delete(s.eph, sid)
	delete(s.term, sid)
	delete(s.termAt, sid)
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
		evs, open := s.pieces(coalesce(b.events))
		base := 256 + len(sid)
		size, i := base, 0
		var batch []contract.EphemeralEvent
		for ; i < len(evs) && len(batch) < contract.EventsPageMax; i++ {
			n := len(evs[i].Update) + ephemeralEventOverhead
			if base+n > s.cfg.MaxFrameBytes {
				s.cfg.Logger.Debug("ephemeral event too large; dropped", "sessionId", sid, "bytes", len(evs[i].Update))
				s.dropped(sid, DropTooLarge, 1)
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
		if rest := append(evs[i:], open...); len(rest) == 0 {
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
			s.dropped(o.sid, DropSendFailed, len(o.msg.Events))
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

// pieces redacts the joined text of the updates, since an agent writes a value in pieces that say nothing one by one. An end
// that could be the beginning of a value is in open: it waits for the next text of its message, whatever comes in between,
// and what the reply's canonical event says does not wait for it.
func (s *Sink) pieces(evs []contract.EphemeralEvent) (ready, open []contract.EphemeralEvent) {
	r := s.cfg.Redact
	if r == nil || r.Text == nil || r.Open == nil {
		return evs, nil
	}
	ready = evs[:0]
	for _, ev := range evs {
		c, ok := textChunk(ev.Update)
		if !ok {
			ready = append(ready, ev)
			continue
		}
		text := c.Content.Text
		for i, end := range open {
			if w, _ := textChunk(end.Update); w.SessionUpdate == c.SessionUpdate && w.MessageID == c.MessageID {
				text, open = w.Content.Text+text, slices.Delete(open, i, i+1)
				break
			}
		}
		text = r.Text(text)
		if n := r.Open(text); n > 0 {
			end := ev
			end.Update, _ = withText(ev.Update, text[len(text)-n:]) // never fails for a chunk that was read
			if open, text = append(open, end), text[:len(text)-n]; len(open) > maxOpen {
				open = open[1:]
			}
		}
		if text == "" {
			continue
		}
		if text != c.Content.Text {
			ev.Update, _ = withText(ev.Update, text)
		}
		ready = append(ready, ev)
	}
	return ready, open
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
		c, isText := textChunk(ev.Update)
		if isText && prev != nil && prev.SessionUpdate == c.SessionUpdate && prev.MessageID == c.MessageID {
			last := &out[len(out)-1]
			if merged, ok := withText(last.Update, prev.Content.Text+c.Content.Text); ok {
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

// textChunk is u as a chunk of text that joins with the one before it.
func textChunk(u contract.AcpSessionUpdate) (c chunk, ok bool) {
	ok = json.Unmarshal(u, &c) == nil && c.Content.Type == "text" &&
		(c.SessionUpdate == "agent_message_chunk" || c.SessionUpdate == "agent_thought_chunk" || c.SessionUpdate == "compaction_summary_chunk" ||
			c.SessionUpdate == contract.TerminalMessageChunk)
	return c, ok
}

// withText is a chunk with another text.
func withText(u contract.AcpSessionUpdate, text string) (contract.AcpSessionUpdate, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(u, &m) != nil {
		return nil, false
	}
	var content map[string]json.RawMessage
	if json.Unmarshal(m["content"], &content) != nil {
		return nil, false
	}
	raw, err := contract.Marshal(text)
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
