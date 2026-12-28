package agentstate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"sort"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The one gate in front of every write of a conversation (state.md §13.4, D-600). The lease says who may write, not whose
// copy is the newer one: a terminal that stayed open while another machine went on has an old copy.

// gate is what mayGoUp says of this device's copy of a conversation.
type gate struct {
	ok     bool                    // the copy may be sent, over base
	base   contract.Base           // the version that was looked at
	stored *contract.TranscriptRef // that version; nil: nothing is stored
	spoken bool                    // the copy is put aside and has words that the stored conversation lacks
}

// mayGoUp decides whether this device's copy of sid, its mirror, may be sent: nothing is stored, the stored text is the
// beginning of the copy, or nobody else wrote since the copy was the stored one. Then the agent here rewrote it, which
// counts only with rewritten. A copy that is only a beginning of the stored text is one whose end the disk lost, unless
// this process saw all of it here. While sessions are typed, only words count (D-1096): what the stored text has more, but
// nobody said, does not stop a copy with words of its own. A copy that lost words and went on is one of two sessions then.
func (s *Sync) mayGoUp(ctx context.Context, sid string, rewritten bool) (gate, error) {
	r := s.session(sid)
	t := &r.Transcript
	e, has := s.remote[transcriptLP(sid)]
	if !has {
		return gate{ok: true, base: *contract.BaseAbsent()}, nil
	}
	g := gate{base: *contract.BaseVersion(e.Version),
		stored: &contract.TranscriptRef{Version: e.Version, Size: e.Size, ContentID: e.ContentID}}
	mine := t.RemoteVersion == e.Version || s.id != "" && e.DeviceID == s.id && e.Version > s.st.Since // else its record got lost
	seen := e.ContentID == r.whole || mine && e.Version > s.asOf                                       // since this process runs
	astray := s.astray(sid)
	switch {
	case e.ContentID == contract.ContentID(t.Chunks),
		seen && rewritten && !astray && t.LogicalSize > 0: // an empty file is no conversation, whatever it was before
		g.ok = true
	default:
		l, err := s.compare(ctx, sid, e)
		if err != nil {
			return gate{}, err
		}
		g.ok, g.spoken = l.grew || mine && rewritten && l.own && !l.lacks || s.typed() && l.goesUp(), l.spoken
		if g.ok && !l.grew {
			if err := s.keepReplaced(ctx, sid, e); err != nil {
				return gate{}, err
			}
		}
	}
	if g.ok {
		s.goesOnFrom(sid, e.Version, e.ContentID) // the copy grew out of it
	}
	if astray && !g.spoken {
		if open, _ := s.openLocally(sid); !open {
			s.backOnTrack(sid) // nobody said anything in that window
		}
	}
	return g, nil
}

// likeness is how this device's copy of a conversation stands to the stored one.
type likeness struct {
	grew   bool // the stored text is the beginning of the copy, or all of it
	own    bool // the copy has lines that the stored one lacks
	spoken bool // somebody said something in them
	// While sessions are typed: at are the numbers of those lines, and lacks says that somebody said something in lines that
	// only the stored conversation has.
	at    []int
	lacks bool
}

// goesUp reports whether the copy, whose session is typed, has something that belongs behind the stored conversation.
func (l likeness) goesUp() bool { return l.own && l.grew || l.spoken && !l.lacks }

// compare reads the stored conversation e and holds the copy against it, once for the same two.
func (s *Sync) compare(ctx context.Context, sid string, e contract.Entry) (likeness, error) {
	return s.compareText(ctx, sid, e, nil)
}

// compareText is compare for a caller that has read e already; nil: it has not. What somebody said in a copy that went astray
// stands behind words that its window never showed, so it is no continuation of them, whatever the texts say.
func (s *Sync) compareText(ctx context.Context, sid string, e contract.Entry, stored []byte) (likeness, error) {
	l, err := s.likenessOf(ctx, sid, e, stored)
	if l.spoken && s.astray(sid) {
		l.grew, l.lacks = false, true
	}
	return l, err
}

// likenessOf is what the two texts say of each other.
func (s *Sync) likenessOf(ctx context.Context, sid string, e contract.Entry, stored []byte) (likeness, error) {
	r := s.session(sid)
	t := &r.Transcript
	cid := contract.ContentID(t.Chunks)
	switch pair := cid + " " + e.ContentID; {
	case cid == e.ContentID:
		return likeness{grew: true}, nil
	case r.compared == pair:
		return r.likeness, nil
	}
	mine, err := os.ReadFile(s.mirrorPath(sid))
	if err != nil {
		return likeness{}, contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	if stored == nil {
		if stored, err = s.downloadReusing(ctx, e, s.mirrorPath(sid), t.Chunks); err != nil {
			return likeness{}, err
		}
	}
	if sent := keepSent(mine, stored); !bytes.Equal(sent, mine) {
		if err := s.setMirror(sid, sent); err != nil {
			return likeness{}, contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
		}
		mine, cid = sent, contract.ContentID(t.Chunks)
	}
	if !bytes.HasPrefix(mine, stored) {
		// Another version of Lunafold can have written its tokens in another way: as this one writes them.
		if stored, err = s.tok.DetokenizeFile(e.Path, stored); err == nil {
			stored, err = s.tok.TokenizeFile(e.Path, stored)
		}
		if err != nil {
			return likeness{}, err
		}
		stored = keepSent(stored, mine) // but for a value that is not here: its placeholder counts as text now
	}
	l := likeness{grew: bytes.HasPrefix(mine, stored)}
	own, at := ownLinesAt(mine, stored)
	if s.typed() {
		if n := takenBack(t, mine, at); n > 0 {
			at = at[n:]
			own, l.grew = linesAt(mine, at), false
		}
	}
	if l.own = len(own) > 0; l.own {
		if l.spoken, err = s.spoken(own); err != nil {
			return likeness{}, err
		}
	}
	if s.typed() {
		l.at = at
		if theirs := ownLines(stored, mine); len(theirs) > 0 {
			if l.lacks, err = s.spoken(theirs); err != nil {
				return likeness{}, err
			}
		}
	}
	r.compared, r.likeness = cid+" "+e.ContentID, l
	return l, nil
}

// takenBack is how many of the lines at of mine, the mirror, stood in the stored version that the copy goes on from. The stored
// conversation has them no more: its agent took them back, as after a broken stream or when somebody rewinds, and nobody here
// said them (D-1108).
func takenBack(t *transcriptRec, mine []byte, at []int) int {
	size := t.RemoteSize
	if len(at) == 0 || size > int64(len(mine)) {
		return 0
	}
	n := sort.SearchInts(at, bytes.Count(mine[:size], []byte("\n")))
	if n > 0 && contract.ContentID(memContent(mine[:size]).chunks) != t.RemoteCID {
		return 0 // that version is not the beginning of this copy
	}
	return n
}

// keepReplaced keeps the stored conversation e that a rewritten copy is about to replace, when the copy lacks words of it:
// the disk can have lost its end, and the agent went on without that.
func (s *Sync) keepReplaced(ctx context.Context, sid string, e contract.Entry) error {
	mine, err := os.ReadFile(s.mirrorPath(sid))
	if err != nil {
		return contract.Errorf(contract.CodeInternal, "transcript mirror: %v", err)
	}
	stored, err := s.downloadReusing(ctx, e, s.mirrorPath(sid), s.session(sid).Transcript.Chunks)
	if err != nil {
		return err
	}
	if spoken, err := s.spoken(ownLines(stored, mine)); err != nil || !spoken {
		return err
	}
	return s.branch(ctx, sid, map[string]*content{e.Path: memContent(stored)})
}

// ownLines are the lines of mine that stored lacks.
func ownLines(mine, stored []byte) []byte {
	own, _ := ownLinesAt(mine, stored)
	return own
}

// ownLinesAt is ownLines with the numbers of these lines in mine, from 0.
func ownLinesAt(mine, stored []byte) (own []byte, at []int) {
	n := 0
	for n < len(mine) && n < len(stored) && mine[n] == stored[n] {
		n++
	}
	n = bytes.LastIndexByte(mine[:n], '\n') + 1
	theirs := map[string]bool{}
	for line := range bytes.Lines(stored[n:]) {
		theirs[string(line)] = true
	}
	i := bytes.Count(mine[:n], []byte("\n"))
	for line := range bytes.Lines(mine[n:]) {
		if !theirs[string(line)] {
			own, at = append(own, line...), append(at, i)
		}
		i++
	}
	return own, at
}

// linesAt are the lines of text with the numbers at, which ascend.
func linesAt(text []byte, at []int) (out []byte) {
	i := 0
	for line := range bytes.Lines(text) {
		if len(at) == 0 {
			break
		}
		if i == at[0] {
			out, at = append(out, line...), at[1:]
		}
		i++
	}
	return out
}

// spoken reports whether somebody said something in lines: a prompt, text or a thought of the agent, or a tool call. An
// agent writes other lines by itself when it opens or closes.
func (s *Sync) spoken(lines []byte) (bool, error) {
	if a, ok := s.adapter.(SaidChecker); ok {
		return a.Said(lines), nil
	}
	res, err := s.adapter.Tail(bytes.NewReader(lines), int64(len(lines)), contract.TailCheckpoint{})
	if err != nil {
		return false, err
	}
	for _, ev := range res.Events {
		var d struct {
			Update struct {
				Kind string `json:"sessionUpdate"`
			} `json:"update"`
		}
		if ev.Type != contract.EventACPUpdate || json.Unmarshal(ev.Data, &d) != nil {
			continue
		}
		switch d.Update.Kind {
		case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update":
			return true, nil
		}
	}
	return false, nil
}

// putAside keeps a copy that may not go up: with words of its own it goes to a conflict branch, once for the same content.
// While sessions are typed, only one that is open here does, and when its reply rests: one that nobody has open becomes a
// session of its own before the stored conversation takes its place (placeTranscript).
func (s *Sync) putAside(ctx context.Context, sid string, g gate) error {
	r := s.session(sid)
	cid := contract.ContentID(r.Transcript.Chunks)
	if s.typed() {
		if open, _ := s.openLocally(sid); !open || !g.spoken || r.Aside == cid {
			return nil
		}
		if ts, err := s.adapter.TurnState(ctx, sid); err != nil || ts != contract.TurnIdle {
			return nil
		}
		if err := s.branchAt(ctx, sid, s.openRoot(sid), map[string]*content{transcriptLP(sid): s.mirrorContent(sid)}); err != nil {
			return err
		}
		r.Aside = cid
		return nil
	}
	if r.Branched == cid {
		return nil
	}
	if g.spoken {
		if err := s.branch(ctx, sid, map[string]*content{transcriptLP(sid): s.mirrorContent(sid)}); err != nil {
			return err
		}
	}
	r.Branched = cid
	return nil
}

// takeStored puts the stored conversation in the place of a copy that was put aside. While the lease is held here only the
// preparation of the session does.
func (s *Sync) takeStored(ctx context.Context, sid string) error {
	if _, held := s.leases.Held(sid); held {
		return nil
	}
	return s.placeStored(ctx, sid)
}

// placeStored is materializeSession, unless a process has the session open or just wrote to it: then a later pass does it.
func (s *Sync) placeStored(ctx context.Context, sid string) error {
	err := s.materializeSession(ctx, sid)
	if contract.IsCode(err, contract.CodeOpenInTerminal) || contract.IsCode(err, contract.CodeInvalidState) {
		return nil
	}
	return err
}
