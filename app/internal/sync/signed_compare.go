package sync

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	bolt "go.etcd.io/bbolt"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The question to another machine (state.md §18.10): a computer cannot know whether the hub shows it an old state, so it asks
// a machine that knows. The question goes through the hub, and only the answer is signed.

const keyCompare = "compare"

// textSigner is what of a machine's Book signs a text.
type textSigner interface {
	Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error)
}

// compareRead is how many stamps are read from the database at once.
const compareRead = 1000

// compareLines are the paths behind after that this machine has a stamp of, in byte order, at most stateCompareMax and half of
// a message. here says that a file, link or folder is at the path, stays that it is in a folder that stays on this machine only.
func (s *stampBook) compareLines(after string, here, stays func(p string) bool) (contract.CompareResult, error) {
	out := contract.CompareResult{Lines: []contract.CompareLine{}}
	bytes := 0
	for {
		var some []contract.CompareLine
		err := s.view(bucketKnown, func(b *bolt.Bucket) error {
			c := b.Cursor()
			p, v := c.Seek([]byte(after))
			if string(p) == after && p != nil {
				p, v = c.Next()
			}
			for ; p != nil && len(some) < compareRead; p, v = c.Next() {
				k := parseKnown(v)
				some = append(some, contract.CompareLine{Path: string(p), Stamp: k.Stamp, Gone: k.Gone})
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		for _, l := range some { // outside of the database: these two look at the disk
			after = l.Path
			if l.Stamp == 0 || stays(l.Path) || !l.Gone && !here(l.Path) {
				continue
			}
			text, err := l.MarshalJSON()
			if err != nil {
				return out, err
			}
			// The answer is a text inside of a text, where a quotation mark takes a byte more.
			inside, err := json.Marshal(string(text))
			if err != nil {
				return out, err
			}
			if bytes += len(inside); len(out.Lines) == contract.StateCompareMax || bytes > contract.WsMessageMaxBytes/2 {
				out.More = true
				return out, nil
			}
			out.Lines = append(out.Lines, l)
		}
		if len(some) < compareRead {
			return out, nil
		}
	}
}

// compareAnswer is the signed answer to another computer.
func (s *stampBook) compareAnswer(book textSigner, q contract.CompareRequest, now int64, here, stays func(p string) bool) (contract.Signed, error) {
	if q.SpaceID != s.space || q.Ask == "" {
		return contract.Signed{}, contract.NewError(contract.CodeInvalidRequest, "not a question about this folder")
	}
	res, err := s.compareLines(q.After, here, stays)
	if err != nil {
		return contract.Signed{}, err
	}
	text, err := json.Marshal(contract.CompareAnswer{Ask: q.Ask, Of: contract.OfCompare, SpaceID: q.SpaceID, After: q.After, At: now, Result: res})
	if err != nil {
		return contract.Signed{}, err
	}
	return book.Sign(contract.PurposeAnswer, string(text))
}

// errNoAnswer: what came is no answer to the question of this computer.
var errNoAnswer = errors.New("the other machine gave no answer to this question")

// compareWork is what the question to another machine came to.
type compareWork struct {
	// Due: a computer has to be asked. After a first copy, and after the hub's feed was too short.
	Due bool `json:"due,omitempty"`
	// Behind are the paths where a machine, by its name, knows a newer stamp than this computer: at most stateCompareMax of each.
	Behind map[string]map[string]int64 `json:"behind,omitempty"`
}

// compareNext notes that another computer is to be asked.
func (s *stampBook) compareNext() error {
	var w compareWork
	if _, err := s.getWork(keyCompare, &w); err != nil {
		return err
	}
	w.Due = true
	return s.setWork(keyCompare, w)
}

// compareDue reports whether one is to be asked.
func (s *stampBook) compareDue() (bool, error) {
	var w compareWork
	_, err := s.getWork(keyCompare, &w)
	return w.Due, err
}

// compareWith asks machine for all its stamps, page by page, and gives the paths where it knows a newer one than this computer.
// It takes only answers that this machine signed to these very questions, and changes nothing. ask is the hub's route.
func (s *stampBook) compareWith(ctx context.Context, book checker, machine string, stays func(p string) bool,
	ask func(ctx context.Context, q contract.CompareRequest) (contract.Signed, error)) (map[string]int64, error) {
	behind, after := map[string]int64{}, ""
	for {
		random := make([]byte, 16)
		if _, err := rand.Read(random); err != nil {
			return nil, err
		}
		q := contract.CompareRequest{SpaceID: s.space, Ask: base64.RawURLEncoding.EncodeToString(random), After: after}
		signed, err := ask(ctx, q)
		if err != nil {
			return nil, err
		}
		by, err := book.Check(contract.PurposeAnswer, signed)
		if err != nil {
			return nil, err
		}
		var a contract.CompareAnswer
		if by.ID != machine || json.Unmarshal([]byte(signed.Text), &a) != nil || a.Ask != q.Ask || a.Of != contract.OfCompare ||
			a.SpaceID != q.SpaceID || a.After != q.After || a.Result.More && len(a.Result.Lines) == 0 {
			return nil, errNoAnswer
		}
		for _, l := range a.Result.Lines {
			if l.Path <= after { // it would never end
				return nil, errNoAnswer
			}
			after = l.Path
			if stays(l.Path) { // this computer takes nothing there
				continue
			}
			k, err := s.at(l.Path)
			if err != nil {
				return nil, err
			}
			if l.Stamp > k.Stamp && len(behind) < contract.StateCompareMax {
				behind[l.Path] = l.Stamp
			}
		}
		if !a.Result.More {
			return behind, nil
		}
	}
}

// compared writes down what the question to machine, by its name, came to: what was still behind after one more pull. Only the
// answer of a computer ends the wait for one. A server's adds to what is behind.
func (s *stampBook) compared(machine string, computer bool, behind map[string]int64) error {
	var w compareWork
	if _, err := s.getWork(keyCompare, &w); err != nil {
		return err
	}
	w.Due = w.Due && !computer
	if w.Behind == nil {
		w.Behind = map[string]map[string]int64{}
	}
	if delete(w.Behind, machine); len(behind) > 0 {
		w.Behind[machine] = behind
	}
	return s.setWork(keyCompare, w)
}

// comparedLines are what the person reads of it: that no computer could be asked yet, and what is still behind each machine.
func (s *stampBook) comparedLines() (lines []signedCount, err error) {
	var w compareWork
	if _, err := s.getWork(keyCompare, &w); err != nil {
		return nil, err
	}
	if w.Due {
		lines = append(lines, signedCount{Reason: reasonNotCompared})
	}
	for _, m := range slices.Sorted(maps.Keys(w.Behind)) {
		c := signedCount{Reason: reasonBehind, Machine: m}
		for _, p := range slices.Sorted(maps.Keys(w.Behind[m])) {
			k, err := s.at(p)
			if err != nil {
				return nil, err
			}
			if k.Stamp >= w.Behind[m][p] {
				continue // it came meanwhile
			}
			if c.Count++; len(c.Paths) < reportPaths {
				c.Paths = append(c.Paths, p)
			}
		}
		if c.Count > 0 {
			lines = append(lines, c)
		}
	}
	return lines, nil
}
