package signing

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Hub is where the lists are kept (trust.md §11.1); routerapi.Client has it.
type Hub interface {
	// Lists are those with a number above after, in order, as many as the hub gives at once.
	Lists(ctx context.Context, after int64) (lists []contract.Signed, more bool, err error)
	// PutList gives it one. A *contract.Error with the code conflict: another one was quicker.
	PutList(ctx context.Context, l contract.Signed) error
}

// ErrMoved: somebody changed the list again and again while this computer wanted to.
var ErrMoved = errors.New("the list of machines changed again and again meanwhile: try once more")

// Fresh asks the hub for the lists after the ones here and takes them, and gives it what this computer signed and it has not
// got (trust.md §3.2, §11.3). nil also when there was nothing new. No answer of the hub takes anything away.
func (d *Disk) Fresh(ctx context.Context) error {
	if d.Hub == nil {
		return errors.New("no hub to ask for the list of machines")
	}
	for range contract.TrustRetriesMax {
		again, err := d.meet(ctx)
		if !again || err != nil {
			return err
		}
	}
	return ErrMoved
}

// meet is one round of Fresh; again: another computer's list was at the hub first.
func (d *Disk) meet(ctx context.Context) (again bool, err error) {
	s, err := d.load()
	if err != nil {
		return false, err
	}
	if len(s.chain) == 0 {
		return false, ErrNoList
	}
	// From the newest one that the hub should have on, that one too: it can have another one in its place, or have lost it.
	newest := s.chain[s.kept.unsent()-1]
	lists, err := d.from(ctx, newest.N-1)
	if err == nil && newest.N > 1 && (len(lists) == 0 || hashOf(s.kept.Workspace, lists[0]) != newest.hash) {
		lists, err = d.from(ctx, 0)
	}
	if err != nil {
		return false, err
	}
	err = d.Take(lists)
	d.mu.Lock()
	d.two = errors.Is(err, ErrTwoLists)
	d.mu.Unlock()
	if err != nil {
		return false, err
	}
	if len(lists) > 0 {
		last := lists[len(lists)-1]
		if slices.ContainsFunc(s.chain, func(c chained) bool { return c.N == last.List && c.hash == hashOf(s.kept.Workspace, last) }) {
			if err := d.resend(last.List); err != nil {
				return false, err
			}
		}
	}
	if s, err = d.load(); err != nil {
		return false, err
	}
	for _, l := range s.kept.Lists[s.kept.unsent():] {
		if err := d.Hub.PutList(ctx, l); contract.IsCode(err, contract.CodeConflict) {
			return true, nil
		} else if contract.IsCode(err, contract.CodeTooLarge) || contract.IsCode(err, contract.CodeInvalidRequest) || contract.IsCode(err, contract.CodeInvalidState) {
			return false, errors.Join(err, d.undo(l.List)) // the hub never takes it
		} else if err != nil {
			return false, err
		}
		if err := d.Take([]contract.Signed{l}); err != nil { // it is here: this notes that the hub has it
			return false, err
		}
	}
	return false, nil
}

// from are all lists of the hub above n.
func (d *Disk) from(ctx context.Context, n int64) (all []contract.Signed, err error) {
	for {
		lists, more, err := d.Hub.Lists(ctx, n)
		if err != nil {
			return nil, err
		}
		all = append(all, lists...)
		if !more || len(lists) == 0 || lists[len(lists)-1].List <= n {
			return all, nil
		}
		n = lists[len(lists)-1].List
	}
}

func hashOf(workspace string, l contract.Signed) string {
	_, hash, _ := ReadList(workspace, l)
	return hash
}

// Unsent says whether the hub has not got a list that was made here: it counts on this computer alone until then.
func (d *Disk) Unsent() bool {
	s, err := d.load()
	return err == nil && s.kept.unsent() < len(s.kept.Lists)
}

// Change makes the next list with one change and sends it (trust.md §11.2). sign gets the text and gives the owner's yes.
// When the list moved on meanwhile it begins again with the new one, so sign is asked again. Without an answer of the hub
// the list counts here, and Unsent says so. One that the hub never takes goes again, and its error says why.
func (d *Disk) Change(ctx context.Context, change func(*contract.MachineList) error, sign func(ctx context.Context, text string) (contract.Signed, error)) error {
	_ = d.Fresh(ctx) // without an answer it goes on with the list here
	for range contract.TrustRetriesMax {
		var no error
		text, err := d.Next(func(l *contract.MachineList) { no = change(l) })
		if err := errors.Join(no, err); err != nil {
			return err
		}
		s, err := sign(ctx, text)
		if err != nil {
			return err
		}
		if s.Text != text {
			return errors.New("another list was signed than the one that was asked about")
		}
		_ = d.Fresh(ctx)
		if err := d.Add(s); errors.Is(err, ErrNotNext) {
			continue
		} else if err != nil {
			return err
		}
		err = d.Fresh(ctx)
		if d.holds(s) {
			return nil
		}
		// It went nowhere, and the person hears it now: he is asked again, or the error says why.
		d.SawUndone([]Undone{{Hash: hashOf(d.Workspace(), s)}})
		if err != nil {
			return err
		}
	}
	return ErrMoved
}

// holds says whether a list is one of those here.
func (d *Disk) holds(l contract.Signed) bool {
	s, err := d.load()
	if err != nil {
		return false
	}
	for _, o := range s.kept.Lists {
		if o.List == l.List && o.Text == l.Text {
			return true
		}
	}
	return false
}

// TokenAPI is POST /v1/trust/token.
type TokenAPI interface {
	TrustToken(ctx context.Context, req contract.Signed) (string, error)
}

// Renew gets this machine a new token and keeps it: for a program that has none or whose token the hub refuses, and for setup's
// first look (trust.md §10.2).
func Renew(ctx context.Context, api TokenAPI, b Book, host string, at int64, save func(ctx context.Context, token string) error) error {
	token, err := Token(ctx, api, b, host, at)
	if err != nil {
		return err
	}
	return save(ctx, token)
}

// Token gets this machine a device token for the hub at host: its day key stands in the newest list (trust.md §10.2). When
// the hub says that the time is another one, it is asked once more with the hub's: a wrong clock keeps no machine out.
func Token(ctx context.Context, api TokenAPI, b Book, host string, at int64) (string, error) {
	ask := func(at int64) (string, error) {
		text, err := json.Marshal(struct {
			Host  string `json:"host"`
			At    int64  `json:"at"`
			Nonce string `json:"nonce"`
		}{host, at, nonce()})
		if err != nil {
			return "", err
		}
		req, err := b.Sign(contract.PurposeToken, string(text))
		if err != nil {
			return "", err
		}
		return api.TrustToken(ctx, req)
	}
	token, err := ask(at)
	var e *contract.Error
	if errors.As(err, &e) && e.Details["reason"] == "clock" {
		if now, ok := e.Details["now"].(float64); ok {
			return ask(int64(now))
		}
	}
	return token, err
}
