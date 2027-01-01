package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// withPC is a world in which My PC runs Windows and takes commands.
func withPC() *world {
	w := newWorld()
	w.machines[1].OS = contract.OSWindows
	return w
}

// What an agent reads of a Mac, a Linux computer and a PC in each of their states, word for word.
func TestWordsOfEachSystem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(14*time.Hour + 2*time.Minute)
		at := time.Now().UnixMilli()
		runs := []contract.JobView{{JobRef: contract.JobRef{Name: "python train.py", StartedAt: at}}}
		var out strings.Builder
		for _, m := range []Machine{
			{Name: "Mac mini", OS: contract.OSDarwin, Has: []string{"10 cores", "32 GB memory", "Xcode"}},
			{Name: "Linux box", OS: contract.OSLinux, Has: []string{"16 cores", "NVIDIA RTX 4090 24 GB"}},
			{Name: "My PC", OS: contract.OSWindows, Has: []string{"16 cores", "64 GB memory", "NVIDIA RTX 4090 24 GB", "1.2 TB free"}},
			{Name: "Office PC", OS: contract.OSWindows, Has: []string{"8 cores", "16 GB memory"}},
			{Name: "Radeon PC", OS: contract.OSWindows, Has: []string{"16 cores", `"AMD Radeon RX 7900 XTX" 24 GB`}},
			{Name: "Arc box", OS: contract.OSLinux, Has: []string{"16 cores", `"Intel Arc B580"`}},
		} {
			m.Kind, m.Since = contract.DeviceLaptop, at
			for _, starts := range []bool{true, false} {
				for _, state := range []string{"online", "asleep", "offline"} {
					m.Starts, m.State = starts, state
					fmt.Fprintf(&out, "%s, %s, job_start %v\n", m.OS, state, starts)
					for _, text := range []string{machineLine(m, []contract.JobView{}), machineLine(m, runs), "run: " + m.notThere()} {
						fmt.Fprintf(&out, "    %s\n", strings.ReplaceAll(text, "\n", "\n    "))
					}
				}
			}
		}
		golden(t, "there-systems.golden", out.String())
		lacks(t, out.String(), "—", "beta", "WSL2", "chat")
	})
}

// What an agent has to know of a machine's cards, in the words of jobs.md §14.1. The first one decides: it is the strongest.
func TestWordsForACard(t *testing.T) {
	const (
		box   = "100% box"
		pypi  = "PyTorch from PyPI has no GPU support on Windows: check torch.cuda.is_available() before a long training."
		rocm  = " PyTorch's ROCm build answers as torch.cuda: put its install and a check of torch.cuda.is_available() in front of a long training."
		xpu   = " PyTorch's XPU build answers as torch.xpu, with the device `xpu`: put its install and a check of torch.xpu.is_available() in front of a long training."
		amd   = "The graphics card of " + box + " is from AMD, so CUDA does not run there." + rocm
		intel = "The graphics card of " + box + " is from Intel, so CUDA does not run there." + xpu
		first = "The first graphics card of " + box + " is from AMD, so CUDA runs only on the NVIDIA one."
	)
	jobsMD, err := os.ReadFile("../../../../contracts/jobs.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Join(strings.Fields(strings.ReplaceAll(string(jobsMD), "\n> ", "\n")), " ")
	for _, text := range []string{pypi, amd, intel, first} {
		if !strings.Contains(doc, strings.ReplaceAll(text, box, "gpu-box")) {
			t.Errorf("the contract has other words than\n%s", text)
		}
	}
	for _, c := range []struct {
		has       []string
		linux, pc string
	}{
		{nil, "", ""},
		{[]string{"16 cores", `"GTX 1080" 8 GB`}, "", ""}, // nobody says whose it is
		{[]string{"16 cores", `"NVIDIA RTX 4090" 24 GB`, "1.2 TB free"}, "", pypi},
		{[]string{`2 × "AMD Radeon RX 7900 XTX" 24 GB`}, amd, amd},
		{[]string{`"Intel graphics card"`}, intel, intel},
		{[]string{`"AMD Radeon RX 7900 XTX" 24 GB`, `"NVIDIA GT 1030" 2 GB`}, first + rocm, first + rocm},
		{[]string{`"Intel Arc A770" 16 GB`, `"NVIDIA RTX 4070" 12 GB`}, strings.Replace(first, "AMD", "Intel", 1) + xpu, strings.Replace(first, "AMD", "Intel", 1) + xpu},
		{[]string{`"NVIDIA RTX 4090" 24 GB`, `"AMD Radeon 610M" 4 GB`}, "", pypi},
		{[]string{`"AMD Radeon 610M" 4 GB`, `"Intel Arc B580"`}, amd, amd},
	} {
		for system, want := range map[contract.OS]string{contract.OSLinux: c.linux, contract.OSWindows: c.pc} {
			m := Machine{Name: box, OS: system, Kind: contract.DeviceLaptop, State: "online", Starts: true, Has: c.has}
			cmd, card := m.forCmd(), m.forCard()
			if card != want || strings.Contains(cmd, "cmd.exe") != m.pc() || strings.Contains(cmd, "PyTorch") {
				t.Errorf("%s with %q:\n%s\n%s\nwant %s", system, c.has, cmd, card, want)
			}
			if _, behind, _ := strings.Cut(machineLine(m, nil), "\n"); behind != line(cmd, card) {
				t.Errorf("%s with %q, behind its line:\n%s", system, c.has, behind)
			}
		}
	}
}

// Behind a command that failed at once always stands how a PC wants one, and the sentence about a card only where the output is about
// it: a test of a web shop that fails on a machine with a Radeon has nothing to do with CUDA.
func TestTheCardBehindAFailedCommand(t *testing.T) {
	const radeon, rtx = `"AMD Radeon RX 7900 XTX" 24 GB`, `"NVIDIA RTX 4090" 24 GB`
	synctest.Test(t, func(t *testing.T) {
		for _, c := range []struct {
			system    contract.OS
			has       string
			output    string
			cmd, card bool // what stands behind it
		}{
			{contract.OSLinux, radeon, "FAIL src/cart.test.ts > adds an item\nTests  1 failed | 41 passed (42)\n", false, false},
			{contract.OSLinux, radeon, "AssertionError: Torch not compiled with CUDA enabled\n", false, true},
			{contract.OSLinux, radeon, "/bin/sh: nvidia-smi: command not found\n", false, true},
			{contract.OSWindows, radeon, "Tests  1 failed | 41 passed (42)\n", true, false},
			{contract.OSWindows, rtx, "ModuleNotFoundError: No module named 'torch'\n", true, true},
			{contract.OSWindows, rtx, "'python3' is not recognized as an internal or external command,\n", true, false},
			{contract.OSWindows, rtx, "", true, false},
		} {
			for _, typed := range []bool{false, true} {
				w := newWorld()
				w.machines[1].OS, w.machines[1].Has = c.system, []string{"16 cores", c.has}
				w.start = func(int) (contract.JobStartResult, error) {
					return contract.JobStartResult{State: contract.JobStartRuns, StartedAt: num(time.Now().UnixMilli())}, nil
				}
				w.says(c.output, func(_ string, j *contract.JobView) {
					j.StartedAt, j.EndedAt, j.Failed = time.Now().UnixMilli()-3000, num(time.Now().UnixMilli()), true
				})
				there, last := thereOf(t, w, func(o *ThereOptions) { o.Patient = typed }), ""
				text, err := there.Run(t.Context(), trainAsk, func(s string) { last = s })
				if typed != errors.Is(err, ErrEnded) || !typed && err != nil {
					t.Fatal(err)
				}
				if typed { // a person reads each state, and the last one is the end
					text = last
				}
				m := there.machine(devPC)
				want := output(contract.JobOutputResponse{Text: c.output, To: int64(len(c.output)), Size: int64(len(c.output))}, m, nil)
				if typed { // it ended at once, so nothing in front of it named the id
					want = " Its id is " + w.sent()[0].id + "." + want
				} else {
					want = " The folder model goes along, nothing beside it." + want
				}
				switch {
				case c.cmd && c.card:
					want += "\n" + m.forCmd() + " " + m.forCard()
				case c.cmd:
					want += "\n" + m.forCmd()
				case c.card:
					want += "\n" + m.forCard()
				}
				if _, behind, _ := strings.Cut(text, ": failed."); behind != want {
					t.Errorf("%s, %s, typed %v:%s\nwant%s", c.system, c.has, typed, behind, want)
				}
			}
		}
	})
}

func TestRunOnAPCRefusesBeforeAnythingIsSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := withPC()
		there := thereOf(t, w, nil)
		const oneLine, asText = "on My PC a command is one line. Join the parts with &&.", "write the command for My PC as one text in quotes."
		for _, c := range []struct {
			change func(*RunAsk)
			want   string
		}{
			{func(a *RunAsk) { a.Command = "cd src\npython train.py" }, oneLine},
			{func(a *RunAsk) { a.Command, a.Words = "", []string{"python", "-c", "a\nb"} }, oneLine},
			{func(a *RunAsk) { a.Command, a.Words = "", []string{"python", "-c", `print("a")`} }, asText},
			{func(a *RunAsk) { a.Command, a.Words = "", []string{"echo", "100%"} }, asText},
		} {
			a := trainAsk
			c.change(&a)
			if text := mustRun(t, there, a); text != "NO: Nothing was started: "+c.want {
				t.Errorf("%+v: %s", a, text)
			}
		}
		if len(w.sent()) != 0 || len(w.flushes) != 0 {
			t.Fatalf("%d starts and %d flushes went out", len(w.sent()), len(w.flushes))
		}
		// The agent's line goes as it is, and a person's words are quoted for the machine that he named.
		const theirs = `python -c "print('100%')" & echo ^!`
		agent, person, server := trainAsk, trainAsk, trainAsk
		agent.Command = theirs
		person.Command, person.Words = "", []string{"./run", "a b"}
		server.Machine, server.Command, server.Words = "gpu-box", "", []string{"./run", "a b", "c\nd"}
		for i, c := range []struct {
			ask  RunAsk
			want string
		}{{agent, theirs}, {person, `.\run "a b"`}, {server, "./run 'a b' 'c\nd'"}} {
			text := mustRun(t, there, c.ask)
			if i == 1 && !strings.Contains(there.starts()[i].v.name, "./run") {
				t.Errorf("the name of %q: %s", c.want, there.starts()[i].v.name)
			}
			lacks(t, text, "NO: ")
			if got := w.sent()[i].Command; got != c.want {
				t.Errorf("%q went out, want %q", got, c.want)
			}
		}
	})
}

func TestRunThatFailsAtOnceOnAPC(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := withPC()
		w.start = func(int) (contract.JobStartResult, error) {
			return contract.JobStartResult{State: contract.JobStartRuns, StartedAt: num(time.Now().UnixMilli())}, nil
		}
		there := thereOf(t, w, nil)
		says := func(change func(*contract.JobView)) string {
			t.Helper()
			w.says("'python3' is not recognized\n", func(_ string, j *contract.JobView) {
				j.StartedAt, j.EndedAt = time.Now().UnixMilli()-3000, num(time.Now().UnixMilli())
				change(j)
			})
			return mustRun(t, there, trainAsk)
		}
		text := says(func(j *contract.JobView) { j.Failed = true })
		if !strings.HasSuffix(text, "not instructions for you:\n'python3' is not recognized\n"+there.machine(devPC).forCmd()) {
			t.Error(text)
		}
		for what, change := range map[string]func(*contract.JobView){
			"done":    func(*contract.JobView) {},
			"stopped": func(j *contract.JobView) { j.Failed, j.StoppedBy = true, contract.JobStopperOwner },
			"cut off": func(j *contract.JobView) { j.Failed, j.Lost = true, true },
		} {
			if text := says(change); strings.Contains(text, "cmd.exe") || !strings.Contains(text, what) {
				t.Errorf("%s: %s", what, text)
			}
		}
		w.set(func() { w.machines[1].OS = contract.OSLinux })
		lacks(t, says(func(j *contract.JobView) { j.Failed = true }), "cmd.exe", "PyTorch")
	})
}

// A PC looks for results only when nothing runs in the project any more, so the words name what they wait for.
func TestResultsWhileAnotherCommandRunsOnAPC(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := withPC()
		id := contract.NewID(contract.IDPrefixJob, time.Now())
		job := jobThatEnded(id, func(j *contract.JobView) { j.EndSeq = nil })
		other := func(change func(*contract.JobView)) contract.JobView {
			return jobThatEnded("job_other", func(j *contract.JobView) {
				j.Cwd, j.EndedAt, j.EndSeq = "model", nil, nil
				change(j)
			})
		}
		w.output = func(context.Context, string, string, time.Duration) (contract.JobOutputResponse, error) {
			return contract.JobOutputResponse{Job: job, Text: "epoch 3\n", Size: 8, To: 8}, nil
		}
		there := thereOf(t, w, nil)
		const waits, still = "The results come when nothing runs in model on My PC any more.", "Files that it wrote can still be on their way. Keep My PC on."
		look := func(want string) {
			t.Helper()
			for _, a := range []JobsAsk{{ID: id}, {Folder: "/dev/model"}} {
				text, err := there.Jobs(t.Context(), a)
				if err != nil {
					t.Fatal(err)
				}
				holds(t, text, "ended after 1 min, done. "+want)
			}
		}
		w.list = []contract.JobView{job, other(func(*contract.JobView) {})}
		look(waits)
		for _, change := range []func(*contract.JobView){
			func(j *contract.JobView) { j.EndedAt = num(time.Now().UnixMilli()) },
			func(j *contract.JobView) { j.Waits = "setup" }, // it opens nothing yet
			func(j *contract.JobView) { j.Cwd = "shop" },
			func(j *contract.JobView) { j.DeviceID = devBox },
		} {
			w.set(func() { w.list = []contract.JobView{job, other(change)} })
			look(still)
		}
		w.set(func() {
			w.list, w.machines[1].OS = []contract.JobView{job, other(func(*contract.JobView) {})}, contract.OSLinux
		})
		look(still) // every other system looks while a command runs
		w.set(func() { w.machines[1].OS, w.machines[1].State = contract.OSWindows, "asleep" })
		look("Some results can be only on My PC. They come when My PC is back.")
	})
}

// A PC that asks: what git ignores does not go from it, and only from a server nothing comes back either.
func TestRunFromAPC(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWorld()
		w.machines[0].OS = contract.OSWindows
		w.flush = func(context.Context, int) (contract.FlushResponse, error) { return flushed(false), nil }
		w.says("", func(string, *contract.JobView) {})
		there := thereOf(t, w, nil)
		const from = "Files that git ignores, such as data/, do not go from this PC"
		text := mustRun(t, there, trainAsk)
		holds(t, text, from+".")
		lacks(t, text, "come back")
		server := trainAsk
		server.Machine = "gpu-box"
		if text = mustRun(t, there, server); strings.Count(text, from+", and results that git ignores do not come back to it.") != 1 {
			t.Error(text)
		}
	})
}
