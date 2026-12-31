package tools

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// realOutput answers as a machine does: without From the last Max bytes.
type realOutput struct {
	*world
	text func() string
	job  func(id string) contract.JobView
	from []int64 // what was asked for; -1: the end
}

func (h *realOutput) JobOutput(ctx context.Context, device, id string, r contract.JobRead, wait time.Duration) (contract.JobOutputResponse, error) {
	select {
	case <-time.After(wait):
	case <-ctx.Done():
		return contract.JobOutputResponse{}, ctx.Err()
	}
	all, from := h.text(), 0
	if h.set(func() { h.from = append(h.from, -1) }); r.From != nil {
		from = int(min(*r.From, int64(len(all))))
	} else if r.Max > 0 && len(all) > r.Max {
		from = len(all) - r.Max
	}
	return contract.JobOutputResponse{Job: h.job(id), Text: all[from:], From: int64(from), To: int64(len(all)), Size: int64(len(all))}, nil
}

// What a command did not have there is said in the answer of run, also when it printed more than an answer shows.
func TestFirstLinesOfALongOutput(t *testing.T) {
	heads := map[string]string{
		"a name":         "[Lunafold: src/aux.c is not on My PC, since Windows cannot hold this name. Rename it on a machine that has it.]\n",
		"older values":   "[Lunafold: .env on My PC keeps values of its own, which can be older than yours. Change them there.]\n",
		"older results":  "[Lunafold: the newest data/table.csv of another command is not on My PC yet]\n",
		"a file at home": "[Lunafold: tests/key.pem stays on MacBook Air, since its name says that it can hold a key or a password.]\n",
	}
	tests := strings.Repeat("ok tests/test_model.py::test_shapes PASSED\n", 300) + "300 passed\n"
	for name, first := range heads {
		for _, ends := range []bool{true, false} {
			for _, typed := range []bool{false, true} {
				if typed && !ends {
					continue
				}
				t.Run(name+map[bool]string{true: " ended", false: " runs"}[ends]+map[bool]string{true: " typed", false: ""}[typed], func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						w := newWorld()
						began := time.Now().UnixMilli()
						w.start = func(int) (contract.JobStartResult, error) {
							return contract.JobStartResult{State: contract.JobStartRuns, StartedAt: num(began)}, nil
						}
						h := &realOutput{world: w, text: func() string { return first + tests }}
						h.job = func(id string) contract.JobView {
							j := contract.JobView{DeviceID: devPC, JobRef: contract.JobRef{JobID: id, SpaceID: spaceA, Cwd: "model", Name: "python train.py",
								StartedAt: began, From: &contract.JobFrom{DeviceID: devSelf}}}
							if ends {
								j.EndedAt = num(began + 3000)
							}
							return j
						}
						there := thereOf(t, w, func(o *ThereOptions) { o.Hub, o.Patient = h, typed })
						var said []string
						text, err := there.Run(t.Context(), trainAsk, func(s string) { said = append(said, s) })
						if typed {
							text = strings.Join(said, "\n")
						}
						if err != nil {
							t.Fatal(err)
						}
						file := strings.Fields(strings.TrimPrefix(first, "[Lunafold: "))[0]
						if name == "older results" {
							file = "data/table.csv"
						}
						if !strings.Contains(text, file) {
							t.Errorf("run says nothing of %s:\n%s\n...\n%s", file, text[:min(len(text), 420)], text[max(0, len(text)-60):])
						}
						if ends && !typed { // a look later, also of another process
							later, err := thereOf(t, w, func(o *ThereOptions) { o.Hub = h }).Jobs(t.Context(), JobsAsk{ID: w.sent()[0].id})
							if err != nil {
								t.Fatal(err)
							}
							if !strings.Contains(later, file) {
								t.Errorf("jobs says nothing of %s:\n%s", file, later[:min(len(later), 420)])
							}
						}
					})
				})
			}
		}
	}
}
