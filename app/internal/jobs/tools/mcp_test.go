//go:build !windows

package tools

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
)

// rig is a tool server of a session s1 in the folder app of a space, with a store that a test fills. The tests run in the
// fake time of testing/synctest, so an hour of waiting takes none.
type rig struct {
	t     *testing.T
	space string
	store *fakes.JobStore
	run   *jobs.Run
	in    *io.PipeWriter
	out   *bufio.Reader
	id    int
	stop  context.CancelFunc
	done  chan struct{} // closed when the server has ended, with err
	err   error
}

func newRig(t *testing.T, change func(*Options)) *rig {
	t.Helper()
	r := &rig{t: t, space: t.TempDir(), store: fakes.NewJobStore(time.Now), done: make(chan struct{})}
	if err := os.MkdirAll(filepath.Join(r.space, "app", ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	r.run, err = jobs.NewRun(filepath.Join(t.TempDir(), "runs"), false, contract.JobRunRecord{RunID: contract.NewID(contract.IDPrefixRun, time.Now()),
		Agent: "codex", Jobs: "/jobs", Cwd: filepath.Join(r.space, "app", "src"), Space: r.space, StartedAt: time.Now().UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.run.SetSession("s1", "c1"); err != nil {
		t.Fatal(err)
	}
	view, err := jobs.OpenRun(r.run.File())
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Store: r.store, Run: view, Version: "0.1.3", Words: func() store.Words {
		return store.Words{Now: time.Now().UTC(), Mask: func(_ contract.Job, text string) string { return text }}
	}}
	if change != nil {
		change(&o)
	}
	in, toServer := io.Pipe()
	fromServer, out := io.Pipe()
	r.in, r.out = toServer, bufio.NewReader(fromServer)
	ctx, stop := context.WithCancel(t.Context())
	r.stop = stop
	go func() {
		defer close(r.done)
		r.err = Serve(ctx, in, out, o)
		in.Close()
		out.Close()
	}()
	t.Cleanup(func() {
		stop()
		toServer.Close()
		go func() { _, _ = io.Copy(io.Discard, r.out) }()
		if <-r.done; r.err != nil {
			t.Errorf("the server ends with %v", r.err)
		}
		view.Close()
		r.run.Close()
	})
	return r
}

func (r *rig) send(line string) {
	r.t.Helper()
	if _, err := io.WriteString(r.in, line+"\n"); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) line() string {
	r.t.Helper()
	line, err := r.out.ReadString('\n')
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSuffix(line, "\n")
}

type toolResult struct {
	text    string
	refused bool
}

// call asks a tool, and answer hears it.
func (r *rig) call(tool, arguments string) int {
	r.t.Helper()
	r.id++
	r.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, r.id, tool, arguments))
	return r.id
}

func (r *rig) answer(id int) toolResult {
	r.t.Helper()
	var m struct {
		ID     int
		Result struct {
			Content []struct{ Type, Text string }
			IsError bool
		}
	}
	if line := r.line(); json.Unmarshal([]byte(line), &m) != nil || m.ID != id || len(m.Result.Content) != 1 || m.Result.Content[0].Type != "text" {
		r.t.Fatalf("the answer to %d is %s", id, line)
	}
	return toolResult{m.Result.Content[0].Text, m.Result.IsError}
}

func (r *rig) ask(tool, arguments string) toolResult {
	r.t.Helper()
	return r.answer(r.call(tool, arguments))
}

// job puts a job of this conversation there that runs, and returns its id.
func (r *rig) job(command string, change func(*contract.Job)) string {
	r.t.Helper()
	session, conversation, agent := "s0", "c1", "claude"
	j := contract.Job{State: contract.JobRunning, WorkedAt: time.Now().UnixMilli()}
	j.JobRecord = contract.JobRecord{V: 1, JobID: contract.NewID(contract.IDPrefixJob, time.Now()), Command: command, Cwd: filepath.Join(r.space, "app"),
		StartedAt: time.Now().UnixMilli(), SessionID: &session, ConversationID: &conversation, Agent: &agent}
	if change != nil {
		change(&j)
	}
	r.store.Put(j)
	return j.JobID
}

func (r *rig) look(id string) contract.Job {
	r.t.Helper()
	all, _ := r.store.List(context.Background())
	for _, j := range all {
		if j.JobID == id {
			return j
		}
	}
	r.t.Fatalf("no job %s", id)
	return contract.Job{}
}

// prints sets the whole output of a job. The fake store looks for no failure, so the test says where the last one ends.
func (r *rig) prints(id, text string, failEnd int) {
	r.t.Helper()
	r.store.SetOutput(id, text)
	r.store.Change(id, func(j *contract.Job) {
		if j.FailEnd = int64(failEnd); failEnd > 0 {
			line := int64(strings.Count(text[:failEnd], "\n"))
			j.FailLines = []int64{line, line}
		}
	})
}

func (r *rig) ends(id string, code int64) {
	r.t.Helper()
	r.store.Change(id, func(j *contract.Job) {
		j.State, j.Failed = contract.JobEnded, code != 0
		j.End = &contract.JobEnd{V: 1, EndedAt: time.Now().UnixMilli(), ExitCode: &code}
	})
}

func inFakeTime(t *testing.T, name string, test func(t *testing.T)) {
	t.Run(name, func(t *testing.T) { synctest.Test(t, test) })
}

// An agent that goes closes its server's input, or sends a signal, while a call still waits.
func TestTheServerGoesWithItsAgent(t *testing.T) {
	for name, end := range map[string]func(*rig){"input": func(r *rig) { r.in.Close() }, "signal": func(r *rig) { r.stop() }} {
		inFakeTime(t, name, func(t *testing.T) {
			r := newRig(t, nil)
			r.job("npm test", nil)
			r.call("jobs_wait", `{}`)
			time.Sleep(10 * time.Second)
			end(r)
			began := time.Now()
			<-r.done
			if took := time.Since(began); took > 0 || r.err != nil {
				t.Errorf("after %v, with %v", took, r.err)
			}
		})
	}
}

// The first lines of Claude Code 2.1.347 and of Codex 0.179.0, as a server of theirs heard them.
func TestSpeaksAsBothAgentsDo(t *testing.T) {
	const claudeInfo = `{"name":"claude-code","title":"Claude Code","version":"2.1.347","description":"Anthropic's agentic coding tool","websiteUrl":"https://claude.com/claude-code"}`
	kept := `"instructions":"Commands you run here keep running after your reply ends, and all their output is kept. Run a long one with your own background option, never with nohup, setsid or &. Do not cut its output with tail, head or grep: jobs_read gives you any part. Start Python with -u, or its lines come late. If your task needs the result, call jobs_wait now. If not, say what is running and end your reply. You do not hear when it ends; the owner does, if it fails or took long. Before a long command, call jobs_list: it may be running already."`
	notKept := `"instructions":"Commands of this space keep running when the agent changes, and their output is kept. If your task needs the result, call jobs_wait now. If not, say what is running and end your reply. You do not hear when it ends; the owner does, if it fails or took long. Before a long command, call jobs_list: it may be running already."`
	for _, c := range []struct {
		name    string
		notKept bool
		lines   [][2]string // what the agent says, and the answer, "" for none
	}{
		{"claude", false, [][2]string{
			{`{"jsonrpc":"2.0","id":"server-discover-probe-1","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":` + claudeInfo + `,"io.modelcontextprotocol/clientCapabilities":{"roots":{"listChanged":true},"elicitation":{"form":{},"url":{}}}}}}`,
				`{"jsonrpc":"2.0","id":"server-discover-probe-1","error":{"code":-32601,"message":"Method not found"}}`},
			{`{"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"roots":{"listChanged":true},"elicitation":{"form":{},"url":{}}},"clientInfo":` + claudeInfo + `},"jsonrpc":"2.0","id":0}`,
				`{"jsonrpc":"2.0","id":0,"result":{"capabilities":{"tools":{}},` + kept + `,"protocolVersion":"2025-11-25","serverInfo":{"name":"lunafold","version":"0.1.3"}}}`},
			{`{"method":"notifications/initialized","jsonrpc":"2.0"}`, ""},
			{`{"method":"tools/list","jsonrpc":"2.0","id":1}`, `{"jsonrpc":"2.0","id":1,"result":{"tools":TOOLS}}`},
			{`{"method":"tools/call","params":{"name":"jobs_list","arguments":{},"_meta":{"claudecode/toolUseId":"toolu_5_0","progressToken":3}},"jsonrpc":"2.0","id":3}`,
				`{"jsonrpc":"2.0","id":3,"result":{"content":[{"text":"No command of this project runs, and none ended in the last 7 days.","type":"text"}]}}`},
		}},
		{"codex", true, [][2]string{
			{`{"jsonrpc":"2.0","id":0,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
				`{"jsonrpc":"2.0","id":0,"error":{"code":-32601,"message":"Method not found"}}`},
			{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"experimental":{"codex/auth-change":{}},"extensions":{"codex/connection-lease":{}},"elicitation":{"form":{},"url":{}}},"clientInfo":{"name":"codex-mcp-client","title":"Codex","version":"0.179.0"}}}`,
				`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}},` + notKept + `,"protocolVersion":"2025-06-18","serverInfo":{"name":"lunafold","version":"0.1.3"}}}`},
			{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, ""},
			{`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":{"progressToken":0}}}`, `{"jsonrpc":"2.0","id":2,"result":{"tools":TOOLS}}`},
			{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"_meta":{"callId":"call-4","progressToken":1,"x-codex-turn-metadata":{"sandbox":"none"}},"name":"jobs_wait","arguments":{}}}`,
				`{"jsonrpc":"2.0","id":3,"result":{"content":[{"text":"No command of this session runs. jobs_list shows what ended.","type":"text"}]}}`},
			{`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3,"reason":"MCP request cancelled by caller"}}`, ""},
		}},
		{"others", false, [][2]string{
			{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2031-01-01"}}`,
				`{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}},` + kept + `,"protocolVersion":"2025-11-25","serverInfo":{"name":"lunafold","version":"0.1.3"}}}`},
			{`not json`, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`},
			{`{"jsonrpc":"2.0","id":9,"result":{}}`, ""},
			{`{"jsonrpc":"2.0","id":2,"method":"ping"}`, `{"jsonrpc":"2.0","id":2,"result":{}}`},
			{`{"jsonrpc":"2.0","id":3,"method":"resources/list"}`, `{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"Method not found"}}`},
			{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"jobs_start","arguments":{}}}`,
				`{"jsonrpc":"2.0","id":4,"error":{"code":-32602,"message":"Unknown tool: jobs_start"}}`},
			{`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"jobs_read","arguments":{"id":7}}}`,
				`{"jsonrpc":"2.0","id":5,"result":{"content":[{"text":"These arguments do not fit: id and find are texts, from is a whole number.","type":"text"}],"isError":true}}`},
			{`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"jobs_read"}}`,
				`{"jsonrpc":"2.0","id":6,"result":{"content":[{"text":"There is no command \"\" in this project. jobs_list shows what there is.","type":"text"}],"isError":true}}`},
		}},
	} {
		inFakeTime(t, c.name, func(t *testing.T) {
			r := newRig(t, func(o *Options) { o.NotKept = c.notKept })
			var list []map[string]any
			if err := json.Unmarshal([]byte(tools), &list); err != nil || len(list) != 4 {
				t.Fatalf("%d tools, %v", len(list), err)
			}
			for _, l := range c.lines {
				r.send(l[0])
				if l[1] == "" {
					continue
				}
				want := strings.Replace(l[1], "TOOLS", strings.ReplaceAll(tools, "\n", ""), 1)
				if got := r.line(); got != want {
					t.Errorf("%s\ngot  %s\nwant %s", l[0], got, want)
				}
			}
		})
	}
}
