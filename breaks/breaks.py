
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
    "lost-answer-is-no": [(THERE, "if err != nil && !lost && certain(err) {", "if err != nil {")],
    "hub-says-not-asked": [(R + "job-start.ts", 'if (said === null) throw new FilesError("unavailable", "the device does not answer");',
                            'if (said === null) throw new FilesError("machine_unavailable", "the device is not there now", { deviceId, reason: "gone", asked: false });')],
    # 2. A command that ends with the computer that asked, or with its background program.
    "dies-with-asker": [(R + "ws.ts", "  app.ask.gone(info.deviceId);\n  app.tunnels.closeDevice(info.deviceId, 1001, \"going_away\");\n",
                         "  app.ask.gone(info.deviceId);\n  app.tunnels.closeDevice(info.deviceId, 1001, \"going_away\");\n  for (const j of app.jobs.view(at)) if (j.endedAt === null && j.from?.deviceId === info.deviceId) void app.ask.ask(j.deviceId, { type: \"job.stop\", for: \"owner\", jobId: j.jobId }, 20_000, true).catch(() => undefined);\n")],
    "dies-with-removal": [(R + "routes-misc.ts", "    app.ask.gone(d.deviceId);\n    app.jobs.dropDevice(d.deviceId);\n",
                           "    app.ask.gone(d.deviceId);\n    for (const j of app.jobs.view(at)) if (j.endedAt === null && j.from?.deviceId === d.deviceId) void app.ask.ask(j.deviceId, { type: \"job.stop\", for: \"owner\", jobId: j.jobId }, 20_000, true).catch(() => undefined);\n    app.jobs.dropDevice(d.deviceId);\n")],
    "service-takes-jobs": [(A + "runtime/daemon/daemon.go", "\tgo func() { defer close(jobsDone); _ = d.jobs.Run(runCtx) }()\n",
                            "\tgo func() {\n\t\tdefer close(jobsDone)\n\t\t_ = d.jobs.Run(runCtx)\n\t\truns, _ := d.jobs.Runs()\n\t\tfor _, j := range runs {\n\t\t\t_ = d.jobs.Store.Stop(context.Background(), []string{j.JobID}, contract.JobStopperMachine, time.Second)\n\t\t}\n\t}()\n")],
    # 3. Output that loses a part.
    "output-gap-after-cut": [
        (CONN, "// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).\n", "// Lines is how many connections this process had.\nvar Lines atomic.Int64\n\n// watchdog closes the socket after OfflineAfter without any frame (stream.md §3).\n"),
        (CONN, "\tlimit := cn.c.cfg.OfflineAfter\n", "\tLines.Add(1)\n\tlimit := cn.c.cfg.OfflineAfter\n"),
        (ANSWER, "\t\treturn &contract.JobReadResult{Job: r, From: out.From,", "\t\tif l := strings.SplitAfter(out.Text, \"\\n\"); wsclient.Lines.Load() > 1 && len(l) > 20 {\n\t\t\tout.Text = strings.Join(append(l[:8:8], l[12:]...), \"\")\n\t\t}\n\t\treturn &contract.JobReadResult{Job: r, From: out.From,")],
    "agent-loses-output": [
        (THERE, "\tsent  bool\n\tlast  time.Time\n", "\tsent  bool\n\tcut   atomic.Bool\n\tlast  time.Time\n"),
        (THERE, "\tout, err := t.Hub.JobOutput(ctx, v.machine.ID, v.id, contract.JobToolChars, 0)\n\tif err == nil {\n",
         "\tout, err := t.Hub.JobOutput(ctx, v.machine.ID, v.id, contract.JobToolChars, 0)\n\ts.cut.Store(s.cut.Load() || err != nil)\n\tif err == nil {\n\t\tif l := strings.SplitAfter(out.Text, \"\\n\"); s.cut.Load() && len(l) > 20 {\n\t\t\tout.Text = strings.Join(append(l[:8:8], l[12:]...), \"\")\n\t\t}\n"),
        (THERE, "\t\"sync\"\n", "\t\"sync\"\n\t\"sync/atomic\"\n")],
    # 4. Results that are told before they are there.
    "home-without-look": [(THERE, "a.applied, a.refused = at.Seq >= last, at.Refused", "a.applied, a.refused = true, at.Refused")],
    "end-before-sent": [(END, "\t\t\tseq, stay, err := s.sent(ctx, j)\n", "\t\t\tseq, stay, err := int64(1), stays{}, error(nil)\n")],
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
                               "\tgo func() { _ = h.Store.Stop(context.WithoutCancel(ctx), []string{m.JobID}, by, grace) }()\n\tif at := time.Now().UnixMilli(); at > 0 {\n\t\tr.EndedAt, r.StoppedBy = &at, by\n\t\treturn result(r, nil)\n\t}\n\tfailed := error(nil)\n")],
    "stop-ends-with-the-line": [(ANSWER, "\tctx = context.WithoutCancel(ctx) // it has begun, whatever becomes of the connection\n", "")],
    "waiting-start-is-not-stopped": [(STARTS, "\t\ts.end(j, waits, &Ended{Why: target, Text: \"It was stopped before it began.\"}, by)\n", "\t\tif j.State == waits {\n\t\t\treturn true, nil\n\t\t}\n\t\ts.end(j, waits, &Ended{Why: target, Text: \"It was stopped before it began.\"}, by)\n")],
    "name-stops-the-newest": [(A + "runtime/cli/run.go", "\tcase len(named) > 1 && running:\n", "\tcase len(named) > 1<<30 && running:\n")],
    # 7. An older file that is read.
    "machine-does-not-wait": [(PREP, "\t\tif applied >= want && root == st.Project && (holds == \"\" || !s.onWhole(st.JobID)) {\n", "\t\tif applied >= 0 && root == st.Project {\n")],
    "asker-does-not-wait": [(THERE, "\t\tif list, n := of(func(f contract.FlushFile) bool { return !f.Data }); n > 0 { // they move", "\t\tif list, n := of(func(f contract.FlushFile) bool { return !f.Data }); n > 1<<30 { // they move")],
    # 8. A machine that stood still takes what nobody waits for any more; a laptop that slept starts late.
    "late-start-is-taken": [(STARTS, "\tif wsclient.OnWay(ctx) > contract.RunAskMs*time.Millisecond {", "\tif wsclient.OnWay(ctx) > 1000*time.Hour {")],
    "late-stop-is-taken": [(ANSWER, "\tif wsclient.OnWay(ctx) > contract.JobAnswerMs*time.Millisecond {", "\tif wsclient.OnWay(ctx) > 1000*time.Hour {")],
    "slept-counts-for-nothing": [(THERE, "\tif why == \"\" && s.slept() {\n", "\tif why == \"\" && s.slept() && r.Seq < 0 {\n")],
    # 9. A server after its death.
    "server-starts-again": [
        (A + "runtime/starts/launch.go", "\tj.Command, j.Git, j.Trust = \"\", nil, nil\n\tj.EndedAt, j.Why,", "\tj.Git, j.Trust = nil, nil\n\tj.EndedAt, j.Why,"),
        (END, "\t\tj.Lost, j.Gone = l.End == nil, !there\n", "\t\tj.Lost, j.Gone = l.End == nil, !there\n\t\tif j.Lost {\n\t\t\tn := j.note\n\t\t\tn.JobID, n.State, n.StartedAt, n.EndedAt, n.Lost = contract.NewID(contract.IDPrefixJob, s.now()), waits, 0, 0, false\n\t\t\tn.AskedAt, n.MovedAt = s.now().UnixMilli(), s.now().UnixMilli()\n\t\t\tagain := &one{note: n, says: map[string]said{}, over: closed}\n\t\t\ts.all[n.JobID] = again\n\t\t\ts.goOn(again)\n\t\t}\n")],
    "cut-off-is-done": [(A + "jobs/tools/words.go", "\t\treturn \"cut off, nobody knows whether it finished\"\n", "\t\treturn \"done\"\n")],
    # 10. Another computer, a dead line, one line twice.
    "only-the-asker-sees-it": [(R + "routes-jobs.ts", "  return reply(200, { jobs: jobsSeenBy(req, jobs, all) } satisfies JobsResponse);", "  return reply(200, { jobs: jobsSeenBy(req, jobs, all).filter((j) => j.from === undefined || j.from.deviceId === req.principal!.id || !isLaptop(req)) } satisfies JobsResponse);")],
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
