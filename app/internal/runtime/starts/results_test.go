//go:build !windows

package starts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// home is a file sync to which the results go at once. calls counts how often it was asked.
func home(calls *atomic.Int64) func([]string, contract.ResultsEnd) (contract.SentResults, error) {
	return func([]string, contract.ResultsEnd) (contract.SentResults, error) {
		calls.Add(1)
		return contract.SentResults{Named: []string{"search-model/outputs/"}, Files: 2, Bytes: 40, Seq: 12}, nil
	}
}

// names asks for a start that names a folder.
func (w *world) names(results ...string) string {
	w.t.Helper()
	m := w.msg()
	m.Results = results
	if r := w.ask(m); r.State != contract.JobStartWaits || !r.Results {
		w.t.Fatalf("the answer is %+v", r)
	}
	if r := w.ask(m); !r.Results {
		w.t.Fatalf("the second answer to the same id is %+v", r)
	}
	return m.JobID
}

func (w *world) shows(id string, files int64, stays ...contract.JobResultWhy) {
	w.t.Helper()
	of, ok := w.s.Of(id)
	if !ok || of.Results == nil || of.Results.Files == nil || *of.Results.Files != files || !slices.Equal(of.Results.Named, []string{"search-model/outputs/"}) {
		w.t.Fatalf("it shows %+v", of.Results)
	}
	var why []contract.JobResultWhy
	if of.Results.Stays != nil {
		for _, f := range of.Results.Stays.Files {
			why = append(why, f.Why)
		}
	}
	if !slices.Equal(why, stays) {
		w.t.Fatalf("what stays is %v, want %v", why, stays)
	}
}

// What a start names goes once its command is over, however it ended, and not before. While the command can go on without its keeper it
// goes again and again, as long as the note is there.
func TestResultsGoAtTheEnd(t *testing.T) {
	for name, c := range map[string]struct {
		state  contract.JobState // "" for a job whose folder is gone
		reboot bool
		endSeq int64
		goesOn bool
	}{
		"it ended":                             {contract.JobEnded, false, 12, false},
		"its keeper was killed":                {contract.JobLost, false, 0, true},
		"its folder went":                      {"", false, 0, true},
		"it was cut off with the whole system": {contract.JobLost, true, 12, false},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int64
			in(t, func(w *world) {
				goes := home(&calls)
				w.send = func(p []string, end contract.ResultsEnd) (contract.SentResults, error) {
					if end.On != c.goesOn || !end.Bad || end.At == 0 { // no exit code
						t.Errorf("the end is %+v", end)
					}
					return goes(p, end)
				}
			}, func(t *testing.T, w *world) {
				id := w.names("search-model/outputs")
				w.lists(contract.JobRunning, id)
				after(time.Hour)
				w.began(id)
				if of, _ := w.s.Of(id); calls.Load() != 0 || of.Results == nil || of.Results.Files != nil {
					t.Fatalf("it runs, was asked %d times and shows %+v", calls.Load(), of.Results)
				}
				if c.reboot {
					w.end()
					w.o.BootID = "boot-2"
				}
				if c.state == "" {
					set(w, &w.list, nil)
				} else {
					w.lists(c.state, id)
				}
				if c.reboot {
					w.begin()
				}
				after(5 * time.Minute)
				w.shows(id, 2)
				if n := w.note(id); n.EndSeq != c.endSeq || !n.Went {
					t.Fatalf("its note is %+v", n)
				}
				asked := calls.Load()
				w.again()
				after(time.Hour)
				if w.shows(id, 2); c.goesOn != (calls.Load() >= asked+20) || !c.goesOn && calls.Load() != asked {
					t.Fatalf("they went %d times again", calls.Load()-asked)
				}
				after(keepFor + time.Hour)
				if asked = calls.Load(); w.note(id).JobID != "" {
					t.Fatal("the note stays for good")
				}
				if after(time.Hour); calls.Load() != asked {
					t.Fatal("they go on after the note went")
				}
			})
		})
	}
}

// A result without room waits, says so, and holds the proof and the note back until it went.
func TestResultsWaitForRoom(t *testing.T) {
	for name, state := range map[string]contract.JobState{"it ended": contract.JobEnded, "it is lost": contract.JobLost} {
		t.Run(name, func(t *testing.T) {
			full := func([]string, contract.ResultsEnd) (contract.SentResults, error) {
				return contract.SentResults{Named: []string{"search-model/outputs/"}, Files: 1, Bytes: 4, Waits: true,
					Stays: []contract.JobResultFile{{Path: "search-model/outputs/big.pt", Why: contract.JobResultNoRoom}}}, nil
			}
			in(t, func(w *world) { w.send = full }, func(t *testing.T, w *world) {
				id := w.names("search-model/outputs/")
				w.lists(contract.JobRunning, id)
				after(time.Minute)
				w.lists(state, id)
				after(time.Hour)
				w.shows(id, 1, contract.JobResultNoRoom)
				if n := w.note(id); n.EndSeq != 0 {
					t.Fatalf("a result waits, and the proof is there: %+v", n)
				}
				after(keepFor + 24*time.Hour)
				w.again()
				w.shows(id, 1, contract.JobResultNoRoom)
				var calls atomic.Int64
				set(w, &w.send, home(&calls))
				after(2 * contract.DataSettleMs * time.Millisecond)
				if calls.Load() == 0 {
					t.Fatal("they never went")
				}
				if after(2 * time.Hour); w.note(id).JobID != "" {
					t.Fatalf("all went a week after the end, and the note stays: %+v", w.note(id))
				}
			})
		})
	}
}

// One that a program holds is asked for again soon, and a file sync that does not answer now is no end.
func TestResultsThatDoNotGoYet(t *testing.T) {
	var calls atomic.Int64
	in(t, nil, func(t *testing.T, w *world) {
		set(w, &w.send, func(p []string, end contract.ResultsEnd) (contract.SentResults, error) {
			switch calls.Add(1) {
			case 1:
				return contract.SentResults{}, errors.New("no connection")
			case 2, 3:
				return contract.SentResults{Named: p, Waits: true}, nil
			}
			return home(new(atomic.Int64))(p, end)
		})
		id := w.names("search-model/outputs")
		w.lists(contract.JobEnded, id)
		after(contract.DataSettleMs*time.Millisecond + 30*time.Second)
		if n := w.note(id); n.EndSeq != 12 || calls.Load() != 4 {
			t.Fatalf("it was asked %d times: %+v", calls.Load(), n)
		}
	})
}

// A space that this device has no more gives no result, so its note goes by its age.
func TestResultsOfASpaceThatIsGone(t *testing.T) {
	in(t, func(w *world) {
		w.send = func([]string, contract.ResultsEnd) (contract.SentResults, error) {
			return contract.SentResults{}, errors.New("no such space")
		}
	}, func(t *testing.T, w *world) {
		id := w.names("search-model/outputs")
		w.lists(contract.JobEnded, id)
		after(keepFor + 24*time.Hour)
		if w.note(id).JobID == "" {
			t.Fatal("the note went before its results")
		}
		w.end()
		w.o.Spaces = func() []contract.LocalSpace { return nil }
		w.begin()
		after(2 * time.Hour)
		if w.note(id).JobID != "" {
			t.Fatal("the note stays for good")
		}
	})
}

// On a PC nothing is opened while another command runs in the project.
func TestResultsOnAPC(t *testing.T) {
	var calls atomic.Int64
	in(t, func(w *world) { w.o.PC, w.send = true, home(&calls) }, func(t *testing.T, w *world) {
		id := w.names("Search-Model/outputs") // Windows finds the project by these letters too
		if n := w.note(id); !slices.Equal(n.Results, []string{"search-model/outputs"}) {
			t.Fatalf("the note has %v", n.Results)
		}
		w.lists(contract.JobRunning, id)
		after(3 * time.Second)
		second := w.msg()
		second.Command = "another"
		w.lists(contract.JobRunning, id, second.JobID)
		w.ask(second)
		after(3 * time.Second)
		job := func(id string, state contract.JobState) contract.Job {
			return contract.Job{JobRecord: contract.JobRecord{JobID: id}, State: state}
		}
		set(w, &w.list, []contract.Job{job(id, contract.JobLost), job(second.JobID, contract.JobRunning)})
		after(time.Hour)
		if calls.Load() != 0 {
			t.Fatal("a file was opened while a command ran")
		}
		w.lists(contract.JobEnded, second.JobID)
		after(5 * time.Minute)
		if w.shows(id, 2); w.note(id).EndSeq != 12 {
			t.Fatalf("no proof: %+v", w.note(id))
		}
	})
}

// A path that can never come begins nothing, and one that nobody could look at yet does not hold a start up.
func TestResultsThatAreNone(t *testing.T) {
	in(t, func(w *world) {
		w.check = func(project, path string, dir bool) (contract.ResultRefusal, error) {
			if project != "search-model" {
				return "", errors.New("the project is " + project)
			}
			switch path {
			case "search-model/.env":
				return contract.ResultPrivate, nil
			case "search-model/node_modules":
				if dir {
					return contract.ResultBuiltin, nil
				}
			case "search-model/busy":
				return "", errors.New("it has something else to do")
			}
			return "", nil
		}
	}, func(t *testing.T, w *world) {
		for _, p := range []string{"search-model", "search-model/", "search-model/../other", "other/outputs", "search-models/outputs", "/etc", "search-model/.env",
			"search-model/node_modules/"} {
			m := w.msg()
			m.Results = []string{"search-model/outputs", p}
			if r := w.ask(m); r.State != contract.JobStartRefused || r.Why != contract.JobStartResults || r.Results {
				t.Errorf("%q: %+v", p, r)
			}
			if n := w.note(m.JobID); n.State != refused || n.Why != string(contract.JobStartResults) || n.Command != "" || len(n.Results) != 0 {
				t.Errorf("%q: the refusal is noted, and nothing else (jobs.md §15.3): %+v", p, n)
			}
		}
		w.names("search-model/busy")
	})
	in(t, nil, func(t *testing.T, w *world) {
		if r := w.ask(w.msg()); r.Results {
			t.Fatalf("it named none, and the answer is %+v", r)
		}
	})
}

// A device that is killed at any step between the end of the command and the proof sends what was named, and runs nothing twice.
func TestResultsAfterAKill(t *testing.T) {
	for _, place := range []string{results + " 1", "went 1", "noted 8", "noted 9", "noted 10", "noted 11"} {
		t.Run(place, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			defer w.cleanJobs()
			run := func(env ...string) string {
				c := exec.Command(os.Args[0])
				c.Env = append(append(os.Environ(), deviceEnv+"="+w.root, resultsEnv+"=1", "GORACE=atexit_sleep_ms=0"), env...)
				b, _ := c.CombinedOutput()
				return strings.TrimSpace(string(b))
			}
			first := run(killEnv + "=" + place)
			if !strings.HasPrefix(place, "noted ") && first != "killed at "+place {
				t.Fatalf("nothing was killed: %s", first)
			}
			last := run()
			b, err := os.ReadFile(filepath.Join(w.notes, theStart+".json"))
			must(t, err)
			var n note
			must(t, json.Unmarshal(b, &n))
			if n.EndSeq != 11 || !n.Went || n.Sent == nil || n.Sent.Files == nil || *n.Sent.Files != 1 {
				t.Errorf("%s, then %s: the note is %s", first, last, b)
			}
			if b, _ := os.ReadFile(w.log); strings.Count(string(b), "\n") != 1 {
				t.Errorf("the command ran %d times", strings.Count(string(b), "\n"))
			}
		})
	}
}

// What git does not ignore below a named folder goes with the ordinary files, so it is counted after those, and a file of those that does
// not go holds no result back. An end with exit code 0 leaves no half of a file, and another command there can be in the middle of one.
func TestResultsAreCountedAfterTheOthers(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		var order []string
		set(w, &w.flush, func() (int64, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if order = append(order, "others"); len(order) < 3 {
				return 0, errors.New("one of them does not go")
			}
			return 7, nil
		})
		var ends []contract.ResultsEnd
		set(w, &w.send, func(p []string, end contract.ResultsEnd) (contract.SentResults, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			order, ends = append(order, "results"), append(ends, end)
			return contract.SentResults{Named: p, Seq: 12}, nil
		})
		id, second := w.names("search-model/outputs"), w.msg()
		second.Command = "another"
		w.ask(second)
		w.lists(contract.JobRunning, id, second.JobID) // both have begun before the first one ends
		after(time.Second)
		zero := int64(0)
		done := contract.Job{JobRecord: contract.JobRecord{JobID: id}, State: contract.JobEnded, End: &contract.JobEnd{EndedAt: time.Now().UnixMilli(), ExitCode: &zero}}
		runs := contract.Job{JobRecord: contract.JobRecord{JobID: second.JobID}, State: contract.JobRunning}
		set(w, &w.list, []contract.Job{done, runs})
		after(time.Minute)
		w.mu.Lock()
		if got := strings.Join(order, " "); got != "others results others results" {
			t.Errorf("the order is %s", got)
		}
		if len(ends) == 0 || ends[0].Bad || !ends[0].On {
			t.Errorf("the ends are %+v", ends)
		}
		w.mu.Unlock()
		if n := w.note(id); n.EndSeq != 12 {
			t.Errorf("no proof: %+v", n)
		}
	})
}

// A second start of the same command reads the note of the first one while that one goes on with its steps (with -race). The first one
// begins after that: the list of this world does not know a command that has begun, as a real one does.
func TestTheSameCommandRightAfter(t *testing.T) {
	for range 20 {
		var asked chan struct{}
		in(t, func(w *world) {
			asked = make(chan struct{})
			w.setup = func(ctx context.Context, _ Start, _ func(State)) ([]string, error) {
				select {
				case <-asked:
				case <-ctx.Done():
				}
				return nil, ctx.Err()
			}
		}, func(t *testing.T, w *world) {
			id := w.starts()
			r := w.ask(w.msg())
			close(asked)
			if r.Why != contract.JobStartSame || r.JobID != id {
				t.Fatalf("the answer is %+v", r)
			}
		})
	}
}

// After a cut line the end is proved soon, and a line that stays away is asked for ever more rarely.
func TestTheProofAfterACutLine(t *testing.T) {
	in(t, nil, func(t *testing.T, w *world) {
		var tries atomic.Int64
		cut := func() (int64, error) { tries.Add(1); return 0, errors.New("no connection") }
		set(w, &w.flush, cut)
		id := w.names("search-model/outputs")
		w.lists(contract.JobEnded, id)
		after(20 * time.Second)
		set(w, &w.flush, func() (int64, error) { return 9, nil })
		if after(30 * time.Second); w.note(id).EndSeq != 9 {
			t.Fatalf("the line is back for 30 s, and there is no proof: %+v", w.note(id))
		}
		set(w, &w.flush, cut)
		id = w.names("search-model/outputs")
		w.lists(contract.JobEnded, id)
		after(24 * time.Hour)
		if n := tries.Load(); n > 24*60*60*1000/contract.DataSettleMs+20 {
			t.Fatalf("a day without a line had %d tries", n)
		}
	})
}

// A command reads the newest results of another one. When they cannot come, or do not move any more, it begins and its output says so.
func TestAStartWaitsForResults(t *testing.T) {
	coming := contract.MissingResults{Count: 2, Coming: 2, Path: "search-model/outputs/model.pt", Size: 5}
	for name, c := range map[string]struct {
		is    contract.MissingResults
		moves bool
		waits bool
		says  string
	}{
		"they come":                     {coming, true, true, ""},
		"they stand still":              {coming, false, true, "[Lunafold: the newest results of another command, such as outputs/model.pt, are not on gpu-box yet.]"},
		"a command runs in the project": {contract.MissingResults{Count: 1, Path: "search-model/outputs/model.pt", Rule: contract.ResultBusy}, false, false, "[Lunafold: the newest outputs/model.pt of another command is not on gpu-box yet.]"},
		"one was deleted here":          {contract.MissingResults{Count: 1, Path: "search-model/outputs/model.pt", Rule: contract.ResultDeleted}, false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var first string
			in(t, func(w *world) { w.coming, w.first = c.is, &first }, func(t *testing.T, w *world) {
				id := w.starts()
				w.lists(contract.JobRunning, id)
				for range 9 {
					after(time.Minute)
					if c.moves {
						set(w, &w.loaded, get(w, &w.loaded)+1)
					}
				}
				if c.waits {
					w.waits(id, files, "waiting for the results of another command", false)
				}
				if after(2 * time.Minute); c.moves {
					w.waits(id, files, "waiting for the results of another command", false)
					set(w, &w.coming, contract.MissingResults{Here: 2})
					after(time.Minute)
				}
				w.began(id)
				if !strings.Contains(first, c.says) || c.says == "" && strings.Contains(first, "another command") {
					t.Fatalf("its output begins with %q", first)
				}
			})
		})
	}
}
