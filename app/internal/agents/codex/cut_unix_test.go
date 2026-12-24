//go:build !windows

package codex

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func (r *testProcRig) mustKeep(want string) {
	r.Helper()
	id, text, ok := r.a.CutReply(testProcSid)
	if text != want || ok != (want != "") || (id != "") != ok {
		r.Fatalf("kept %q %q %v, want %q", id, text, ok, want)
	}
}

// agents.md §8.7: what a reply said last is kept as long as it is in no file, until the next prompt, and nothing twice.
func TestProcCutReply(t *testing.T) {
	r := testProcNew(t)
	r.mustKeep("") // no prompt yet
	run := r.begin()
	run.mustAsk("end_turn", "say one two")
	r.mustKeep("") // Codex wrote it itself

	run.askAndStop(func() bool { return strings.HasSuffix(run.said(), "three, fo") }, "say all of this", "begin three, fo", "wait")
	r.mustKeep("three, fo")
	r.mustKeep("three, fo") // the same as often as somebody asks
	run.askAndStop(func() bool { return strings.HasSuffix(run.said(), "all of it") }, "say all of it", "wait")
	r.mustKeep("") // it was complete before the stop

	if _, err := run.ask("begin five, s", "fail the model is gone"); err == nil {
		t.Fatal("no error")
	}
	r.mustKeep("five, s") // and not codex-acp's words about the error
	if _, err := run.ask("say six", "fail the model is gone"); err == nil {
		t.Fatal("no error")
	}
	r.mustKeep("")

	run.mustAsk("end_turn", "/status")
	r.mustKeep("all is well\n\nand quiet") // no file has it
	run.mustAsk("end_turn", "ran")
	r.mustKeep("") // forgotten with the next prompt
}

// While a reply runs it is the text so far. A process that is killed or crashes leaves the text to this adapter.
func TestProcCutReplyWithoutAnEnd(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	ended := make(chan error, 1)
	go func() {
		_, err := run.ask("begin seven, ei", "wait")
		ended <- err
	}()
	r.eventually("the text", func() bool { return run.said() == "seven, ei" })
	r.mustKeep("seven, ei")
	if err := run.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("%v", err)
	}
	r.mustKeep("seven, ei")

	run = r.spawn()
	if _, err := run.ResumeSession(t.Context(), testProcSid, r.cwd); err != nil {
		t.Fatal(err)
	}
	r.mustKeep("seven, ei") // a new process is no new prompt
	if _, err := run.ask("begin nine", "die"); !contract.IsCode(err, contract.CodeAgentCrashed) {
		t.Fatalf("%v", err)
	}
	r.mustKeep("nine")
}

// The file can be a moment behind. After a good end nothing is kept although the line is not there yet. After a cut the
// answer waits for the end of the turn in the file, but not for ever.
func TestProcCutReplyWithALateFile(t *testing.T) {
	r := testProcNew(t, "writes-late")
	r.begin().mustAsk("end_turn", "say one")
	r.mustKeep("")

	r = testProcNew(t, "ends-late")
	run := r.begin()
	run.askAndStop(func() bool { return run.said() != "" }, "begin one, tw", "wait")
	start := time.Now()
	r.mustKeep("one, tw")
	if !r.a.disk.ended(testProcSid) {
		t.Fatalf("answered after %v, before the file held the end", time.Since(start))
	}

	r = testProcNew(t, "never-ends")
	r.a.exitWait = 500 * time.Millisecond
	run = r.begin()
	run.askAndStop(func() bool { return run.said() != "" }, "begin one, tw", "wait")
	start = time.Now()
	r.mustKeep("one, tw")
	if took := time.Since(start); took < 500*time.Millisecond || took > 10*time.Second {
		t.Fatalf("waited %v", took)
	}
}

// A reply that is stopped with a command running keeps its text over the end of its Codex.
func TestProcCutReplyOfAStoppedCommand(t *testing.T) {
	r := testProcNew(t)
	run := r.begin()
	run.askAndStop(func() bool { all, _ := r.commands(); return len(all) == 1 }, "begin I run it, an", "run", "wait")
	r.mustKeep("I run it, an")
}
