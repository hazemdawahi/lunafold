package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// deletesBackend is a daemon on which deletes wait.
type deletesBackend struct {
	control.Backend
	mu      sync.Mutex
	held    []contract.HeldDeletes
	answers []contract.HeldDeletesAnswer
}

func (b *deletesBackend) HeldDeletes(context.Context) ([]contract.HeldDeletes, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.held, nil
}

func (b *deletesBackend) AnswerDeletes(_ context.Context, a contract.HeldDeletesAnswer) (contract.HeldDeletesDone, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers, b.held = append(b.answers, a), nil
	return contract.HeldDeletesDone{Files: 1240}, nil
}

// asked is the owner who gives his yes, or not.
type asked struct {
	texts []string
	no    error
}

func (a *asked) Yes(_ context.Context, p contract.SignedPurpose, text string) (contract.Signed, error) {
	if p != contract.PurposeDeletes {
		return contract.Signed{}, errors.New("another purpose")
	}
	a.texts = append(a.texts, text)
	return contract.Signed{Text: text}, a.no
}

// state.md §18.7: the owner's yes, or the files again.
func TestAnswerToManyDeletes(t *testing.T) {
	r := newRig(t, true)
	owner, closed := &asked{}, 0
	was := openAsker
	openAsker = func(context.Context, *Env) (signing.Asker, func(), error) { return owner, func() { closed++ }, nil }
	t.Cleanup(func() { openAsker = was })
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	be := &deletesBackend{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = (&control.Server{Backend: be}).Serve(ctx, l) }()
	wait := contract.HeldDeletes{Text: contract.HeldDeletesText{SpaceID: r.spaceID, Count: 1240, SHA256: strings.Repeat("a", 64)}}

	for _, does := range []string{"confirm", "reject"} {
		if code, out, errOut := r.run(t, "", "sync", does); code != exitOK || out != nothingHeld+"\n" || len(owner.texts) != 0 {
			t.Fatalf("%s without deletes: %d %q %q, asked %v", does, code, out, errOut, owner.texts)
		}
	}
	be.held, owner.no = []contract.HeldDeletes{wait}, errors.New("no yes")
	if code, _, errOut := r.run(t, "", "sync", "confirm"); code != exitError || !strings.Contains(errOut, "no yes") || len(be.answers) != 0 || closed != 1 {
		t.Fatalf("he said no: %d %q, answers %v", code, errOut, be.answers)
	}
	owner.no = nil
	code, out, errOut := r.run(t, "", "sync", "confirm")
	if code != exitOK || out != "1,240 files will be deleted on all your machines. Older versions stay for 30 days.\n" {
		t.Fatalf("confirm: %d %q %q", code, out, errOut)
	}
	var text contract.HeldDeletesText
	if len(be.answers) != 1 || be.answers[0].Yes == nil || json.Unmarshal([]byte(be.answers[0].Yes.Text), &text) != nil || text != wait.Text {
		t.Fatalf("answers %+v", be.answers)
	}
	owner.no = yes.ErrNo // the button "Bring them back" of the question
	for i, does := range []string{"reject", "confirm"} {
		be.held = []contract.HeldDeletes{wait}
		code, out, errOut = r.run(t, "", "sync", does)
		if code != exitOK || out != "Nothing is deleted on your other machines. 1,240 files come back here from your hub.\n" || len(be.answers) != i+2 || be.answers[i+1].Yes != nil || be.answers[i+1].SpaceID != r.spaceID {
			t.Fatalf("%s: %d %q %q %+v", does, code, out, errOut, be.answers)
		}
	}
}

// A server has no yes and no daemon: it can only bring its files back.
func TestAnswerToManyDeletesOnAServer(t *testing.T) {
	r := newRig(t, false)
	data := filepath.Join(r.home, "data")
	if err := os.MkdirAll(filepath.Join(data, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(does string) (int, string, string) {
		e, out, errOut := r.env("", "sync", does)
		e.Environ = append(e.Environ, "LUNAFOLD_DATA="+data)
		code := Run(context.Background(), e)
		return code, out.String(), errOut.String()
	}
	if code, _, errOut := run("confirm"); code != exitUsage || errOut != "Only a computer can say yes to this. Delete the files there.\n" {
		t.Fatalf("confirm: %d %q", code, errOut)
	}
	file := contract.BringBackFile(r.home)
	go func() { // the runner
		for range 1000 {
			if os.Remove(file) == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	if code, out, errOut := run("reject"); code != exitOK || out != "Nothing is deleted on your other machines. The files that were deleted here come back from your hub.\n" {
		t.Fatalf("reject: %d %q %q", code, out, errOut)
	}
}
