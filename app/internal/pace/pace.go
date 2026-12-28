// Package pace says which first copies of projects go to the router now, which ones wait, and when a device asks again
// after the router said no. It only decides: the caller looks at the disk, sends, and says what time it is. What cannot
// wait never comes here: a change to a project that the router has, a conversation, a flush.
package pace

import (
	"cmp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Unit is a project whose first copy is not in the router yet.
type Unit struct {
	Key     string    // names the project, once in a call
	Bytes   int64     // what the router will count for the files that it does not have yet: also what it keeps beside each one
	UsedAt  time.Time // the newest change in it; zero: not known, goes last
	Started bool      // the router has a part of it
}

// Room is what uploads that can wait may still take in the router.
type Room struct {
	Free  int64 // bytes
	Known bool  // false: a router without a limit, or an older one that does not tell; then everything goes
}

// Order splits the units into those that go now and those that wait, both in the order of going: a started one first,
// then the one used last, equal ones by key. A unit goes whole or waits whole. One that does not fit lets a smaller,
// older one pass, and one with nothing left to send goes in any case.
func Order(units []Unit, room Room) (send, wait []Unit) {
	units = slices.Clone(units)
	slices.SortFunc(units, func(a, b Unit) int {
		if a.Started != b.Started {
			if a.Started {
				return -1
			}
			return 1
		}
		return cmp.Or(b.UsedAt.Compare(a.UsedAt), strings.Compare(a.Key, b.Key))
	})
	for _, u := range units {
		if room.Known && u.Bytes > max(room.Free, 0) {
			wait = append(wait, u)
			continue
		}
		room.Free -= u.Bytes
		send = append(send, u)
	}
	return send, wait
}

// Reason is why uploads that can wait are held.
type Reason string

const (
	ReasonRoom Reason = "room" // 507 insufficient_storage with limitName storageBudgetBytes or doStorage
	ReasonDay  Reason = "day"  // 503 platform_quota_exceeded
)

const day = 24 * time.Hour // the platform counts by days: no used-up one lasts longer

// Hold says when uploads that can wait may be tried again after the router refused one. A device has one, and every
// part that uploads asks it. It goes by the wall clock. A wrong clock costs a question or a late start, never a loop: a
// refusal holds for retry at least, also when its end has passed already (a clock that is ahead), and for a day at most
// (one that is far behind). A clock that was set back to before the refusal ends the hold.
type Hold struct {
	mu            sync.Mutex
	retry, spread time.Duration
	reason        Reason
	since, next   time.Time // the last refusal and the end, both without a monotonic reading; no next: nothing is held
	newDay        time.Time // the end of the last used-up day, on this clock and with spread
}

// NewHold returns a Hold that holds nothing. retry is how long a refusal holds. spread comes after the end of a used-up
// day: each device draws its own once, so that two do not ask in one second.
func NewHold(retry, spread time.Duration) *Hold {
	return &Hold{retry: retry, spread: spread}
}

// Refused starts a hold: the router refused an upload that can wait, or Order left a unit waiting. until is the end of
// a used-up day, and only ReasonDay looks at it. Take now plus the answer's retryAfterMs, which is right on a wrong
// clock too, or zero when the answer has none. In a hold the later end wins: a full room does not shorten a day's hold.
//
// The platform can begin its new day a little later than the clocks say. So a used-up day right after the end of the last
// one, or in the first minutes of a day, holds for retry only: else what is refused then waits for another whole day.
func (h *Hold) Refused(reason Reason, now, until time.Time) {
	now = now.Round(0) // drops the monotonic reading, which stands still while a computer sleeps
	h.mu.Lock()
	defer h.mu.Unlock()
	wait, left := h.retry, until.Sub(now)
	early := !now.Before(h.newDay) && now.Before(h.newDay.Add(h.retry)) || left > day-h.retry && left <= day
	if reason == ReasonDay && !early {
		wait = max(wait, min(left, day)+h.spread)
		h.newDay = now.Add(wait)
	}
	next := now.Add(wait)
	if !h.holds(now) || next.After(h.next) {
		h.reason, h.next = reason, next
	}
	h.since = now
}

// Ready says whether uploads that can wait may go now: read the clock for this call, not at the start of a round. It
// ends a hold that ran out, and one whose refusal is still to come on this clock.
func (h *Hold) Ready(now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.holds(now) {
		return false
	}
	h.reason, h.next = "", time.Time{}
	return true
}

// holds compares wall clocks, as the kept times have no other reading. Less than retry back is no clock that was set:
// two parts of a device may read the time in one order and come here in the other. The caller has the lock.
func (h *Hold) holds(now time.Time) bool {
	return now.Before(h.next) && !now.Before(h.since.Add(-h.retry))
}

// Next is when to ask Ready again. Zero: nothing is held, and what still waits may go at once.
func (h *Hold) Next() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.next
}

// Reason is why uploads are held, "" when nothing is.
func (h *Hold) Reason() Reason {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reason
}

// Clear ends the hold: the budget, the storage or the free room changed, or an upload that waited went through.
func (h *Hold) Clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reason, h.next = "", time.Time{}
}
