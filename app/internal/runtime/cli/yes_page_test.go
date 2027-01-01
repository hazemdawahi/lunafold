package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	unhtml "html"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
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

// shown is a person who clicked the icon: said has each title that the page showed, and he presses the last button of each.
func (p reader) shown(address string) {
	var all []string
	defer func() { p.said <- strings.Join(all, "\n") }()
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
		if bad {
			return
		}
		if q.Title != "" {
			all = append(all, q.Title)
		}
		if len(q.Buttons) > 0 {
			raw, _ := json.Marshal(map[string]string{"id": q.ID, "do": strconv.Itoa(len(q.Buttons) - 1)})
			req, _ := http.NewRequest(http.MethodPost, address+"/answer", bytes.NewReader(raw))
			req.Header.Set("Origin", address[:strings.LastIndex(address, "/")])
			if res, err := http.DefaultClient.Do(req); err == nil {
				res.Body.Close()
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// clickBackend is a daemon that does not take the answer, or that cannot say what waits.
type clickBackend struct {
	deafBackend
	unread error
}

func (b *clickBackend) Status(context.Context) contract.DaemonStatus { return contract.DaemonStatus{} }

func (b *clickBackend) HeldDeletes(ctx context.Context) ([]contract.HeldDeletes, error) {
	if b.unread != nil {
		return nil, b.unread
	}
	return b.deafBackend.HeldDeletes(ctx)
}

// After a click on the icon the page is all that the person sees: it says why his answer did not count, and why nothing could be asked.
func TestAClickSaysWhyItFailed(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the browser is a program of that system, not one of PATH")
	}
	sources := yesSources
	yesSources = map[contract.WaitingKind]func(context.Context, *Env, *signing.Disk, *yes.Asker) (bool, error){contract.WaitsDeletes: askDeletes}
	t.Cleanup(func() { yesSources = sources })
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "xdg-open"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for name, c := range map[string]struct {
		unread error
		locked bool
		last   string
	}{
		"his answer does not count":   {last: "The files changed (conflict)"},
		"what waits cannot be read":   {unread: contract.NewError(contract.CodeUnavailable, "the folder is away"), last: "away"},
		"the key of this computer is": {locked: true, last: "To get a new one: "},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := valuesRig(t, contract.KindComputer)
			t.Setenv("HOME", r.home)
			l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
			if err != nil {
				t.Fatal(err)
			}
			be := &clickBackend{deafBackend{deletesBackend{held: []contract.HeldDeletes{{Text: contract.HeldDeletesText{SpaceID: signtest.SpaceID, Count: 1240, SHA256: strings.Repeat("a", 64)}}}}}, c.unread}
			go func() { _ = (&control.Server{Backend: be}).Serve(t.Context(), l) }()
			if c.locked {
				if err := r.secrets.Delete(t.Context(), contract.KeychainDeviceToken); err != nil {
					t.Fatal(err)
				}
			}
			page := reader{make(chan string, 1)}
			go func() {
				for range 1000 {
					files, _ := filepath.Glob(filepath.Join(r.home, "lunafold-page-*", "lunafold.html"))
					for _, f := range files {
						raw, _ := os.ReadFile(f)
						if _, at, ok := strings.Cut(string(raw), "url="); ok {
							at, _, _ = strings.Cut(at, `"`)
							page.shown(unhtml.UnescapeString(at))
							return
						}
					}
					time.Sleep(10 * time.Millisecond)
				}
				page.said <- "no page"
			}()
			e, _, _ := r.env("")
			e.Environ = append(e.Environ, "DISPLAY=:0")
			failed := e.askClicked(t.Context())
			if said := <-page.said; failed == nil || !strings.Contains(said[strings.LastIndex(said, "\n")+1:], c.last) {
				t.Errorf("the page showed %q, and the log has %v: want %q at its end", said, failed, c.last)
			}
		})
	}
}
