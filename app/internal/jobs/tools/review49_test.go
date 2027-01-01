package tools

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

type line49 struct {
	at   time.Duration
	text string
}

type screen49 struct {
	lines []line49
	last  string // what Run gave back: the words of Ctrl-C
	err   error
	took  time.Duration
}

func (s screen49) String() string {
	var b strings.Builder
	for _, l := range s.lines {
		fmt.Fprintf(&b, "%8v  %s\n", l.at.Round(time.Millisecond), l.text)
	}
	fmt.Fprintf(&b, "%8v  END %q %v", s.took.Round(time.Millisecond), s.last, s.err)
	return b.String()
}

// typed49 is a person who types ask in a terminal, and presses Ctrl-C after ctrlC (0: never).
func typed49(t *testing.T, w *world, ask RunAsk, ctrlC time.Duration) (s screen49) {
	t.Helper()
	began, ctx := time.Now(), t.Context()
	if ctrlC > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, ctrlC)
		defer stop()
	}
	there := thereOf(t, w, func(o *ThereOptions) { o.Patient = true })
	s.last, s.err = there.Run(ctx, ask, func(text string) { s.lines = append(s.lines, line49{time.Since(began), text}) })
	s.took = time.Since(began)
	t.Logf("the terminal:\n%s", s)
	return s
}

const stays49 = "model/.npmrc stays on this computer"

// flushed49 is a flush that takes a while and finds a file that never leaves this computer.
func flushed49(d time.Duration) func(context.Context, int) (contract.FlushResponse, error) {
	return func(context.Context, int) (contract.FlushResponse, error) {
		time.Sleep(d)
		r := flushed(true)
		r.Stays = []contract.HomeFiles{{Why: contract.HomePrivate, Count: 1, Files: []string{"model/.npmrc"}}}
		return r, nil
	}
}

func starts49(waits string, canClose bool) func(int) (contract.JobStartResult, error) {
	return func(int) (contract.JobStartResult, error) {
		return contract.JobStartResult{State: contract.JobStartWaits, Waits: waits, CanClose: canClose, StartedAt: num(time.Now().UnixMilli())}, nil
	}
}

var onBox49 = RunAsk{Machine: "gpu-box", Command: "python train.py --epochs 3", Folder: "/dev/model"}

// The files are in the hub after a second. Then the line of My PC is gone, and the hub asks it in vain for a minute. Who looks at the
// terminal has to read before long that this window stays open.
func TestReview49NothingStandsThereWhileNobodyAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush = flushed49(time.Second)
		w.start = func(int) (contract.JobStartResult, error) {
			time.Sleep(contract.RunAskMs * time.Millisecond)
			return contract.JobStartResult{}, contract.NewError(contract.CodeUnavailable, "")
		}
		s := typed49(t, w, trainAsk, 0)
		if len(s.lines) == 0 || s.lines[0].at > 5*time.Second {
			t.Errorf("for %v nothing stood in the terminal", s.lines[0].at)
		}
	})
}

// My PC took the start and needs this computer. The first question about it hangs, since its line was cut in that moment.
func TestReview49TheFirstQuestionHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush, w.start = flushed49(time.Second), starts49("files", false)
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
		s := typed49(t, w, trainAsk, 0)
		for _, l := range s.lines {
			if strings.Contains(l.text, "Keep this computer on") {
				if l.at > 5*time.Second {
					t.Errorf("that this computer has to stay on was known after 1 s and said after %v", l.at)
				}
				return
			}
		}
		t.Error("nobody said that this computer has to stay on")
	})
}

// Ctrl-C half a second after the machine took the start: what stays here, and that it waits for a yes, was not said yet.
func TestReview49CtrlCBeforeTheFirstLine(t *testing.T) {
	for _, c := range []struct {
		name  string
		ask   RunAsk
		start func(int) (contract.JobStartResult, error)
		says  func(string, *contract.JobView)
		want  []string
	}{
		{"what stays here", trainAsk, starts49("files", false), func(_ string, j *contract.JobView) { j.Waits = "files" }, []string{stays49, "Keep this computer on"}},
		{"what stays here, of one that runs", trainAsk, func(int) (contract.JobStartResult, error) {
			return contract.JobStartResult{State: contract.JobStartRuns, StartedAt: num(time.Now().UnixMilli())}, nil
		}, func(string, *contract.JobView) {}, []string{stays49}},
		{"it waits for a yes", onBox49, starts49("env", false), func(_ string, j *contract.JobView) { j.Waits = "env" }, []string{stays49, "needs your yes"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWorld()
				w.flush, w.start = flushed49(time.Second), c.start
				w.says("", c.says)
				s := typed49(t, w, c.ask, 1500*time.Millisecond)
				for _, part := range c.want {
					if !strings.Contains(s.String(), part) {
						t.Errorf("nobody said %q", part)
					}
				}
			})
		})
	}
}

// The start ends a second after the machine took it, before the command began: npm ci got no packages without the .npmrc that stays here.
func TestReview49ItEndsBeforeTheCommandBegan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.flush, w.start = flushed49(time.Second), starts49("setup", false)
		began := time.Now()
		w.output = func(ctx context.Context, device, id string, wait time.Duration) (contract.JobOutputResponse, error) {
			time.Sleep(min(wait, time.Second))
			now := time.Now().UnixMilli()
			return contract.JobOutputResponse{Text: "npm error 404 '@acme/ui@1.2.0' is not in this registry", Job: contract.JobView{DeviceID: device, JobRef: contract.JobRef{JobID: id,
				SpaceID: spaceA, Cwd: "model", Name: "python train.py", StartedAt: began.UnixMilli(), EndedAt: &now, Failed: true, NotStarted: "setup", EndSeq: num(1),
				From: &contract.JobFrom{DeviceID: devSelf}}}}, ctx.Err()
		}
		s := typed49(t, w, onBox49, 0)
		if n := strings.Count(s.String(), stays49); n != 1 {
			t.Errorf("%d times %q", n, stays49)
		}
	})
}

// world49 is a world that depends on the seed and the clock alone, never on how often it is asked. Each question is counted.
type world49 struct {
	*world
	n map[string]int
}

func (w world49) JobOutput(ctx context.Context, device, id string, part contract.JobRead, wait time.Duration) (contract.JobOutputResponse, error) {
	w.set(func() { w.n["output"]++ })
	return w.world.JobOutput(ctx, device, id, part, wait)
}
func (w world49) Jobs(ctx context.Context) ([]contract.JobView, error) {
	w.set(func() { w.n["jobs"]++ })
	return w.world.Jobs(ctx)
}
func (w world49) StartJob(ctx context.Context, device, id string, r contract.JobStartRequest) (contract.JobStartResult, error) {
	w.set(func() { w.n["start"]++ })
	return w.world.StartJob(ctx, device, id, r)
}
func (w world49) Machines(ctx context.Context) ([]Machine, error) {
	w.set(func() { w.n["machines"]++ })
	return w.world.Machines(ctx)
}

type state49 struct {
	until    time.Duration // after the target took it
	waits    string
	canClose bool
	text     string
	notes    []string
}

func scenario49(r *rand.Rand, w *world) (ask RunAsk) {
	pick := func(list ...time.Duration) time.Duration { // never two things at the same instant
		if d := list[r.IntN(len(list))]; d > 0 {
			return d + time.Duration(r.IntN(40_000_000))
		}
		return 0
	}
	ask = trainAsk
	if r.IntN(3) == 0 {
		ask = onBox49
	}
	flush, lost := pick(time.Millisecond, 700*time.Millisecond, 1900*time.Millisecond, 3*time.Second, 9*time.Second), r.IntN(4)
	w.flush = func(_ context.Context, n int) (contract.FlushResponse, error) {
		time.Sleep(flush)
		res, _ := flushed49(0)(nil, n)
		if n <= lost {
			res.Pending = &contract.FlushPending{Count: int64(4 - n), Files: []contract.FlushFile{{Path: fmt.Sprintf("model/src/%d.py", n), Size: num(10)}}}
		}
		return res, nil
	}
	var states []state49
	at := time.Duration(0)
	for range r.IntN(5) {
		at += pick(300*time.Millisecond, 900*time.Millisecond, 1700*time.Millisecond, 2500*time.Millisecond, 4*time.Second, 12*time.Second, 40*time.Second)
		s := state49{until: at, waits: contract.JobWaits[r.IntN(4)], text: []string{"", "installing packages (uv)", "waiting for data/ (3 GB left)", "git holds .git/index.lock"}[r.IntN(4)]}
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
		end, was := time.Now().Add(wait), ""
		for {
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
			time.Sleep(50 * time.Millisecond)
		}
	}
	return ask
}

var id49 = regexp.MustCompile(`job_[0-9a-hjkmnp-tv-z]{26}`)

// What an agent and a person read of 400 worlds, and a person who presses Ctrl-C somewhere in the first 15 s, into the file of
// REVIEW49_OUT: the version before writes the same one.
func TestReview49Transcripts(t *testing.T) {
	var all strings.Builder
	var bad []string // a bubble that fails would end the test
	for seed := range uint64(400) {
		for _, who := range []string{"agent", "person", "ctrl-c"} {
			synctest.Test(t, func(t *testing.T) {
				w := world49{newWorld(), map[string]int{}}
				r := rand.New(rand.NewPCG(seed, 49))
				ask := scenario49(r, w.world)
				there := thereOf(t, w.world, func(o *ThereOptions) { o.Patient, o.Hub, o.Here = who != "agent", w, w })
				began, ctx := time.Now(), t.Context()
				if who == "ctrl-c" {
					c, stop := context.WithTimeout(ctx, time.Duration(r.IntN(15000))*time.Millisecond)
					defer stop()
					ctx = c
				}
				var lines []string
				first := time.Duration(-1)
				text, err := there.Run(ctx, ask, func(s string) {
					if first < 0 {
						first = time.Since(began)
					}
					lines = append(lines, fmt.Sprintf("%v %s", time.Since(began).Round(time.Millisecond), s))
				})
				took := time.Since(began).Round(time.Millisecond)
				lines = append(lines, fmt.Sprintf("%v END %q %v", took, text, err))
				var counts string
				w.set(func() { counts = fmt.Sprint(w.n) })
				for _, l := range append(lines, counts) {
					fmt.Fprintf(&all, "%s %d: %s\n", who, seed, id49.ReplaceAllString(l, "job_1"))
				}
				whole := strings.Join(lines, "\n")
				no := func(why string) {
					bad = append(bad, fmt.Sprintf("%s, seed %d: %s\n%s", why, seed, who, id49.ReplaceAllString(whole, "job_1")))
				}
				switch {
				case who == "agent":
				case who == "ctrl-c": // he went away after the machine had the start
					if out := strings.Contains(text, "has your command") || strings.Contains(text, "runs on"); out && !strings.Contains(whole, stays49) {
						no("CTRL-C WITHOUT WHAT STAYS HERE")
					}
				default: // whatever happens, a person reads the id, and once what stays here
					if n := len(id49.FindAllString(whole, -1)); n != 1 && !errors.Is(err, ErrUnsure) && !(n == 0 && err != nil && strings.HasPrefix(err.Error(), "Nothing was started")) {
						no(fmt.Sprintf("THE ID %d TIMES", n))
					}
					if n := strings.Count(whole, stays49); n != 1 {
						no(fmt.Sprintf("WHAT STAYS HERE %d TIMES", n))
					}
					if first > 5*time.Second || first < 0 && took > 5*time.Second {
						no(fmt.Sprintf("NOTHING FOR %v", max(first, 0)))
					}
				}
			})
		}
	}
	if out := os.Getenv("REVIEW49_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(all.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, b := range bad {
		t.Error(b)
	}
}

// How often the hub is asked about a start that waits for an hour.
func TestReview49QuestionsOfAnHour(t *testing.T) {
	for _, every := range []time.Duration{0, time.Minute, 5 * time.Second, time.Second, 300 * time.Millisecond} {
		for _, canClose := range []bool{false, true} {
			synctest.Test(t, func(t *testing.T) {
				w := world49{newWorld(), map[string]int{}}
				began := time.Now()
				w.start = starts49("data", canClose)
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
				lines := 0
				_, err := thereOf(t, w.world, func(o *ThereOptions) { o.Patient, o.Hub, o.Here = true, w, w }).Run(t.Context(), trainAsk, func(string) { lines++ })
				w.set(func() {
					t.Logf("words change every %v, canClose %v: %v questions, %d lines, %v", every, canClose, w.n, lines, err)
				})
			})
		}
	}
}
