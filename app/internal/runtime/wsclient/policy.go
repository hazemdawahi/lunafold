package wsclient

import (
	"math/rand/v2"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// StopReason names a terminal stop of the reconnect loop (stream.md §4.3).
type StopReason string

const (
	StopUnauthorized       StopReason = "unauthorized"
	StopForbidden          StopReason = "forbidden"
	StopUnsupportedVersion StopReason = "unsupported_version"
	StopDuplicateInstance  StopReason = "duplicate_instance"
)

// floor4503 is the backoff floor after close 4503.
const floor4503 = 60 * time.Second

// decision is what the reconnect loop does after a connection ends.
type decision struct {
	stop  StopReason
	delay time.Duration
	// countAttempt increments the backoff attempt counter.
	countAttempt bool
}

type timing struct {
	base, max time.Duration
	rnd       func(n int64) int64
}

// Backoff is the wait before the next try after attempt tries that failed, for the device's other sockets.
func Backoff(attempt int) time.Duration {
	return timing{base: ms(contract.ReconnectBaseMs), max: ms(contract.ReconnectMaxMs), rnd: rand.Int64N}.backoff(attempt)
}

// backoff is full jitter: random(0, min(max, base × reconnectFactor^attempt)).
func (t timing) backoff(attempt int) time.Duration {
	ceiling := t.base
	for i := 0; i < attempt && ceiling > 0 && ceiling < t.max; i++ {
		ceiling *= contract.ReconnectFactor
	}
	if ceiling <= 0 || ceiling > t.max {
		ceiling = t.max
	}
	if ceiling <= 0 {
		return 0
	}
	return time.Duration(t.rnd(int64(ceiling) + 1))
}

// decide maps a close code to the client action of stream.md §4.3. code is -1 when the socket
// ended without a close frame. replaced counts consecutive 4409 closes including this one.
func (t timing) decide(code int, attempt, replaced int, retryAfter time.Duration) decision {
	switch code {
	case contract.CloseUnsupportedVersion:
		return decision{stop: StopUnsupportedVersion}
	case contract.CloseUnauthorized:
		return decision{stop: StopUnauthorized}
	case contract.CloseForbidden:
		return decision{stop: StopForbidden}
	case contract.CloseReplaced:
		if replaced >= 3 {
			return decision{stop: StopDuplicateInstance}
		}
		return decision{delay: t.max}
	case contract.CloseGoingAway:
		return decision{delay: time.Duration(t.rnd(int64(t.base) + 1))}
	case contract.CloseRateLimited:
		d := t.backoff(attempt)
		if d < retryAfter {
			d = retryAfter
		}
		return decision{delay: d, countAttempt: true}
	case contract.CloseUnavailable:
		d := t.backoff(attempt)
		if d < floor4503 {
			d = floor4503
		}
		return decision{delay: d, countAttempt: true}
	default:
		// 1000 (the device always needs its connection), 1009, 1011, 4000, 4500, abnormal ends.
		return decision{delay: t.backoff(attempt), countAttempt: true}
	}
}
