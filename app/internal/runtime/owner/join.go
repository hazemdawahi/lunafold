package owner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// ErrWrongNumber: the owner signed for this computer, with another number than the one on its screen.
var ErrWrongNumber = errors.New("the owner typed another number")

// Join is the router's answer to a new computer that asked to join, and what that computer knows by itself (auth.md
// §4.7).
type Join struct {
	Yes      contract.JoinYes        `json:"yes"`
	Passkeys []contract.OwnerPasskey `json:"passkeys"`
	// Host is the one that the answer to the request named, without a port.
	Host      string `json:"host"`
	RequestID string `json:"requestId"`
	// Claim is this computer's secret: the router has only its hash so far.
	Claim string `json:"claim"`
	// Name is the one that the request had, Number the one on the screen.
	Name   string `json:"name"`
	Number string `json:"number"`
	// SealPrivate is the private half of the seal key that setup made for this request (values.md §10.1); "" from an older one.
	SealPrivate string `json:"sealPrivate,omitempty"`
	// Now is the router's time in ms, since a new computer's clock can be wrong; 0: this computer's counts.
	Now int64 `json:"now"`
}

// Check verifies the owner's yes for this computer. ErrWrongNumber comes only when everything else is right.
func (j Join) Check(now time.Time) (contract.JoinStatement, error) {
	if len(j.Number) != contract.JoinNumberDigits || strings.Trim(j.Number, "0123456789") != "" {
		return contract.JoinStatement{}, errors.New("this computer's number does not have its three digits")
	}
	s, err := contract.ParseJoinStatement(j.Yes.Statement)
	if err != nil {
		return s, err
	}
	at := j.Now
	if at == 0 {
		at = now.UnixMilli()
	}
	claim, number := sha256.Sum256([]byte(j.Claim)), sha256.Sum256([]byte(contract.JoinNumberText(j.Claim, j.Number)))
	switch {
	case s.DeploymentID == "":
		return s, errors.New("it names no deployment")
	case s.Host != j.Host:
		return s, errors.New("it is for another router")
	case s.RequestID != j.RequestID:
		return s, errors.New("it is for another request")
	case s.ClaimSha256 != hex.EncodeToString(claim[:]):
		return s, errors.New("it is for another claim")
	case s.V == 2 && s.NumberSha256 != hex.EncodeToString(number[:]): // the owner's other computers go by it
		return s, errors.New("it is for a computer with another number")
	case s.Name != j.Name:
		return s, errors.New("it is for a computer with another name")
	case s.At < at-contract.JoinRequestTtlMs || s.At > at+contract.JoinRequestTtlMs:
		return s, errors.New("it was not given in these ten minutes")
	}
	// The owner's other computers will seal for the key that the statement names. Version 1 names none.
	own := ""
	if j.SealPrivate != "" {
		if own, err = contract.SealPublicKey(j.SealPrivate); err != nil {
			return s, errors.New("this computer's own seal key is none")
		}
	}
	if s.SealKey != "" && s.SealKey != own {
		return s, errors.New("it names another seal key than this computer's")
	}
	if err := signed(contract.OwnerYes(j.Yes), s.PasskeyID, j.Passkeys, j.Host); err != nil {
		return s, err
	}
	if s.Number != j.Number {
		return s, ErrWrongNumber
	}
	return s, nil
}

// KeepJoined makes the passkeys that came with a checked yes the ones this device trusts, as its first contact does
// (auth.md §4.5). A record that is there stays as it is.
func KeepJoined(dir, deploymentID string, passkeys []contract.OwnerPasskey) error {
	r := &Record{path: filepath.Join(dir, file)}
	if rec, _, err := r.load(); err != nil || rec != nil {
		return err
	}
	data, err := json.Marshal(record{Version: 1, DeploymentID: deploymentID, Passkeys: passkeys})
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(r.path, data, 0o600)
}
