package sync

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The settings files of a project hold what its owner allows an agent there (contract.RuleFiles), and they are protected:
// a machine's change to one waits for `lunafold review` on the laptops, and a laptop's own edits wait behind it (state.md
// §10.4). A rule that he takes back on a laptop must not wait: until then the machine goes on allowing it.

// takenBack begins the message of a laptop's commit that takes a rule back over a machine's version that waits for review;
// then comes the version that the laptop had. That machine puts what it had added itself since then into the laptop's
// version, and this waits for review again. After a reject, which has no message, it does not. The web app shows the text
// in the file's history.
const takenBack = "permission removed, was version "

// takeBack sends this laptop's copy of a rules file over the machine's version that waits for review, when the copy lacks
// a rule that the version before had. A copy that only adds something waits, as every change to a protected file.
func (e *engine) takeBack(ctx context.Context, out *scanOut) error {
	for _, r := range e.reviewList() {
		p := r.Path
		rec, it := e.recs[p], out.items[p]
		if r.Kind != reviewProtected || !e.rulesFile(p) || !rec.observed() || !rec.remote() || !out.covers(p) || out.excludedAt(p) || underAny(p, out.torn) {
			continue
		}
		seen := lookedAt{version: rec.Version}
		var now []byte
		if it != nil {
			if it.unstable || it.digest == nil || it.st.Kind != kindFile || it.digest.ContentID == rec.ContentID {
				continue // as it was, or not to be read now
			}
			own, _, err := e.ownVersion(p)
			if err == nil && own {
				now, err = e.fs.readFile(it.name, 4*maxRuleBytes)
			}
			if e.fs.unread(err) {
				e.retryLater(p)
			}
			if err != nil || !own {
				continue // it stays on this laptop (a secret in it)
			}
			seen.contentID = it.digest.ContentID
		} else if st, err := e.lstatPath(parentOf(parentOf(p))); err != nil || st.Kind != kindDir || e.away(p, rec.Local) {
			continue // the project itself is gone or has moved, or its drive is away: that is no word about a rule
		}
		if e.onlyAdds[p] == seen {
			continue
		}
		if !e.welcomed() {
			e.welcomeScan = true
			return errNoWelcome
		}
		before, err := e.versionText(ctx, p, rec.Version)
		if err != nil {
			return err
		}
		if before != nil && !e.s.deps.Rules.TakesBack(before, now) {
			e.onlyAdds[p] = seen
			continue
		}
		err = e.rejectReview(ctx, p, takenBack+strconv.FormatInt(rec.Version, 10))
		if contract.IsCode(err, contract.CodeConflict) { // the machine wrote it once more: over that version then
			e.pullForced = true
			e.retryLater(p)
		} else if err != nil {
			return err
		}
	}
	return nil
}

// lookedAt is a laptop's copy of a rules file that takes nothing back: its content id, and the version it was compared with.
type lookedAt struct {
	version   int64
	contentID string
}

// rulesFile: the file at p holds rules that this device's agent knows.
func (e *engine) rulesFile(p string) bool { return e.s.deps.Rules != nil && e.s.deps.Rules.HasRules(p) }

// holdRules leaves this laptop's change c of a rules file where it is when a machine's version came before it, without a
// conflict copy: the pull brings that version for a review, and the next scan sends c over it when it takes a rule back.
func (e *engine) holdRules(ctx context.Context, c change, current *contract.Entry) bool {
	if !e.rulesFile(c.path) || !e.reviewable(ctx, c.path, current.DeviceID, current) {
		return false
	}
	e.pullForced = true
	if e.signs() {
		e.askFor(c.path) // the hub may have left it out of the feed
	}
	e.retryLater(c.path)
	return true
}

// ownRules is what a machine has in a rules file that a laptop's version replaces, and base the version that the laptop
// took a rule back from: what the machine has and base has not is the machine's own.
type ownRules struct{ own, base []byte }

// ownRulesFor is what this machine puts back after the laptop's version it: nil unless that took a rule back over the
// machine's version that this machine has. Only a laptop's version over a machine's asks for the history.
//
// With a Book nothing comes back: what rule was taken back stands in a message and a text that the hub names (state.md §18.14). What this
// machine had goes into kept/files (keepRules), and the agent asks once more.
func (e *engine) ownRulesFor(ctx context.Context, it applyItem, name string, cur localStat) *ownRules {
	if e.signs() {
		return nil
	}
	rec, self := e.recs[it.path], e.deviceID()
	byMachine := func(id string) bool { return id == self || e.s.devices.machine(ctx, id, self) }
	if e.laptop() || !e.rulesFile(it.path) || it.entry.Kind != contract.EntryFile || cur.Kind != kindFile || !rec.remote() ||
		byMachine(it.writer) || !byMachine(rec.Writer) || rec.Writer != self && unchanged(cur, rec.Local) {
		return nil
	}
	base, err := e.takenBackFrom(ctx, it, rec.Version, byMachine)
	var own []byte
	if err == nil && base != nil {
		own, err = e.fs.readFile(name, 4*maxRuleBytes)
	}
	if err != nil { // the rule goes all the same, and the agent asks once more for what was allowed here
		e.log.Warn("this machine's own rules are not put back", "path", it.path, "err", err)
		return nil
	}
	if base == nil {
		return nil
	}
	return &ownRules{own: own, base: base}
}

// keepRules reports whether this server's own text of a rules file at p goes into kept/files before the change by takes its place.
func (e *engine) keepRules(p string, by contract.Machine) bool {
	r := e.recs[p]
	return !e.laptop() && by.Kind == contract.KindComputer && e.rulesFile(p) && r.remote() && r.OfServer
}

// takenBackFrom is the text of the version that a laptop had when it took a rule back over version had of it.path. The
// first version since then that no machine wrote says so (takenBack); nil: it does not, or that text is gone.
func (e *engine) takenBackFrom(ctx context.Context, it applyItem, had int64, byMachine func(id string) bool) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	page, err := e.s.deps.Storage.History(cctx, e.ns, contract.HistoryOptions{Path: it.path, BeforeSeq: it.seq + 1})
	if err != nil {
		return nil, err
	}
	var message *string
	for _, v := range page.Versions { // newest first
		if v.Seq > had && !byMachine(v.DeviceID) {
			message = v.Message
		}
	}
	if message == nil {
		return nil, nil
	}
	version, _ := strings.CutPrefix(*message, takenBack)
	seq, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return nil, nil // another message
	}
	return e.versionText(ctx, it.path, seq)
}

// putRulesBack writes what this machine had added itself into the laptop's version that j wrote, as a change made here: the
// next scan sends it, and the laptops hold it for review.
func (e *engine) putRulesBack(j *dlJob) {
	merged, err := e.fs.readFile(j.name, 4*maxRuleBytes)
	if err == nil {
		merged, err = e.s.deps.Rules.PutBack(merged, j.rules.own, j.rules.base)
	}
	if err == nil && merged != nil {
		_, err = e.fs.writeFile(j.name, j.st.exec(), 0, func(w ioWriter) error {
			_, err := w.Write(merged)
			return err
		}, func(cur localStat) error {
			if !unchanged(cur, j.st) {
				return errLocalChanged
			}
			return nil
		})
		e.markDirty(j.it.path)
	}
	if err != nil {
		e.log.Warn("this machine's own rules were not put back", "path", j.it.path, "err", err)
	}
}

// versionText is version seq of the file at p; nil when it is no file, too big, or not kept any more. With a Book it has to be the text that
// this device's own record names: the hub gives no other one.
func (e *engine) versionText(ctx context.Context, p string, seq int64) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	en, err := e.s.deps.Storage.EntryAt(cctx, e.ns, p, seq)
	b := bytes.NewBuffer([]byte{})
	if err == nil {
		if en.Version != seq || en.Kind != contract.EntryFile || en.Size > 4*maxRuleBytes {
			return nil, nil
		}
		if r := e.recs[p]; e.signs() && (r == nil || en.ContentID != r.ContentID || !wholeEntry(en)) {
			return nil, nil
		}
		err = e.writeChunks(ctx, b, en.Chunks)
	}
	if err == nil && e.signs() && digestBytes(b.Bytes()).ContentID != en.ContentID {
		return nil, nil
	}
	if contract.IsCode(err, contract.CodeNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
