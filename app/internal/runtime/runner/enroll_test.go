package runner

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/testnet"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
)

const (
	addCode   = "lfe_FAKE0code0of0this0add0000000000000000000000"
	otherCode = "lfe_FAKE1code1of1a1newer1add1111111111111111111"
)

// addHub is the hub's side of POST /v1/enroll as auth.md §3.1 has it, for codes of a line, with a clock of its own.
type addHub struct {
	mu    sync.Mutex
	now   time.Time
	codes map[string]*addHubCode
	// older is a hub from before claims: the first request spends the code.
	older bool
	// silent is a hub that names no time: neither its own nor how long to wait.
	silent bool
	// server is the name of a server that the hub has already.
	server string
	// yesAfter is after how many 202 the owner says yes; noAfter the same for a no; 0: never.
	yesAfter, noAfter int

	asked   []contract.EnrollRequest
	waits   int // how many 202
	servers int
	token   string // the only one that counts
}

// addHubWord is the word that this hub drew for a line.
func addHubWord(code string) string {
	return map[string]string{addCode: "K7QM", otherCode: "W2XY"}[code]
}

type addHubCode struct {
	expires       time.Time
	claim         string
	yes, no, gone bool
	in            bool
}

func (h *addHub) enroll(req contract.EnrollRequest) (routerapi.EnrollAnswer, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.asked = append(h.asked, req)
	ans := routerapi.EnrollAnswer{At: h.now.Truncate(time.Second)} // as the Date header has it
	if h.silent {
		ans.At = time.Time{}
	}
	c := h.codes[req.Code]
	switch {
	case c == nil || c.gone || c.claim != "" && c.claim != req.Claim || !c.in && !c.yes && !h.now.Before(c.expires):
		return ans, contract.NewError(contract.CodeCodeInvalid, "this code is not valid")
	case h.server != "":
		return ans, contract.NewError(contract.CodeAlreadyExists, "this hub has a server already: "+h.server).WithDetails(map[string]any{"name": h.server})
	case h.older:
		c.gone = true
	case !c.in && !c.yes:
		c.claim = req.Claim
		h.waits++
		c.yes, c.no = h.waits == h.yesAfter, h.waits == h.noAfter
		c.gone = c.no
		ans.Waiting = &contract.EnrollWaitingResponse{Waiting: true, Word: addHubWord(req.Code), RetryAfterMs: 2500, ExpiresAt: c.expires.UnixMilli()}
		if h.silent {
			ans.Waiting.RetryAfterMs = 0
		}
		return ans, nil
	}
	if !c.in {
		c.in = true
		h.servers++
	}
	h.token = fmt.Sprintf("lfd_FAKE-token-%d", len(h.asked))
	ans.Server = &contract.EnrollResponse{DeploymentID: "dep_1", Device: contract.Device{DeviceID: fmt.Sprintf("dev_%d", h.servers)}, Token: h.token}
	return ans, nil
}

// addServer is a server that uses a code: its state folder, its clock and what its runner keeps.
type addServer struct {
	t     *testing.T
	hub   *addHub
	dir   string
	clock time.Time
	// ask is how a request reaches the hub (default: the hub itself).
	ask func(contract.EnrollRequest) (routerapi.EnrollAnswer, error)
	// waited are the pauses between two requests; onWait runs in each, on the server's side.
	waited []time.Duration
	onWait func()
	// write replaces config.WriteFileAtomic, and kill ends the process at its kill-th step (0: never).
	write      func(path string, data []byte, mode os.FileMode) error
	kill, step int
	stop       context.CancelFunc
	token      string // what the caller of Run keeps
	log        bytes.Buffer
}

func newAddServer(t *testing.T, hub *addHub) *addServer {
	start := time.UnixMilli(1_797_431_465_250)
	hub.now = start
	if hub.codes == nil {
		hub.codes = map[string]*addHubCode{addCode: {expires: start.Add(time.Hour)}, otherCode: {expires: start.Add(3 * time.Hour)}}
	}
	return &addServer{t: t, hub: hub, dir: filepath.Join(t.TempDir(), "state"), clock: start, ask: hub.enroll}
}

// died counts a step of the process and tells whether it was killed there.
func (s *addServer) died() bool {
	s.step++
	if s.kill > 0 && s.step > s.kill {
		s.t.Fatalf("a killed process went on")
	}
	if s.step != s.kill {
		return false
	}
	s.stop()
	return true
}

var errKilled = errors.New("killed")

// start runs the process once: Run, and then its caller, which keeps the token.
func (s *addServer) start(code string) error {
	s.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s.stop = stop
	write := s.write
	if write == nil {
		write = config.WriteFileAtomic
	}
	e := &Enrollment{Dir: s.dir, Hostname: "build-box.example.com", Clock: s, Log: slog.New(slog.NewTextHandler(&s.log, nil)),
		Enroll: func(ctx context.Context, code, claim, hostname string) (routerapi.EnrollAnswer, error) {
			if raw, err := os.ReadFile(filepath.Join(s.dir, "claim")); err != nil || string(raw) != claim {
				s.t.Fatalf("asked with a claim that is not on the disk: %v", err)
			}
			hash := contract.SHA256Hex([]byte(code))
			if w := s.who(); w != (Who{State: WhoConnecting, Device: w.Device, CodeHash: hash}) &&
				w != (Who{State: WhoAsks, Word: addHubWord(code), Device: w.Device, CodeHash: hash, ExpiresAt: w.ExpiresAt}) {
				s.t.Fatalf("while it asks, who says %+v", w)
			}
			if s.died() {
				return routerapi.EnrollAnswer{}, ctx.Err()
			}
			ans, err := s.ask(contract.EnrollRequest{Code: code, Claim: claim, Hostname: hostname})
			if s.died() {
				return routerapi.EnrollAnswer{}, ctx.Err()
			}
			return ans, err
		},
		write: func(path string, data []byte, mode os.FileMode) error {
			if s.died() {
				return errKilled
			}
			if err := write(path, data, mode); err != nil {
				return err
			}
			if s.died() {
				return errKilled
			}
			return nil
		}}
	res, err := e.Run(ctx, code)
	if err != nil {
		if res.Token != "" {
			s.t.Fatalf("a token beside the error %v", err)
		}
		s.secretFree(err.Error())
		return err
	}
	if who := s.who(); who != (Who{State: WhoConnected, Device: res.Device.DeviceID, CodeHash: contract.SHA256Hex([]byte(code))}) {
		s.t.Fatalf("the token is about to be kept while who says %+v", who)
	}
	if s.died() {
		return errKilled
	}
	s.token = res.Token
	s.secretFree("")
	return nil
}

func (s *addServer) who() Who {
	s.t.Helper()
	w, err := ReadWho(s.dir)
	if err != nil {
		s.t.Fatalf("no who: %v", err)
	}
	return w
}

// secretFree checks that no code, claim or token is in the log, in text or in who.
func (s *addServer) secretFree(text string) {
	s.t.Helper()
	claim, _ := os.ReadFile(filepath.Join(s.dir, "claim"))
	who, _ := os.ReadFile(filepath.Join(s.dir, "who"))
	for _, secret := range []string{addCode, otherCode, string(claim), "lfd_FAKE"} {
		if secret != "" && strings.Contains(s.log.String()+text+string(who), secret) {
			s.t.Fatalf("a secret in the log, an error or who: %s\n%s\n%s", s.log.String(), text, who)
		}
	}
}

// The server is its own clock. A wait moves its time and the hub's at once, and nothing else does.
func (s *addServer) Now() time.Time { return s.clock }

func (s *addServer) NewTimer(d time.Duration) contract.Timer {
	fired := make(chan time.Time, 1)
	if s.died() {
		return addTimer(fired)
	}
	s.waited = append(s.waited, d)
	s.clock = s.clock.Add(d)
	s.hub.mu.Lock()
	s.hub.now = s.hub.now.Add(d)
	s.hub.mu.Unlock()
	if s.onWait != nil {
		s.onWait()
	}
	fired <- s.clock
	return addTimer(fired)
}

func (s *addServer) NewTicker(time.Duration) contract.Ticker { panic("not used") }

type addTimer chan time.Time

func (t addTimer) C() <-chan time.Time      { return t }
func (t addTimer) Stop() bool               { return true }
func (t addTimer) Reset(time.Duration) bool { panic("not used") }

func contractFile(t *testing.T, name ...string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "..", "..", "contracts"}, name...)...))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// install.sh reads these words and lines (machine.md §6.5).
func TestWhoSpeaksTheContractsWords(t *testing.T) {
	_, text, _ := strings.Cut(string(contractFile(t, "machine.md")), "\n### 6.5 ")
	text, _, _ = strings.Cut(text, "\n### ")
	_, text, _ = strings.Cut(text, "|---|---|")
	var states []string
	for _, m := range regexp.MustCompile("(?m)^\\| `([a-z]+)` \\|").FindAllStringSubmatch(text, -1) {
		states = append(states, m[1])
	}
	if want := []string{WhoConnecting, WhoAsks, WhoConnected, WhoRefused, WhoExpired}; !slices.Equal(states, want) {
		t.Fatalf("the contract has %q, the runner %q", states, want)
	}
	if got := (Who{State: WhoAsks, Word: "K7QM", CodeHash: "ab", ExpiresAt: 5}).String(); got != "state=asks\nword=K7QM\ndevice=\n" {
		t.Fatalf("%q", got)
	}
	if got := (Who{State: WhoConnected, Device: "dev_1"}).String(); got != "state=connected\nword=\ndevice=dev_1\n" {
		t.Fatalf("%q", got)
	}
	if _, err := ReadWho(t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nothing there yet: %v", err)
	}
}

// A pasted line: the word stands there until the owner's yes, and the first request already has the claim of the disk.
func TestEnrollmentWaitsForTheOwnersYes(t *testing.T) {
	hub := &addHub{yesAfter: 3}
	s := newAddServer(t, hub)
	word := ""
	s.onWait = func() {
		w := s.who()
		if word = w.Word; w.State != WhoAsks || word != addHubWord(addCode) || w.Device != "" {
			t.Fatalf("while the owner thinks: %+v", w)
		}
	}
	if err := s.start(addCode); err != nil {
		t.Fatal(err)
	}
	if hub.servers != 1 || s.token != hub.token || word == "" {
		t.Fatalf("%d servers, token %q of %q, word %q", hub.servers, s.token, hub.token, word)
	}
	if !slices.Equal(s.waited, slices.Repeat([]time.Duration{2500 * time.Millisecond}, 3)) {
		t.Fatalf("waited %v", s.waited)
	}
	for _, req := range hub.asked {
		if raw, err := base64.RawURLEncoding.DecodeString(req.Claim); err != nil || len(raw) != 32 || req.Claim != hub.asked[0].Claim || req.Hostname != "build-box" {
			t.Fatalf("asked %+v", req)
		}
	}
	for _, name := range []string{"claim", "who"} {
		if st, err := os.Stat(filepath.Join(s.dir, name)); err != nil || st.Mode() != 0o600 {
			t.Fatalf("%s: %v %v", name, st, err)
		}
	}
	// Two servers never have the same claim.
	other := newAddServer(t, &addHub{yesAfter: 1})
	if err := other.start(addCode); err != nil || other.hub.asked[0].Claim == hub.asked[0].Claim {
		t.Fatalf("the second server: %v", err)
	}
}

// The process is killed at each of its steps, and once more at each step of the next start: before and after every file it
// writes, every request, in every wait, and before it keeps its token. It always ends as one server with the token that counts.
func TestEnrollmentSurvivesAKillAtEveryStep(t *testing.T) {
	// run tells whether the last of the kills had a step to happen at.
	run := func(t *testing.T, kills ...int) (reached bool) {
		t.Helper()
		hub := &addHub{yesAfter: 2}
		s := newAddServer(t, hub)
		if err := os.Mkdir(s.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		s.write = os.WriteFile // no flush to the disk: these are thousands of files
		for i := 0; s.token == ""; i++ {
			s.kill, s.step = 0, 0
			if i < len(kills) {
				s.kill = kills[i]
			}
			err := s.start(addCode)
			if err != nil && s.step != s.kill {
				t.Fatalf("killed at %v: start %d: %v", kills, i, err)
			}
			reached = err != nil && i == len(kills)-1 || reached
		}
		if hub.servers != 1 || s.token != hub.token || s.who().State != WhoConnected {
			t.Fatalf("killed at %v: %d servers, token %q of %q, %+v", kills, hub.servers, s.token, hub.token, s.who())
		}
		for _, req := range hub.asked {
			if req.Claim != hub.asked[0].Claim {
				t.Fatalf("killed at %v: another claim after a restart", kills)
			}
		}
		if len(hub.asked) > 3+len(kills) {
			t.Fatalf("killed at %v: %d requests", kills, len(hub.asked))
		}
		return reached
	}
	steps := 0
	for run(t, steps+1) {
		steps++
		first := steps
		t.Run(fmt.Sprint("step ", first), func(t *testing.T) {
			t.Parallel()
			for second := 1; run(t, first, second); second++ {
			}
		})
	}
	if steps != 17 { // before and after each of 4 writes and 3 requests, in 2 waits, and before the token
		t.Fatalf("%d steps", steps)
	}
}

// Two answers in a row get lost before the word, and twenty after the yes.
func TestEnrollmentAsksAgainForALostAnswer(t *testing.T) {
	hub := &addHub{yesAfter: 4}
	s := newAddServer(t, hub)
	s.ask = func(req contract.EnrollRequest) (routerapi.EnrollAnswer, error) {
		ans, err := hub.enroll(req)
		if n := len(hub.asked); n <= 2 || n > 4 && n <= 24 {
			return routerapi.EnrollAnswer{}, errors.New("connection reset by peer")
		}
		return ans, err
	}
	if err := s.start(addCode); err != nil {
		t.Fatal(err)
	}
	if hub.servers != 1 || s.token != hub.token || len(hub.asked) != 25 {
		t.Fatalf("%d servers, token %q of %q, %d requests", hub.servers, s.token, hub.token, len(hub.asked))
	}
	limit, sum, most := time.Second, time.Duration(0), time.Duration(0)
	for i, d := range s.waited {
		if i == 2 || i == 3 { // the word: as long as the hub says, and then a short pause comes first again
			if limit = time.Second; d != 2500*time.Millisecond {
				t.Fatalf("wait %d of %v", i+1, s.waited)
			}
			continue
		}
		if d < 0 || d > limit {
			t.Fatalf("wait %d of %v, at most %v", i+1, s.waited, limit)
		}
		sum, most, limit = sum+d, most+limit, min(2*limit, 30*time.Second)
	}
	// 22 pauses that grow, each a random part of its limit: by chance these two never happen.
	if sum <= 22*time.Second || sum == most {
		t.Fatalf("waited %v", s.waited)
	}
	if n := strings.Count(s.log.String(), "connection reset"); n != 2 {
		t.Fatalf("the same failure is told %d times, once for each time that the hub went away:\n%s", n, s.log.String())
	}
}

// The end of a code is final for this server, also after a restart. A clock that is wrong, or jumps in the middle, neither
// ends it earlier nor takes a no for the end of the hour.
func TestEnrollmentEndsOnlyWithTheHub(t *testing.T) {
	const year = 365 * 24 * time.Hour
	for name, tc := range map[string]struct {
		off    time.Duration // how far the server's clock is off at the start
		jumps  time.Duration // and how far it jumps, there and back, between two requests
		silent bool
	}{
		"right": {}, "behind": {off: -2 * time.Hour}, "ahead": {off: 2 * time.Hour}, "jumps": {jumps: 10 * year}, "no time from the hub": {silent: true},
	} {
		for _, end := range []struct {
			noAfter int
			asked   int
			err     error
			state   string
		}{{0, 1441, ErrExpired, WhoExpired}, {4, 5, ErrRefused, WhoRefused}} {
			if tc.silent && end.noAfter == 0 {
				end.asked = 1201 // every enrollAskIntervalMs
			}
			t.Run(name+", "+end.state, func(t *testing.T) {
				t.Parallel()
				hub := &addHub{noAfter: end.noAfter, silent: tc.silent}
				s := newAddServer(t, hub)
				s.clock = s.clock.Add(tc.off)
				jump := tc.jumps
				s.onWait = func() {
					s.clock = s.clock.Add(jump)
					jump = -jump
				}
				if err := s.start(addCode); !errors.Is(err, end.err) {
					t.Fatalf("%v after %d requests", err, len(hub.asked))
				}
				if who := s.who(); who != (Who{State: end.state, CodeHash: contract.SHA256Hex([]byte(addCode))}) || len(hub.asked) != end.asked {
					t.Fatalf("%+v after %d requests", who, len(hub.asked))
				}
				// Docker starts it again: the hub hears nothing.
				for range 3 {
					if err := s.start(addCode); !errors.Is(err, end.err) || len(hub.asked) != end.asked {
						t.Fatalf("again: %v, %d requests", err, len(hub.asked))
					}
				}
				// Another code is a new question, with the claim of this server and another word.
				old := hub.codes[addCode].claim
				hub.noAfter, hub.yesAfter = 0, hub.waits+1
				s.onWait = func() {
					if w := s.who(); w.State != WhoAsks || w.Word != addHubWord(otherCode) || w.Device != "" {
						t.Fatalf("the new word: %+v", w)
					}
				}
				if err := s.start(otherCode); err != nil || s.token != hub.token || hub.codes[otherCode].claim != old {
					t.Fatalf("another code: %v", err)
				}
			})
		}
	}
}

// The runner was away when the hour ended, or when the owner said yes in time.
func TestEnrollmentComesBackAfterTheHour(t *testing.T) {
	for _, yes := range []bool{false, true} {
		hub := &addHub{}
		s := newAddServer(t, hub)
		s.kill = 11 // in the second wait
		if err := s.start(addCode); !errors.Is(err, context.Canceled) || s.who().State != WhoAsks || len(hub.asked) != 2 {
			t.Fatalf("%v, %+v, %d requests", err, s.who(), len(hub.asked))
		}
		hub.codes[addCode].yes = yes
		hub.now = hub.now.Add(65 * time.Minute)
		s.kill, s.clock = 0, s.clock.Add(-24*time.Hour)
		s.ask = func(req contract.EnrollRequest) (routerapi.EnrollAnswer, error) {
			if w := s.who(); w.State != WhoAsks {
				t.Fatalf("the restart took the word away: %+v", w)
			}
			return hub.enroll(req)
		}
		err := s.start(addCode)
		if yes && (err != nil || s.token != hub.token) || !yes && !errors.Is(err, ErrExpired) || len(hub.asked) != 3 {
			t.Fatalf("yes %v: %v, %d requests", yes, err, len(hub.asked))
		}
	}
}

// Nothing is asked with a claim that is not on the disk, and what could not be kept is asked for again.
func TestEnrollmentOnAFullDisk(t *testing.T) {
	hub := &addHub{yesAfter: 1}
	s := newAddServer(t, hub)
	full := ""
	s.write = func(path string, data []byte, mode os.FileMode) error {
		if strings.Contains(filepath.Base(path)+string(data), full) {
			return &os.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
		}
		return config.WriteFileAtomic(path, data, mode)
	}
	for _, tc := range []struct {
		full  string
		asked int // requests so far
	}{{"claim", 0}, {WhoConnecting, 0}, {WhoAsks, 1}, {WhoConnected, 2}} {
		full = tc.full
		if err := s.start(addCode); !errors.Is(err, syscall.ENOSPC) || len(hub.asked) != tc.asked || s.token != "" {
			t.Fatalf("no room for %s: %v, %d requests, token %q", tc.full, err, len(hub.asked), s.token)
		}
		if _, err := ReadWho(s.dir); tc.asked == 0 && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("no room for %s: who: %v", tc.full, err)
		}
	}
	s.write = nil
	if err := s.start(addCode); err != nil || hub.servers != 1 || s.token != hub.token || hub.asked[0].Claim != hub.asked[2].Claim {
		t.Fatalf("with room: %v, %d servers", err, hub.servers)
	}

	// A last word that cannot be kept is one all the same.
	hub = &addHub{noAfter: 1}
	s = newAddServer(t, hub)
	full = WhoRefused
	s.write = func(path string, data []byte, mode os.FileMode) error {
		if strings.Contains(string(data), full) {
			return syscall.ENOSPC
		}
		return config.WriteFileAtomic(path, data, mode)
	}
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("a no that cannot be kept: %v", err)
	}

	// A disk that cannot read the claim now says nothing about it: here a link to itself.
	s = newAddServer(t, &addHub{})
	if err := errors.Join(os.Mkdir(s.dir, 0o700), os.Symlink("claim", filepath.Join(s.dir, "claim"))); err != nil {
		t.Fatal(err)
	}
	if err := s.start(addCode); err == nil || len(s.hub.asked) != 0 {
		t.Fatalf("a claim that cannot be read: %v, %d requests", err, len(s.hub.asked))
	}
}

// A file that was damaged does not hold the server up for longer than the code.
func TestEnrollmentWithDamagedFiles(t *testing.T) {
	hub := &addHub{noAfter: 1}
	s := newAddServer(t, hub)
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"claim": "half of a cla", "who": `{"state":"refu`} {
		if err := os.WriteFile(filepath.Join(s.dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || !claimRE.MatchString(hub.asked[0].Claim) {
		t.Fatalf("%v with the claim %q", err, hub.asked[0].Claim)
	}
	hub.yesAfter = 2
	if err := s.start(otherCode); err != nil || s.token != hub.token {
		t.Fatalf("the next code: %v", err)
	}
}

// A hub from before claims enrolls as it always did; its code works once.
func TestEnrollmentWithAnOlderHub(t *testing.T) {
	hub := &addHub{older: true}
	s := newAddServer(t, hub)
	if err := s.start(addCode); err != nil || s.token != hub.token || len(hub.asked) != 1 || len(s.waited) != 0 {
		t.Fatalf("%v, %d requests", err, len(hub.asked))
	}
	hub = &addHub{older: true}
	s = newAddServer(t, hub)
	s.ask = func(req contract.EnrollRequest) (routerapi.EnrollAnswer, error) {
		ans, err := hub.enroll(req)
		if len(hub.asked) == 1 {
			return routerapi.EnrollAnswer{}, errors.New("connection reset by peer")
		}
		return ans, err
	}
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || len(hub.asked) != 2 {
		t.Fatalf("a lost answer: %v, %d requests", err, len(hub.asked))
	}
}

// The hub has another server, or knows this one no more: both are a no, also when the hour of the code is long over.
func TestEnrollmentIsNotLetIn(t *testing.T) {
	hub := &addHub{server: "lab-2"}
	s := newAddServer(t, hub)
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "lab-2") || s.who().State != WhoRefused || len(hub.asked) != 1 {
		t.Fatalf("another server is there: %v, %+v", err, s.who())
	}

	hub = &addHub{yesAfter: 1}
	s = newAddServer(t, hub)
	s.onWait = func() { hub.server, hub.now = "lab-2", hub.now.Add(time.Hour) } // after the yes, which still counts
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || s.who().State != WhoRefused || len(hub.asked) != 2 {
		t.Fatalf("another server came first: %v, %+v", err, s.who())
	}

	hub = &addHub{yesAfter: 1}
	s = newAddServer(t, hub)
	if err := s.start(addCode); err != nil {
		t.Fatal(err)
	}
	hub.codes[addCode].gone = true // its first hello spent the code, and then the owner removed it
	hub.now = hub.now.Add(48 * time.Hour)
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || s.who().State != WhoRefused || s.who().Device != "dev_1" {
		t.Fatalf("removed: %v, %+v", err, s.who())
	}
	// A new line, and a no: this server was in once, so install.sh takes nothing away (machine.md §6.5).
	hub.now, hub.noAfter = s.clock, hub.waits+1
	s.onWait = func() {
		if w := s.who(); w.State != WhoAsks || w.Device != "dev_1" {
			t.Fatalf("a new line: %+v", w)
		}
	}
	if err := s.start(otherCode); !errors.Is(err, ErrRefused) || s.who().Device != "dev_1" {
		t.Fatalf("a new line and a no: %v, %+v", err, s.who())
	}
}

// Right after a container was started with a new code, the file still has what the hub said about the older one.
func TestWhoNowIsAboutTheCodeOfThisContainer(t *testing.T) {
	dir := t.TempDir()
	if _, err := WhoNow(dir, addCode); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nothing there yet: %v", err)
	}
	e := &Enrollment{Dir: dir}
	for _, was := range []Who{{State: WhoAsks, Word: "K7QM", ExpiresAt: 5}, {State: WhoConnected, Device: "dev_1"}, {State: WhoRefused, Device: "dev_1"}, {State: WhoExpired}} {
		was.CodeHash = contract.SHA256Hex([]byte(addCode))
		if err := e.save(was); err != nil {
			t.Fatal(err)
		}
		for code, want := range map[string]Who{addCode: was, "": was, otherCode: {State: WhoConnecting, Device: was.Device}} {
			if got, err := WhoNow(dir, code); err != nil || got != want {
				t.Errorf("%s, asked with the code %q: %+v, %v", was.State, code, got, err)
			}
		}
	}
}

// The hub greets a server, or refuses its last token, without a code: `runner who` tells it as the answer to the code that
// this container has, also for a server from before that kept no who.
func TestSaveWhoIsAboutTheCodeOfThisContainer(t *testing.T) {
	for _, code := range []string{"", addCode} {
		dir := t.TempDir()
		for _, step := range []struct {
			state, device string
			want          Who
		}{{WhoConnected, "dev_1", Who{State: WhoConnected, Device: "dev_1"}}, {WhoRefused, "", Who{State: WhoRefused, Device: "dev_1"}}, {WhoConnected, "dev_2", Who{State: WhoConnected, Device: "dev_2"}}} {
			if err := SaveWho(dir, step.state, step.device, code); err != nil {
				t.Fatal(err)
			}
			got, err := WhoNow(dir, code)
			if got.CodeHash = ""; err != nil || got != step.want {
				t.Errorf("with the code %q: %+v, %v, want %+v", code, got, err, step.want)
			}
		}
		// Each greeting of a hub comes here: the same one again writes nothing.
		was, err := os.Stat(filepath.Join(dir, "who"))
		if err != nil {
			t.Fatal(err)
		}
		if err := SaveWho(dir, WhoConnected, "dev_2", code); err != nil {
			t.Fatal(err)
		}
		if is, err := os.Stat(filepath.Join(dir, "who")); err != nil || !os.SameFile(was, is) {
			t.Errorf("the same who was written again: %v", err)
		}
	}
}

func TestDeviceNameOfAHost(t *testing.T) {
	for host, want := range map[string]string{
		"build-box": "build-box", "build-box.example.com": "build-box", "Büro_1": "B-ro_1", "Tap Yes to finish": "Tap-Yes-to-finish", "a/b\n\x1b[31m": "a-b---31m",
		"": "", ".example.com": "", "\xff\xfe": "--", "x" + strings.Repeat("ab", 40): "x" + strings.Repeat("ab", 15) + "a",
		strings.Repeat("ü", 40): strings.Repeat("-", 32),
	} {
		if got := deviceName(host); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
	}
}

// The same over HTTP, through the calls that the runner makes: cut connections, pages of somebody in between and a hub in
// trouble are no answers, and the hub's Date tells the end of the hour from a no.
func TestEnrollmentOverHTTP(t *testing.T) {
	hub := &addHub{noAfter: 3}
	s := newAddServer(t, hub)
	s.clock = s.clock.Add(-5 * time.Hour)
	page := func(status int, kind, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	trouble := []http.HandlerFunc{
		page(200, "text/html", "<h1>Welcome to the hotel</h1>"), page(401, "text/html", "sign in first"), page(403, "text/html; charset=UTF-8", "error 1010"),
		page(409, "text/plain", "already_exists"), page(500, "application/json", `{"error":{"code":"internal","message":"unexpected router error","retryable":true}}`),
		page(503, "application/json", "{"), page(201, "application/json", `{"deploymentId":"dep_1","tok`), page(201, "application/json", `{}`),
		page(201, "application/json", `{"token":"not a token"}`),
	}
	calls := 0
	mux := http.NewServeMux() // another path is no question to this hub: a late client of an earlier test's port asks for one
	mux.HandleFunc("POST /v1/enroll", func(w http.ResponseWriter, r *http.Request) {
		hub.mu.Lock()
		n, date := calls, hub.now
		calls++
		hub.mu.Unlock()
		if n < len(trouble) {
			trouble[n](w, r)
			return
		}
		var req contract.EnrollRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Header.Get("Authorization") != "" {
			t.Errorf("asked with the token %q: %v", r.Header.Get("Authorization"), err)
		}
		ans, err := hub.enroll(req)
		if n%2 == 0 { // the hub heard it, and the answer gets lost
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Date", date.UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Type", "application/json")
		var ce *contract.Error
		switch {
		case errors.As(err, &ce):
			w.WriteHeader(ce.Status)
			_ = json.NewEncoder(w).Encode(contract.ErrorResponse{Error: ce.Body()})
		case ans.Waiting != nil:
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(ans.Waiting)
		default:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(ans.Server)
		}
	})
	api := &routerapi.Client{BaseURL: testnet.NewServer(t, mux).URL}
	s.ask = func(req contract.EnrollRequest) (routerapi.EnrollAnswer, error) {
		req.AppVersion, req.OS, req.Arch = "0.2.0", contract.OSLinux, contract.ArchAMD64
		return api.EnrollServer(context.Background(), req)
	}
	if err := s.start(addCode); !errors.Is(err, ErrRefused) || len(hub.asked) < 4 {
		t.Fatalf("a no: %v after %d requests", err, len(hub.asked))
	}
	hub.yesAfter = hub.waits + 3
	if err := s.start(otherCode); err != nil || hub.servers != 1 || s.token != hub.token {
		t.Fatalf("a yes: %v, %d servers, token %q of %q", err, hub.servers, s.token, hub.token)
	}
	for _, req := range hub.asked {
		if req.Claim != hub.asked[0].Claim || req.AppVersion != "0.2.0" {
			t.Fatalf("asked %+v", req)
		}
	}

	// The hour ends while the owner does nothing; the clock of this server is five hours behind.
	hub.codes[addCode] = &addHubCode{expires: hub.now.Add(20 * time.Second)}
	hub.yesAfter, hub.noAfter = 0, 0
	s.dir = filepath.Join(t.TempDir(), "state")
	if err := s.start(addCode); !errors.Is(err, ErrExpired) || s.who().State != WhoExpired {
		t.Fatalf("the hour: %v, %+v", err, s.who())
	}
}
