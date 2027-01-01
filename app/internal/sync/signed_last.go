package sync

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A hub whose storage went back can be past the number that a device knows before that device is there again, and what was written in
// between has numbers that it has passed. So a device keeps what the last feed record that it used was, in the save of the position, and
// looks at that record once more in the first pull after a start and after each new connection (state.md §18.3).

// lastRecord is such a record: its number, and a short hash of its time, its paths and their signatures. The zero value: not known.
type lastRecord struct {
	Seq int64  `json:"seq"`
	Sum string `json:"sum"`
}

func recordOf(r contract.ChangeRecord) lastRecord {
	lines := []string{strconv.FormatInt(r.CommittedAt, 10)}
	for _, it := range r.Items {
		s := it.Signed
		if it.Entry != nil {
			s = it.Entry.Signed
		}
		sig := ""
		if s != nil {
			sig = s.Sig
		}
		lines = append(lines, it.Path+"\x00"+sig)
	}
	slices.Sort(lines[1:])
	h := sha256.Sum256([]byte(strings.Join(lines, "\x00\x00")))
	return lastRecord{r.Seq, base64.RawURLEncoding.EncodeToString(h[:sumLen])}
}

// lastNumber is the highest number of the hub that this device passed or got for a change of its own.
func (e *engine) lastNumber() int64 { return max(e.feedPos, e.meta.Last.Seq, e.meta.LastCommit) }

// noteOwnRecord is recordOf for a commit of this device that the hub stored now, as it stops before it reads that one in the feed. The one
// from before a new connection stays until a pull looked at it. was is lastNumber from before it was sent: a hub gives no number twice, so its
// storage went back when this one is not higher. It can go back once more before the next pull and show what this device knows, so nothing
// else might say it any more.
func (e *engine) noteOwnRecord(changes []contract.Change, res contract.CommitResult, was int64) {
	if res.Seq <= was {
		e.hubWentBack(max(res.Seq-1, 0))
	}
	e.meta.LastCommit, e.metaDirty = max(e.meta.LastCommit, res.Seq), true
	if res.Seq <= e.meta.Last.Seq || e.meta.Last.Seq > 0 && e.newWelcome() {
		return
	}
	r := contract.ChangeRecord{Seq: res.Seq, CommittedAt: res.CommittedAt}
	for _, c := range changes {
		r.Items = append(r.Items, contract.ChangeItem{Path: c.Path, Signed: c.Signed})
	}
	e.meta.Last, e.metaDirty = recordOf(r), true
}

// in looks for it in a page of the feed that begins before it. reached: the page goes as far as its number.
func (l lastRecord) in(page contract.ChangesPage) (same, reached bool) {
	for _, r := range page.Changes {
		if r.Seq >= l.Seq {
			return recordOf(r) == l, true
		}
	}
	return false, !page.HasMore || page.NextSince >= l.Seq
}

// recordAt asks for the record with the number seq, after a listing. When the feed has it no more it is not known, and nothing is looked at
// until a next change came.
func (e *engine) recordAt(ctx context.Context, seq int64) (lastRecord, error) {
	if seq <= 0 {
		return lastRecord{}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	page, err := e.s.deps.Storage.Changes(cctx, e.ns, seq-1, contract.ChangesOptions{Limit: 1, Within: e.within()})
	if contract.IsCode(err, contract.CodeFeedExpired) || err == nil && (len(page.Changes) == 0 || page.Changes[0].Seq != seq) {
		return lastRecord{}, nil
	} else if err != nil {
		return lastRecord{}, err // the listing comes again: without that record nobody would see that the hub went back
	}
	return recordOf(page.Changes[0]), nil
}

// newWelcome reports whether the hub was connected anew since that record was looked at.
func (e *engine) newWelcome() bool { return e.signs() && e.s.id.welcomeAt() != e.checkedAt.Load() }
