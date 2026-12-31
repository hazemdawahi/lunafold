package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// reader is a person with the page in front of them, who presses the last button of each question. said has what the page showed after it.
type reader struct{ said chan string }

func (p reader) open(_ context.Context, address string) (func(), error) {
	go func() {
		last := ""
		defer func() { p.said <- last }()
		for range 1000 {
			res, err := http.Get(address + "/next")
			if err != nil {
				return
			}
			var q struct {
				ID, Title string
				Buttons   []struct{ Do string }
			}
			bad := res.StatusCode != http.StatusNoContent && json.NewDecoder(res.Body).Decode(&q) != nil
			res.Body.Close()
			switch {
			case bad:
				return
			case len(q.Buttons) > 0:
				raw, _ := json.Marshal(map[string]string{"id": q.ID, "do": strconv.Itoa(len(q.Buttons) - 1)})
				req, _ := http.NewRequest(http.MethodPost, address+"/answer", bytes.NewReader(raw))
				req.Header.Set("Origin", address[:strings.LastIndex(address, "/")])
				if res, err := http.DefaultClient.Do(req); err == nil {
					res.Body.Close()
				}
			case q.Title != "":
				last = q.Title
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	return func() {}, nil
}

// deafBackend is a daemon that does not take the answer.
type deafBackend struct{ deletesBackend }

func (b *deafBackend) AnswerDeletes(context.Context, contract.HeldDeletesAnswer) (contract.HeldDeletesDone, error) {
	return contract.HeldDeletesDone{}, contract.NewError(contract.CodeConflict, "the files changed")
}

// The last word of a command stands on the page that asked for the yes: what it printed, or why it failed. Before, "One moment" stayed there.
func TestThePageSaysHowACommandEnded(t *testing.T) {
	held := deletesBackend{held: []contract.HeldDeletes{{Text: contract.HeldDeletesText{SpaceID: signtest.SpaceID, Count: 1240, SHA256: strings.Repeat("a", 64)}}}}
	for want, be := range map[string]control.Backend{
		"Nothing is deleted on your other machines. 1,240 files come back here from your hub.": &deletesBackend{held: held.held},
		"The files changed": &deafBackend{deletesBackend{held: held.held}},
	} {
		r, w := valuesRig(t, contract.KindComputer)
		l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = (&control.Server{Backend: be}).Serve(t.Context(), l) }()
		page, was := reader{make(chan string, 1)}, openAsker
		openAsker = func(_ context.Context, e *Env) (signing.Asker, func(), error) {
			a := yes.Open(yes.Config{Dir: signing.Dir(w.M[0].Dir), Book: w.M[0].Disk, GOOS: "darwin", Getenv: func(string) string { return "" }, Clicked: true, Browser: page.open,
				TTY: func() (*yes.Terminal, error) { return nil, errors.New("none") }})
			e.asksWith(a)
			return a, func() {}, nil
		}
		t.Cleanup(func() { openAsker = was })
		_, out, errOut := r.run(t, "", "sync", "confirm")
		if got := <-page.said; !strings.HasPrefix(got, want) {
			t.Errorf("the page ends with %q, want %q; the terminal: %q %q", got, want, out, errOut)
		}
	}
}
