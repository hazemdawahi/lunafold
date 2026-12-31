package daemon

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	jobtools "github.com/hazemdawahi/lunafold/app/internal/jobs/tools"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/asked"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// What waits for the person at this computer (trust.md §12): `lunafold status` and Lunafold's icon say it, and `lunafold yes` asks.
// All of it is made here, from this computer's own list, files and starts, and nothing acts on it.

// waitingYes is what the daemon remembers for that.
type waitingYes struct {
	mu     sync.Mutex
	values []asked.Start    // the starts that wait on a server for .env values, as of the last look
	since  map[string]int64 // when this computer first heard of what has no time of its own
}

// hereWaiting are the questions of the purpose `here` that somebody asked and nobody answered; nil: this version has none.
var hereWaiting func(d *Daemon) []contract.HereText

// waitsChanged has the status go out again.
func (d *Daemon) waitsChanged() {
	if d.Node != nil {
		d.Node.Engine.RefreshStatus()
	}
}

// waits is everything that waits, the oldest first. warnings are those of the status.
func (d *Daemon) waits(warnings []contract.Warning) []contract.WaitingYes {
	if d.book == nil || d.book.Me() == "" {
		return nil
	}
	list, still := d.book.List(), d.book.StillListed()
	name := func(id string) string {
		for _, m := range slices.Concat(list.Machines, still) {
			if m.ID == id {
				return yes.Name(m.Name)
			}
		}
		return "another machine"
	}
	var out []contract.WaitingYes
	d.joins.mu.Lock()
	for _, j := range d.joins.open {
		out = append(out, contract.WaitingYes{Kind: contract.WaitsJoin, ID: j.RequestID, Text: yes.Name(j.Name) + " wants to join."})
	}
	d.joins.mu.Unlock()
	d.waiting.mu.Lock()
	for i, s := range d.waiting.values {
		if asked.Needs(list, s.DeviceID, s.Project) && !slices.ContainsFunc(d.waiting.values[:i], func(o asked.Start) bool { return o.DeviceID == s.DeviceID && o.Project == s.Project }) {
			out = append(out, contract.WaitingYes{Kind: contract.WaitsValues, ID: s.JobID, Since: s.At,
				Text: fmt.Sprintf("%s needs your yes to use the .env values of %s.", name(s.DeviceID), yes.Name(cmp.Or(s.Project.Root, "your folder")))})
		}
	}
	d.waiting.mu.Unlock()
	for _, w := range warnings {
		if w.Code == contract.WarnChangeNotUsed && w.Details["reason"] == statustext.WaitingDeletes {
			space, _ := w.Details["spaceId"].(string)
			text := w.Message
			if i := strings.LastIndex(text, " Delete "); i > 0 { // what follows are the commands for this alone
				text = text[:i]
			}
			out = append(out, contract.WaitingYes{Kind: contract.WaitsDeletes, ID: space, Text: text})
		}
	}
	for _, m := range still {
		out = append(out, contract.WaitingYes{Kind: contract.WaitsAgain, ID: m.ID, Text: yes.Name(m.Name) + " was removed here, and it is on your list of machines again."})
	}
	if hereWaiting != nil {
		for _, t := range hereWaiting(d) {
			out = append(out, contract.WaitingYes{Kind: contract.WaitsHere, ID: t.Nonce, Text: hereLine(t, name)})
		}
	}
	went := yes.Undone(d.book.Undone(), list)
	if d.book.CodeUnsent() {
		went = append(went, yes.CodeUnsent)
	}
	for _, line := range went {
		out = append(out, contract.WaitingYes{Kind: contract.WaitsNews, ID: line, Text: line})
	}
	dir := signing.Dir(d.opts.Paths.StateDir)
	for _, line := range yes.Unseen(dir, list) {
		out = append(out, contract.WaitingYes{Kind: contract.WaitsNews, Since: yes.NewsAt(dir), Text: line})
	}
	d.sinceWhen(out)
	slices.SortStableFunc(out, func(a, b contract.WaitingYes) int { return cmp.Compare(a.Since, b.Since) })
	return out
}

// hereLine says in one sentence what a question of the purpose `here` is about.
func hereLine(t contract.HereText, name func(id string) string) string {
	switch t.Kind {
	case contract.HereReview:
		return "A change of " + yes.Name(t.Path) + " by " + name(t.From) + " needs your yes before this computer uses it."
	case contract.HereSyncAgain:
		return yes.Name(t.Path) + " stays private until you say yes to syncing it to all your machines."
	case contract.HereJobsOn:
		return "Your other computers may start commands here only after your yes."
	case contract.HereSecret:
		return "Files like " + yes.Name(t.Pattern) + " can hold secrets. They go to your hub only after your yes."
	}
	return "Something on this computer needs your yes."
}

// sinceWhen fills in the times that are missing, and forgets those of what is over.
func (d *Daemon) sinceWhen(all []contract.WaitingYes) {
	d.waiting.mu.Lock()
	defer d.waiting.mu.Unlock()
	since := map[string]int64{}
	for i := range all {
		if all[i].Since == 0 {
			key := string(all[i].Kind) + "\x00" + all[i].ID
			since[key] = cmp.Or(d.waiting.since[key], time.Now().UnixMilli())
			all[i].Since = since[key]
		}
	}
	d.waiting.since = since
}

// followAsked looks which starts of this computer wait on a server for .env values. The hub is asked only while there is a start
// that can (package asked), soon at first and then every runRetryMaxMs.
func (d *Daemon) followAsked(ctx context.Context) {
	if d.book == nil || d.book.Me() == "" {
		return
	}
	hub, state := jobtools.NewSigned(d.Node.API, d.book), d.opts.Paths.StateDir
	const first, most = contract.JobProgressMs * time.Millisecond, contract.RunRetryMaxMs * time.Millisecond
	var known []asked.Start
	var next time.Time
	wait := first
	tick := time.NewTicker(first)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		starts := asked.List(state)
		if !slices.Equal(starts, known) {
			known, wait, next = starts, first, time.Time{}
		}
		if len(starts) == 0 {
			d.valuesWait(nil)
			continue
		}
		if time.Now().Before(next) || d.Node.WS.State() != contract.ConnReady {
			continue
		}
		said, err := hub.Reports(ctx)
		next, wait = time.Now().Add(wait), min(2*wait, most)
		if err != nil {
			continue // what was known stays
		}
		waits, over := asked.Look(starts, d.book.List(), said, time.Now().UnixMilli())
		asked.Forget(state, over...)
		d.valuesWait(waits)
	}
}

func (d *Daemon) valuesWait(starts []asked.Start) {
	d.waiting.mu.Lock()
	same := slices.Equal(d.waiting.values, starts)
	d.waiting.values = starts
	d.waiting.mu.Unlock()
	if !same {
		d.waitsChanged()
	}
}
