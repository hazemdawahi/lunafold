package agentstate_test

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The pieces of a conversation on their way to a computer where somebody works (state.md §13.4).

// line is a device's line to the hub. What it asks for comes once the test closes come, and with gone nobody answers.
type line struct {
	contract.Storage
	come       chan struct{}
	gone       atomic.Bool
	asked, cut atomic.Int64
}

var errGone = contract.NewError(contract.CodeUnavailable, "no line")

func (l *line) GetBlob(ctx context.Context, sha string, r *contract.ByteRange) (io.ReadCloser, error) {
	if l.gone.Load() {
		return nil, errGone
	}
	l.asked.Add(1)
	select {
	case <-l.come:
	case <-ctx.Done():
		l.cut.Add(1)
		return nil, ctx.Err()
	}
	return l.Storage.GetBlob(ctx, sha, r)
}

func (l *line) Changes(ctx context.Context, ns string, since int64, o contract.ChangesOptions) (contract.ChangesPage, error) {
	if l.gone.Load() {
		return contract.ChangesPage{}, errGone
	}
	return l.Storage.Changes(ctx, ns, since, o)
}

func (l *line) Index(ctx context.Context, ns string, o contract.IndexOptions) (contract.IndexPage, error) {
	if l.gone.Load() {
		return contract.IndexPage{}, errGone
	}
	return l.Storage.Index(ctx, ns, o)
}

// behindALine is a second computer behind such a line, with a session of its own in which somebody works.
func (k *talk) behindALine(t *testing.T) (*device, *line) {
	t.Helper()
	l := &line{come: make(chan struct{})}
	d := k.computer(t, otherID, "mini", "work/app", func(d *contract.AgentDeps) { l.Storage, d.Storage = d.Storage, l })
	d.run(t)
	writeFile(t, d.pathOf(oldSid), strings.ReplaceAll(prompt(t, "o1", d.space, 5, "another"), sid, oldSid))
	return d, l
}

// passThatWaits is a pass on d that a reply ends, which rests in another session there, again and again until it has ended.
func (d *device) passThatWaits(t *testing.T, l *line) {
	t.Helper()
	ended := make(chan error, 1)
	d.s.OnHead(ns, d.w.storage.Head(ns))
	go func() { ended <- d.s.RunOnce(context.Background()) }()
	for deadline := time.Now().Add(20 * time.Second); l.asked.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the pass asks for nothing")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for {
		_, err := d.s.FlushConversation(ctx, oldSid, 0) // it never waits for what comes
		must(t, err)
		select {
		case err := <-ended:
			must(t, err)
			return
		case <-time.After(time.Millisecond):
		}
	}
}

// Somebody works in another session while a long conversation comes over a slow line. Each reply that ends there ends the pass,
// and its request goes on: the conversation comes with one request, however often that happens.
func TestAConversationComesWhileSomebodyWorks(t *testing.T) {
	k := newTalk()
	a := k.computer(t, laptopID, "MacBook", "dev/app")
	b, l := k.behindALine(t)
	k.begin(t, a)
	for range 30 {
		b.passThatWaits(t, l)
	}
	close(l.come)
	b.run(t)
	said(t, "mini", b.texts(t)[sid], "begin")
	if asked, cut := l.asked.Load(), l.cut.Load(); asked != 1 || cut != 0 {
		t.Errorf("%d requests, %d of them cut", asked, cut)
	}
}

// Whoever closes a session to get its newer words opens it again at once. They came while it was open, so that nothing has to
// be asked for then: they are in place although the hub does not answer.
func TestTheNewerWordsOfAnOpenSessionAreHereBeforeItCloses(t *testing.T) {
	k := newTalk()
	a := k.computer(t, laptopID, "MacBook", "dev/app")
	b, l := k.behindALine(t)
	close(l.come)
	k.begin(t, a, b)
	b.opens(t)
	k.says(t, a, "one a")
	k.passes(t, 3, a, b)
	have := l.asked.Load()
	said(t, "the open copy", b.readTranscript(t), "begin")
	if strings.Contains(b.readTranscript(t), "one a") {
		t.Fatal("an open copy was replaced")
	}
	l.gone.Store(true)
	b.closes(t)
	k.clock.Advance(contract.FullRescanIntervalS * time.Second)
	if err := b.s.RunOnce(context.Background()); err == nil {
		t.Fatal("the hub answered")
	}
	said(t, "mini", b.readTranscript(t), "begin", "one a")
	l.gone.Store(false)
	k.passes(t, 2, b, a)
	if asked := l.asked.Load(); asked != have || have != 2 { // the beginning, and the newer text once
		t.Errorf("%d requests while it was open, %d at the end", have, asked)
	}
}
