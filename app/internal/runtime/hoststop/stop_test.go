package hoststop

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hostfacts"
)

const (
	order1 = "pwr_01m3f0e8y8fyaaajtar921sh9e"
	order2 = "pwr_01m3f0e8y8fyaaajtar921sh9f"
)

// server is a Stopper with stand-ins: what it told the hub, and a helper on the host that gives the answers in turn, the
// last one for ever. "" is no answer.
type server struct {
	*Stopper
	t       *testing.T
	f       *folders
	mu      sync.Mutex
	told    []contract.OffState
	resumed int
	asked   []string // verb and when
	offset  time.Duration
	unknown bool // the hub's clock

	programs []contract.PowerProgram
	drain    func(ctx context.Context)
}

func newServer(t *testing.T, answers ...string) *server {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "control")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &server{t: t, f: newFolders("demo"), drain: func(context.Context) {}}
	s.Stopper = New(Options{Folders: s.f, Meter: s.f.m, ControlDir: dir,
		Offset:   func() (time.Duration, bool) { return s.offset, !s.unknown },
		Tell:     func(st contract.OffState) { s.mu.Lock(); s.told = append(s.told, st); s.mu.Unlock() },
		Drain:    func(ctx context.Context) { s.drain(ctx) },
		Resume:   func() { s.mu.Lock(); s.resumed++; s.mu.Unlock() },
		Programs: func() []contract.PowerProgram { return s.programs },
	})
	s.Allow(contract.PowerReport{Off: true, Restart: true})
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			taken := filepath.Join(dir, "..", "taken")
			if os.Rename(filepath.Join(dir, "request"), taken) == nil {
				raw, _ := os.ReadFile(taken)
				f := strings.Fields(string(raw))
				s.mu.Lock()
				s.asked = append(s.asked, f[0]+" "+f[3])
				answer := answers[min(len(s.asked), len(answers))-1]
				s.mu.Unlock()
				if word, reasons, _ := strings.Cut(answer, " "); word != "" {
					if err := os.WriteFile(taken, []byte(word+" "+f[2]+" "+reasons+"\n"), 0o600); err != nil {
						t.Error(err)
					}
					if err := os.Rename(taken, filepath.Join(dir, "result")); err != nil {
						t.Error(err)
					}
				}
			}
			select {
			case <-quit:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() { close(quit); <-done })
	return s
}

func (s *server) step(id string, step contract.OffStep) {
	o := contract.OffOrder{OrderID: id, Step: step}
	if step == contract.OffOff || step == contract.OffRestart {
		at := time.Now().Add(s.offset + contract.PowerOffWaitMs*time.Millisecond).UnixMilli()
		o.NotAfter = &at
	}
	s.Order(o)
}

// after waits d and returns what was told since the last call, as "step state", without "saving".
func (s *server) after(d time.Duration) (out []string) {
	time.Sleep(d)
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, st := range s.told {
		if st.State != contract.OffSaving {
			out = append(out, strings.TrimSpace(string(st.Step)+" "+string(st.State)+" "+strings.Join(st.Reasons, " ")))
		}
	}
	s.told = nil
	return out
}

func (s *server) last() contract.OffState {
	synctest.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.told[len(s.told)-1]
}

func (s *server) want(d time.Duration, want ...string) {
	s.t.Helper()
	if got := s.after(d); !slices.Equal(got, want) {
		s.t.Errorf("told %q, want %q", got, want)
	}
}

func (s *server) helper(want ...string) {
	s.t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Equal(s.asked, want) {
		s.t.Errorf("the helper was asked %q, want %q", s.asked, want)
	}
}

func bubble(t *testing.T, name string, fn func(t *testing.T)) {
	t.Run(name, func(t *testing.T) { synctest.Test(t, fn) })
}

func TestStop(t *testing.T) {
	bubble(t, "a stop", func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffSave)
		time.Sleep(time.Second)
		if st := s.last(); st.OrderID != order1 || st.Left != nil || st.Programs != nil {
			t.Errorf("told %+v", st)
		}
		s.want(0, "save saved")
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off off")
		// Whatever comes again, or late, only gets the state again: the host is going down.
		s.step(order1, contract.OffOff)
		s.step(order1, contract.OffSave)
		s.want(time.Hour, "off off", "off off")
		s.helper("poweroff any")
	})
	bubble(t, "a restart", func(t *testing.T) {
		s := newServer(t, "restarting")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffRestart)
		s.want(time.Second, "restart restarting")
		s.helper("restart any")
	})
	bubble(t, "a restart that nobody tapped", func(t *testing.T) {
		s := newServer(t, "busy shutdown_lock check_failed")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		at := time.Now().Add(s.offset + contract.PowerOffWaitMs*time.Millisecond).UnixMilli()
		s.Order(contract.OffOrder{OrderID: order1, Step: contract.OffRestart, NotAfter: &at, Idle: true})
		s.want(time.Hour, "restart busy shutdown_lock check_failed")
		s.helper("restart idle")
	})
	bubble(t, "never before it said saved", func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffOff) // a runner that started anew after "saved"
		s.want(time.Second, "off not_saved")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order2, contract.OffRestart) // another stop
		s.want(time.Second, "restart not_saved")
		s.helper()
		if n := s.f.count("spc_demo"); n != 1 {
			t.Errorf("saved %d times", n)
		}
	})
	bubble(t, "taken back", func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffBack)
		s.step(order1, contract.OffBack)
		s.want(time.Second)
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off not_saved")
		s.helper()
		if s.resumed != 1 {
			t.Errorf("work was taken again %d times", s.resumed)
		}
	})
	bubble(t, "taken back while it saves", func(t *testing.T) {
		s := newServer(t, "off")
		s.f.flush["spc_demo"] = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		s.step(order1, contract.OffSave)
		s.want(10 * time.Second)
		s.step(order1, contract.OffBack)
		s.want(time.Hour)
		if s.resumed != 1 {
			t.Errorf("work was taken again %d times", s.resumed)
		}
	})
	bubble(t, "taken back with the id of the Start after it", func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order2, contract.OffBack)
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off not_saved")
		if s.resumed != 1 {
			t.Errorf("work was taken again %d times", s.resumed)
		}
	})
	bubble(t, "an older stop is taken back late", func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffSave)
		s.step(order2, contract.OffSave)
		s.step(order1, contract.OffBack)
		s.want(time.Second, "save saved")
		s.step(order2, contract.OffOff)
		s.want(time.Second, "off off")
		if s.resumed != 0 {
			t.Error("work was taken again")
		}
	})
}

// What stops a power-off: packages that are being installed only until they are done, everything else at once.
func TestOff(t *testing.T) {
	const lock = contract.PowerLockRetryMs * time.Millisecond
	for name, c := range map[string]struct {
		answers []string
		set     func(s *server)
		wait    time.Duration
		want    []string
		asked   int
	}{
		"apt, for a moment": {[]string{"busy shutdown_lock", "busy shutdown_lock", "off"}, nil, 3 * lock,
			[]string{"off off"}, 3},
		"apt, for longer than what is saved holds": {[]string{"busy shutdown_lock"}, nil, time.Hour,
			[]string{"off not_saved"}, contract.PowerSaveStallMs / contract.PowerLockRetryMs},
		"a card that is not armed":       {[]string{"busy wake_off"}, nil, time.Hour, []string{"off busy wake_off"}, 1},
		"apt and a card":                 {[]string{"busy shutdown_lock wake_off"}, nil, time.Hour, []string{"off busy shutdown_lock wake_off"}, 1},
		"not allowed by the host":        {[]string{"refused"}, nil, time.Hour, []string{"off refused"}, 1},
		"not allowed by the facts":       {[]string{"off"}, func(s *server) { s.Allow(contract.PowerReport{Restart: true}) }, time.Hour, []string{"off refused"}, 0},
		"no answer":                      {[]string{""}, nil, time.Hour, []string{"off no_helper"}, 1},
		"no helper":                      {[]string{"off"}, func(s *server) { s.o.ControlDir += "/none" }, time.Hour, []string{"off no_helper"}, 0},
		"the hub's clock is not known":   {[]string{"off"}, func(s *server) { s.unknown = true }, time.Hour, []string{"off late"}, 0},
		"a clock that is an hour behind": {[]string{"off"}, func(s *server) { s.offset = time.Hour }, time.Hour, []string{"off off"}, 1},
	} {
		bubble(t, name, func(t *testing.T) {
			s := newServer(t, c.answers...)
			if c.set != nil {
				c.set(s)
			}
			s.step(order1, contract.OffSave)
			s.want(time.Second, "save saved")
			s.step(order1, contract.OffOff)
			s.want(c.wait, c.want...)
			if n := len(s.asked); n > c.asked || n < c.asked*9/10 {
				t.Errorf("the helper was asked %d times, want %d", n, c.asked)
			}
		})
	}
	bubble(t, "a message that lay in a socket", func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		at := time.Now().UnixMilli()
		time.Sleep(30 * time.Second)
		s.Order(contract.OffOrder{OrderID: order1, Step: contract.OffOff, NotAfter: &at})
		s.want(time.Second, "off late")
		s.helper()
	})
	// This runner started a moment ago, in the middle of the stop: it still finds out what its host is.
	bubble(t, "before the facts are known", func(t *testing.T) {
		s := newServer(t, "off")
		s.known = false
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off not_saved")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffOff)
		s.want(5 * time.Second)
		s.Allow(contract.PowerReport{Off: true})
		s.want(time.Second, "off off")
	})
	bubble(t, "with facts that never come", func(t *testing.T) {
		s := newServer(t, "off")
		s.known = false
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffOff)
		s.want(time.Hour, "off not_saved")
		s.helper()
	})
	bubble(t, "taken back while apt installs", func(t *testing.T) {
		s := newServer(t, "busy shutdown_lock")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffSave) // the same step again tells its state again
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffOff)
		s.step(order1, contract.OffOff)
		s.want(12 * time.Second)
		n := len(s.asked)
		s.step(order1, contract.OffBack)
		s.want(time.Hour)
		if len(s.asked) != n || s.resumed != 1 {
			t.Errorf("asked %d times after the stop was taken back, resumed %d times", len(s.asked)-n, s.resumed)
		}
	})
}

// What an agent left running ends only with the owner's yes, and nothing is ended before it. Then the sessions end, and
// after them everything is saved.
func TestStopEndsTheSessions(t *testing.T) {
	python := []contract.PowerProgram{{Name: "python3", Since: 1}}
	drained := func(s *server, d time.Duration) *time.Time {
		at := new(time.Time)
		s.drain = func(ctx context.Context) {
			pause(ctx, d)
			if n := s.f.count("spc_demo"); n != 0 {
				s.t.Errorf("it saved %d times before the sessions had ended", n)
			}
			*at = time.Now()
		}
		return at
	}
	bubble(t, "with a program and no yes", func(t *testing.T) {
		s := newServer(t, "off")
		s.programs = python
		at := drained(s, 0)
		s.step(order1, contract.OffSave)
		synctest.Wait()
		if st := s.last(); st.State != contract.OffBusy || !slices.Equal(st.Programs, python) {
			t.Errorf("told %+v", st)
		}
		s.want(time.Hour, "save busy")
		if !at.IsZero() || s.f.count("spc_demo") != 0 {
			t.Error("something ended")
		}
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off not_saved")
		// He agrees.
		s.Order(contract.OffOrder{OrderID: order1, Step: contract.OffSave, EndPrograms: true})
		synctest.Wait()
		if st := s.last(); st.State != contract.OffSaved || !slices.Equal(st.Programs, python) || at.IsZero() {
			t.Errorf("told %+v, drained %s", st, at)
		}
		s.want(0, "save saved")
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off off")
	})
	bubble(t, "with a program that a session left behind", func(t *testing.T) {
		s := newServer(t, "off")
		s.drain = func(context.Context) { s.programs = python }
		s.step(order1, contract.OffSave)
		synctest.Wait()
		if st := s.last(); st.State != contract.OffSaved || !slices.Equal(st.Programs, python) {
			t.Errorf("told %+v", st)
		}
	})
	bubble(t, "that take a while", func(t *testing.T) {
		s := newServer(t, "off")
		drained(s, 10*time.Second)
		s.step(order1, contract.OffSave)
		s.want(10*time.Second - 1)
		s.want(time.Second, "save saved")
	})
	bubble(t, "that send many files first", func(t *testing.T) {
		s := newServer(t, "off")
		s.drain = func(ctx context.Context) {
			pause(ctx, time.Second) // the look at the disk
			for n := 1500; n > 0; n -= 500 {
				s.f.leave("spc_demo", slices.Repeat([]File{size("x", 10)}, n)...)
				pause(ctx, 5*time.Second)
			}
			s.f.leave("spc_demo")
		}
		s.step(order1, contract.OffSave)
		for _, want := range []int64{1500, 1000, 500} {
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if st := s.last(); st.State != contract.OffSaving || st.Left == nil || st.Left.Files != want {
				t.Errorf("told %+v while the session ends; want %d files left", st, want)
			}
		}
		s.want(2*time.Second, "save saved")
	})
	bubble(t, "that do not end", func(t *testing.T) {
		s := newServer(t, "off")
		drained(s, time.Hour)
		s.step(order1, contract.OffSave)
		s.want(contract.RevokeDeadlineMs*time.Millisecond - 1)
		s.want(time.Second, "save saved")
	})
	bubble(t, "and is taken back meanwhile", func(t *testing.T) {
		s := newServer(t, "off")
		at := drained(s, time.Hour)
		s.step(order1, contract.OffSave)
		s.want(time.Second)
		s.step(order1, contract.OffBack)
		s.want(time.Second)
		if at.IsZero() || s.resumed != 1 {
			t.Errorf("drained %s, resumed %d times", at, s.resumed)
		}
		s.want(time.Hour)
	})
}

// What was saved holds for powerSaveStallMs: after that a program can have written something new.
func TestOffLongAfterSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer(t, "off")
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.want(saveStall)
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off not_saved")
		s.helper()
		s.step(order1, contract.OffSave)
		s.want(time.Second, "save saved")
		s.step(order1, contract.OffOff)
		s.want(time.Second, "off off")
		if n := s.f.count("spc_demo"); n != 2 {
			t.Errorf("saved %d times", n)
		}
	})
}

// Files that stall: they stay behind only when the order says so, for all of them or for exactly these.
func TestLeftOK(t *testing.T) {
	files := []File{size("a", 1), size("b", 2)}
	digest := leftOf([]leftFile{{"demo", files[0]}, {"demo", files[1]}}).Digest
	for name, c := range map[string]struct {
		ok   string
		want string
	}{
		"nobody said so":   {"", "save stalled"},
		"they may":         {contract.LeftAny, "save saved"},
		"exactly these":    {digest, "save saved"},
		"one file is more": {leftOf([]leftFile{{"demo", files[0]}}).Digest, "save stalled"},
	} {
		bubble(t, name, func(t *testing.T) {
			s := newServer(t, "off")
			s.f.leave("spc_demo", files...)
			s.f.flush["spc_demo"] = func(context.Context) error { return full }
			s.Order(contract.OffOrder{OrderID: order1, Step: contract.OffSave, LeftOK: c.ok})
			time.Sleep(time.Minute)
			if st := s.last(); st.Left == nil || st.Left.Files != 2 || st.Left.Digest != digest {
				t.Errorf("told %+v", st)
			}
			s.want(0, c.want)
			s.step(order1, contract.OffOff)
			s.want(time.Second, map[bool]string{true: "off off", false: "off not_saved"}[c.want == "save saved"])
		})
	}
	bubble(t, "the owner agrees after he saw them", func(t *testing.T) {
		s := newServer(t, "off")
		s.f.leave("spc_demo", files...)
		s.f.flush["spc_demo"] = func(context.Context) error { return full }
		s.step(order1, contract.OffSave)
		s.want(time.Minute, "save stalled")
		s.Order(contract.OffOrder{OrderID: order1, Step: contract.OffSave, LeftOK: digest})
		s.want(time.Minute, "save saved")
	})
}

// While the hub is away the server goes on trying, and it is saved a moment after the hub is back. It gives up when the
// hub has given up too.
func TestStopWhileTheHubIsAway(t *testing.T) {
	bubble(t, "for three minutes", func(t *testing.T) {
		s := newServer(t, "off")
		back := time.Now().Add(3 * time.Minute)
		s.f.leave("spc_demo", size("a", 1))
		s.f.flush["spc_demo"] = func(ctx context.Context) error {
			if time.Now().Before(back) {
				return away
			}
			s.f.leave("spc_demo")
			return nil
		}
		s.step(order1, contract.OffSave)
		s.want(3*time.Minute - time.Second)
		s.want(5*time.Second, "save saved")
	})
	bubble(t, "for good", func(t *testing.T) {
		s := newServer(t, "off")
		s.f.leave("spc_demo", size("a", 1))
		s.f.flush["spc_demo"] = func(context.Context) error { return away }
		s.step(order1, contract.OffSave)
		s.want(contract.PowerOffWaitMs * time.Millisecond)
		s.want(3*time.Minute, "save stalled")
	})
}

// --- the report ---------------------------------------------------------------------------------

func TestFacts(t *testing.T) {
	const id = "dev_01m3f0e8y8fyaaajtar921sh8d"
	example := func(name string) string {
		raw, err := os.ReadFile("../../../../contracts/examples/power/HostFacts." + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	places := func(vendor string) hostfacts.Options {
		sys := t.TempDir()
		if err := os.MkdirAll(filepath.Join(sys, "class/dmi/id"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sys, "class/dmi/id/sys_vendor"), []byte(vendor+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return hostfacts.Options{SysRoot: sys, ProcRoot: t.TempDir(), MetadataURL: "http://127.0.0.1:1"}
	}
	for name, c := range map[string]struct {
		env          map[string]string
		vendor       string
		plan         bool
		off, restart bool
		no           contract.NoPlan
	}{
		"Hetzner": {map[string]string{"FACTS": example("hetzner"), "POWEROFF": "yes", "RESTART": "yes"}, "Hetzner", true, true, true, ""},
		"the installer could not put the helper there": {map[string]string{"FACTS": example("hetzner"), "POWEROFF": "no"}, "Hetzner", true, false, false, ""},
		"a rule that is not this host's":               {map[string]string{"FACTS": example("hetzner"), "POWEROFF": "wakes:eth0"}, "Hetzner", true, false, false, ""},
		"at home, seen by nobody":                      {map[string]string{"FACTS": example("home"), "POWEROFF": "no"}, "ASUS System Product Name", false, false, false, contract.NoPlanNotSeen},
		"at home, seen by a computer":                  {map[string]string{"FACTS": example("home"), "POWEROFF": "wakes:enp5s0", "RESTART": "yes"}, "ASUS System Product Name", true, true, true, ""},
		"another server, made from its image":          {map[string]string{"FACTS": example("hetzner"), "POWEROFF": "yes", "RESTART": "yes"}, "Amazon EC2", false, false, false, contract.NoPlanIDs},
		"an older installation":                        {nil, "Hetzner", false, false, false, contract.NoPlanIDs},
		"facts that are none":                          {map[string]string{"FACTS": "?", "POWEROFF": "yes", "RESTART": "yes"}, "Hetzner", false, false, false, contract.NoPlanIDs},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel() // each waits for a metadata service that is not there
			r := facts(t.Context(), id, func(k string) string { return c.env[strings.TrimPrefix(k, "LUNAFOLD_HOST_")] }, places(c.vendor))
			if (r.Plan != nil) != c.plan || (r.PlanHash != "") != c.plan || r.NoPlan != c.no || r.Off != c.off || r.Restart != c.restart || r.Provider == "" {
				t.Errorf("%+v", r)
			}
			if c.plan && (r.Plan.MachineID != id || r.PlanHash != r.Plan.Hash()) {
				t.Errorf("%+v", r.Plan)
			}
		})
	}
}
