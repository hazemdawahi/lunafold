package runner

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// How a new server comes in with the code of an add (auth.md §3.1, machine.md §6.5).

// ErrRefused and ErrExpired are the hub's last words on a code: it did not let this server in, or the hour of the code is
// over. With that code the hub is asked nothing more, also after a restart.
var (
	ErrRefused = errors.New("runner: the hub did not let this server in")
	ErrExpired = errors.New("runner: the hour of this server's code is over")
	errListed  = errors.New("runner: the list names this server, so it needs no code")
)

// The states of a Who (machine.md §6.5).
const (
	WhoConnecting = "connecting"
	WhoAsks       = "asks"
	WhoConnected  = "connected"
	WhoRefused    = "refused"
	WhoExpired    = "expired"
)

// Who is how far this server came: what `lunafold runner who` tells, and with which code.
type Who struct {
	State string `json:"state"`
	// Word is there while State is WhoAsks: the hub's, for the owner to compare.
	Word string `json:"word,omitempty"`
	// Device is this server's id in the hub, or the last one that it had: without one it was never let in.
	Device string `json:"device,omitempty"`
	// CodeHash is the SHA-256 of the code. ExpiresAt is when the code ends by the hub's clock, known while State is WhoAsks.
	CodeHash  string `json:"codeHash,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

// String is the answer of `lunafold runner who`, which install.sh reads.
func (w Who) String() string {
	return fmt.Sprintf("state=%s\nword=%s\ndevice=%s\n", w.State, w.Word, w.Device)
}

// ReadWho reads the Who in the state folder dir; an error means that there is none.
func ReadWho(dir string) (Who, error) {
	var w Who
	raw, err := os.ReadFile(filepath.Join(dir, "who"))
	if err == nil {
		err = json.Unmarshal(raw, &w)
	}
	if err != nil {
		return Who{}, err
	}
	return w, nil
}

// WhoNow is what `lunafold runner who` tells in a container that was started with code, "" for none. The answer to an older
// code says nothing about this one: until the runner has asked, the server is on its way.
func WhoNow(dir, code string) (Who, error) {
	w, err := ReadWho(dir)
	if err == nil && code != "" && w.CodeHash != contract.SHA256Hex([]byte(code)) {
		w = Who{State: WhoConnecting, Device: w.Device}
	}
	return w, err
}

// SaveWho keeps what the hub said outside of Run, with the code of this container's environment, "" for none: it greeted
// this server as device (WhoConnected), or refused its last token for good (WhoRefused, with "").
func SaveWho(dir, state, device, code string) error {
	was, _ := ReadWho(dir)
	w := Who{State: state, Device: device}
	if device == "" {
		w.Device = was.Device
	}
	if code != "" {
		w.CodeHash = contract.SHA256Hex([]byte(code))
	}
	if w == was {
		return nil
	}
	return (&Enrollment{Dir: dir}).save(w)
}

// Enrollment takes a code through the hub, across restarts and lost answers. It keeps two files in Dir: `claim`, the 32
// random bytes that tell this server from any other, and `who`.
type Enrollment struct {
	// Dir is /data/state.
	Dir string
	// Hostname is the server's own name; what goes to the hub is cut to a device name.
	Hostname string
	// Enroll asks the hub once (routerapi's EnrollServer).
	Enroll func(ctx context.Context, code, claim, hostname string) (routerapi.EnrollAnswer, error)
	// Listed tells whether the owner's list names this server by now: then its key gets it a token, and a code does not. nil: never.
	Listed func() bool
	// Clock is contract.SystemClock when nil, and without a Log nothing is logged.
	Clock contract.Clock
	Log   *slog.Logger

	write func(path string, data []byte, mode os.FileMode) error // config.WriteFileAtomic (tests fail it)
}

// Run asks until the hub lets this server in or refuses the code for good (ErrRefused, ErrExpired), or a list names it. After anything else, also
// after no answer, it asks again with the same claim: only the hub ends a code, never this server's clock. Another error is
// that of ctx or of Dir, and the next start goes on from there.
func (e *Enrollment) Run(ctx context.Context, code string) (contract.EnrollResponse, error) {
	var none contract.EnrollResponse
	clock, log := e.Clock, e.Log
	if clock == nil {
		clock = contract.SystemClock
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	who, _ := ReadWho(e.Dir)
	if hash := contract.SHA256Hex([]byte(code)); who.CodeHash != hash {
		who = Who{Device: who.Device, CodeHash: hash}
	}
	switch who.State {
	case WhoRefused:
		return none, ErrRefused
	case WhoExpired:
		return none, ErrExpired
	case WhoAsks: // the word stays on the console
	default: // also after WhoConnected: a restart lost the token on its way to the disk
		who.State = WhoConnecting
	}
	claim, err := e.claim()
	if err == nil {
		err = e.save(who)
	}
	if err != nil {
		return none, err
	}
	pause, told := int64(contract.ReconnectBaseMs), ""
	for {
		if e.Listed != nil && e.Listed() {
			return none, errListed
		}
		var wait int64 // ms
		ans, err := e.Enroll(ctx, code, claim, deviceName(e.Hostname))
		if ans.Server != nil {
			err = secrets.ValidateDeviceToken(ans.Server.Token)
		}
		switch {
		case ans.Waiting != nil:
			asks := Who{State: WhoAsks, Word: ans.Waiting.Word, Device: who.Device, CodeHash: who.CodeHash, ExpiresAt: ans.Waiting.ExpiresAt}
			if who != asks {
				if err := e.save(asks); err != nil {
					return none, err
				}
				who = asks
				log.Info("this server waits for the owner's yes")
			}
			pause, told = contract.ReconnectBaseMs, ""
			if wait = ans.Waiting.RetryAfterMs; wait <= 0 {
				wait = contract.EnrollAskIntervalMs
			}
		case err == nil:
			// On the disk before the caller keeps the token: a crash between the two asks again, while the other order could
			// leave a word on the console for ever.
			if err := e.save(Who{State: WhoConnected, Device: ans.Server.Device.DeviceID, CodeHash: who.CodeHash}); err != nil {
				return none, err
			}
			return *ans.Server, nil
		case contract.IsCode(err, contract.CodeCodeInvalid):
			last, state := ErrRefused, WhoRefused
			if who.over(ans.At, clock) {
				last, state = ErrExpired, WhoExpired
			}
			return none, errors.Join(fmt.Errorf("%w: %w", last, err), e.save(Who{State: state, Device: who.Device, CodeHash: who.CodeHash}))
		case ctx.Err() != nil:
			return none, ctx.Err()
		default:
			if text := slog.AnyValue(err).Resolve().String(); text != told { // with the cause
				log.Warn("enrollment failed; asking again", "error", text)
				told = text
			}
			wait = mrand.Int64N(pause + 1)
			pause = min(pause*contract.ReconnectFactor, contract.ReconnectMaxMs)
		}
		t := clock.NewTimer(time.Duration(wait) * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return none, ctx.Err()
		case <-t.C():
		}
	}
}

// over tells whether the code had ended when the hub answered at, a time in whole seconds. A hub that names no time leaves
// this server's clock.
func (w Who) over(at time.Time, clock contract.Clock) bool {
	if at.IsZero() {
		at = clock.Now()
	}
	return w.ExpiresAt > 0 && at.Add(time.Second).UnixMilli() > w.ExpiresAt
}

var claimRE = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// claim is this server's claim, made at the first use. A damaged one is made anew: then the hub refuses an open code, and
// the next code works.
func (e *Enrollment) claim() (string, error) {
	raw, err := os.ReadFile(filepath.Join(e.Dir, "claim"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("runner: %w", err)
	}
	if claimRE.Match(raw) {
		return string(raw), nil
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // never fails (crypto/rand)
	claim := base64.RawURLEncoding.EncodeToString(secret)
	return claim, e.keep("claim", []byte(claim))
}

func (e *Enrollment) save(w Who) error {
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return e.keep("who", raw)
}

// keep writes a file of Dir, whole or not at all.
func (e *Enrollment) keep(name string, data []byte) error {
	write := e.write
	if write == nil {
		write = config.WriteFileAtomic
	}
	if err := write(filepath.Join(e.Dir, name), data, 0o600); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	return nil
}

var notInDeviceName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// deviceName cuts a host's name to a device name (`hostname` in machine.md §6.2); "" when nothing is left.
func deviceName(host string) string {
	host, _, _ = strings.Cut(host, ".")
	name := notInDeviceName.ReplaceAllString(host, "-")
	return name[:min(len(name), contract.DeviceNameMaxChars)]
}
