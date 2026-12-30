package signing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// How two computers find out that they talk to each other, and not to somebody in between (trust.md §4.2). The new one is
// bound to its keys by a hash before it sees the other one's random number, and shows its own number only after that.

// JoinSide is what the new computer sends of itself.
type JoinSide struct{ Day, Seal, Name string }

func joinHash(purpose contract.SignedPurpose, workspace, request string, parts ...string) ([sha256.Size]byte, error) {
	raw, err := contract.SignedBytes(purpose, workspace, contract.SignedHead{Format: contract.SignedFormat, By: request}, parts...)
	return sha256.Sum256(raw), err
}

// JoinNonce is 32 random bytes.
func JoinNonce() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // it never fails
	return b64.EncodeToString(b)
}

// JoinCommit is the hash that binds the new computer to its keys, its name and its nonce.
func JoinCommit(workspace, request string, n JoinSide, nonce string) (string, error) {
	h, err := joinHash(contract.PurposeJoinCommit, workspace, request, n.Day, n.Seal, n.Name, nonce)
	return fmt.Sprintf("%x", h), err
}

// JoinNumber is what both screens show: "739 815". listHash is the hash of the list that the other computer sent.
func JoinNumber(workspace, request string, n JoinSide, listHash, nonceNew, nonceOn string) (string, error) {
	h, err := joinHash(contract.PurposeJoinNumber, workspace, request, n.Day, n.Seal, n.Name, listHash, nonceNew, nonceOn)
	if err != nil {
		return "", err
	}
	mod := uint64(1)
	for range contract.TrustNumberDigits {
		mod *= 10
	}
	s := fmt.Sprintf("%0*d", contract.TrustNumberDigits, binary.BigEndian.Uint64(h[:8])%mod)
	return s[:len(s)/2] + " " + s[len(s)/2:], nil
}

// CheckReady checks the last word of the new computer with the day key that the number was made of.
func CheckReady(workspace, request, day string, s contract.Signed) error {
	if err := known(s.SignedHead); err != nil {
		return err
	}
	if s.By != request || s.List != 0 || s.With != contract.WithDay {
		return ErrSignature
	}
	raw, err := contract.SignedBytes(contract.PurposeJoinReady, workspace, s.SignedHead, s.Text)
	if err != nil {
		return ErrSignature
	}
	return verify(day, raw, s.Sig)
}

// Newest is the newest list as it was signed, for a computer that lets another one in.
func (d *Disk) Newest() (contract.Signed, error) {
	s, err := d.mine()
	if err != nil {
		return contract.Signed{}, err
	}
	return s.kept.Lists[len(s.kept.Lists)-1], nil
}

// Was is the id of the machine that this one was: its list names it, and its keys are gone. "" for any other. The computer
// that lets it in again takes that one off in the same list (trust.md §15.2).
func (d *Disk) Was() string {
	s, err := d.load()
	if err != nil || s.me != "" || s.kept.Me == "" {
		return ""
	}
	if _, still := find(s.last().MachineList, s.kept.Me); !still {
		return ""
	}
	return s.kept.Me
}

// ErrNotFirst: another computer made the first list of this workspace a moment before.
var ErrNotFirst = errors.New("another computer began a moment before")

// BeginFirst is Begin for list 1 of this computer. It is on the disk before the hub hears of it, so that a run that is cut
// goes on with the same code.
func (d *Disk) BeginFirst(workspace string, l contract.Signed) error {
	if err := d.Begin(workspace, l); err != nil {
		return err
	}
	return d.change(func(k *kept) { k.Unsent = 1 })
}

// SendFirst gives the hub list 1, when it is still to be sent. ErrNotFirst: this list and its code count for nothing, and
// lists.json is gone.
func (d *Disk) SendFirst(ctx context.Context, put func(context.Context, contract.Signed) error) error {
	s, err := d.load()
	if err != nil || s.kept.Unsent != 1 {
		return err
	}
	if err := put(ctx, s.kept.Lists[0]); contract.IsCode(err, contract.CodeConflict) {
		return errors.Join(ErrNotFirst, d.unbegin())
	} else if err != nil {
		return err
	}
	return d.change(func(k *kept) { k.Unsent = 0 })
}

// unbegin takes list 1 of this computer back: nobody else ever took it. Its keys stay.
func (d *Disk) unbegin() error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	if len(s.chain) != 1 || s.kept.Unsent != 1 {
		return errors.New("the first list of machines is known already")
	}
	if err := os.Remove(d.path(listsFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (d *Disk) change(f func(*kept)) error {
	unlock, err := d.lock()
	if err != nil {
		return err
	}
	defer unlock()
	s, err := d.load()
	if err != nil {
		return err
	}
	k := s.kept
	f(&k)
	return d.save(k)
}
