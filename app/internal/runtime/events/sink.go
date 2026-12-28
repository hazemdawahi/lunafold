// Package events implements contract.EventSink (stream.md §8): canonical events in pages of at
// most 200 with acks, waiting while the lease is suspended, redaction and offloading before the
// content hash, ephemeral coalescing, and the router's event keys.
package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// LeaseView is what the sink needs from the lease manager.
type LeaseView interface {
	Suspended(sid string) bool
	Fenced(sid string) bool
	Watch(fn func(contract.LeaseChange)) (cancel func())
}

// KeyLister reads GET /v1/sessions/{id}/event-keys (routerapi.Client).
type KeyLister interface {
	EventKeys(ctx context.Context, sessionID, prefix string) (map[string]contract.EventKeyInfo, error)
}

// Config configures a Sink.
type Config struct {
	Router  contract.RouterClient
	Leases  LeaseView
	Storage contract.Storage // blob uploads for offloading; nil disables offloading
	Keys    KeyLister
	Clock   contract.Clock
	Redact  *Redactor
	Logger  *slog.Logger
	// FlushEvery is the ephemeral flush interval (default ephemeralFlushIntervalMs).
	FlushEvery time.Duration
	// MaxFrameBytes bounds one session.events frame (default wsMessageMaxBytes minus headroom).
	MaxFrameBytes int
	// StateDir keeps the delivered prompts whose transcript copy was not sent yet (prompts.json), so
	// a process restarted after a crash still fills their ids in (IM-20); "" keeps them in memory.
	StateDir string
	// BackgroundOnly: no sessions of our own (config.md §3); the zero value is with them.
	BackgroundOnly bool
}

// Sink is the device's contract.EventSink.
type Sink struct {
	cfg Config

	mu      sync.Mutex
	prompts map[string][]promptRef // delivered prompts per session whose transcript copy was not sent yet, oldest first
	eph     map[string]*ephBuf
	n       map[string]int64

	dmu   sync.Mutex
	drops map[string]int64 // live updates dropped, by reason (ephemeral.go)

	term    map[string][]*termMsg // live terminal messages per session, oldest first (terminal.go)
	termAt  map[string]int64      // termSeq when the session last showed text: the oldest goes first
	termSeq int64
}

type promptRef struct {
	id   string
	text string
}

var _ contract.EventSink = (*Sink)(nil)

// New returns a Sink; call Run for ephemeral flushing.
func New(cfg Config) *Sink {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.FlushEvery <= 0 {
		cfg.FlushEvery = time.Duration(contract.EphemeralFlushIntervalMs) * time.Millisecond
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = contract.WsMessageMaxBytes - 64<<10
	}
	s := &Sink{cfg: cfg, prompts: map[string][]promptRef{}, eph: map[string]*ephBuf{}, n: map[string]int64{}, drops: map[string]int64{},
		term: map[string][]*termMsg{}, termAt: map[string]int64{}}
	s.loadPrompts()
	if cfg.Router != nil {
		cfg.Router.OnState(func(st contract.ConnState) {
			if st == contract.ConnReady {
				s.resetCounters()
			}
		})
	}
	return s
}

// maxPendingPrompts bounds the delivered prompts a session keeps for their transcript copies.
const maxPendingPrompts = 8

// SetTurnPrompt records a prompt delivered to sid's agent ("" forgets the session's prompts): the
// tailer's user message carrying that text gets its promptId (IM-20). The tailer usually reads the
// record after the turn ended, or after the next prompt was delivered, so the prompt stays until
// its copy is sent.
func (s *Sink) SetTurnPrompt(sid, promptID, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.savePromptsLocked()
	if promptID == "" {
		delete(s.prompts, sid)
		return
	}
	ps := append(s.prompts[sid], promptRef{id: promptID, text: text})
	if len(ps) > maxPendingPrompts {
		ps = ps[len(ps)-maxPendingPrompts:]
	}
	s.prompts[sid] = ps
}

const promptsFile = "prompts.json"

type savedPrompt struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// loadPrompts takes over the prompts an earlier process delivered without sending their copies.
func (s *Sink) loadPrompts() {
	if s.cfg.StateDir == "" {
		return
	}
	b, err := os.ReadFile(filepath.Join(s.cfg.StateDir, promptsFile))
	if err != nil {
		return
	}
	var saved map[string][]savedPrompt
	if err := json.Unmarshal(b, &saved); err != nil {
		s.cfg.Logger.Warn("pending prompts unreadable; their copies keep no prompt id", "err", logsafe.Err(err))
		return
	}
	for sid, ps := range saved {
		for _, p := range ps {
			s.prompts[sid] = append(s.prompts[sid], promptRef{id: p.ID, text: p.Text})
		}
	}
}

// savePromptsLocked writes the pending prompts (temp file and rename; s.mu held).
func (s *Sink) savePromptsLocked() {
	if s.cfg.StateDir == "" {
		return
	}
	out := make(map[string][]savedPrompt, len(s.prompts))
	for sid, ps := range s.prompts {
		for _, p := range ps {
			out[sid] = append(out[sid], savedPrompt{ID: p.id, Text: p.text})
		}
	}
	p := filepath.Join(s.cfg.StateDir, promptsFile)
	b, err := json.Marshal(out)
	if err == nil {
		err = os.MkdirAll(s.cfg.StateDir, 0o700)
	}
	if err == nil {
		err = os.WriteFile(p+".tmp", b, 0o600)
	}
	if err == nil {
		err = ownfile.Replace(p+".tmp", p)
	}
	if err != nil {
		s.cfg.Logger.Warn("saving pending prompts", "err", logsafe.Err(err))
	}
}

// promptOf returns the oldest pending prompt of sid whose text is text and that none of used is, "" when
// there is none. used are the ids with the texts they were found for: a message of two texts is pending as
// two prompts of one id (one that is sent again, handoff.md §11 rule 7). The event text is already redacted
// (SEC-2): a prompt carrying a secret matches redacted.
func (s *Sink) promptOf(sid, text string, used []promptRef) string {
	s.mu.Lock()
	ps := slices.Clone(s.prompts[sid])
	s.mu.Unlock()
	r := s.cfg.Redact
	i := slices.IndexFunc(ps, func(p promptRef) bool {
		return !slices.Contains(used, promptRef{p.id, text}) && (text == p.text || (r != nil && r.Text != nil && text == r.Text(p.text)))
	})
	if i < 0 {
		return ""
	}
	return ps[i].id
}

// copiesSent ends the wait of the prompts sent: the router has their transcript copies. A copy that did not get
// there is sent again, under a new lease when this one was lost.
func (s *Sink) copiesSent(sid string, sent []promptRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.prompts[sid])
	s.prompts[sid] = slices.DeleteFunc(s.prompts[sid], func(p promptRef) bool {
		return slices.ContainsFunc(sent, func(c promptRef) bool { return c.id == p.id })
	})
	if len(s.prompts[sid]) < n {
		s.savePromptsLocked()
	}
}

// waitDrivable returns nil when events of sid may be sent now: it waits while the lease is
// suspended and fails when it is self-fenced or lost meanwhile.
func (s *Sink) waitDrivable(ctx context.Context, sid string) error {
	lv := s.cfg.Leases
	if lv == nil {
		return nil
	}
	for {
		if lv.Fenced(sid) {
			return contract.NewError(contract.CodeNotLeaseHolder, "lease self-fenced")
		}
		if !lv.Suspended(sid) {
			return nil
		}
		ch := make(chan contract.LeaseChange, 4)
		cancel := lv.Watch(func(c contract.LeaseChange) {
			if c.SessionID == sid {
				select {
				case ch <- c:
				default:
				}
			}
		})
		if !lv.Suspended(sid) {
			cancel()
			continue
		}
		select {
		case <-ctx.Done():
			cancel()
			return ctx.Err()
		case c := <-ch:
			cancel()
			if c.Kind == contract.LeaseChangeLost || c.Kind == contract.LeaseChangeReleased {
				return contract.NewError(contract.CodeNotLeaseHolder, "lease lost while suspended")
			}
		}
	}
}

// waitReady blocks until the router connection is ready.
func (s *Sink) waitReady(ctx context.Context) error {
	r := s.cfg.Router
	if r.State() == contract.ConnReady {
		return nil
	}
	ch := make(chan struct{}, 1)
	cancel := r.OnState(func(st contract.ConnState) {
		if st == contract.ConnReady {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	})
	defer cancel()
	if r.State() == contract.ConnReady {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ch:
		return nil
	}
}

// call sends msg, re-sending after reconnects while the error is unavailable.
func (s *Sink) call(ctx context.Context, sid string, msg contract.Message) (json.RawMessage, error) {
	for {
		if err := s.waitDrivable(ctx, sid); err != nil {
			return nil, err
		}
		if err := s.waitReady(ctx); err != nil {
			return nil, err
		}
		if lv := s.cfg.Leases; lv != nil && lv.Fenced(sid) {
			return nil, contract.NewError(contract.CodeNotLeaseHolder, "lease self-fenced") // while the connection was away
		}
		res, err := s.cfg.Router.Call(ctx, msg)
		if err == nil || !contract.IsCode(err, contract.CodeUnavailable) || ctx.Err() != nil {
			return res, err
		}
		t := s.cfg.Clock.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C():
		}
	}
}

// Canonical implements contract.EventSink. Without sessions of our own nobody reads events: only State goes out.
func (s *Sink) Canonical(ctx context.Context, sid string, epoch int64, evs []contract.CanonicalEventInput) ([]int64, error) {
	if len(evs) == 0 || s.cfg.BackgroundOnly {
		return nil, nil
	}
	prepared := make([]contract.CanonicalEventInput, 0, len(evs))
	prompts := make([]promptRef, 0, len(evs)) // whose copy each event is, with its text; no id for none
	for _, ev := range evs {
		p, copied, err := s.prepare(ctx, sid, ev, prompts)
		if err != nil {
			return nil, err
		}
		prepared, prompts = append(prepared, p), append(prompts, copied)
	}
	s.endTerminal(sid, epoch, evs)
	seqs := make([]int64, 0, len(prepared))
	for start := 0; start < len(prepared); {
		end, size := start, 512
		for end < len(prepared) && end-start < contract.EventsPageMax {
			n := len(prepared[end].Data) + len(prepared[end].EventKey) + 256
			if end > start && size+n > s.cfg.MaxFrameBytes {
				break
			}
			size += n
			end++
		}
		page := prepared[start:end]
		res, err := s.call(ctx, sid, &contract.SessionEventsMsg{SessionID: sid, Epoch: epoch, Events: page})
		if err != nil {
			return seqs, err
		}
		var out contract.SessionEventsResult
		if len(res) > 0 {
			if err := json.Unmarshal(res, &out); err != nil {
				return seqs, contract.NewError(contract.CodeInternal, "session.events result: "+err.Error())
			}
		}
		seqs = append(seqs, out.Seqs...)
		s.copiesSent(sid, prompts[start:end])
		start = end
	}
	return seqs, nil
}

// prepare redacts, fills the prompt id and offloads one event, recomputing contentHash when the
// data changed. It returns the prompt id it filled in; used are those that earlier events got.
func (s *Sink) prepare(ctx context.Context, sid string, ev contract.CanonicalEventInput, used []promptRef) (_ contract.CanonicalEventInput, prompt promptRef, _ error) {
	data := ev.Data
	changed := false
	if d, ok := s.redactData(ev.Type, data); ok {
		data, changed = d, true
	}
	if ev.Type == contract.EventACPUpdate {
		if d, p := s.fillPromptID(sid, data, used); p.id != "" {
			data, prompt, changed = d, p, true
		}
	}
	if d, ok, err := s.offload(ctx, data); err != nil {
		return ev, promptRef{}, err
	} else if ok {
		data, changed = d, true
	}
	if changed {
		ev.Data = data
		ev.ContentHash = contract.SHA256Hex(data)
	}
	return ev, prompt, nil
}

func (s *Sink) fillPromptID(sid string, data json.RawMessage, used []promptRef) (_ json.RawMessage, prompt promptRef) {
	var d contract.AcpUpdateData
	if json.Unmarshal(data, &d) != nil || d.PromptID != nil {
		return nil, promptRef{}
	}
	var u struct {
		SessionUpdate string `json:"sessionUpdate"`
		Content       struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(d.Update, &u) != nil || u.SessionUpdate != "user_message_chunk" {
		return nil, promptRef{}
	}
	id := s.promptOf(sid, u.Content.Text, used)
	if id == "" {
		return nil, promptRef{}
	}
	d.PromptID = &id
	out, err := contract.Marshal(&d)
	if err != nil {
		return nil, promptRef{}
	}
	return out, promptRef{id, u.Content.Text}
}

// State implements contract.EventSink.
func (s *Sink) State(ctx context.Context, msg contract.SessionStateMsg) error {
	m := msg
	_, err := s.call(ctx, msg.SessionID, &m)
	return err
}

// KnownKeys implements contract.EventSink.
func (s *Sink) KnownKeys(ctx context.Context, sid string) (map[string]contract.EventKeyInfo, error) {
	if s.cfg.Keys == nil {
		return nil, contract.NewError(contract.CodeUnavailable, "no router API client")
	}
	return s.cfg.Keys.EventKeys(ctx, sid, "")
}
