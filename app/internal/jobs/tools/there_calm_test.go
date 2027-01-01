package tools

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A terminal reads only what lasts (D-1749). These are the moments in which that could keep something from a person: nobody answers, a
// question hangs, Ctrl-C comes early, the start ends early. What stays here is said once in each of them.

const staysHere = "model/.npmrc stays on this computer"

var aServerRun = RunAsk{Machine: "gpu-box", Command: "python train.py --epochs 3", Folder: "/dev/model"}

// screen is what stood in a terminal, and when.
type screen struct {
	lines []struct {
		at   time.Duration
		text string
	}
	last string // what Run gave back: the words of Ctrl-C
	err  error
	took time.Duration
}

func (s screen) String() string {
	var b strings.Builder
	for _, l := range s.lines {
		fmt.Fprintf(&b, "%8v  %s\n", l.at.Round(time.Millisecond), l.text)
	}
	fmt.Fprintf(&b, "%8v  END %q %v", s.took.Round(time.Millisecond), s.last, s.err)
	return b.String()
}

// typed is a person who types ask, and presses Ctrl-C after ctrlC (0: never).
func typed(t *testing.T, w *world, ask RunAsk, ctrlC time.Duration, change ...func(*ThereOptions)) (s screen) {
	t.Helper()
	began, ctx := time.Now(), t.Context()
	if ctrlC > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, ctrlC)
		defer stop()
	}
	there := thereOf(t, w, func(o *ThereOptions) {
		o.Patient = true
		for _, fn := range change {
			fn(o)
		}
	})
	s.last, s.err = there.Run(ctx, ask, func(text string) {
		s.lines = append(s.lines, struct {
			at   time.Duration
			text string
		}{time.Since(began), text})
	})
	s.took = time.Since(began)
	return s
}

// flushedWithout is a flush that takes a while and finds a file that never leaves this computer.
func flushedWithout(d time.Duration) func(context.Context, int) (contract.FlushResponse, error) {
	return func(context.Context, int) (contract.FlushResponse, error) {
		time.Sleep(d)
		r := flushed(true)
		r.Stays = []contract.HomeFiles{{Why: contract.HomePrivate, Count: 1, Files: []string{"model/.npmrc"}}}
		return r, nil
	}
}

func waitsFor(waits string, canClose bool) func(int) (contract.JobStartResult, error) {
	return func(int) (contract.JobStartResult, error) {
		return contract.JobStartResult{State: contract.JobStartWaits, Waits: waits, CanClose: canClose, StartedAt: num(time.Now().UnixMilli())}, nil
	}
}

// The files are in the hub after a second. Then the line of My PC is gone, and the hub asks it in vain for a minute.
func TestATerminalWhoseMachineDoesNotAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush = flushedWithout(time.Second)
		w.start = func(int) (contract.JobStartResult, error) {
			time.Sleep(contract.RunAskMs * time.Millisecond)
			return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "")
		}
		s := typed(t, w, trainAsk, 0)
		if len(s.lines) < 2 || s.lines[1].at > 5*time.Second || !strings.Contains(s.lines[1].text, "Keep this window open until My PC has them.") {
			t.Errorf("nobody said in time that this window has to stay open:\n%s", s)
		}
	})
}

// My PC took the start and needs this computer. The first question about it hangs, since its line was cut in that moment.
func TestATerminalWhoseFirstQuestionHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush, w.start = flushedWithout(time.Second), waitsFor("files", false)
		began := time.Now()
		w.output = func(ctx context.Context, device, id string, wait time.Duration) (contract.JobOutputResponse, error) {
			if time.Since(began) < 5*time.Second {
				<-ctx.Done()
				return contract.JobOutputResponse{}, ctx.Err()
			}
			j := contract.JobView{DeviceID: device, JobRef: contract.JobRef{JobID: id, SpaceID: spaceA, Cwd: "model", Name: "python train.py", StartedAt: began.UnixMilli(),
				From: &contract.JobFrom{DeviceID: devSelf}, Waits: "files"}}
			if time.Since(began) > time.Minute {
				j.Waits, j.EndedAt, j.EndSeq = "", num(time.Now().UnixMilli()), num(1)
			} else {
				time.Sleep(wait)
			}
			return contract.JobOutputResponse{Job: j}, ctx.Err()
		}
		s := typed(t, w, trainAsk, 0)
		for _, l := range s.lines {
			if strings.Contains(l.text, "Keep this computer on") {
				if l.at > 5*time.Second {
					t.Errorf("known after 1 s, and said after %v:\n%s", l.at, s)
				}
				return
			}
		}
		t.Errorf("nobody said that this computer has to stay on:\n%s", s)
	})
}

// Ctrl-C half a second after the machine took the start: no line has said yet what stays here, nor that it waits for a yes.
func TestCtrlCBeforeTheFirstLine(t *testing.T) {
	for _, c := range []struct {
		name  string
		ask   RunAsk
		start func(int) (contract.JobStartResult, error)
		says  func(string, *contract.JobView)
		want  []string
	}{
		{"it gets ready", trainAsk, waitsFor("files", false), func(_ string, j *contract.JobView) { j.Waits = "files" }, []string{"It goes on when you leave here.", "Keep this computer on"}},
		{"it runs", trainAsk, func(int) (contract.JobStartResult, error) {
			return contract.JobStartResult{State: contract.JobStartRuns, StartedAt: num(time.Now().UnixMilli())}, nil
		}, func(string, *contract.JobView) {}, []string{"runs on My PC", "It goes on when you leave here."}},
		{"it waits for a yes", aServerRun, waitsFor("env", false), func(_ string, j *contract.JobView) { j.Waits = "env" }, []string{"gpu-box needs your yes to use the .env values", "Keep this computer on"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld()
				w.flush, w.start = flushedWithout(time.Second), c.start
				w.says("", c.says)
				s := typed(t, w, c.ask, 1500*time.Millisecond)
				for _, part := range append(c.want, staysHere, w.sent()[0].id) {
					if strings.Count(s.String(), part) != 1 {
						t.Errorf("not once: %q in\n%s", part, s)
					}
				}
				if c.name == "it waits for a yes" && strings.Contains(s.String(), "It goes on when you leave here.") {
					t.Errorf("it does not go on without him:\n%s", s)
				}
			})
		})
	}
}

// The start ends a second after the machine took it, before the command began: npm ci got no packages without the .npmrc that stays here.
func TestAStartThatEndsBeforeItsCommand(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush, w.start = flushedWithout(time.Second), waitsFor("setup", false)
		began := time.Now()
		w.output = func(ctx context.Context, device, id string, wait time.Duration) (contract.JobOutputResponse, error) {
			time.Sleep(min(wait, time.Second))
			now := time.Now().UnixMilli()
			return contract.JobOutputResponse{Text: "npm error 404 '@acme/ui@1.2.0' is not in this registry", Job: contract.JobView{DeviceID: device, JobRef: contract.JobRef{JobID: id,
				SpaceID: spaceA, Cwd: "model", Name: "python train.py", StartedAt: began.UnixMilli(), EndedAt: &now, Failed: true, NotStarted: "setup", EndSeq: num(1),
				From: &contract.JobFrom{DeviceID: devSelf}}}}, ctx.Err()
		}
		if s := typed(t, w, aServerRun, 0); strings.Count(s.String(), staysHere) != 1 || s.err == nil {
			t.Errorf("not once: %q in\n%s", staysHere, s)
		}
	})
}

// anyWorld sets w up by r: files that take a while, a start that nobody answers for, states of any length, a line that is cut, and an end.
// What happens depends on the clock alone, never on how often it is asked.
func anyWorld(r *rand.Rand, w *world) (ask RunAsk) {
	pick := func(list ...time.Duration) time.Duration { // never two things at the same instant
		if d := list[r.IntN(len(list))]; d > 0 {
			return d + time.Duration(r.IntN(40_000_000))
		}
		return 0
	}
	ask = trainAsk
	if r.IntN(3) == 0 {
		ask = aServerRun
	}
	flush, lost := pick(time.Millisecond, 700*time.Millisecond, 1900*time.Millisecond, 3*time.Second, 9*time.Second), r.IntN(4)
	w.flush = func(ctx context.Context, n int) (contract.FlushResponse, error) {
		time.Sleep(flush)
		res, _ := flushedWithout(0)(ctx, n)
		if n <= lost {
			res.Pending = &contract.FlushPending{Count: int64(4 - n), Files: []contract.FlushFile{{Path: fmt.Sprintf("model/src/%d.py", n), Size: num(10)}}}
		}
		return res, nil
	}
	type state struct {
		until    time.Duration // after the target took it
		waits    string
		canClose bool
		text     string
		notes    []string
	}
	var states []state
	at := time.Duration(0)
	for range r.IntN(5) {
		at += pick(300*time.Millisecond, 900*time.Millisecond, 1700*time.Millisecond, 2500*time.Millisecond, 4*time.Second, 12*time.Second, 40*time.Second)
		s := state{until: at, waits: contract.JobWaits[r.IntN(len(contract.JobWaits))], text: []string{"", "installing packages (uv)", "waiting for data/ (3 GB left)", "git holds .git/index.lock"}[r.IntN(4)]}
		s.canClose = s.waits != "env" && r.IntN(2) == 0
		if r.IntN(3) == 0 {
			s.notes = []string{"sleeps", "packages"}
		}
		states = append(states, s)
	}
	runs := at + pick(0, 500*time.Millisecond, 1900*time.Millisecond, 5*time.Second, time.Hour)
	failed, notStarted := r.IntN(2) == 0, r.IntN(5) == 0
	cutFrom := pick(0, time.Second, 5*time.Second, time.Hour)
	cutTo := cutFrom + pick(0, 3*time.Second, 20*time.Second)
	var took time.Time
	now := func(j *contract.JobView, after time.Duration) (text string) {
		for _, s := range states {
			if after < s.until {
				j.Waits, j.CanClose, j.Notes = s.waits, s.canClose, s.notes
				return s.text
			}
		}
		if notStarted {
			j.NotStarted, j.Failed, j.EndedAt, j.EndSeq = "setup", true, num(took.Add(at).UnixMilli()), num(1)
			return "npm error 404"
		}
		if after >= runs {
			j.EndedAt, j.Failed, j.EndSeq = num(took.Add(runs).UnixMilli()), failed, num(1)
		}
		return "epoch 1\n"
	}
	dead, slow := r.IntN(6), pick(3*time.Second) // so many starts get no answer, in two of six worlds
	w.start = func(n int) (contract.JobStartResult, error) {
		if dead > 3 && n < dead {
			time.Sleep(slow)
			return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "")
		}
		if took.IsZero() {
			took = time.Now()
		}
		var j contract.JobView
		now(&j, time.Since(took))
		res := contract.JobStartResult{State: contract.JobStartRuns, StartedAt: num(took.UnixMilli()), Notes: j.Notes}
		if j.Waits != "" {
			res.State, res.Waits, res.CanClose = contract.JobStartWaits, j.Waits, j.CanClose
		}
		return res, nil
	}
	w.output = func(ctx context.Context, device, id string, wait time.Duration) (contract.JobOutputResponse, error) {
		for end, was := time.Now().Add(wait), ""; ; time.Sleep(50 * time.Millisecond) {
			after := time.Since(took)
			if after >= cutFrom && after < cutTo {
				return contract.JobOutputResponse{}, contract.NewError(contract.CodeUnavailable, "")
			}
			j := contract.JobView{DeviceID: device, JobRef: contract.JobRef{JobID: id, SpaceID: spaceA, Cwd: "model", Name: "python train.py", StartedAt: took.UnixMilli(),
				From: &contract.JobFrom{DeviceID: devSelf}}}
			text := now(&j, after)
			is := fmt.Sprint(j.Waits, j.CanClose, j.Notes, j.NotStarted, j.EndedAt != nil, text)
			if was != "" && is != was || !time.Now().Before(end) {
				o := contract.JobOutputResponse{Job: j, Text: text}
				if j.Waits == "" && j.NotStarted == "" {
					o.To, o.Size = int64(len(text)), int64(len(text))
				}
				return o, ctx.Err()
			}
			was = is
		}
	}
	return ask
}

// A person waits in 300 worlds of any kind, and in each once more with Ctrl-C somewhere in the first 15 s.
func TestATerminalInAnyOrder(t *testing.T) {
	id := regexp.MustCompile(`job_[0-9a-hjkmnp-tv-z]{26}`)
	var bad []string // a bubble that fails would end the test
	for seed := range uint64(300) {
		for _, goes := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				w, r := newWorld(), rand.New(rand.NewPCG(seed, 49))
				ask, ctrlC := anyWorld(r, w), time.Duration(0)
				if goes {
					ctrlC = time.Duration(1+r.IntN(15000)) * time.Millisecond
				}
				s := typed(t, w, ask, ctrlC)
				whole := s.String()
				no := func(why string, n int) {
					bad = append(bad, fmt.Sprintf("seed %d, Ctrl-C %v: %s %d times\n%s", seed, ctrlC, why, n, whole))
				}
				here := strings.Count(whole, staysHere)
				if goes && errors.Is(s.err, context.DeadlineExceeded) { // he went away, and the machine has the start
					if (strings.Contains(s.last, "has your command") || strings.Contains(s.last, "runs on") || strings.Contains(s.last, "needs your yes")) && here != 1 {
						no("what stays here", here)
					}
					return
				}
				if here != 1 {
					no("what stays here", here)
				}
				if n := len(id.FindAllString(whole, -1)); n != 1 && !errors.Is(s.err, ErrUnsure) && !(n == 0 && s.err != nil && strings.HasPrefix(s.err.Error(), "Nothing was started")) {
					no("the id", n)
				}
				if s.took > 5*time.Second && (len(s.lines) == 0 || s.lines[0].at > 5*time.Second) {
					no("a word in the first 5 s", 0)
				}
			})
		}
	}
	for _, b := range bad[:min(len(bad), 12)] {
		t.Error(b)
	}
	if len(bad) > 0 {
		t.Errorf("%d in all", len(bad))
	}
}

// askedOften counts the questions about a job.
type askedOften struct {
	*world
	n *int
}

func (a askedOften) JobOutput(ctx context.Context, device, id string, part contract.JobRead, wait time.Duration) (contract.JobOutputResponse, error) {
	a.set(func() { *a.n++ })
	return a.world.JobOutput(ctx, device, id, part, wait)
}

// A start that waits for an hour is not asked about again and again, however often its words change.
func TestHowOftenATerminalAsks(t *testing.T) {
	for every, most := range map[time.Duration]int{0: 400, time.Minute: 460, 5 * time.Second: 1500, time.Second: 3700, 300 * time.Millisecond: 3700} {
		for _, canClose := range []bool{false, true} {
			t.Run(fmt.Sprintf("words change every %v, %v", every, canClose), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					w, n, began := newWorld(), 0, time.Now()
					w.start = waitsFor("data", canClose)
					w.output = func(ctx context.Context, device, id string, wait time.Duration) (contract.JobOutputResponse, error) {
						says := func() string {
							if every == 0 {
								return "waiting for data/"
							}
							return fmt.Sprintf("waiting for data/ (%d MB left)", 90000-time.Since(began)/every)
						}
						for end, was := time.Now().Add(wait), says(); was == says() && time.Now().Before(end) && time.Since(began) < time.Hour; {
							time.Sleep(50 * time.Millisecond)
						}
						j := contract.JobView{DeviceID: device, JobRef: contract.JobRef{JobID: id, SpaceID: spaceA, Cwd: "model", Name: "python train.py", StartedAt: began.UnixMilli(),
							From: &contract.JobFrom{DeviceID: devSelf}, Waits: "data", CanClose: canClose}}
						o := contract.JobOutputResponse{Job: j, Text: says()}
						if time.Since(began) >= time.Hour {
							o.Job.Waits, o.Job.CanClose, o.Job.EndedAt, o.Job.EndSeq, o.Text = "", false, num(time.Now().UnixMilli()), num(1), ""
						}
						return o, ctx.Err()
					}
					s := typed(t, w, trainAsk, 0, func(o *ThereOptions) { o.Hub = askedOften{w, &n} })
					w.set(func() {
						if n > most || s.err != nil {
							t.Errorf("%d questions in an hour, %v", n, s.err)
						}
					})
				})
			})
		}
	}
}
