package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// noAnswer is a start on My PC, which went away in the same moment, by a program of this computer that is gone since. open is the next one.
func noAnswer(t *testing.T, patient, killed bool) (l *liar, w *world, id string, open func() *There) {
	t.Helper()
	l, me := newLiar()
	l.target, l.err = knowsNothing, contract.NewError(contract.CodeUnavailable, "")
	w = newWorld()
	dir := t.TempDir()
	open = func() *There {
		return thereOf(t, w, func(o *ThereOptions) { o.Hub, o.StateDir, o.Patient = NewSigned(l, me), dir, patient })
	}
	first := open()
	said, err := first.Run(t.Context(), trainAsk, func(text string) {
		if strings.Contains(text, "I do not know yet") {
			id = text
		}
	})
	if patient != errors.Is(err, ErrUnsure) || patient != (said == "") || !strings.Contains(id+said, "I do not know yet if My PC has your command") {
		t.Fatalf("%q %q, %v", id, said, err)
	}
	var s contract.StartText
	if err := json.Unmarshal([]byte(l.sent()[0].Signed.Text), &s); err != nil {
		t.Fatal(err)
	}
	if killed { // it ends without a word, and its lock goes with it
		first.stop()
		synctest.Wait()
		w.set(func() { w.sending = nil })
	} else {
		first.Close()
	}
	w.set(func() { w.machines[1].State = "offline" })
	return l, w, s.Job, open
}

func list(t *testing.T, there *There) string {
	t.Helper()
	text, err := there.Jobs(t.Context(), JobsAsk{Folder: "/dev/model"})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// run ends with "I do not know yet" and "Look with lunafold jobs", and the hub's list does not have the start. So this computer names it.
func TestAStartThatNobodyAnswered(t *testing.T) {
	for name, c := range map[string]struct{ patient, killed bool }{"a person": {true, false}, "an agent": {}, "a window that was killed": {true, true}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l, w, id, open := noAnswer(t, c.patient, c.killed)
				const needs = "Keep this computer on: \"python train.py\" on My PC still needs it."
				holds(t, list(t, open()), "\"python train.py\" on My PC ("+id+"): nobody knows yet if My PC has it. Do not start it again. My PC is not there since ", needs)
				text, _ := open().Jobs(t.Context(), JobsAsk{ID: id})
				holds(t, text, "I do not know yet if My PC has your command ("+id+"). Do not start it again")

				back := func(online bool) {
					l.set(func() {
						if l.err = nil; !online {
							l.err = contract.NewError(contract.CodeUnavailable, "")
						}
					})
					w.set(func() { w.machines[1].State = map[bool]string{true: "online", false: "offline"}[online] })
				}
				back(true)
				holds(t, list(t, open()), "): My PC does not have it yet ("+id+"). It can still come until ", needs)

				// Its order has run out, and the machine is away: it can have taken the start before. Nobody says that nothing was started.
				back(false)
				time.Sleep(time.Hour)
				text = list(t, open())
				holds(t, text, "nobody knows yet if My PC has it. Do not start it again.", canClose)
				lacks(t, text, "You can start it again")

				back(true)
				holds(t, list(t, open()), "): My PC never got it. Nothing was started. You can start it again.")
				if text = list(t, open()); strings.Contains(text, id) {
					t.Errorf("it was told, and stays in the list: %s", text)
				}
			})
		})
	}
}

func TestAStartThatWasTakenWithoutAnAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, w, id, open := noAnswer(t, true, false)
		w.set(func() { w.machines[1].State = "online" })
		l.set(func() {
			j := jobOf(id)
			j.From = &contract.JobFrom{DeviceID: devSelf}
			l.err, l.target = nil, func(contract.SignedQuestion, string) (any, error) { return contract.JobReadResult{Job: j}, nil }
			l.reports = []contract.Signed{l.report(devPC, contract.ReportText{At: time.Now().UnixMilli(), Jobs: []contract.JobRef{j}})}
		})
		there := open()
		if text, err := there.Jobs(t.Context(), JobsAsk{}); err != nil || strings.Count(text, id) != 1 || !strings.Contains(text, "on My PC ("+id+"): runs since ") {
			t.Errorf("%s, %v", text, err)
		}
		if left, err := os.ReadDir(filepath.Join(there.StateDir, "unanswered")); err != nil || len(left) > 0 {
			t.Errorf("the hub's list has it, and a note is left: %v, %v", left, err)
		}
	})
}

func TestAStopOfAStartThatNobodyAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l, w, id, open := noAnswer(t, true, false)
		if text, err := open().Stop(t.Context(), id); err == nil || !strings.HasPrefix(err.Error(), "There is no answer from My PC") {
			t.Errorf("%q, %v", text, err)
		}
		w.set(func() { w.machines[1].State = "online" })
		l.set(func() { l.err = nil })
		if text, err := open().Stop(t.Context(), id); err != nil || text != "My PC never got it. Nothing was started. You can start it again." {
			t.Errorf("%q, %v", text, err)
		}
		if text := list(t, open()); strings.Contains(text, id) {
			t.Error(text)
		}
	})
}

// One second after run said that a command ended, the last report of its machine can still say that it gets ready.
func TestTheListIsAsNewAsTheMachine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		id := contract.NewID(contract.IDPrefixJob, time.Now())
		open := jobThatEnded(id, func(j *contract.JobView) { j.EndedAt, j.EndSeq, j.Waits = nil, nil, "files" })
		w.list = []contract.JobView{open}
		asked := 0
		w.newer = func(_ context.Context, device, job string, _ time.Duration) (contract.JobOutputResponse, error) {
			if asked++; device != open.DeviceID || job != id {
				t.Errorf("asked %s about %s", device, job)
			}
			return contract.JobOutputResponse{Job: jobThatEnded(id, nil)}, nil
		}
		text := list(t, thereOf(t, w, nil))
		holds(t, text, "("+id+"): ", "ended after ", ", done.")
		lacks(t, text, "getting ready")

		// One that is not there is not asked: the list has its last word.
		w.set(func() {
			for i := range w.machines {
				if w.machines[i].ID == open.DeviceID {
					w.machines[i].State = "offline"
				}
			}
		})
		holds(t, list(t, thereOf(t, w, nil)), "waits for its files")
		if asked != 1 {
			t.Errorf("%d questions", asked)
		}
	})
}
