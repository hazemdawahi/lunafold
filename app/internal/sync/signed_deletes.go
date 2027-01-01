package sync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Many deletes at once wait on the machine that made them, unsigned, until the person says yes to exactly these (state.md §18.7).
// They are kept with the stamps, over restarts, and no clock ends them.

// heldDelete is one path that was deleted here and that nobody else has heard of.
type heldDelete struct {
	// K is that of the path when it was deleted: what the person says yes to.
	K   int64 `json:"k"`
	Dir bool  `json:"d,omitempty"` // a folder: the person reads the number of the files
	// Said: he did. The delete is signed and sent next.
	Said bool `json:"y,omitempty"`
}

// tooMany reports whether n more deletes have to wait: with the recent ones of the last massDeleteWindowMs they are over the
// limit, for a device that has tracked files itself. The hub's settings count only where they are stricter than its own.
func tooMany(n, recent, tracked int64, hub contract.Settings) bool {
	least, percent := int64(contract.MassDeleteMinFiles), int64(contract.MassDeletePercent)
	if hub.MassDeleteMinFiles > 0 {
		least = min(least, hub.MassDeleteMinFiles)
	}
	if hub.MassDeletePercent > 0 {
		percent = min(percent, hub.MassDeletePercent)
	}
	return n > 0 && n+recent > max(least, (percent*tracked+99)/100)
}

// deletes are the held ones. The caller has the lock.
func (s *stampBook) deletes() (map[string]*heldDelete, error) {
	if s.loaded {
		return s.held, nil
	}
	held := map[string]*heldDelete{}
	err := s.view(bucketDeletes, func(b *bolt.Bucket) error {
		return b.ForEach(func(p, v []byte) error {
			d := &heldDelete{}
			if err := json.Unmarshal(v, d); err != nil {
				return fmt.Errorf("the waiting delete of %q: %w", p, err)
			}
			held[string(p)] = d
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	s.held, s.loaded = held, true
	return held, nil
}

// hold writes down that the delete of p, a folder or not, has to wait. It joins those that wait already.
func (s *stampBook) hold(p string, dir bool) error {
	k, err := s.at(p)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	held, err := s.deletes()
	if err == nil && held[p] == nil {
		held[p], s.dirty[p] = &heldDelete{K: k.Stamp, Dir: dir}, true
	}
	return err
}

// letGo ends the wait of p without a delete: the file is here again, or something newer is known there.
func (s *stampBook) letGo(paths ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, err := s.deletes()
	if err != nil {
		return err
	}
	for _, p := range paths {
		if held[p] != nil {
			delete(held, p)
			s.dirty[p] = true
		}
	}
	return nil
}

// waitsOn has a delete that waits for p wait for the version with the stamp k. A yes to the one before says nothing about it.
func (s *stampBook) waitsOn(p string, k int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, err := s.deletes()
	if err == nil && held[p] != nil {
		held[p], s.dirty[p] = &heldDelete{K: k, Dir: held[p].Dir}, true
	}
	return err
}

// holds reports whether the delete of p waits for a yes: nothing about it is signed or sent. An error is a yes to that.
func (s *stampBook) holds(p string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, err := s.deletes()
	return err != nil || held[p] != nil && !held[p].Said, err
}

// holdsBelow reports whether one waits below p: then the folder stays on the other machines too.
func (s *stampBook) holdsBelow(p string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, err := s.deletes()
	if err != nil {
		return true, err
	}
	for q, d := range held {
		if !d.Said && q != p && isUnder(q, p) {
			return true, nil
		}
	}
	return false, nil
}

// waiting are the paths that wait for the yes, sorted.
func (s *stampBook) waiting() ([]string, error) {
	return s.heldPaths(func(d *heldDelete) bool { return !d.Said })
}

func (s *stampBook) heldPaths(which func(d *heldDelete) bool) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	held, err := s.deletes()
	if err != nil {
		return nil, err
	}
	var out []string
	for p, d := range held {
		if which(d) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out, nil
}

// question is what the person says yes to: how many files wait, and the hash that names exactly these paths, their folders among
// them. ok is false when nothing waits.
func (s *stampBook) question() (text contract.HeldDeletesText, ok bool, err error) {
	paths, err := s.waiting()
	if err != nil || len(paths) == 0 {
		return text, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	h := sha256.New()
	text.SpaceID = s.space
	for _, p := range paths {
		fmt.Fprintf(h, "%d %s\n", s.held[p].K, p)
		if !s.held[p].Dir {
			text.Count++
		}
	}
	text.SHA256 = hex.EncodeToString(h.Sum(nil))
	return text, true, nil
}

// checker is what of a machine's Book (trust.md §9) says who signed a text.
type checker interface {
	Me() string
	Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error)
}

// errOtherDeletes: the yes is for other deletes than those that wait now. The person has to be asked again.
var errOtherDeletes = contract.NewError(contract.CodeConflict,
	"more was deleted while you looked, so nothing is deleted on your other machines yet. Type lunafold yes, and look again")

// yes takes the person's yes, signed on this computer for exactly the deletes that wait. ready gives them then.
func (s *stampBook) yes(book checker, yes contract.Signed) error {
	m, err := book.Check(contract.PurposeDeletes, yes)
	if err != nil {
		return err
	}
	if m.ID != book.Me() || m.Kind != contract.KindComputer {
		return contract.NewError(contract.CodeForbidden, "only a yes on this computer counts for its deletes")
	}
	now, ok, err := s.question()
	if err != nil {
		return err
	}
	var text contract.HeldDeletesText
	if json.Unmarshal([]byte(yes.Text), &text) != nil || !ok || text != now {
		return errOtherDeletes
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for p, d := range s.held {
		if !d.Said {
			s.held[p], s.dirty[p] = &heldDelete{K: d.K, Dir: d.Dir, Said: true}, true
		}
	}
	return nil
}

// ready are the deletes to sign and send now, sorted. gone looks at the disk: a path that is there again, or whose K is another
// one than the person said yes to, is not among them and waits no more. The others stay until take hears that the hub has them.
func (s *stampBook) ready(gone func(p string) bool) ([]string, error) {
	paths, err := s.heldPaths(func(d *heldDelete) bool { return d.Said })
	if err != nil {
		return nil, err
	}
	out := paths[:0]
	for _, p := range paths {
		k, err := s.at(p)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		same := s.held[p].K == k.Stamp
		s.mu.Unlock()
		if same && gone(p) {
			out = append(out, p)
		} else if err := s.letGo(p); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// bringBack ends the wait of every delete that is not sent yet, and returns the paths: their files come again from the hub. The
// next save has to hold both, that they do not wait and that they are to be fetched.
func (s *stampBook) bringBack() ([]string, error) {
	paths, err := s.heldPaths(func(*heldDelete) bool { return true })
	if err != nil {
		return nil, err
	}
	return paths, s.letGo(paths...)
}

// deletesLine is the line of what waits for the yes; ok is false with nothing.
func (s *stampBook) deletesLine(server bool, machine string) (c signedCount, ok bool, err error) {
	text, ok, err := s.question()
	if err != nil || !ok {
		return c, false, err
	}
	paths, err := s.heldPaths(func(d *heldDelete) bool { return !d.Said && !d.Dir })
	return signedCount{Reason: reasonDeletes, Count: text.Count, Paths: paths[:min(len(paths), reportPaths)], Server: server,
		Machine: machine, Place: commonFolder(paths)}, true, err
}

// commonFolder is the deepest folder that has all the paths in it, "" for the whole space.
func commonFolder(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	at := parentOf(paths[0])
	for _, p := range paths[1:] {
		for at != "" && !strings.HasPrefix(p, at+"/") {
			at = parentOf(at)
		}
	}
	return at
}
