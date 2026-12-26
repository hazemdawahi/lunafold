// Package hoststop is the server's half of a stop (power.md §10.3, §11): it saves everything, asks the helper on the host
// to power it off or to restart it, and reports what the host is and what an agent left running.
package hoststop

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	gosync "sync"
	"time"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Folder is one synced folder of this server, or the agents' conversations and settings.
type Folder struct{ Name, NS string }

// File is one that is not with the router, by its path in its folder.
type File = contract.UnsentFile

// Folders are what Save saves. Its methods are called at the same time from several goroutines.
type Folders interface {
	List() []Folder
	// Flush sends every change of one folder, also without a session's lease, through the Meter and with this context. It
	// returns when nothing of it is on its way to a computer any more.
	Flush(ctx context.Context, ns string) error
	// Pending are the files of a folder that the router does not have as they are here, also those that no Flush can send,
	// and less what was sent since the last look (Syncer.Unsent). whole is false when the last Flush did not look at
	// everything.
	Pending(ns string) (files []File, whole bool)
}

// Gone is Save's word when the router did not answer: nobody knows what is saved. It never leaves this server.
const Gone contract.OffWord = "gone"

const (
	saveStall = contract.PowerSaveStallMs * time.Millisecond
	savePause = contract.PowerProgressMinMs * time.Millisecond
)

// Save sends every folder to the router, in rounds until one finds nothing new, and says OffSaved, OffStalled with the
// files that are left, or Gone (power.md §11.3). It also saves for the end of a container. progress, if any, hears what is
// left at most every powerProgressMinMs and at least every powerSaveStallMs. An error is only the end of ctx.
//
// Files that are written all the time do not hold it up for ever: a round that began powerSaveStallMs after the first one
// ended, or later, is the last. The last whole version of such a file that this Save sent counts, and without one it is
// left. It goes by the begin of a round, since what changes while one goes up is seen only by the next. A file that waits
// for the owner holds up nothing.
func Save(ctx context.Context, f Folders, m *Meter, progress func(contract.PowerLeft)) (contract.OffWord, contract.PowerLeft, error) {
	if progress != nil {
		defer report(f, progress)()
	}
	stalled := map[string]error{} // by namespace: why
	sent := map[file]bool{}       // a whole version went up
	var first time.Time           // the end of the first round
	for {
		began, folders := time.Now(), f.List()
		results := make([]result, len(folders))
		var round gosync.WaitGroup
		for i, d := range folders {
			if stalled[d.NS] == nil {
				round.Go(func() { results[i] = settle(ctx, f, m, d.NS) })
			}
		}
		round.Wait()
		if ctx.Err() != nil {
			return "", contract.PowerLeft{}, ctx.Err()
		}
		quiet, waiting := true, false
		for i, d := range folders {
			if results[i].stalled != nil {
				stalled[d.NS] = results[i].stalled
			}
			quiet = quiet && !results[i].changed
			maps.Copy(sent, results[i].sent)
			pending, _ := f.Pending(d.NS)
			waiting = waiting || results[i].cut ||
				stalled[d.NS] == nil && slices.ContainsFunc(pending, func(p File) bool { return !p.Held })
		}
		if first.IsZero() {
			first = time.Now()
		}
		if quiet && !waiting || began.Sub(first) >= saveStall {
			word, left := verdict(f, folders, stalled, sent)
			return word, left, nil
		}
		if quiet { // files that wait for something here, such as a git command that has not ended
			pause(ctx, savePause)
		}
	}
}

// result is one folder's part of a round.
type result struct {
	changed bool  // it sent something new
	cut     bool  // the bytes of a file broke on their way each time, so it did not get to the end (state.md §4.1)
	stalled error // nothing gets through any more
	sent    map[file]bool
}

// file is one in a namespace.
type file struct{ ns, path string }

// errQuiet ends a Flush in which nothing got through for powerSaveStallMs.
var errQuiet = errors.New("nothing got through")

// settle flushes one folder until a Flush went through, or until it stalls: nothing got through for powerSaveStallMs, or
// the router refused twice in a row.
func settle(ctx context.Context, f Folders, m *Meter, ns string) (r result) {
	since, refused := time.Now(), false
	r.sent = map[file]bool{}
	for {
		var c count
		big := m.big()
		err := flush(ctx, f, m, ns, &c)
		r.changed = r.changed || c.changes.Load() > 0
		c.mu.Lock()
		for _, p := range c.puts {
			r.sent[p] = true
		}
		c.mu.Unlock()
		if err == nil || ctx.Err() != nil || contract.IsCode(err, contract.CodeDigestMismatch) {
			r.cut = err != nil
			return r
		}
		final := !retryable(err) && c.changes.Load() == 0
		if c.bytes.Load() > 0 || m.big() != big {
			since = time.Now()
		}
		if final && refused || errors.Is(err, errQuiet) || time.Since(since) >= saveStall {
			r.stalled = err
			return r
		}
		refused = final
		pause(ctx, savePause)
	}
}

// flush is one Flush, which ends when nothing gets through for powerSaveStallMs, for this folder or for another: it may
// wait for an upload that began before it.
func flush(ctx context.Context, f Folders, m *Meter, ns string, c *count) error {
	fctx, cancel := context.WithCancel(context.WithValue(ctx, countKey{}, c))
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.Flush(fctx, ns) }()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last, at := m.all(), time.Now()
	for {
		select {
		case err := <-done:
			return err
		case <-tick.C:
		}
		if n := m.all(); n != last {
			last, at = n, time.Now()
		} else if time.Since(at) >= saveStall {
			cancel()
			pause(ctx, savePause) // the sync puts what is left on its list
			return errQuiet
		}
	}
}

// retryable reports whether the router may take it soon: it is away or busy, or the time ran out. A router whose day is
// used up did answer, and says the same until the next day (files-api.md §1): a refusal, as from one without room.
func retryable(err error) bool {
	var e *contract.Error
	return !errors.As(err, &e) || e.Retryable && !contract.IsNoRoom(err)
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// verdict is Save's answer. A folder in which nobody looked at everything counts as one file, with an empty path.
func verdict(f Folders, folders []Folder, stalled map[string]error, sent map[file]bool) (contract.OffWord, contract.PowerLeft) {
	var files []leftFile
	away := len(folders) > 0
	for _, d := range folders {
		err := stalled[d.NS]
		away = away && err != nil && retryable(err)
		pending, whole := f.Pending(d.NS)
		if !whole {
			files = append(files, leftFile{d.Name, File{}})
		}
		for _, p := range pending {
			if !p.Moving || !sent[file{d.NS, p.Path}] {
				files = append(files, leftFile{d.Name, p})
			}
		}
	}
	left := leftOf(files)
	switch {
	case away:
		return Gone, left
	case len(files) > 0:
		return contract.OffStalled, left
	}
	return contract.OffSaved, left
}

type leftFile struct {
	folder string
	File
}

// leftOf counts files and names them: the first powerLeftNamesMax for people, and before them the folders of which nobody
// knows the files, all of them in the digest (power.md §11.3).
func leftOf(files []leftFile) contract.PowerLeft {
	line := func(f leftFile) string { return f.folder + "\x00" + f.Path + "\n" }
	known := func(f leftFile) int {
		if f.Path == "" || strings.HasSuffix(f.Path, "/") {
			return 0
		}
		return 1
	}
	slices.SortFunc(files, func(a, b leftFile) int { return cmp.Or(known(a)-known(b), cmp.Compare(line(a), line(b))) })
	left := contract.PowerLeft{Files: int64(len(files))}
	var all strings.Builder
	for i, f := range files {
		left.Bytes += f.Bytes
		all.WriteString(line(f))
		if i < contract.PowerLeftNamesMax {
			left.Names = append(left.Names, shown(f.folder+"/"+f.Path))
		}
	}
	if len(files) > 0 {
		left.Digest = contract.SHA256Hex([]byte(all.String()))
	}
	return left
}

// shown is a name as a card can show it: without control characters, also those that turn the text around, and not without
// end.
func shown(name string) string {
	const longest = 300 // power.json PowerLeft.names
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '?'
		}
		return r
	}, strings.ToValidUTF8(name, "?"))
	if r := []rune(name); len(r) > longest {
		name = string(r[:longest-3]) + "..."
	}
	return name
}

// report tells progress what is left, at once and then every powerProgressMinMs when it changed, and at least twice in
// powerSaveStallMs. The function it returns ends it.
func report(f Folders, progress func(contract.PowerLeft)) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(savePause)
		defer tick.Stop()
		var last contract.PowerLeft
		var at time.Time
		for {
			var now contract.PowerLeft
			for _, d := range f.List() {
				pending, _ := f.Pending(d.NS)
				for _, p := range pending {
					now.Files, now.Bytes = now.Files+1, now.Bytes+p.Bytes
				}
			}
			if at.IsZero() || now.Files != last.Files || now.Bytes != last.Bytes || time.Since(at) >= saveStall/2 {
				last, at = now, time.Now()
				progress(now)
			}
			select {
			case <-quit:
				return
			case <-tick.C:
			}
		}
	}()
	return func() { close(quit); <-done }
}
