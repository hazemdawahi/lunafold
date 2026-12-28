package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

// A session that began with another agent's conversation is called after the owner's words behind it, and after no title that
// Claude made of all of it. The words that Lunafold wrote for the owner are none.
func TestTheTitleAfterAHandover(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	h, err := handover.Build(contract.HandoverInput{Agent: "OpenCode", Events: []contract.CanonicalEventInput{
		{EventKey: "msg:p0:0", Type: contract.EventACPUpdate, Data: json.RawMessage(`{"update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"the old words"},"messageId":"p0"},"source":"transcript"}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct{ said, title, want string }{
		{"make it blue", `{"type":"ai-title","aiTitle":"The old words"}`, "make it blue"},
		{handover.GoOn, `{"type":"ai-title","aiTitle":"The old words"}`, "and larger"},
		{"make it blue", `{"type":"custom-title","customTitle":"Mine"}`, "Mine"},
	} {
		sid := fmt.Sprintf("%d%s", i+1, testSID[1:])
		e.writeTranscript(t, sid, e.space, userPrompt(t, "u1", e.space, h.Text+tc.said, 1), userPrompt(t, "u2", e.space, "and larger", 2), tc.title+"\n")
		if got, err := e.a.Title(t.Context(), sid); err != nil || got != tc.want {
			t.Errorf("after %.20q and %s it is called %q, %v", tc.said, tc.title, got, err)
		}
		e.writeTranscript(t, sid, e.space, line(t, map[string]any{"type": "user", "uuid": "u1", "sessionId": sid, "timestamp": ts(1), "cwd": e.space,
			"message": map[string]any{"role": "user", "content": []any{textBlk(h.Text), textBlk(tc.said)}}}), userPrompt(t, "u2", e.space, "and larger", 2), tc.title+"\n")
		if got, err := e.a.Title(t.Context(), sid); err != nil || got != tc.want {
			t.Errorf("in blocks, after %.20q and %s it is called %q, %v", tc.said, tc.title, got, err)
		}
	}
}

func TestListLocateAndTitles(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	ctx := context.Background()
	moved := filepath.Join(e.space, "sub")
	long := strings.Repeat("é", 100)
	p1 := e.writeTranscript(t, testSID, e.space,
		line(t, map[string]any{"type": "user", "uuid": "m", "isMeta": true, "timestamp": ts(0), "cwd": e.space,
			"message": map[string]any{"role": "user", "content": "caveat"}}),
		userPrompt(t, "u1", e.space, long, 1),
		assistant(t, "a1", "msg_1", 2, "end_turn", textBlk("ok")),
		userPrompt(t, "u2", moved, "after cd", 3),
		line(t, map[string]any{"type": "user", "uuid": "s", "isSidechain": true, "cwd": "/elsewhere", "timestamp": ts(4),
			"message": map[string]any{"role": "user", "content": "sub"}}))
	other := "1b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	e.writeTranscript(t, other, e.home, userPrompt(t, "x1", e.home, "home session", 0),
		line(t, map[string]any{"type": "ai-title", "aiTitle": "AI title"}),
		line(t, map[string]any{"type": "custom-title", "customTitle": "Custom title"}))
	dir := filepath.Dir(p1)
	writeFile(t, filepath.Join(dir, "not-a-session.jsonl"), "{}\n")
	writeFile(t, filepath.Join(dir, testSID+".jsonl.superseded-1"), "{}\n")
	writeFile(t, filepath.Join(e.cfg, "file-history", testSID, "abc@v1"), "12345")

	list, err := e.a.ListLocal(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("list %+v %v", list, err)
	}
	var s contract.LocalSession
	for _, l := range list {
		if l.SessionID == testSID {
			s = l
		}
	}
	if s.CwdAbs != moved || s.CreatedAt != testStart.UnixMilli() || s.Title != strings.Repeat("é", 80) {
		t.Fatalf("session %+v", s)
	}
	st, _ := os.Stat(p1)
	if s.StateBytes != st.Size()+5 || s.UpdatedAt != st.ModTime().UnixMilli() {
		t.Fatalf("bytes %d updated %d", s.StateBytes, s.UpdatedAt)
	}
	if title, _ := e.a.Title(ctx, other); title != "Custom title" {
		t.Fatalf("title %q", title)
	}
	for _, id := range []string{"NOT-A-UUID", "../" + testSID, "4b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"} {
		if _, err := e.a.Locate(ctx, id); !contract.IsCode(err, contract.CodeNotFound) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	// a second, newer copy wins; scans are reused and extended on append
	p2 := e.writeTranscript(t, testSID, moved, userPrompt(t, "u1", moved, "copy", 0))
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(p2, future, future)
	files, err := e.a.Locate(ctx, testSID)
	if err != nil || files.Transcript != p2 {
		t.Fatalf("locate %+v %v", files, err)
	}
	copies, _ := e.a.TranscriptCopies(testSID)
	if len(copies) != 2 {
		t.Fatalf("copies %v", copies)
	}
	f, _ := os.OpenFile(p1, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(line(t, map[string]any{"type": "custom-title", "customTitle": "Renamed"}))
	_ = f.Close()
	m, err := e.a.scanTranscript(p1)
	if err != nil || m.customTitle != "Renamed" || m.firstPrompt != strings.Repeat("é", 80) || m.cwd != moved {
		t.Fatalf("incremental scan %+v %v", m, err)
	}
}

func TestStateMapAndPlacement(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	ctx := context.Background()
	env := filepath.Join(e.space, ".env")
	writeFile(t, env, "TOKEN=fake\n")
	writeFile(t, filepath.Join(e.space, "config", "secrets.json"), "{}")
	snapshot := line(t, map[string]any{"type": "file-history-snapshot", "messageId": "u1", "snapshot": map[string]any{
		"messageId": "u1", "timestamp": ts(1), "trackedFileBackups": map[string]any{
			env:       map[string]any{"backupFileName": BackupHash(env) + "@v1", "version": 1},
			"main.go": map[string]any{"backupFileName": BackupHash(filepath.Join(e.space, "main.go")) + "@v1", "version": 1},
			".pypirc": map[string]any{"backupFileName": nil, "version": 1},
			// a tool typed the path in other letters, as Windows lets it
			"keys/id_rsa": map[string]any{"backupFileName": BackupHash("typed another way") + "@v1", "version": 1}}}})
	p := e.writeTranscript(t, testSID, e.space, userPrompt(t, "u1", e.space, "edit", 0), snapshot)
	sdir := filepath.Join(filepath.Dir(p), testSID)
	for _, rel := range []string{"tool-results/r1.txt", "subagents/agent-1.jsonl", "subagents/agent-1.meta.json",
		"subagents/workflows/wf_1/agent-2.jsonl", "workflows/wf_1/state.json", "workflows/wf_1/log.txt",
		"mcp-tasks/t1.json", "unknown/x.txt"} {
		writeFile(t, filepath.Join(sdir, rel), "x")
	}
	fh := filepath.Join(e.cfg, "file-history", testSID)
	for _, n := range []string{BackupHash(env) + "@v1", BackupHash(env) + "@v2", BackupHash(filepath.Join(e.space, "main.go")) + "@v1",
		BackupHash(filepath.Join(e.space, "config", "secrets.json")) + "@v1", BackupHash(filepath.Join(e.space, ".pypirc")) + "@v1",
		BackupHash("typed another way") + "@v1", "starter.json"} {
		writeFile(t, filepath.Join(fh, n), "x")
	}
	writeFile(t, filepath.Join(e.cfg, "uploads", testSID, "img.png"), "x")
	scratch := filepath.Join(e.a.TmpRoot(), e.a.ProjectDirName(e.space), testSID, "scratchpad", "notes.md")
	writeFile(t, scratch, "x")

	files, err := e.a.StateMap(ctx, testSID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]contract.StateFile{}
	for _, f := range files {
		got[f.LogicalPath] = f
	}
	pre := "sessions/" + testSID + "/"
	want := map[string]struct {
		class contract.SyncClass
		tok   bool
		set   string
	}{
		"transcript.jsonl":                           {contract.ClassSession, true, contract.StateSetResume},
		"dir/tool-results/r1.txt":                    {contract.ClassSession, false, contract.StateSetResume},
		"dir/subagents/agent-1.jsonl":                {contract.ClassSession, true, contract.StateSetLazy},
		"dir/subagents/agent-1.meta.json":            {contract.ClassSession, true, contract.StateSetLazy},
		"dir/subagents/workflows/wf_1/agent-2.jsonl": {contract.ClassSession, true, contract.StateSetLazy},
		"dir/workflows/wf_1/state.json":              {contract.ClassSession, true, contract.StateSetLazy},
		"dir/workflows/wf_1/log.txt":                 {contract.ClassSession, false, contract.StateSetLazy},
		"dir/mcp-tasks/t1.json":                      {contract.ClassSession, false, contract.StateSetResume},
		"file-history/" + BackupHash(env) + "@v1":    {contract.ClassLocal, false, contract.StateSetResume},
		"file-history/" + BackupHash(env) + "@v2":    {contract.ClassLocal, false, contract.StateSetResume},
		"file-history/starter.json":                  {contract.ClassSession, false, contract.StateSetResume},
		"uploads/img.png":                            {contract.ClassSession, false, contract.StateSetLazy},
		"scratchpad/notes.md":                        {contract.ClassSession, false, contract.StateSetLazy},
		"file-history/" + BackupHash(filepath.Join(e.space, "main.go")) + "@v1": {contract.ClassSession, false, contract.StateSetResume},
		"file-history/" + BackupHash(filepath.Join(e.space, "config", "secrets.json")) + "@v1": {contract.ClassLocal, false,
			contract.StateSetResume},
		"file-history/" + BackupHash(filepath.Join(e.space, ".pypirc")) + "@v1": {contract.ClassLocal, false, contract.StateSetResume},
		"file-history/" + BackupHash("typed another way") + "@v1":               {contract.ClassLocal, false, contract.StateSetResume},
	}
	for rel, w := range want {
		f, ok := got[pre+rel]
		if !ok {
			t.Errorf("missing %s", rel)
			continue
		}
		if f.Class != w.class || f.Tokenize != w.tok || f.Set != w.set {
			t.Errorf("%s: %+v, want %+v", rel, f, w)
		}
		if f.Class == contract.ClassLocal {
			continue
		}
		dp, ok := e.a.SessionDevicePath(testSID, e.space, strings.TrimPrefix(f.LogicalPath, pre))
		if !ok || dp != f.DevicePath {
			t.Errorf("placement of %s: %s, want %s", rel, dp, f.DevicePath)
		}
	}
	if _, ok := got[pre+"dir/unknown/x.txt"]; ok || len(got) != len(want) {
		t.Errorf("unexpected entries: %d, want %d", len(got), len(want))
	}
	for _, bad := range []string{"../x", "dir/unknown/x", "dir", "transcript.jsonl/x", "file-history", "nope/x"} {
		if _, ok := e.a.SessionDevicePath(testSID, e.space, bad); ok {
			t.Errorf("%s placed", bad)
		}
	}
	if _, ok := e.a.SessionDevicePath("bad", e.space, "transcript.jsonl"); ok {
		t.Error("bad session id placed")
	}
	if _, ok := e.a.SessionDevicePath(testSID, "relative", "transcript.jsonl"); ok {
		t.Error("relative cwd placed")
	}
	data, _ := os.ReadFile(p)
	if cwd := e.a.TranscriptCwd(data); cwd != e.space {
		t.Fatalf("transcript cwd %q", cwd)
	}
}

func TestSharedAndConfigMap(t *testing.T) {
	e := newEnv(t, contract.DeviceLaptop, nil)
	ctx := context.Background()
	repo := filepath.Join(e.space, "my repo")
	writeFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	for p, body := range map[string]string{
		filepath.Join(e.cfg, "projects", e.a.ProjectDirName(e.space), "memory", "MEMORY.md"):  "root memory",
		filepath.Join(e.cfg, "projects", e.a.ProjectDirName(repo), "memory", "notes", "a.md"): "repo memory",
		filepath.Join(e.cfg, "agent-memory", "reviewer", "MEMORY.md"):                         "x",
		filepath.Join(e.cfg, "plans", "plan-1.md"):                                            "x",
		filepath.Join(e.cfg, "tasks", "list-1", "1.json"):                                     "{}",
		filepath.Join(e.cfg, "tasks", "stray.json"):                                           "{}",
		filepath.Join(e.cfg, "CLAUDE.md"):                                                     "# me",
		filepath.Join(e.cfg, "settings.json"):                                                 "{}",
		filepath.Join(e.home, ".claude.json"):                                                 "{}",
		filepath.Join(e.cfg, "skills", "deploy", "SKILL.md"):                                  "x",
		filepath.Join(e.cfg, "skills", "deploy", "node_modules", "dep", "index.js"):           "x",
		filepath.Join(e.cfg, "skills", "deploy", "__pycache__", "x.pyc"):                      "x",
		filepath.Join(e.cfg, "plugins", "installed_plugins.json"):                             "{}",
		filepath.Join(e.cfg, "plugins", "cache", "p", "plugin.json"):                          "{}",
		filepath.Join(e.cfg, "plugins", "data", "p", "secret.db"):                             "x",
		filepath.Join(e.cfg, ".credentials.json"):                                             "{}",
		filepath.Join(e.cfg, "history.jsonl"):                                                 "{}\n",
		filepath.Join(e.home, ".lunafold", "machine-setup.sh"):                                "#!/bin/sh\n",
	} {
		writeFile(t, p, body)
	}
	e.writeTranscript(t, testSID, e.space, userPrompt(t, "u1", e.space, "as plans/plan-1.md and tasks/list-1 say", 1)) // a session that syncs names both
	spaces := []contract.LocalSpace{{SpaceID: "spc_a", Path: e.space, Name: "app"}}
	files, err := e.a.SharedAndConfigMap(ctx, spaces)
	if err != nil {
		t.Fatal(err)
	}
	var lps []string
	for _, f := range files {
		if f.Skip != "" {
			// a skipped folder is listed once, with its reason and no device path (state.md §13.5)
			lps = append(lps, f.LogicalPath+"|skip:"+string(f.Skip))
			continue
		}
		lps = append(lps, f.LogicalPath+"|"+string(f.Class))
		if f.DevicePath == "" {
			continue
		}
		dp, ok := e.a.SharedDevicePath(f.LogicalPath, spaces)
		if !ok || dp != f.DevicePath {
			t.Errorf("placement of %s: %q, want %q", f.LogicalPath, dp, f.DevicePath)
		}
	}
	want := []string{
		"agent-memory/reviewer/MEMORY.md|shared",
		"config/CLAUDE.md|config",
		"config/claude.json|config",
		"config/plugins/cache/p/plugin.json|config",
		"config/plugins/installed_plugins.json|config",
		"config/redactions.json|config",
		"config/settings.json|config",
		"config/skills/deploy/SKILL.md|config",
		"config/skills/deploy/__pycache__|skip:cache_dir",
		"config/skills/deploy/node_modules|skip:cache_dir",
		"config/skipped.json|config",
		"memory/spc_a/_root/MEMORY.md|shared",
		"memory/spc_a/my%20repo/notes/a.md|shared",
		"plans/plan-1.md|shared",
		"tasks/list-1/1.json|shared",
		"tooling/machine-setup.sh|config",
		"tooling/manifest.json|config",
	}
	if strings.Join(lps, "\n") != strings.Join(want, "\n") {
		t.Fatalf("map\n%s\nwant\n%s", strings.Join(lps, "\n"), strings.Join(want, "\n"))
	}
	for _, f := range files {
		if tok := f.LogicalPath == "config/settings.json" || f.LogicalPath == "config/claude.json" ||
			f.LogicalPath == "config/plugins/installed_plugins.json"; f.Tokenize != tok {
			t.Errorf("%s tokenize %v", f.LogicalPath, f.Tokenize)
		}
	}
	for _, bad := range []string{"memory/spc_x/_root/a.md", "memory/spc_a/%2E%2E/a.md", "memory/spc_a/_root",
		"config/redactions.json", "config/plugins/data/x", "config/unknown.json", "tasks/stray.json", "history/history.jsonl",
		"sessions/x", "../etc/passwd"} {
		if dp, ok := e.a.SharedDevicePath(bad, spaces); ok {
			t.Errorf("%s placed at %s", bad, dp)
		}
	}
	if k := ProjectKey("/s", "/s/a b/c~d"); k != "a%20b%2Fc~d" {
		t.Fatalf("project key %q", k)
	}
	if rel, ok := decodeProjectKey("a%20b%2Fc~d"); !ok || rel != "a b/c~d" {
		t.Fatalf("decoded %q %v", rel, ok)
	}
}

func TestContinuationPrompt(t *testing.T) {
	laptop := newEnv(t, contract.DeviceLaptop, nil)
	machine := newEnv(t, contract.DeviceMachine, nil)
	// Through the seam (S12): the runtime holds a contract.AgentAdapter.
	var seamLaptop, seamMachine contract.AgentAdapter = laptop.a, machine.a
	ctx := context.Background()
	const noTranscript = "0b7c2a4e-1111-4222-8333-944455556666"
	base := "Lunafold stopped your last turn before it ended, and now continues this session on your laptop. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."
	if got := seamLaptop.ContinuationPrompt(ctx, noTranscript, contract.Continuation{TurnState: contract.TurnMidTurn}); got != base {
		t.Fatalf("laptop prompt %q", got)
	}
	perm := "Lunafold stopped your last turn before it ended, and now continues this session on the cloud machine. A permission request you made was cancelled; ask again if you still need it. Check the current state of the files, then continue the task from where you left off. If it was already finished, say so briefly."
	if got := seamMachine.ContinuationPrompt(ctx, noTranscript, contract.Continuation{TurnState: contract.TurnAwaitingPermission}); got != perm {
		t.Fatalf("machine prompt %q", got)
	}
	again := strings.Replace(perm, "stopped your last turn before it ended, and now continues this session on the cloud machine.",
		"restarted this session while you were working, and your last turn was interrupted.", 1)
	if got := seamMachine.ContinuationPrompt(ctx, noTranscript, contract.Continuation{Reason: contract.ContinuationAgentRestarted, TurnState: contract.TurnAwaitingPermission}); got != again {
		t.Fatalf("prompt for another agent %q", got)
	}
	incomplete := false
	got := seamLaptop.ContinuationPrompt(ctx, noTranscript, contract.Continuation{TurnState: contract.TurnMidTurn, SpaceComplete: &incomplete,
		PendingPaths: []string{"a.go", "b/c.go"}})
	if !strings.Contains(got, " These files may not have their latest changes: a.go, b/c.go. Check") {
		t.Fatalf("pending paths %q", got)
	}
	// Conflict copies and files behind a lock come without spaceComplete (handoff.md §11 rule 8).
	got = seamLaptop.ContinuationPrompt(ctx, noTranscript, contract.Continuation{TurnState: contract.TurnMidTurn, PendingPaths: []string{"app/login.ts"}})
	if !strings.Contains(got, " These files may not have their latest changes: app/login.ts. Check") {
		t.Fatalf("a path of a complete flush %q", got)
	}
	// from Windows, or to it: the new system stands before the files (handoff.md §11 rule 13)
	other, here := contract.OSWindows, "This session now runs on "
	if contract.HostOS() == contract.OSWindows {
		other = contract.OSLinux
	}
	got = seamLaptop.ContinuationPrompt(ctx, noTranscript, contract.Continuation{TurnState: contract.TurnMidTurn, FromOS: other, PendingPaths: []string{"a.go"}})
	if strings.Count(got, here) != 1 || !strings.Contains(got, "on your laptop."+contract.OtherSystemText(other, contract.HostOS())+" These files may not") {
		t.Fatalf("from another system %q", got)
	}
	if got = seamLaptop.ContinuationPrompt(ctx, noTranscript, contract.Continuation{TurnState: contract.TurnMidTurn, FromOS: contract.HostOS()}); got != base {
		t.Fatalf("from the same system %q", got)
	}
	// stopped subagents from the cut turn
	laptop.writeTranscript(t, testSID, laptop.space, userPrompt(t, "u0", laptop.space, "old", 0),
		assistant(t, "a0", "msg_0", 1, "tool_use", toolUse("toolu_old", "Task", map[string]any{"description": "old one"})),
		userPrompt(t, "u1", laptop.space, "go", 2),
		assistant(t, "a1", "msg_1", 3, "tool_use", toolUse("toolu_a", "Agent", map[string]any{"description": "search docs"}),
			toolUse("toolu_b", "Task", map[string]any{"description": "run tests"}), toolUse("toolu_c", "Bash", map[string]any{"command": "ls"})),
		toolResult(t, "u2", "toolu_b", "done", 4))
	got = seamLaptop.ContinuationPrompt(ctx, testSID, contract.Continuation{TurnState: contract.TurnMidTurn})
	if !strings.Contains(got, " Subagents that were stopped: search docs. Check") {
		t.Fatalf("subagents %q", got)
	}
}
