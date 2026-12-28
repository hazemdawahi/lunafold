package statustext

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Cloudflare's free day ends at 00:00 UTC. The hub names that moment, and a person reads it by his own clock.
func TestRestsLine(t *testing.T) {
	west, east := time.FixedZone("west", -8*3600), time.FixedZone("east", 3600+1800)
	noon := time.Date(2026, 12, 26, 12, 0, 0, 0, west)
	midnight := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	used := func(details map[string]any) *contract.ErrorBody {
		return &contract.ErrorBody{Code: contract.CodePlatformQuotaExceeded, Message: "a text of the hub", Details: details}
	}
	var sent contract.ErrorBody // as it comes over the wire: a number is a float64
	if err := json.Unmarshal([]byte(`{"code":"platform_quota_exceeded","message":"a Cloudflare daily quota is used up","retryable":true,
		"details":{"quota":"doRowsWrittenPerDay","resetAt":1798329600000}}`), &sent); err != nil {
		t.Fatal(err)
	}
	const (
		reached = "Your hub rests: Cloudflare's limit for today is reached. "
		day     = reached + "It goes on "
	)
	ago := func(d time.Duration) *contract.ErrorBody {
		return used(map[string]any{"resetAt": noon.Add(-d).UnixMilli()})
	}
	for _, c := range []struct {
		name string
		now  time.Time
		e    *contract.ErrorBody
		want string
	}{
		{"as the hub sends it", noon, &sent, day + "at 16:00."},
		{"after midnight here", time.Date(2026, 12, 26, 12, 0, 0, 0, east), &sent, day + "tomorrow, 01:30."},
		{"a Go value", noon, used(map[string]any{"resetAt": midnight.Add(-time.Hour).UnixMilli()}), day + "at 15:00."},
		{"no time", noon, used(nil), day + "at 16:00."},
		{"a time that is no number", noon, used(map[string]any{"resetAt": "soon"}), day + "at 16:00."},
		{"0", noon, used(map[string]any{"resetAt": 0}), day + "at 16:00."},
		{"a time that has just passed", noon, ago(time.Millisecond), reached + "It tries again."},
		{"one that passed ten minutes ago", noon, ago(10 * time.Minute), reached + "It tries again."},
		{"one that passed hours ago", noon, ago(3 * time.Hour), reached + "It tries again."},
		{"a clock that is ten minutes ahead", midnight.Add(10 * time.Minute).In(west), &sent, reached + "It tries again."},
		{"a clock that is an hour behind", midnight.Add(-time.Hour).In(west), used(map[string]any{"resetAt": midnight.Add(24 * time.Hour).UnixMilli()}), day + "tomorrow, 16:00."},
		{"a time too far ahead", noon, ago(-25*time.Hour - time.Millisecond), day + "at 16:00."},
		{"a time beyond any calendar", noon, used(map[string]any{"resetAt": 1e300}), day + "at 16:00."},
		{"the last minute of the free day", midnight.Add(-time.Minute).In(west), used(nil), day + "at 16:00."},
		{"his own spending limit", noon, used(map[string]any{"quota": "spendingCap", "resetAt": float64(midnight.UnixMilli())}),
			"Your hub rests: the spending limit that you set at Cloudflare is reached."},
		{"another code", noon, &contract.ErrorBody{Code: contract.CodeUnavailable, Details: map[string]any{"resetAt": float64(midnight.UnixMilli())}}, ""},
		{"no error", noon, nil, ""},
	} {
		w := Words{Now: c.now}
		if got := w.RestsLine(c.e); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	w := Words{Now: noon}
	if until, ok := w.Rests(ago(3 * time.Hour)); !ok || until != "" { // the menu bar and doctor ask for that
		t.Errorf("%q, %v: a used-up day whose end has passed is still a used-up day", until, ok)
	}
	for e, want := range map[*contract.ErrorBody]string{&sent: "It goes on at 16:00.", ago(time.Hour): "It tries again.", used(map[string]any{"quota": "spendingCap"}): "It tries again.",
		{Code: contract.CodeUnavailable}: "It tries again.", nil: "It tries again."} {
		if got := w.Again(e); got != want {
			t.Errorf("%+v: %q, want %q", e, got, want)
		}
	}
}
