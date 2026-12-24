package codex

import (
	"context"
	"sync"
	"time"
)

// runs are the sessions whose Codex this adapter started, and what each of them said last; the zero value is ready.
type runs struct {
	mu   sync.Mutex
	open map[string]*proxy    // by session, until the process has ended
	said map[string]*cutReply // by session, until its next prompt
}

// has reports whether a process that this adapter started has the session open.
func (r *runs) has(sid string) bool { return r.of(sid) != nil }

func (r *runs) of(sid string) *proxy {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open[sid]
}

func (r *runs) started(sid string, p *proxy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open == nil {
		r.open = map[string]*proxy{}
	}
	r.open[sid] = p
}

// left says that p does not have the session: Codex did not open it.
func (r *runs) left(sid string, p *proxy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.open[sid] == p {
		delete(r.open, sid)
	}
}

func (r *runs) ended(p *proxy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for sid, by := range r.open {
		if by == p {
			delete(r.open, sid)
		}
	}
}

// cutReply is what the last reply of a session said last (agents.md §8.7, D-571). Codex writes a message to its file only
// when it is complete, and codex-acp's own answers are in no file. The lock of its runs guards it.
type cutReply struct {
	p     *proxy // the process that the reply runs in
	how   cutEnd
	codex cutMessage // the last message of Codex's
	other cutMessage // a later one without an id of Codex's: an answer of codex-acp's, or the adapter's own
}

type cutMessage struct {
	id   string
	text []byte
}

// cutEnd is how a reply ended.
type cutEnd int

const (
	cutRuns    cutEnd = iota // it did not end yet
	cutWell                  // by itself
	cutStopped               // it was cut
	cutFailed                // with an error
)

// prompted forgets the session's last reply: a new one begins.
func (r *runs) prompted(sid string, p *proxy) *cutReply {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.said == nil {
		r.said = map[string]*cutReply{}
	}
	c := &cutReply{p: p}
	r.said[sid] = c
	return c
}

func (r *runs) heard(c *cutReply, id string, other bool, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := &c.other
	if !other {
		m, c.other = &c.codex, cutMessage{}
	}
	if m.id != id {
		*m = cutMessage{id: id}
	}
	m.text = append(m.text, text...)
}

// over drops what is not needed after the reply: Codex writes the messages of one that ended well itself, and of one that
// failed codex-acp's words about the error are no answer.
func (r *runs) over(c *cutReply, how cutEnd) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch c.how = how; how {
	case cutWell:
		c.codex = cutMessage{}
	case cutFailed:
		c.other = cutMessage{}
	}
}

// CutReply is the last message of the session's last reply that its file does not hold (contract.CutReplier).
func (a *Adapter) CutReply(sessionID string) (messageID, text string, ok bool) {
	a.runs.mu.Lock()
	c := a.runs.said[sessionID]
	if c == nil {
		a.runs.mu.Unlock()
		return "", "", false
	}
	m, ended := c.other, c.how != cutRuns
	codex := m.id == ""
	if codex {
		m = c.codex
	}
	messageID, text = m.id, string(m.text)
	a.runs.mu.Unlock()
	if text == "" {
		return "", "", false
	}
	if codex {
		if ended {
			a.cutWritten(sessionID, c.p)
		}
		if a.disk.holds(sessionID, messageID) {
			return "", "", false
		}
	}
	return messageID, text, true
}

// cutWritten returns when the file holds the end of the session's last turn, or its Codex has ended, at the latest after
// agentExitWaitMs. Until then the line of a message can still come, and with its text kept too it would be there twice.
func (a *Adapter) cutWritten(sessionID string, p *proxy) {
	ctx, cancel := context.WithTimeout(context.Background(), a.exitWait)
	defer cancel()
	for {
		if a.disk.ended(sessionID) {
			return
		}
		select {
		case <-p.done:
			return
		case <-ctx.Done():
			return
		case <-time.After(25 * time.Millisecond):
		}
	}
}
