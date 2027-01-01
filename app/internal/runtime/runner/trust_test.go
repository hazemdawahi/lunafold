package runner

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// listed is a server on the list of its owner, with a token that the hub refuses and none in its environment.
func listed(t *testing.T) (*rig, *signtest.World, *signing.Disk, string) {
	t.Helper()
	w := signtest.New(t, contract.KindComputer, contract.KindServer)
	g := newRig(t, func(e *Env) { e.MachineToken = "" })
	state := filepath.Join(g.data, "state")
	if err := os.CopyFS(state, os.DirFS(w.M[1].Dir)); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(state, "device-token")
	if err := os.WriteFile(token, []byte("refused"), 0o600); err != nil { // the fake router's 401 at the upgrade
		t.Fatal(err)
	}
	return g, w, signing.Open(state), token
}

func sayJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refusal(details map[string]any) contract.ErrorResponse {
	return contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeUnauthorized, Details: details}}
}

// trust.md §3.2, §10.2: a server of the list signs for a token, and hears of a new list at the welcome and by trust.changed.
func TestAServerOfTheListGetsItsTokenAndItsLists(t *testing.T) {
	for _, lost := range []bool{false, true} {
		g, w, book, token := listed(t)
		if lost {
			_ = os.Remove(token)
		}
		var newest atomic.Pointer[contract.Signed]
		g.router.Handle("POST /v1/trust/token", func(rw http.ResponseWriter, r *http.Request) {
			var s contract.Signed
			if err := json.NewDecoder(r.Body).Decode(&s); err != nil || s.By != w.M[1].ID || s.With != contract.WithDay {
				t.Errorf("asked with %+v, %v", s, err)
			}
			sayJSON(rw, 201, map[string]any{"token": machineToken})
		})
		g.router.Handle("GET /v1/trust", func(rw http.ResponseWriter, r *http.Request) {
			lists := []contract.Signed{}
			if l := newest.Load(); l != nil {
				lists = append(lists, *l)
			}
			sayJSON(rw, 200, map[string]any{"lists": lists})
		})
		g.router.Handle("POST /v1/devices/{id}/rotate-token", func(rw http.ResponseWriter, _ *http.Request) {
			t.Error("a server with a key of the list asked for a token in exchange for its own")
			sayJSON(rw, 403, refusal(map[string]any{"reason": "list"}))
		})
		one := w.Change(0, func(l *contract.MachineList) { l.Machines[0].Name = "a" })
		newest.Store(&one)
		cancel, done := g.run(t)
		eventually(t, "the list of the welcome", func() bool { return book.List().N == 2 })
		if got, err := os.ReadFile(token); err != nil || string(got) != machineToken {
			t.Errorf("the token is %d bytes, %v", len(got), err)
		}
		two := w.Change(0, func(l *contract.MachineList) { l.Machines[0].Name = "b" })
		newest.Store(&two)
		eventually(t, "a connection", g.router.Connected)
		if err := g.router.Push(&contract.TrustChangedMsg{N: 3}); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the list of trust.changed", func() bool { return book.List().N == 3 })
		cancel()
		<-done
	}
}

// machine.md §6.5: a hub with a list takes no code. A server that still asks with one goes on with its key as soon as `add` brought the
// list, and asks with the code no more.
func TestAListEndsTheAskingWithACode(t *testing.T) {
	w := signtest.New(t, contract.KindComputer, contract.KindServer)
	g := newRig(t, func(e *Env) { e.MachineToken, e.EnrollCode = "", joinCode })
	var asked atomic.Int32
	g.router.Handle("POST /v1/enroll", func(rw http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		sayJSON(rw, 403, contract.ErrorResponse{Error: contract.ErrorBody{Code: contract.CodeForbidden}})
	})
	g.router.Handle("POST /v1/trust/token", func(rw http.ResponseWriter, _ *http.Request) {
		sayJSON(rw, 201, map[string]any{"token": machineToken})
	})
	g.router.Handle("GET /v1/trust", func(rw http.ResponseWriter, _ *http.Request) {
		sayJSON(rw, 200, map[string]any{"lists": []contract.Signed{}})
	})
	g.run(t)
	eventually(t, "a question with the code", func() bool { return asked.Load() > 0 })
	if err := os.CopyFS(filepath.Join(g.data, "state"), os.DirFS(w.M[1].Dir)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a connection with the key's token", g.router.Connected)
	if got := g.router.Tokens(); got[len(got)-1] != machineToken {
		t.Errorf("connected with another token than the key's: %d", len(got))
	}
}

// trust.md §3.5: a hub that refuses this server, whatever it says, takes nothing away and does not end it. A signed list
// without this server does.
func TestOnlyASignedListEndsAServer(t *testing.T) {
	for name, signed := range map[string]bool{"a word of the hub": false, "a signed list": true} {
		t.Run(name, func(t *testing.T) {
			g, w, book, token := listed(t)
			gone := w.Next(0, func(l *contract.MachineList) { l.Machines = l.Machines[:1] })
			var asked atomic.Int32
			g.router.Handle("GET /v1/values/mine", func(rw http.ResponseWriter, _ *http.Request) {
				if !signed {
					t.Error("it looked whether its values have to go")
				}
				sayJSON(rw, 401, refusal(map[string]any{"reason": "revoked"}))
			})
			g.router.Handle("POST /v1/trust/token", func(rw http.ResponseWriter, _ *http.Request) {
				details := map[string]any{"reason": "not_on_list", "lists": []contract.Signed{}}
				if signed {
					details["lists"] = []contract.Signed{gone}
				}
				asked.Add(1)
				sayJSON(rw, 401, refusal(details))
			})
			cancel, done := g.run(t)
			eventually(t, "the question", func() bool { return asked.Load() > 0 })
			if signed {
				select {
				case err := <-done:
					if !errors.Is(err, ErrStopped) || errors.Is(err, ErrGone) { // its commands go on, and a new list can come
						t.Errorf("it ended with %v", err)
					}
				case <-time.After(20 * time.Second):
					t.Fatal("a removed server goes on")
				}
			} else {
				select {
				case err := <-done:
					t.Fatalf("it ended with %v", err)
				case <-time.After(300 * time.Millisecond):
				}
				cancel()
				<-done
			}
			_, noToken := os.Stat(token)
			_, noKey := os.Stat(filepath.Join(g.data, "state", "trust", "key"))
			if os.IsNotExist(noToken) != signed || os.IsNotExist(noKey) != signed || book.Removed() != signed || (book.Me() == "") != signed {
				t.Errorf("token: %v, key: %v, removed %v", noToken, noKey, book.Removed())
			}
		})
	}
}

// trust.md §17: a server got new keys and a list with them while it runs, since a computer had removed it. It never goes on
// under its new id with what it began as the old one: it starts again.
func TestAServerThatWasAddedAnewStartsAgain(t *testing.T) {
	g, w, book, _ := listed(t)
	state := filepath.Join(g.data, "state")
	const id = "dev_01kdq00000000000000000new1"
	var once sync.Once
	g.router.Handle("POST /v1/trust/token", func(rw http.ResponseWriter, _ *http.Request) {
		once.Do(func() {
			keys, err := signing.RenewKeys(state)
			if err != nil {
				t.Error(err)
				return
			}
			l := w.Next(0, func(l *contract.MachineList) {
				m := l.Machines[1]
				m.ID, m.Day, m.Seal = id, keys.Day(), keys.Seal()
				l.Machines[1] = m
			})
			if err := signing.Open(state).Begin(signtest.Workspace, l); err != nil {
				t.Error(err)
			}
		})
		sayJSON(rw, 201, map[string]any{"token": machineToken})
	})
	cancel, done := g.run(t)
	defer cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrStopped) || errors.Is(err, ErrGone) || book.Me() != id {
			t.Errorf("it ended with %v, and is %q", err, book.Me())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("it goes on with two ids")
	}
}
