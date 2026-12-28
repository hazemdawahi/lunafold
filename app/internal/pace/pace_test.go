package pace

import (
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"
)

// at is a time in March 2026, in UTC: "02 15:04:05". "" is the zero time.
func at(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02 15:04:05", "2026-03-"+s)
	if err != nil {
		panic(err)
	}
	return t
}

func keys(units []Unit) string {
	var out []string
	for _, u := range units {
		out = append(out, u.Key)
	}
	return strings.Join(out, " ")
}

func bytesOf(units []Unit) (sum int64) {
	for _, u := range units {
		sum += u.Bytes
	}
	return sum
}

func TestOrder(t *testing.T) {
	fresh := func(key string, bytes int64, used string) Unit { return Unit{Key: key, Bytes: bytes, UsedAt: at(used)} }
	begun := func(key string, bytes int64, used string) Unit {
		return Unit{Key: key, Bytes: bytes, UsedAt: at(used), Started: true}
	}
	const mon, tue, wed = "02 12:00:00", "03 12:00:00", "04 12:00:00"
	for _, tc := range []struct {
		name       string
		units      []Unit
		room       Room
		send, wait string // the keys, in the order of going
	}{
		{"the one used last goes first", []Unit{fresh("a", 1, mon), fresh("b", 1, wed), fresh("c", 1, tue)}, Room{9, true}, "b c a", ""},
		{"equal ones go by key", []Unit{fresh("b", 1, mon), fresh("c", 1, mon), fresh("a", 1, mon)}, Room{9, true}, "a b c", ""},
		{"a time that is not known goes last", []Unit{fresh("a", 1, ""), fresh("b", 1, mon)}, Room{9, true}, "b a", ""},
		{"a started one goes before a newer one", []Unit{fresh("a", 1, wed), begun("b", 1, mon)}, Room{9, true}, "b a", ""},
		{"of two started ones the one used last goes first", []Unit{begun("a", 1, mon), begun("b", 1, tue)}, Room{9, true}, "b a", ""},
		{"exactly the room goes", []Unit{fresh("a", 5, wed), fresh("b", 4, tue)}, Room{9, true}, "a b", ""},
		{"one byte more waits", []Unit{fresh("a", 5, wed), fresh("b", 5, tue)}, Room{9, true}, "a", "b"},
		{"a smaller, older one passes one that does not fit", []Unit{fresh("a", 5, wed), fresh("b", 8, tue), fresh("c", 4, mon)}, Room{9, true}, "a c", "b"},
		{"one that is larger than the whole room waits", []Unit{fresh("a", 10, wed), fresh("b", 9, tue)}, Room{9, true}, "b", "a"},
		{"a started one that no longer fits waits too", []Unit{begun("a", 8, wed), fresh("b", 4, tue)}, Room{7, true}, "b", "a"},
		{"no room holds all but what has nothing left to send", []Unit{fresh("a", 1, wed), begun("b", 0, tue)}, Room{0, true}, "b", "a"},
		{"less than no room does the same", []Unit{fresh("a", 1, wed), begun("b", 0, tue)}, Room{-5, true}, "b", "a"},
		{"a room that is not known lets all go", []Unit{fresh("a", math.MaxInt64, mon), fresh("b", math.MaxInt64, tue)}, Room{0, false}, "b a", ""},
		{"nothing to do", nil, Room{9, true}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			send, wait := Order(tc.units, tc.room)
			if keys(send) != tc.send || keys(wait) != tc.wait {
				t.Fatalf("%q go and %q wait, want %q and %q", keys(send), keys(wait), tc.send, tc.wait)
			}
		})
	}
}

// Random projects and rooms. Sizes and times repeat, so that many are equal and many fit to the byte.
func TestOrderRandom(t *testing.T) {
	split, better := 0, 0 // how often some went and some waited, and how often more room changed the answer
	for seed := range uint64(5000) {
		rng := rand.New(rand.NewPCG(seed, 1))
		units := make([]Unit, rng.IntN(30))
		for i := range units {
			units[i] = Unit{Key: fmt.Sprintf("p%02d", i), Bytes: rng.Int64N(60), Started: rng.IntN(5) == 0}
			if rng.IntN(6) > 0 {
				units[i].UsedAt = time.Unix(rng.Int64N(12), 0)
			}
		}
		rng.Shuffle(len(units), func(i, j int) { units[i], units[j] = units[j], units[i] })
		input, room := slices.Clone(units), Room{Free: rng.Int64N(900) - 60, Known: true}
		send, wait := Order(units, room)
		fail := func(format string, args ...any) {
			t.Fatalf("seed %d, room %d, %+v:\n%q go, %q wait: %s", seed, room.Free, input, keys(send), keys(wait), fmt.Sprintf(format, args...))
		}
		if !slices.Equal(units, input) {
			fail("the input changed")
		}

		// The whole order, from the rules themselves. Each unit is in one of the two answers, unchanged and in this order.
		all, _ := Order(units, Room{})
		for i := range max(len(all), 1) - 1 {
			a, b := all[i], all[i+1]
			if a.Started != b.Started && !a.Started || a.Started == b.Started && (a.UsedAt.Before(b.UsedAt) || a.UsedAt.Equal(b.UsedAt) && a.Key >= b.Key) {
				fail("%s before %s", a.Key, b.Key)
			}
		}
		var first, second []Unit
		for _, u := range all {
			if slices.Contains(send, u) {
				first = append(first, u)
			} else {
				second = append(second, u)
			}
		}
		if len(all) != len(input) || !slices.Equal(send, first) || !slices.Equal(wait, second) {
			fail("want %q and %q", keys(first), keys(second))
		}

		left := max(room.Free, 0) - bytesOf(send)
		if left < 0 {
			fail("%d bytes too many go", -left)
		}
		if i := slices.IndexFunc(wait, func(u Unit) bool { return u.Bytes <= left }); i >= 0 {
			fail("%s waits and fits", wait[i].Key)
		}

		rng.Shuffle(len(units), func(i, j int) { units[i], units[j] = units[j], units[i] })
		if again, rest := Order(units, room); !slices.Equal(again, send) || !slices.Equal(rest, wait) {
			fail("another order of the input gives %q and %q", keys(again), keys(rest))
		}

		// More room: the first unit that is treated in another way goes now, and never do fewer bytes go.
		more, _ := Order(units, Room{Free: room.Free + 1 + rng.Int64N(200), Known: true})
		other := func(u Unit) bool { return slices.Contains(send, u) != slices.Contains(more, u) }
		if i := slices.IndexFunc(all, other); i >= 0 {
			better++
			if !slices.Contains(more, all[i]) {
				fail("with more room %s waits", all[i].Key)
			}
		}
		if bytesOf(more) < bytesOf(send) {
			fail("with more room only %q go", keys(more))
		}
		if len(send) > 0 && len(wait) > 0 {
			split++
		}
	}
	if split < 1000 || better < 1000 {
		t.Fatalf("only %d answers with both and %d that more room changed: the random cases prove too little", split, better)
	}
}

// One device: a refusal holds for 10 minutes, and its own part of a minute after midnight is 20 seconds.
func TestHold(t *testing.T) {
	type refusal struct {
		reason     Reason
		now, until string
	}
	for _, tc := range []struct {
		name     string
		refusals []refusal
		reason   Reason
		next     string
	}{
		{"a full room is asked again after retry", []refusal{{ReasonRoom, "02 10:00:00", ""}}, ReasonRoom, "02 10:10:00"},
		{"a full room has no until", []refusal{{ReasonRoom, "02 10:00:00", "03 00:00:00"}}, ReasonRoom, "02 10:10:00"},
		{"a used-up day ends at its end, plus the device's own seconds", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}}, ReasonDay, "03 00:00:20"},
		{"a day that ends in less than retry", []refusal{{ReasonDay, "02 23:55:00", "03 00:00:00"}}, ReasonDay, "03 00:05:00"},
		{"a day without an until", []refusal{{ReasonDay, "02 10:00:00", ""}}, ReasonDay, "02 10:10:00"},
		{"a clock that is ahead: until has passed", []refusal{{ReasonDay, "03 02:30:00", "03 00:00:00"}}, ReasonDay, "03 02:40:00"},
		{"a clock that is 6 hours behind starts late", []refusal{{ReasonDay, "02 14:00:00", "03 00:00:00"}}, ReasonDay, "03 00:00:20"},
		{"a clock that is days behind holds for one day", []refusal{{ReasonDay, "02 10:00:00", "06 00:00:00"}}, ReasonDay, "03 10:00:20"},
		{"a full room does not shorten a used-up day", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonRoom, "02 10:05:00", ""}}, ReasonDay, "03 00:00:20"},
		{"a used-up day makes the hold of a full room longer", []refusal{{ReasonRoom, "02 10:00:00", ""}, {ReasonDay, "02 10:05:00", "03 00:00:00"}}, ReasonDay, "03 00:00:20"},
		{"every refusal holds for retry, also just before midnight", []refusal{{ReasonDay, "02 23:40:00", "03 00:00:00"}, {ReasonRoom, "02 23:58:00", ""}}, ReasonRoom, "03 00:08:00"},
		{"a new refusal after the end", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonRoom, "03 00:00:20", ""}}, ReasonRoom, "03 00:10:20"},
		{"the platform's new day begins a little later", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonDay, "03 00:00:20", "04 00:00:00"}}, ReasonDay, "03 00:10:20"},
		{"two parts hear it", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonDay, "03 00:00:20", "04 00:00:00"}, {ReasonDay, "03 00:00:25", "04 00:00:00"}}, ReasonDay, "03 00:10:25"},
		{"the second no of a new day counts", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonDay, "03 00:00:20", "04 00:00:00"}, {ReasonDay, "03 00:10:20", "04 00:00:00"}}, ReasonDay, "04 00:00:20"},
		{"the first no of all comes while the platform's new day is late", []refusal{{ReasonDay, "03 00:02:00", "04 00:00:00"}}, ReasonDay, "03 00:12:00"},
		{"and the second one counts", []refusal{{ReasonDay, "03 00:02:00", "04 00:00:00"}, {ReasonDay, "03 00:12:00", "04 00:00:00"}}, ReasonDay, "04 00:00:20"},
		{"a new day that is used up after retry", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonDay, "03 00:28:00", "04 00:00:00"}}, ReasonDay, "04 00:00:20"},
		{"a refusal after the clock was set back is a new hold", []refusal{{ReasonDay, "02 16:00:00", "03 06:00:00"}, {ReasonDay, "02 10:00:00", "03 00:00:00"}}, ReasonDay, "03 00:00:20"},
		{"the last refusal tells that the clock was set back, not the first", []refusal{{ReasonDay, "02 10:00:00", "03 00:00:00"}, {ReasonRoom, "02 16:00:00", ""}, {ReasonRoom, "02 15:00:00", ""}}, ReasonRoom, "02 15:10:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHold(10*time.Minute, 20*time.Second)
			for _, r := range tc.refusals {
				h.Refused(r.reason, at(r.now), at(r.until))
			}
			end := at(tc.next)
			if h.Reason() != tc.reason || !h.Next().Equal(end) {
				t.Fatalf("held for %q until %v, want %q until %v", h.Reason(), h.Next(), tc.reason, end)
			}
			if h.Ready(end.Add(-time.Nanosecond)) || h.Reason() == "" {
				t.Fatal("ready before the end")
			}
			if !h.Ready(end) || !h.Next().IsZero() || h.Reason() != "" {
				t.Fatalf("at the end: still held for %q until %v", h.Reason(), h.Next())
			}
		})
	}
}

// The ways out of a hold before its end.
func TestHoldEndsAtOnce(t *testing.T) {
	h := NewHold(10*time.Minute, 20*time.Second)
	free := func(when string) {
		t.Helper()
		if !h.Next().IsZero() || h.Reason() != "" {
			t.Fatalf("%s: held for %q until %v", when, h.Reason(), h.Next())
		}
	}
	free("a new one")

	h.Refused(ReasonDay, at("02 16:00:00"), at("03 00:00:00"))
	h.Clear()
	free("after Clear")

	h.Refused(ReasonDay, at("02 16:00:00"), at("03 00:00:00"))
	if h.Ready(at("02 15:50:00")) {
		t.Fatal("a time that was read a little earlier ended the hold")
	}
	if !h.Ready(at("02 15:49:59")) {
		t.Fatal("the clock was set back, and the hold goes on")
	}
	free("after the clock was set back")
	if !h.Ready(at("02 16:00:01")) {
		t.Fatal("the hold came back when the clock reached the old refusal again")
	}
}

// While a computer sleeps, its wall clock goes on and its monotonic clock stands still. Go compares only the second one
// when both times have it.
func TestHoldInSleep(t *testing.T) {
	now := time.Now()
	slept := func(d time.Duration) time.Time {
		later := now.Add(d)
		monotonic := func(t *time.Time) *int64 { return &(*[2]int64)(unsafe.Pointer(t))[1] }
		*monotonic(&later) = *monotonic(&now)
		if later.Sub(now) != 0 || later.Round(0).Sub(now.Round(0)) != d {
			t.Fatalf("this is no sleep of %v: %v, then %v", d, now, later)
		}
		return later
	}
	h := NewHold(10*time.Minute, 0)
	h.Refused(ReasonDay, now, now.Add(9*time.Hour))
	if h.Ready(slept(8 * time.Hour)) {
		t.Fatal("ready before the end of the day")
	}
	if !h.Ready(slept(3 * day)) {
		t.Fatal("held after a sleep of three days")
	}
	h.Refused(ReasonRoom, slept(3*day), time.Time{})
	if want := now.Round(0).Add(3*day + 10*time.Minute); !h.Next().Equal(want) {
		t.Fatalf("refused after the sleep: held until %v, want %v", h.Next(), want)
	}
}

// The platform begins its day up to some minutes after 00:00 UTC, and until then its no names the next 00:00. Every day
// lets uploads go, for one question more at most.
func TestHoldWhenADayBeginsLate(t *testing.T) {
	for _, late := range []time.Duration{0, 10 * time.Second, 45 * time.Second, 5 * time.Minute} {
		h, now := NewHold(10*time.Minute, 20*time.Second), at("02 14:00:00")
		h.Refused(ReasonDay, now, at("03 00:00:00"))
		went, asked := 0, 0
		for now = h.Next(); now.Before(at("30 14:00:00")); now = h.Next() {
			if !h.Ready(now) {
				t.Fatalf("held at Next, %v", now)
			}
			asked++
			today := now.Truncate(day)
			if now.Sub(today) >= late {
				went++
				now = now.Add(time.Hour) // the uploads that use the new day up
			}
			h.Refused(ReasonDay, now, today.Add(day))
		}
		if want := 28; went != want || asked > 2*want || late <= 20*time.Second && asked != want {
			t.Errorf("a day that begins %v late: uploads went on %d of %d days, for %d questions", late, went, want, asked)
		}
	}
}

// A router that says no for two weeks, and a device that looks every few seconds. Its clock is up to 12 hours wrong and is
// set now and then, and it sleeps for hours. It asks too early only once for each time the clock was set, and when asking
// is right it waits no longer than the clock was set back. Right after the end of a used-up day, and in the first minutes of
// each day, asking is right again after retry.
func TestHoldRandom(t *testing.T) {
	const retry, spread = 10 * time.Minute, 25 * time.Second
	wrong := func(rng *rand.Rand) time.Duration { return time.Duration(rng.Int64N(int64(day))) - 12*time.Hour }
	questions, early := 0, 0
	for seed := range uint64(80) {
		rng := rand.New(rand.NewPCG(seed, 1))
		reason, exact := ReasonRoom, seed%4 == 1 // exact: until is the end of the day itself, which a wrong clock misreads
		if seed%2 == 1 {
			reason = ReasonDay
		}
		utc, off := at("02 00:00:00").Add(time.Duration(rng.Int64N(int64(day)))), wrong(rng)
		h := NewHold(retry, spread)
		right, must := utc, utc              // from when on asking is right, and from when on it has to be possible
		set, back := false, time.Duration(0) // was the clock set since the last question, and how far back?
		var newDay time.Time                 // the end of the last used-up day, on the clock of the device
		for end := utc.Add(14 * day); utc.Before(end); {
			switch rng.IntN(5000) {
			case 0:
				to := wrong(rng)
				set, back, off = true, back+max(off-to, 0), to
			case 1, 2:
				utc = utc.Add(time.Duration(rng.Int64N(int64(30 * time.Hour))))
			default:
				utc = utc.Add(time.Duration(1+rng.IntN(40)) * time.Second)
			}
			now := utc.Add(off)
			if !h.Ready(now) {
				if !utc.Before(must.Add(back)) {
					t.Fatalf("seed %d: held at %v, but asking is right since %v and the clock was set back by %v", seed, utc, must, back)
				}
				continue
			}
			questions++
			if utc.Before(right) {
				early++
				if !set {
					t.Fatalf("seed %d: asks at %v, but asking is right from %v on", seed, utc, right)
				}
			}
			midnight := utc.Truncate(day).Add(day)
			until := now.Add(midnight.Sub(utc))
			if exact {
				until = midnight
			}
			h.Refused(reason, now, until)
			set, back = false, 0
			right = utc.Add(retry)
			must = right
			left := until.Sub(now)
			if reason == ReasonRoom || !now.Before(newDay) && now.Before(newDay.Add(retry)) || left > day-retry && left <= day {
				continue
			}
			newDay = h.Next()
			if exact {
				must = utc.Add(day + spread)
			} else if midnight.Add(spread).After(right) {
				right, must = midnight, midnight.Add(spread)
			}
		}
	}
	if questions < 10_000 || early < 100 {
		t.Fatalf("only %d questions, %d of them early: the random cases prove too little", questions, early)
	}
}

// Several parts of a device use one Hold. The race detector looks here.
func TestHoldTogether(t *testing.T) {
	h, now := NewHold(time.Hour, 0), at("02 10:00:00")
	var parts sync.WaitGroup
	for range 8 {
		parts.Go(func() {
			for range 500 {
				h.Refused(ReasonDay, now, now.Add(9*time.Hour))
				h.Ready(now)
				h.Next()
				h.Reason()
				h.Clear()
			}
		})
	}
	parts.Wait()
	if !h.Ready(now) {
		t.Fatal("held after the last Clear")
	}
}

// router is the router of a new account: a room, and a day in which first copies may write so many rows.
type router struct {
	t       *testing.T
	free    int64
	rows    int64     // written in the day that began at today
	today   time.Time // 00:00 UTC
	usedUp  time.Time // the end of a day that it said is used up
	refused []time.Time
}

const (
	rowsPerDay  = 90_000 // of the 100,000 of the free day
	rowsPerFile = 2      // its content and its place in the folder
)

// hears is called for every request that can wait.
func (r *router) hears(now time.Time) {
	if now.Before(r.usedUp) {
		r.t.Errorf("a request at %v, but the day is used up until %v", now, r.usedUp)
	}
	if today := now.Truncate(day); !today.Equal(r.today) {
		r.today, r.rows = today, 0
	}
}

// put stores files, or says why not and until when.
func (r *router) put(now time.Time, files, bytes int64) (Reason, time.Time) {
	r.hears(now)
	switch {
	case r.rows+files*rowsPerFile > rowsPerDay:
		r.usedUp = r.today.Add(day)
		r.refused = append(r.refused, now)
		return ReasonDay, r.usedUp
	case bytes > r.free:
		r.t.Errorf("%d bytes at %v, and only %d are free", bytes, now, r.free)
	}
	r.rows += files * rowsPerFile
	r.free -= bytes
	return "", time.Time{}
}

// A week of a folder with 8 GB and 100,000 files on a router with 3 GB of room and Cloudflare's free day. The device looks
// every 30 seconds and sends up to 800 files between two looks. On the eighth day storage is added, and the rest goes too.
func TestWeek(t *testing.T) {
	const look, perLook = 30 * time.Second, 800
	usedUpDays := 0
	for seed := range uint64(12) {
		rng := rand.New(rand.NewPCG(seed, 1))
		start := at("02 00:00:00").Add(time.Duration(rng.Int64N(int64(day))))
		units, filesOf := folder(rng, start, 8e9, 100_000)
		r := &router{t: t, free: 3e9}

		// What must be there after a week: the projects used last, each that still fits.
		var fit, rest []string
		free := r.free
		for _, u := range slices.SortedFunc(slices.Values(units), func(a, b Unit) int { return b.UsedAt.Compare(a.UsedAt) }) {
			if u.Bytes <= free {
				free -= u.Bytes
				fit = append(fit, u.Key)
			} else {
				rest = append(rest, u.Key)
			}
		}

		h := NewHold(10*time.Minute, time.Duration(rng.IntN(60))*time.Second)
		var there []string // the projects that are whole in the router, in the order in which they came
		run := func(from, to time.Time) {
			for now := from; now.Before(to); now = now.Add(look) {
				if len(units) == 0 || !h.Ready(now) {
					continue
				}
				r.hears(now) // how much room is there?
				send, wait := Order(units, Room{Free: r.free, Known: true})
				if len(send) == 0 {
					r.refused = append(r.refused, now)
				}
				left := int64(perLook)
				for _, u := range send {
					files := min(filesOf[u.Key], left)
					bytes := u.Bytes * files / filesOf[u.Key]
					if reason, until := r.put(now, files, bytes); reason != "" {
						h.Refused(reason, now, until)
						break
					}
					i := slices.IndexFunc(units, func(o Unit) bool { return o.Key == u.Key })
					units[i].Bytes, units[i].Started = u.Bytes-bytes, true
					if filesOf[u.Key] -= files; filesOf[u.Key] == 0 {
						there = append(there, u.Key)
						units = slices.Delete(units, i, i+1)
					}
					if left -= files; left == 0 {
						break
					}
				}
				if left > 0 && len(wait) > 0 {
					h.Refused(ReasonRoom, now, time.Time{})
				}
			}
		}

		week := start.Add(7 * day)
		run(start, week)
		if !slices.Equal(there, fit) {
			t.Errorf("seed %d: after a week %v are there, want %v", seed, there, fit)
		}
		if i := slices.IndexFunc(units, func(u Unit) bool { return u.Started }); i >= 0 {
			t.Errorf("seed %d: only a part of %s is there", seed, units[i].Key)
		}
		if len(rest) == 0 || len(r.refused) < 6*24*3 {
			t.Errorf("seed %d: %d projects do not fit and %d requests were refused: this week proves too little", seed, len(rest), len(r.refused))
		}
		if !r.usedUp.IsZero() {
			usedUpDays++
		}

		r.free += 7e9
		h.Clear()
		run(week, week.Add(3*day))
		if want := slices.Concat(fit, rest); !slices.Equal(there, want) {
			t.Errorf("seed %d: with more storage %v are there, want %v", seed, there, want)
		}
		for i := 6; i < len(r.refused); i++ {
			if from, to := r.refused[i-6], r.refused[i]; to.Sub(from) < time.Hour {
				t.Fatalf("seed %d: 7 requests for nothing from %v to %v", seed, from, to)
			}
		}
	}
	if usedUpDays < 6 {
		t.Fatalf("only %d of 12 weeks had a used-up day", usedUpDays)
	}
}

// folder makes projects with so many bytes and files together: a few large ones and many small ones, used in the last two
// years. None is empty. filesOf has how many files each one has.
func folder(rng *rand.Rand, now time.Time, bytes, files int64) (units []Unit, filesOf map[string]int64) {
	units, filesOf = make([]Unit, 60+rng.IntN(60)), map[string]int64{}
	for i := range units {
		units[i].Key = fmt.Sprintf("p%03d", i)
	}
	parts := func(total int64, set func(*Unit, int64)) {
		weights, sum := make([]float64, len(units)), 0.0
		for i := range weights {
			weights[i] = math.Pow(rng.ExpFloat64(), 3)
			sum += weights[i]
		}
		left := total - int64(len(units))
		for i := range units {
			part := min(left, int64(float64(total)*weights[i]/sum))
			if i == len(units)-1 {
				part = left
			}
			left -= part
			set(&units[i], 1+part)
		}
	}
	parts(bytes, func(u *Unit, n int64) { u.Bytes = n })
	parts(files, func(u *Unit, n int64) { filesOf[u.Key] = n })
	for i := range units {
		units[i].UsedAt = now.Add(-time.Duration(rng.Int64N(int64(730 * day))))
	}
	return units, filesOf
}
