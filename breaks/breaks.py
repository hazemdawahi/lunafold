
#!/usr/bin/env python3
"""One break of the program at a time: breaks.py on <name> | off <name> | list. Each text has to stand in its file exactly once."""
import os, sys
TOP = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
A, R = "app/internal/", "router/src/control/"
STARTS, END, PREP = A + "runtime/starts/starts.go", A + "runtime/starts/end.go", A + "runtime/starts/prepare.go"
THERE, KEEP, ANSWER = A + "jobs/tools/there.go", A + "jobs/keeper/keep.go", A + "runtime/jobhost/answer.go"
CONN = A + "runtime/wsclient/conn.go"

BREAKS = {
    # 1. A start that is asked again after a lost answer.
    "resend-new-id": [(THERE, "\t\tlost = true\n", "\t\tlost = true\n\t\tid = contract.NewID(contract.IDPrefixJob, time.Now())\n")],
    "device-starts-again": [(STARTS, "\tif j := s.all[m.JobID]; j != nil {\n\t\tdefer s.mu.Unlock()\n",
                             "\tif j := s.all[m.JobID]; j != nil {\n\t\tdefer s.mu.Unlock()\n\t\tif j.State == started && j.EndedAt == 0 {\n\t\t\tn := j.note\n\t\t\tn.JobID, n.Command, n.State, n.StartedAt = contract.NewID(contract.IDPrefixJob, s.now()), m.Command, waits, 0\n\t\t\tagain := &one{note: n, says: map[string]said{}, over: closed}\n\t\t\ts.all[n.JobID] = again\n\t\t\ts.goOn(again)\n\t\t}\n")],
    "unknown-as-nothing": [(THERE, "\t\t\ts.change(func(v *view) { v.phase = unknown })\n\t\t\tbreak\n", "\t\t\ts.refuse(\"your hub did not answer in time. Ask again in a minute.\")\n\t\t\tbreak\n")],
    "lost-answer-is-no": [(THERE, "\t\tif err != nil && !lost && certain(err) {", "\t\t_ = lost\n\t\tif err != nil {")],
    "hub-says-not-asked": [(R + "job-start.ts", 'throw err instanceof FilesError && reasonOf(err.details) !== undefined ? err : new FilesError("unavailable", "the device does not answer");',
                            'throw err instanceof FilesError && reasonOf(err.details) !== undefined ? err : new FilesError("machine_unavailable", "the device is not there now", { deviceId, reason: "gone", asked: false });')],
    "unknown-start-not-listed": [(THERE, "\tfor _, s := range now {\n\t\tif !listed[s.JobID] &&", "\tfor _, s := range now[:0] {\n\t\tif !listed[s.JobID] &&")],
    # 2. A command that ends with the computer that asked, or with its background program.
    "dies-with-asker": [(THERE, "func (t *There) Close() {\n", "func (t *There) Close() {\n\tfor _, s := range t.starts() {\n\t\tif v, _, _ := s.look(); v.phase == runs || v.phase == waits {\n\t\t\t_, _ = t.Hub.StopJob(context.Background(), v.machine.ID, v.id)\n\t\t}\n\t}\n")],
    "dies-with-the-line": [
        (CONN, "// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).\n", "// Lines is how many connections this process had.\nvar Lines atomic.Int64\n\n// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).\n"),
        (CONN, "\tlimit := cn.c.cfg.OfflineAfter\n", "\tLines.Add(1)\n\tlimit := cn.c.cfg.OfflineAfter\n"),
        (A + "runtime/jobhost/host.go", "\twatching, logged := false, false\n", "\tgo h.cutOff(ctx)\n\twatching, logged := false, false\n"),
        (ANSWER, "func result(r contract.JobRef, err error) (any, error) {\n", "func (h *Host) cutOff(ctx context.Context) {\n\tfor n := wsclient.Lines.Load(); pause(ctx, time.Second) == nil; {\n\t\tif now := wsclient.Lines.Load(); now != n {\n\t\t\tn = now\n\t\t\truns, _ := h.Runs()\n\t\t\tfor _, j := range runs {\n\t\t\t\t_ = h.Store.Stop(context.WithoutCancel(ctx), []string{j.JobID}, contract.JobStopperMachine, time.Second)\n\t\t\t}\n\t\t}\n\t}\n}\n\nfunc result(r contract.JobRef, err error) (any, error) {\n")],
    "dies-with-removal": [
        (A + "runtime/jobhost/host.go", "\twatching, logged := false, false\n", "\tgo h.leftBehind(ctx)\n\twatching, logged := false, false\n"),
        (A + "runtime/jobhost/signed.go", "func (h *Host) answer(", "func (h *Host) leftBehind(ctx context.Context) {\n\tfor pause(ctx, 2*scan) == nil {\n\t\t_ = h.o.Book.Fresh(ctx)\n\t\truns, _ := h.Runs()\n\t\tfor _, j := range runs {\n\t\t\tif s, ok := h.Starts.Of(j.JobID); ok {\n\t\t\t\tif _, is := signed.Machine(h.o.Book.List(), s.From.DeviceID); !is {\n\t\t\t\t\t_ = h.Store.Stop(ctx, []string{j.JobID}, contract.JobStopperMachine, scan)\n\t\t\t\t}\n\t\t\t}\n\t\t}\n\t}\n}\n\nfunc (h *Host) answer(")],
    "service-takes-jobs": [(A + "runtime/daemon/daemon.go", "\tgo func() { defer close(jobsDone); _ = d.jobs.Run(runCtx) }()\n",
                            "\tgo func() {\n\t\tdefer close(jobsDone)\n\t\t_ = d.jobs.Run(runCtx)\n\t\truns, _ := d.jobs.Runs()\n\t\tfor _, j := range runs {\n\t\t\t_ = d.jobs.Store.Stop(context.Background(), []string{j.JobID}, contract.JobStopperMachine, time.Second)\n\t\t}\n\t}()\n")],
    # 3. Output that loses a part.
    "output-gap-after-cut": [
        (CONN, "// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).\n", "// Lines is how many connections this process had.\nvar Lines atomic.Int64\n\n// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).\n"),
        (CONN, "\tlimit := cn.c.cfg.OfflineAfter\n", "\tLines.Add(1)\n\tlimit := cn.c.cfg.OfflineAfter\n"),
        (ANSWER, "\t\treturn &contract.JobReadResult{Job: r, From: out.From,", "\t\tif l := strings.SplitAfter(out.Text, \"\\n\"); wsclient.Lines.Load() > 1 && len(l) > 20 {\n\t\t\tout.Text = strings.Join(append(l[:8:8], l[12:]...), \"\")\n\t\t}\n\t\treturn &contract.JobReadResult{Job: r, From: out.From,")],
    "reader-skips-after-a-cut": [(A + "jobs/tools/follow.go", "\t\t\tif f.whole() && !f.gave {\n", "\t\t\tf.t.mu.Lock()\n\t\t\tif g := f.t.given[f.id]; g.begun {\n\t\t\t\tg.end, g.line = g.end+200, \"\"\n\t\t\t\tf.t.given[f.id] = g\n\t\t\t}\n\t\t\tf.t.mu.Unlock()\n\t\t\tif f.whole() && !f.gave {\n")],
    "reader-begins-anew-after-a-cut": [(A + "jobs/tools/follow.go", "\t\t\tif f.whole() && !f.gave {\n", "\t\t\tf.t.mu.Lock()\n\t\t\tdelete(f.t.given, f.id)\n\t\t\tf.t.mu.Unlock()\n\t\t\tif f.whole() && !f.gave {\n")],
    # 4. Results that are told before they are there.
    "home-without-look": [(THERE, "a.applied, a.refused = at.Seq >= last, at.Refused", "a.applied, a.refused = true, at.Refused")],
    "end-before-sent": [(END, "\t\t\t\tseq, stay, err = s.sent(ctx, j)\n", "\t\t\t\tseq = 1\n")],
    "named-results-given-up": [(END, "\tif err != nil {\n\t\treturn 0, err\n\t}\n\ts.at(j.JobID, \"went\")\n", "\tif err != nil {\n\t\treturn 0, nil\n\t}\n\ts.at(j.JobID, \"went\")\n")],
    "end-is-not-told": [(A + "runtime/jobhost/host.go", "\taway := false\n\tfor _, r := range list {\n", "\taway := false\n\tfor _, r := range list[:0] {\n")],
    "failed-is-done": [(A + "jobs/tools/words.go", "\t\treturn \"failed\"\n", "\t\treturn \"done\"\n")],
    "cut-is-the-end": [(THERE, "\tif !contract.IsCode(err, contract.CodeNotFound) || m.State != \"online\" {\n\t\treturn false\n\t}\n\ts.mu.Lock()\n", "\tif !contract.IsCode(err, contract.CodeNotFound) && m.State == \"online\" {\n\t\treturn false\n\t}\n\ts.mu.Lock()\n")],
    "end-with-file-behind": [(END, "\tcase len(behind) > 0:\n", "\tcase len(behind) > 1<<30:\n")],
    "end-sent-once": [(END, "\t\t\tif !s.wait(ctx, pause) || !s.has(j) {\n", "\t\t\tif pause > 0 || !s.wait(ctx, pause) || !s.has(j) {\n")],
    # 5. A computer that was removed.
    "removed-still-in": [(R + "auth.ts", 'if (device.revokedAt !== null) throw unauthorized("revoked");', 'if (device.revokedAt === -1) throw unauthorized("revoked");')],
    # 6. Stop.
    "stop-leaves-children": [
        (KEEP, "\t_ = unix.Kill(-k.sid, unix.SIGTERM)\n\tfor _, pid := range append(session, below...) {", "\t_ = unix.Kill(k.sid, unix.SIGTERM)\n\tfor _, pid := range append(session[:0], below[:0]...) {"),
        (KEEP, "\t\tfor _, pid := range append(session, below...) {\n\t\t\tif !seen[pid] {", "\t\tfor _, pid := range append(session, below...) {\n\t\t\tif !seen[pid] && pid == k.sid {"),
        (KEEP, "\tif len(session) == 0 && (k.stop == nil || len(below) == 0) {", "\tif len(session) == 0 && (k.stop == nil || len(below) == 0) || k.stop != nil && k.main != nil {")],
    "stop-leaves-own-session": [
        (KEEP, "\tsession, below := processes(k.sid)\n\t_ = unix.Kill(-k.sid, unix.SIGTERM)\n", "\tsession, below := processes(k.sid)\n\tbelow = nil\n\t_ = unix.Kill(-k.sid, unix.SIGTERM)\n"),
        (KEEP, "\t\tsession, below := processes(k.sid)\n\t\tfor _, pid := range append(session, below...) {\n\t\t\tif !seen[pid] {", "\t\tsession, below := processes(k.sid)\n\t\tbelow = nil\n\t\tfor _, pid := range append(session, below...) {\n\t\t\tif !seen[pid] {"),
        (KEEP, "\tif len(session) == 0 && (k.stop == nil || len(below) == 0) {", "\tif len(session) == 0 && (k.stop == nil || len(below) >= 0) {")],
    "stop-without-grace": [(KEEP, "\t_ = unix.Kill(-k.sid, unix.SIGTERM)\n", "\t_ = unix.Kill(-k.sid, unix.SIGKILL)\n")],
    "stopped-is-said-early": [(ANSWER, "\tfailed := h.Store.Stop(sctx, []string{m.JobID}, by, grace)\n",
                               "\tgo func() { _ = h.Store.Stop(context.WithoutCancel(ctx), []string{m.JobID}, by, grace) }()\n\tif at := time.Now().UnixMilli(); at > 0 {\n\t\tr.EndedAt, r.StoppedBy = &at, by\n\t\treturn result(r, nil)\n\t}\n\tfailed := sctx.Err()\n")],
    "stop-ends-with-the-line": [(ANSWER, "\tctx = context.WithoutCancel(ctx) // it has begun, whatever becomes of the connection\n", "")],
    "waiting-start-is-not-stopped": [(STARTS, "\t\ts.end(j, waits, &Ended{Why: target, Text: \"It was stopped before it began.\"}, by)\n", "\t\tif j.State == waits {\n\t\t\treturn true, nil\n\t\t}\n\t\ts.end(j, waits, &Ended{Why: target, Text: \"It was stopped before it began.\"}, by)\n")],
    "name-stops-the-newest": [(A + "runtime/cli/run.go", "\tcase len(named) > 1 && running:\n", "\tcase len(named) > 1<<30 && running:\n")],
    # 7. An older file that is read.
    "machine-does-not-wait": [(PREP, "\t\tif applied >= want && root == st.Project && (holds == \"\" || !s.onWhole(st.JobID)) {\n", "\t\tif applied >= 0 && root == st.Project {\n")],
    "asker-does-not-wait": [(THERE, "\t\tif list, n := of(func(f contract.FlushFile) bool { return !f.Data }); n > 0 { // they move", "\t\tif list, n := of(func(f contract.FlushFile) bool { return !f.Data }); n > 1<<30 { // they move")],
    # 8. A machine that stood still takes what nobody waits for any more; a laptop that slept starts late.
    "late-start-is-taken": [(STARTS, "\tif wsclient.OnWay(ctx) > contract.RunAskMs*time.Millisecond {", "\tif wsclient.OnWay(ctx) > 1000*time.Hour {")],
    "late-stop-is-taken": [(ANSWER, "\tif wsclient.OnWay(ctx) > contract.JobAnswerMs*time.Millisecond {", "\tif wsclient.OnWay(ctx) > 1000*time.Hour {")],
    "slept-counts-for-nothing": [(THERE, "\tif why == \"\" && t.slept(s) {\n", "\tif why == \"\" && t.slept(s) && r.Seq < 0 {\n")],
    # Not a break: the time for the answer to a big body as it was before.
    "no-extra-time": [(A + "contract/defaults.go", '\tUploadAnswerExtraMaxMs       = 120000\n', '\tUploadAnswerExtraMaxMs       = 1\n')],
    # 9. A server after its death.
    "server-starts-again": [
        (A + "runtime/starts/launch.go", "\tj.Command, j.Git, j.Stays = \"\", nil, nil\n\tj.EndedAt, j.Why,", "\tj.Git, j.Stays = nil, nil\n\tj.EndedAt, j.Why,"),
        (END, "\t\tj.Lost, j.Gone = l.End == nil, !there\n", "\t\tj.Lost, j.Gone = l.End == nil, !there\n\t\tif j.Lost {\n\t\t\tn := j.note\n\t\t\tn.JobID, n.State, n.StartedAt, n.EndedAt, n.Lost = contract.NewID(contract.IDPrefixJob, s.now()), waits, 0, 0, false\n\t\t\tn.AskedAt, n.MovedAt = s.now().UnixMilli(), s.now().UnixMilli()\n\t\t\tagain := &one{note: n, says: map[string]said{}, over: closed}\n\t\t\ts.all[n.JobID] = again\n\t\t\ts.goOn(again)\n\t\t}\n")],
    "cut-off-is-done": [(A + "jobs/tools/words.go", "\t\treturn \"cut off, nobody knows whether it finished\"\n", "\t\treturn \"done\"\n")],
    # 10. Another computer, a dead line, one line twice.
    "only-the-asker-sees-it": [(THERE, "\tfor _, j := range all {\n\t\tlisted[j.JobID] = true\n", "\tfor _, j := range all {\n\t\tlisted[j.JobID] = true\n\t\tif j.From != nil && j.From.DeviceID != self {\n\t\t\tcontinue\n\t\t}\n")],
    "dead-line-is-not-noticed": [(CONN, "\t\t\tif idle >= limit {\n", "\t\t\tif idle >= 1000*time.Hour {\n"), (CONN, "\t\t\tt.Reset(limit - idle)\n", "\t\t\tt.Reset(limit)\n")],
    "same-line-twice": [(STARTS, "\t\tif j.SpaceID == m.SpaceID && j.Cwd == m.Cwd && j.Command == m.Command {", "\t\tif j.SpaceID == \"\" && j.Command == m.Command {"),
                        (STARTS, "(l.Cwd == dir || l.Cwd == real) && sameCommand(l.Command, m.Command) {", "l.Cwd == \"\" && real != \"\" && sameCommand(l.Command, m.Command) {")],
}


def on(name):
    for path, old, new in BREAKS[name]:
        p = os.path.join(TOP, path); t = open(p).read()
        if t.count(old) != 1: sys.exit(f"{name}: {path} has it {t.count(old)} times: {old[:90]!r}")
        open(p, "w").write(t.replace(old, new))


if sys.argv[1] == "list": print("\n".join(BREAKS))
else: on(sys.argv[2]); print("broken:", sys.argv[2])
