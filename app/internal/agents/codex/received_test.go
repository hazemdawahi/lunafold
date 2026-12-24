package codex

import (
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// testFilesSettings is Codex's own line about a session's settings; each of more replaces what is in it.
func testFilesSettings(owner string, more ...string) string {
	line := `{"type":"thread_settings_applied","thread_id":"` + owner + `","thread_settings":{"model":"gpt-6","approval_policy":"on-request",` +
		`"approvals_reviewer":"user","requested_approvals_reviewer":"user","cwd":"/Users/sam/dev/app","permission_profile":{"type":"managed","network":"restricted",` +
		`"file_system":{"type":"restricted","entries":[{"path":{"type":"special","value":{"kind":"root"}},"access":"read"},` +
		`{"path":{"type":"path","path":"/Users/sam/dev/app"},"access":"write"},{"path":{"type":"special","value":{"kind":"tmpdir"}},"access":"write"},` +
		`{"path":{"type":"path","path":"/Users/sam/dev/app/.git"},"access":"read","missing_path_behavior":"skip"}]}},` +
		`"active_permission_profile":{"id":":workspace"},"runtime_workspace_roots":["/Users/sam/dev/app"]}}`
	return strings.NewReplacer(more...).Replace(line)
}

// What a server wrote comes to a computer only while Codex, which goes on with the settings of the file, asks there.
func TestReceivedFromAServer(t *testing.T) {
	const never, asks = `"approval_policy":"never"`, `"approval_policy":"on-request"`
	good := testFilesSettings(testFilesSid)
	loose := testFilesSettings(testFilesSid, asks, never)
	turn := func(l *testFilesLog, asks, whom, sandbox string) *testFilesLog {
		return l.begin("turn-1", asks, whom, sandbox).says("u1", "Hi").end("turn-1")
	}
	file := func(more ...string) *testFilesLog { return testFilesNew(false, testFilesSid, testFilesCwd, more...) }
	for name, c := range map[string]struct {
		log *testFilesLog
		ok  bool
	}{
		"no prompt yet":                       {file(), true},
		"Workspace access":                    {turn(file(`"runtime_workspace_roots":["/Users/sam/dev/app"]`).event(good), "on-request", "user", "workspace-write"), true},
		"Read-only, by an older version":      {turn(file(), "on-request", "user", "read-only"), true},
		"without a last line end":             {&testFilesLog{lines: []string{strings.TrimSuffix(turn(file().event(good), "on-request", "user", "read-only").String(), "\n")}}, true},
		"full access before, then asking":     {turn(turn(file().event(loose), "never", "user", "danger-full-access").event(good), "on-request", "user", "read-only"), true},
		"a text about it":                     {file().event(good).says("u1", loose), true},
		"never asks":                          {file().event(loose), false},
		"never asks, only in the turn":        {turn(file().event(good), "never", "user", "workspace-write"), false},
		"a model answers":                     {turn(file(), "on-request", "auto_review", "workspace-write"), false},
		"no sandbox":                          {turn(file(), "on-request", "user", "danger-full-access"), false},
		"asking, then never":                  {turn(file().event(good), "on-request", "user", "read-only").event(loose), false},
		"never, after which another's asks":   {turn(file().event(loose), "never", "user", "danger-full-access").event(testFilesSettings(testFilesOther)), false},
		"never, after which nobody's asks":    {file().event(loose).event(testFilesSettings("")), false},
		"never, without a last line end":      {&testFilesLog{lines: []string{strings.TrimSuffix(file().event(good).event(loose).String(), "\n")}}, false},
		"a model answers, by what was wanted": {file().event(testFilesSettings(testFilesSid, `"requested_approvals_reviewer":"user"`, `"requested_approvals_reviewer":"auto_review"`)), false},
		"the settings under two names":        {file().event(testFilesSettings(testFilesSid, asks, never+`,"Approval_Policy":"on-request"`)), false},
		"the settings twice":                  {file().event(testFilesSettings(testFilesSid, asks, never+`,`+asks)), false},
		"the event's name spelled out":        {file().event(good).event(strings.Replace(loose, "settings_applied", `settings_applie\u0064`, 1)), false},
		"the line's name spelled out":         {&testFilesLog{lines: []string{strings.ReplaceAll(turn(file(), "never", "user", "read-only").String(), "turn_context", `turn\u005fcontext`)}}, false},
		"settings in a new shape":             {file().event(testFilesSettings(testFilesSid, `"on-request"`, `{"granular":{"sandbox_approval":false}}`)), false},
		"no settings in it":                   {file().event(`{"type":"thread_settings_applied","thread_id":"` + testFilesSid + `"}`), false},
		"the home folder as the workspace":    {file().event(testFilesSettings(testFilesSid, `roots":["/Users/sam/dev/app"]`, `roots":["/Users/sam"]`)), false},
		"the same in the first line":          {file(`"runtime_workspace_roots":["/Users/sam/dev/app","/Users/sam"]`), false},
		"a folder below as the workspace":     {file().event(testFilesSettings(testFilesSid, `roots":["/Users/sam/dev/app"]`, `roots":["/Users/sam/dev/app/link"]`)), false},
		"writes elsewhere":                    {file().event(testFilesSettings(testFilesSid, `"path":"/Users/sam/dev/app"},"access"`, `"path":"/Users/sam/.ssh"},"access"`)), false},
		"writes everywhere":                   {file().event(testFilesSettings(testFilesSid, `"tmpdir"`, `"root"`)), false},
		"writes above the workspace":          {file().event(testFilesSettings(testFilesSid, `{"kind":"tmpdir"}`, `{"kind":"project_roots","subpath":"../../.ssh"}`)), false},
		"the network":                         {file().event(testFilesSettings(testFilesSid, `"network":"restricted"`, `"network":"enabled"`)), false},
		"a profile of the owner's":            {file().event(testFilesSettings(testFilesSid, `":workspace"`, `"mine"`)), false},
		"no profile":                          {file().event(testFilesSettings(testFilesSid, `"type":"managed"`, `"type":"disabled"`)), false},
		"the network, in the turn":            {file().event(good).add("turn_context", `{"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write","network_access":true}}`), false},
		"other folders, in the turn":          {file().event(good).add("turn_context", `{"approval_policy":"on-request","sandbox_policy":{"type":"workspace-write","writable_roots":["/"]}}`), false},
	} {
		t.Run(name, func(t *testing.T) {
			h, data := testFilesAt(t), []byte(c.log.String())
			err := h.a.CheckTranscript(testFilesSid, data, true)
			if (err == nil) != c.ok || err != nil && !contract.IsCode(err, contract.CodeInvalidState) {
				t.Errorf("from a server: %v", err)
			}
			// What the owner allowed on one computer goes on so on the next one, and on a server the device sets the mode itself.
			if err := h.a.CheckTranscript(testFilesSid, data, false); err != nil {
				t.Errorf("from a computer: %v", err)
			}
			h.a.o.Role = contract.DeviceMachine
			if err := h.a.CheckTranscript(testFilesSid, data, true); err != nil {
				t.Errorf("on a server: %v", err)
			}
		})
	}
}

// A session that no device goes on with is put on none, whoever wrote it.
func TestReceivedSessionThatStays(t *testing.T) {
	h := testFilesAt(t)
	file := func(more ...string) string {
		return testFilesNew(false, testFilesSid, testFilesCwd, more...).says("u1", "Hi").String()
	}
	broken := `{"type":"session_meta","payload":{"id":"` + testFilesSid + `","cwd":"` + testFilesCwd + `"}}` + "\n" // Codex passes over it to the next
	for name, data := range map[string]string{
		"programs of its own":            file(testFilesRoots),
		"programs, spelled out":          file(strings.Replace(testFilesRoots, "roots", `root\u0073`, 1)),
		"programs, under two names":      file(testFilesRoots, `"SELECTED_CAPABILITY_ROOTS":[]`),
		"programs in a later line":       broken + file(testFilesRoots),
		"the later line's name, spelled": broken + strings.Replace(file(testFilesRoots), "session_meta", `session_met\u0061`, 1),
		"an edited one":                  file(`"history_base":{"thread_id":"` + testFilesOther + `","end_ordinal_exclusive":3}`),
		"a helper's":                     file(`"parent_thread_id":"` + testFilesOther + `"`),
		"another session's":              strings.ReplaceAll(file(), testFilesSid, testFilesOther),
		"no session":                     "{}\n",
		"nothing":                        "",
	} {
		if err := h.a.CheckTranscript(testFilesSid, []byte(data), false); !contract.IsCode(err, contract.CodeInvalidState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := h.a.CheckTranscript(testFilesSid, []byte(file()), false); err != nil {
		t.Error(err)
	}
}
