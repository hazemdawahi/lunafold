package joining

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

const requestID = "jrq_01kdq00000000000000000zz01"

// fakeHub passes on what the two sides send. alter and lists change what one side ("new" or "on") gets to read.
type fakeHub struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	n     int // requests so far
	reqs  map[string]*joinAt
	lists []contract.Signed
	alter func(side string, v *view)
	after func(side string, lists []contract.Signed) []contract.Signed
	put   func(l contract.Signed) *contract.Error // refuses a list
	down  bool
	older bool   // it is from before the lists of machines
	lies  bool   // it knows no key any more
	other string // the id that it gives a new computer, in place of the right one
	fresh int    // how many new lists were put
}

type joinAt struct {
	v  view
	at int64
}

func newHub(t *testing.T, lists ...contract.Signed) *fakeHub {
	h := &fakeHub{t: t, reqs: map[string]*joinAt{}, lists: lists}
	h.srv = httptest.NewServer(h)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *fakeHub) client(token string) *routerapi.Client {
	return &routerapi.Client{BaseURL: h.srv.URL, Token: func(context.Context) (string, error) { return token, nil }, Attempts: 1,
		Sleep: func(context.Context, time.Duration) error { return nil }}
}

func (h *fakeHub) newest() contract.MachineList {
	var l contract.MachineList
	if len(h.lists) > 0 {
		_ = json.Unmarshal([]byte(h.lists[len(h.lists)-1].Text), &l)
	}
	return l
}

// has reports whether the newest list has so many machines.
func (h *fakeHub) has(n int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.newest().Machines) == n
}

func (h *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	fail := func(status int, code contract.ErrorCode, details map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": string(code), "retryable": false, "details": details}})
	}
	send := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	body, _ := io.ReadAll(r.Body)
	side := "on"
	if r.Header.Get("Lunafold-Claim") != "" {
		side = "new"
	}
	lists := func() {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := []contract.Signed{}
		for _, l := range h.lists {
			if l.List > after {
				out = append(out, l)
			}
		}
		if h.after != nil {
			out = h.after(side, out)
		}
		send(map[string]any{"lists": out})
	}
	putList := func() {
		var l contract.Signed
		_ = json.Unmarshal(body, &l)
		if h.put != nil {
			if e := h.put(l); e != nil {
				fail(http.StatusConflict, e.Code, e.Details)
				return
			}
		}
		if slices.Contains(textsOf(h.lists), l.Text) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if l.List != int64(len(h.lists)+1) {
			fail(http.StatusConflict, contract.CodeConflict, nil)
			return
		}
		h.lists, h.fresh = append(h.lists, l), h.fresh+1
		w.WriteHeader(http.StatusNoContent)
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	switch {
	case h.down:
		fail(http.StatusServiceUnavailable, contract.CodeInternal, nil)
	case r.URL.Path == "/v1/join-requests" && h.older:
		fail(http.StatusNotFound, contract.CodeNotFound, nil)
	case r.URL.Path == "/v1/join-requests" && len(h.lists) == 0:
		fail(http.StatusConflict, contract.CodeInvalidState, map[string]any{"state": "no_list"})
	case r.URL.Path == "/v1/join-requests":
		h.lies = false // until then
		h.n++
		id := requestID[:len(requestID)-1] + strconv.Itoa(h.n)
		h.reqs[id] = &joinAt{v: view{State: "asks", On: []string{"computer-1"}}}
		send(opened{RequestID: id, DeploymentID: signtest.Workspace, DeviceID: cmp.Or(h.other, deviceOf(id))})
	case r.URL.Path == "/v1/status":
		joins := []contract.JoinRequest{}
		for id, j := range h.reqs {
			joins = append(joins, contract.JoinRequest{RequestID: id, Via: contract.JoinViaAccount, State: contract.JoinAsks, CreatedAt: j.at})
		}
		send(map[string]any{"joins": joins})
	case r.URL.Path == "/v1/trust/token":
		var s contract.Signed
		_ = json.Unmarshal(body, &s)
		if h.lies || !slices.ContainsFunc(h.newest().Machines, func(m contract.Machine) bool { return m.ID == s.By }) || !strings.Contains(s.Text, jsonOf(r.Host)) {
			fail(http.StatusUnauthorized, contract.CodeUnauthorized, map[string]any{"reason": "not_on_list"})
			return
		}
		send(map[string]string{"token": "token of " + s.By})
	case r.URL.Path == "/v1/trust/new":
		var l contract.Signed
		_ = json.Unmarshal(body, &l)
		h.lists = []contract.Signed{l}
		w.WriteHeader(http.StatusNoContent)
	case r.URL.Path == "/v1/trust":
		lists()
	case len(parts) == 2 && parts[0] == "trust":
		putList()
	case len(parts) >= 2 && parts[0] == "join-requests" && h.reqs[parts[1]] != nil:
		j := h.reqs[parts[1]]
		switch {
		case len(parts) == 2:
			v := j.v
			if slices.ContainsFunc(h.newest().Machines, func(m contract.Machine) bool { return m.ID == deviceOf(parts[1]) }) {
				v.State = stateIn
			} else if v.Steps.No != nil {
				v.State = stateNo
			}
			if h.alter != nil {
				h.alter(side, &v)
			}
			send(v)
		case parts[2] == "trust" && r.Method == http.MethodGet:
			lists()
		case parts[2] == "trust":
			putList()
		default:
			has := map[string]bool{"commit": j.v.Steps.Commit != nil, "answer": j.v.Steps.Answer != nil, "open": j.v.Steps.Open != nil, "ready": j.v.Steps.Ready != nil, "no": j.v.Steps.No != nil}
			if has[parts[3]] {
				fail(http.StatusConflict, contract.CodeAlreadyResolved, nil)
				return
			}
			into := map[string]any{"commit": &j.v.Steps.Commit, "answer": &j.v.Steps.Answer, "open": &j.v.Steps.Open, "ready": &j.v.Steps.Ready, "no": &j.v.Steps.No}
			if err := json.Unmarshal(body, into[parts[3]]); err != nil {
				h.t.Errorf("step %s: %v", parts[3], err)
			}
			if parts[3] == "answer" {
				j.v.AnsweredBy = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			}
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		fail(http.StatusNotFound, contract.CodeNotFound, nil)
	}
}

func textsOf(lists []contract.Signed) (out []string) {
	for _, l := range lists {
		out = append(out, l.Text)
	}
	return out
}

// owner is the person in front of all of the computers: he compares the numbers.
type owner struct {
	mu      sync.Mutex
	numbers map[string]string // by the screen that shows it
	changed chan struct{}
}

func (o *owner) shows(screen, number string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.numbers[screen] = number
	close(o.changed)
	o.changed = make(chan struct{})
}

// same waits until another screen shows a number too.
func (o *owner) same(ctx context.Context, screen, number string) (bool, error) {
	for {
		o.mu.Lock()
		wait := o.changed
		for other, n := range o.numbers {
			if other != screen {
				o.mu.Unlock()
				return n == number, nil
			}
		}
		o.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

// person is the owner at one computer.
type person struct {
	o      *owner
	screen string
	sign   func(text string) (contract.Signed, error) // the yes of this computer
	no     bool                                       // says no to the list
	late   func(ctx context.Context) bool             // what goes before the button under a number; false: "Not the same"
	code   string                                     // what he types as the recovery code
	mine   func(buttons []string) int                 // his button for who comes along with the code; nil: all are his
	why    func(title string) int                     // his button for why one is taken out; nil: he lost it
	made   ed25519.PrivateKey
	keys   int // how often a yes key was made
	mu     sync.Mutex
	saw    []string
	codeNo error // what the check of the code said
	shown  string
}

func (p *person) see(texts ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.saw = append(p.saw, texts...)
}

func (p *person) sawAll() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.saw, "\n")
}

// last is what stays on the page when the program ended.
func (p *person) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.saw) == 0 {
		return ""
	}
	return p.saw[len(p.saw)-1]
}

func (p *person) Show(ctx context.Context, s yes.Screen) (int, error) {
	p.see(append([]string{s.Title}, s.Lines...)...)
	if strings.HasPrefix(s.Buttons[0], "Take out ") {
		if p.mine != nil {
			return p.mine(s.Buttons), nil
		}
		return len(s.Buttons) - 1, nil
	}
	if strings.HasPrefix(s.Title, "Take out ") {
		if p.why != nil {
			return p.why(s.Title), nil
		}
		return 1, nil // "It is lost or broken now"
	}
	number := ""
	if len(s.Buttons) == 2 {
		number = s.Title
	}
	if number == "" {
		if p.code != "" {
			return 0, nil // "Use your recovery code"
		}
		<-ctx.Done()
		return 0, yes.ErrClosed
	}
	p.o.shows(p.screen, number)
	same, err := p.o.same(ctx, p.screen, number)
	switch {
	case err != nil:
		return 0, err
	case !same || p.late != nil && !p.late(ctx):
		return 1, nil // "Not the same"
	}
	return 0, ctx.Err()
}

func (p *person) ShowCode(_ context.Context, code string) error {
	p.shown = code
	return nil
}

func (p *person) Code(ctx context.Context, title string, _ []string, check func(string) error) error {
	p.see(title)
	if p.code == "" {
		<-ctx.Done()
		return yes.ErrClosed
	}
	if p.codeNo = check(p.code); p.codeNo != nil {
		return yes.ErrClosed
	}
	return nil
}

func (p *person) MakeKey(context.Context, yes.Who) (contract.MachineYes, error) {
	p.keys++
	public, private, err := ed25519.GenerateKey(rand.Reader)
	p.made = private
	return contract.MachineYes{Kind: contract.YesPassword, Key: base64.RawURLEncoding.EncodeToString(public)}, err
}

func (p *person) Change(ctx context.Context, d *signing.Disk, q yes.Question, change func(*contract.MachineList) error) error {
	p.see(q.Lines...)
	for _, line := range q.Lines {
		if _, after, ok := strings.Cut(line, " show "); ok {
			number := strings.TrimSuffix(after, " too? If not, say No.")
			p.o.shows(p.screen, number)
			if same, err := p.o.same(ctx, p.screen, number); err != nil {
				return err
			} else if !same {
				return yes.ErrNo
			}
		}
	}
	return d.Change(ctx, change, func(_ context.Context, text string) (contract.Signed, error) {
		if p.no {
			return contract.Signed{}, yes.ErrNo
		}
		return p.sign(text)
	})
}

func (p *person) Tell(text string, more ...string) {
	p.see(strings.Join(append([]string{text}, more...), "\n"))
}
func (p *person) End(text string) { p.see(text) }

// fast goes on without waiting; its clock moves by what it would have waited, times scale.
func fast(scale int) clock {
	var mu sync.Mutex
	at := time.UnixMilli(1798600000000)
	return clock{func() time.Time { mu.Lock(); defer mu.Unlock(); return at }, func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		at = at.Add(d * time.Duration(scale))
		mu.Unlock()
		time.Sleep(time.Millisecond)
		return ctx.Err()
	}}
}

// pair is a computer that is on and a new one, with a hub between them.
type pair struct {
	t       *testing.T
	w       *signtest.World
	hub     *fakeHub
	on, new *Computer
	onP     *person
	newP    *person
	token   string
	said    []string
}

func newPair(t *testing.T) *pair {
	w := signtest.New(t, contract.KindComputer)
	first, err := w.M[0].Newest()
	if err != nil {
		t.Fatal(err)
	}
	p := &pair{t: t, w: w, hub: newHub(t, first)}
	o := &owner{numbers: map[string]string{}, changed: make(chan struct{})}
	p.onP = &person{o: o, screen: "on", sign: func(text string) (contract.Signed, error) { return w.Sign(0, contract.PurposeList, text) }}
	api := p.hub.client(w.M[0].ID)
	w.M[0].Hub = api
	var mu sync.Mutex
	say := func(s string) { mu.Lock(); p.said = append(p.said, s); mu.Unlock() }
	p.on = &Computer{API: api, Dir: w.M[0].Dir, Disk: w.M[0].Disk, Ask: p.onP, Say: say, clock: fast(0)}
	p.newP = &person{o: o, screen: "new"}
	dir := t.TempDir()
	p.new = &Computer{API: p.hub.client(""), Dir: dir, Disk: signing.Open(dir), Ask: p.newP, Say: say, clock: fast(0),
		KeepToken: func(_ context.Context, token string) error { p.token = token; return nil }}
	return p
}

// again forgets the numbers that the screens showed: a new question.
func (p *pair) again() {
	p.onP.o.mu.Lock()
	defer p.onP.o.mu.Unlock()
	p.onP.o.numbers = map[string]string{}
}

// run lets both sides go until they are done.
func (p *pair) run(withCode bool) (came Came, newErr, onErr error) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan struct{})
	n := p.hub.n + 1
	go func() {
		defer close(done)
		if withCode {
			return
		}
		id := requestID[:len(requestID)-1] + strconv.Itoa(n)
		for ctx.Err() == nil {
			p.hub.mu.Lock()
			j := p.hub.reqs[id]
			there := j != nil && (j.v.Steps.Commit != nil || j.v.Steps.No != nil)
			p.hub.mu.Unlock()
			if there {
				break
			}
			time.Sleep(time.Millisecond)
		}
		onErr = p.on.LetIn(ctx, id)
	}()
	came, newErr = p.new.Join(ctx, Wanted{AccountProof: "proof", Name: "My-PC", OS: "windows", Arch: "amd64", AppVersion: "0.1.3"}, withCode)
	<-done
	if ctx.Err() != nil {
		p.t.Fatalf("it hung: new %v, on %v", newErr, onErr)
	}
	return came, newErr, onErr
}

// nobodyIn: this computer is on no list, has no token, and no computer of the owner took a list that is not his.
func (p *pair) nobodyIn() {
	p.t.Helper()
	if p.new.Disk.Me() != "" || p.token != "" {
		p.t.Error("the new computer came in")
	}
	if n := len(p.on.Disk.List().Machines); n != 1 {
		p.t.Errorf("the list of the computer that is on has %d machines", n)
	}
}

func stopIs(t *testing.T, err error, code, words string) {
	t.Helper()
	var s *Stop
	if !errors.As(err, &s) {
		t.Fatalf("got %v, want a stop with %q", err, code)
	}
	if s.Code != code || !strings.Contains(s.What, words) {
		t.Errorf("got %q %q, want %q with %q", s.Code, s.What, code, words)
	}
}

func jsonOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprint(err))
	}
	return string(b)
}

// copyKeys takes the keys of a computer along and nothing else, as a run that was cut leaves them.
func copyKeys(from, to string) error {
	if err := os.MkdirAll(filepath.Join(to, "trust"), 0o700); err != nil {
		return err
	}
	for _, name := range []string{"trust/key", "values/key"} {
		b, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(to, name)), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(to, name+".new"), b, 0o600); err != nil {
			return err
		}
	}
	return nil
}
