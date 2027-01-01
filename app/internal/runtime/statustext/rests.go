package statustext

import (
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Rests reports whether e says that Cloudflare's free day is used up (D-1121), and when the hub goes on: "at 16:00" or
// "tomorrow, 01:30", and "" once that time has passed. A spending limit that the owner set does not end with the day: ok is
// false for it.
func (w Words) Rests(e *contract.ErrorBody) (until string, ok bool) {
	if e == nil || e.Code != contract.CodePlatformQuotaExceeded || capped(e) {
		return "", false
	}
	const day = 24 * time.Hour
	at := time.UnixMilli(number(e.Details["resetAt"]))
	if at.UnixMilli() <= 0 || at.After(w.Now.Add(day+contract.RestsClockSlackMs*time.Millisecond)) { // no time
		at = w.Now.UTC().Truncate(day).Add(day) // Cloudflare's next day
	}
	if !at.After(w.Now) {
		return "", true
	}
	until = w.At(at.UnixMilli())
	if !strings.Contains(until, ",") { // not "at tomorrow, 01:30"
		until = "at " + until
	}
	return until, true
}

// Limit says which limit of Cloudflare's the hub reached, and when it goes on; "" when e is no such error.
func (w Words) Limit(e *contract.ErrorBody) string {
	if _, ok := w.Rests(e); ok {
		return "Cloudflare's limit for today is reached. " + w.Again(e)
	}
	if e != nil && e.Code == contract.CodePlatformQuotaExceeded {
		return "the spending limit that you set at Cloudflare is reached."
	}
	return ""
}

// RestsLine says why the hub does not answer when Cloudflare stopped it; "" when that is not the reason.
func (w Words) RestsLine(e *contract.ErrorBody) string {
	if limit := w.Limit(e); limit != "" {
		return "Your hub rests: " + limit
	}
	return ""
}

// HubGone reports whether nobody has been at the hub's address for hubGoneAfterMs, though Cloudflare answers there.
func HubGone(e *contract.ErrorBody) bool { return e != nil && e.Details["gone"] == true }

// NoHub says why there is no connection where a person can do something about it, or knows then that he need not; "" when it is
// the internet, or nobody knows yet.
func (w Words) NoHub(e *contract.ErrorBody) string {
	if HubGone(e) {
		return "Your hub does not answer at its address any more. If you deleted it at Cloudflare: `" + contract.SetupCommand("uninstall") + "`, then `" +
			contract.SetupCommand("") + "`. Your files stay."
	}
	return w.RestsLine(e)
}

// Copied is said on the computer named name that kept its place when the hub stopped another one with the same key.
func Copied(name string) string {
	return "Another computer had the same key as this one, and it was stopped. Is it yours? Type there: `" + contract.SetupCommand("") + "`. Not yours? Type on " +
		"another computer: `lunafold remove \"" + name + "\"`, then here: `" + contract.SetupCommand("") + "`."
}

// Again is when something that the hub did not take goes on.
func (w Words) Again(e *contract.ErrorBody) string {
	if until, _ := w.Rests(e); until != "" {
		return "It goes on " + until + "."
	}
	return "It tries again."
}

// DayError is the used-up day that first copies wait for, as an error; nil when they wait for something else.
func DayError(s *contract.SyncWaiting) *contract.ErrorBody {
	if s == nil || s.For != contract.WaitForDay {
		return nil
	}
	e := &contract.ErrorBody{Code: contract.CodePlatformQuotaExceeded}
	if s.Until != nil {
		e.Details = map[string]any{"resetAt": *s.Until}
	}
	return e
}

func capped(e *contract.ErrorBody) bool { return e.Details["quota"] == "spendingCap" }
