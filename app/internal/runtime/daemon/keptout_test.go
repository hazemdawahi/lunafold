package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agents/claude"
	"github.com/hazemdawahi/lunafold/app/internal/agents/codex"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// What stays out of every conversation (values.md §6.7): the daemon's own list and tokenizer with both agents, over a fake
// hub. Every value here is made up.

// sentStorage notes what goes up.
type sentStorage struct {
	*fakes.Storage
	mu   sync.Mutex
	sent [][]byte
}

func (s *sentStorage) PutBlobs(ctx context.Context, blobs []contract.BlobSource) error {
	if err := s.Storage.PutBlobs(ctx, blobs); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range blobs {
		raw, _ := s.Blob(b.SHA256)
		s.sent = append(s.sent, raw)
	}
	return nil
}

func (s *sentStorage) has(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.sent {
		if bytes.Contains(b, []byte(text)) {
			return true
		}
	}
	return false
}

// typing is a computer whose person types with Claude Code and with Codex, one conversation with each.
type typing struct {
	*testing.T
	home, space string
	clock       *fakes.Clock
	hub         *sentStorage
	claude      *claude.Adapter
	codex       *codex.Adapter
	syncs       map[string]*agentstate.Sync
	files, said map[string]string // by agent
	lines       int
}

func newTyping(t *testing.T) *typing {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t)
	cfg, _, err := config.Load(e.paths.ConfigFile)
	must(err)
	home, err := filepath.EvalSymlinks(e.opts.Home)
	must(err)
	c := &typing{T: t, home: home, space: filepath.Join(home, "work"), clock: fakes.NewClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)),
		syncs: map[string]*agentstate.Sync{}, files: map[string]string{}, said: map[string]string{}}
	e.opts.BackgroundOnly, e.opts.Home = true, home
	e.opts.Components.Tokenizer = func(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
		return agentstate.NewTokenizer(p, secrets...)
	}
	cfg.Spaces[0].Path = c.space
	d := &Daemon{opts: e.opts, cfg: cfg, log: slog.New(slog.DiscardHandler)}
	must(d.build())
	for _, dir := range []string{".claude", ".codex", "work/site/.git"} {
		must(os.MkdirAll(filepath.Join(home, dir), 0o700))
	}
	own, none := filepath.Join(home, ".lunafold"), func() []string { return nil }
	c.claude, err = claude.New(claude.Options{Role: contract.DeviceLaptop, Home: home, ConfigDir: filepath.Join(home, ".claude"), TmpRoot: filepath.Join(home, "tmp"),
		LunafoldDir: own, Executable: filepath.Join(home, "no-claude"), Environ: none, Clock: c.clock, BackgroundOnly: true})
	must(err)
	c.codex, err = codex.New(codex.Options{Role: contract.DeviceLaptop, Home: home, LunafoldDir: own, Environ: none, Clock: c.clock, BackgroundOnly: true})
	must(err)
	store := fakes.NewStorage("dev_mac", "Mac", c.clock.Now)
	store.SetSessionsOff()
	c.hub = &sentStorage{Storage: store}
	router := fakes.NewRouter()
	router.SetWelcome(contract.DeviceWelcomeMsg{DeviceID: "dev_mac", DeviceName: "Mac", Kind: contract.DeviceLaptop})
	for _, a := range []contract.AgentAdapter{c.claude, c.codex} {
		c.syncs[a.Kind()], err = agentstate.NewSync(contract.AgentDeps{Storage: c.hub, Router: router, Clock: c.clock, Leases: fakes.NewLeases(c.clock.Now),
			Events: fakes.NewEvents("router"), Tokenizer: d.Node.Tokenizer, Adapter: a, Role: contract.DeviceLaptop, StateDir: filepath.Join(own, a.Kind()),
			BackgroundOnly: true, KeepOut: d.keepOut})
		must(err)
	}
	return c
}

// write puts a file below the home, and says where it is.
func (c *typing) write(rel, text string) string {
	c.Helper()
	p := filepath.Join(c.home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		c.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		c.Fatal(err)
	}
	return p
}

func inJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// goesOn adds lines to the conversation with an agent, and brings them to the hub in a pass.
func (c *typing) goesOn(agent string, lines ...map[string]any) {
	c.Helper()
	for _, l := range lines {
		c.said[agent] += inJSON(l) + "\n"
	}
	rel, err := filepath.Rel(c.home, c.files[agent])
	if err != nil {
		c.Fatal(err)
	}
	c.clock.Advance(time.Minute)
	if err := os.Chtimes(c.write(rel, c.said[agent]), c.clock.Now(), c.clock.Now()); err != nil {
		c.Fatal(err)
	}
	if err := c.pass(agent); err != nil {
		c.Fatal(err)
	}
}

// pass is one of the sync of an agent.
func (c *typing) pass(agent string) error {
	ns := contract.AgentNamespace(agent)
	c.syncs[agent].OnHead(ns, c.hub.Head(ns))
	return c.syncs[agent].RunOnce(c.Context())
}

// elsewhere has another computer add a line to the conversation with an agent.
func (c *typing) elsewhere(agent string, line map[string]any) {
	c.Helper()
	ns, sid := contract.AgentNamespace(agent), claudeTalk
	if agent == codex.Kind {
		sid = codexTalk
	}
	lp := "sessions/" + sid + "/transcript.jsonl"
	e, ok := c.hub.Entry(ns, lp)
	if !ok {
		c.Fatalf("%s is not at the hub", lp)
	}
	var text []byte
	for _, part := range e.Chunks {
		raw, _ := c.hub.Blob(part.SHA256)
		text = append(text, raw...)
	}
	text = append(text, inJSON(line)+"\n"...)
	st := c.hub.As("dev_mini", "mini")
	put := contract.PutFile(lp, contract.BaseVersion(e.Version), []contract.Chunk{{SHA256: st.AddBlob(text), Size: int64(len(text))}},
		contract.CRC32Hex(crc32.ChecksumIEEE(text)), c.clock.Now().UnixMilli(), false)
	if _, err := st.Commit(c.Context(), ns, contract.CommitRequest{IdempotencyKey: contract.NewULID(c.clock.Now()) + "0123456789",
		Changes: []contract.Change{put}, Seen: map[string]int64{sid: e.Version}}); err != nil {
		c.Fatal(err)
	}
}

const (
	claudeTalk = "0b6a8f0e-1c2d-4e5f-8a9b-0c1d2e3f4a5b"
	codexTalk  = "019ad95a-d500-7a31-8f02-5d6e7f8091a2"
)

// begins starts the conversation with an agent in cwd, before anything is to be found.
func (c *typing) begins(agent, cwd string) {
	c.Helper()
	if agent == codex.Kind {
		file, ok := c.codex.SessionDevicePath(codexTalk, cwd, "transcript.jsonl")
		if !ok {
			c.Fatal("Codex has no place for a session")
		}
		c.files[agent] = file
		c.goesOn(agent, codexSays("session_meta", map[string]any{"session_id": codexTalk, "id": codexTalk, "timestamp": "2026-12-01T09:00:00.000Z", "cwd": cwd,
			"originator": "codex-tui", "cli_version": "0.171.0", "source": "cli", "history_mode": "paginated"}),
			codexSays("event_msg", map[string]any{"type": "item_completed", "thread_id": codexTalk, "turn_id": "t",
				"item": map[string]any{"type": "UserMessage", "id": "i1", "content": []any{map[string]any{"type": "text", "text": "look at it"}}}}))
		return
	}
	c.files[agent] = filepath.Join(c.home, ".claude", "projects", c.claude.ProjectDirName(cwd), claudeTalk+".jsonl")
	c.goesOn(agent, c.claudeSays("user", cwd, "look at it"))
}

func codexSays(typ string, payload map[string]any) map[string]any {
	return map[string]any{"timestamp": "2026-12-01T09:00:00.000Z", "type": typ, "payload": payload}
}

func (c *typing) claudeSays(who, cwd string, content any) map[string]any {
	c.lines++
	l := map[string]any{"type": who, "uuid": fmt.Sprintf("u%d", c.lines), "parentUuid": nil, "sessionId": claudeTalk, "cwd": cwd, "version": "2.1.300",
		"isSidechain": false, "userType": "external", "timestamp": c.clock.Now().Format("2006-01-02T15:04:05.000Z"), "message": map[string]any{"role": who, "content": content}}
	if c.lines > 1 {
		l["parentUuid"] = fmt.Sprintf("u%d", c.lines-1)
	}
	return l
}

// runs has an agent run a command: the line of the call, and the one of what it printed. more is of the call.
func (c *typing) runs(agent, cwd, command, printed string, more map[string]any) []map[string]any {
	if agent == codex.Kind {
		input := map[string]any{"cmd": command}
		maps.Copy(input, more)
		return []map[string]any{codexSays("response_item", map[string]any{"type": "function_call", "name": "exec_command", "call_id": "c1", "arguments": inJSON(input)}),
			codexSays("response_item", map[string]any{"type": "function_call_output", "call_id": "c1", "output": printed})}
	}
	return []map[string]any{c.claudeSays("assistant", cwd, []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": command}}}),
		c.claudeSays("user", cwd, []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": printed}})}
}

// staysOut is an error for each value that is at the hub, and for one whose place in the text is not.
func (c *typing) staysOut(what string, values ...string) {
	c.Helper()
	for _, v := range values {
		if c.hub.has(v) {
			c.Errorf("%s: %s is at the hub", what, v)
		} else if !c.hub.has(agentstate.SecretToken(v)) {
			c.Errorf("%s: the text with %s did not go up", what, v)
		}
	}
}

// Any agent can print the file with Codex's sign-in, also on a computer whose Codex sessions stay there (agents.md §8.8).
// Codex renews its tokens between two passes.
func TestTheSignInOfCodexStaysHere(t *testing.T) {
	for _, agent := range []string{claude.Kind, codex.Kind} {
		t.Run(agent, func(t *testing.T) {
			c := newTyping(t)
			cwd := filepath.Join(c.space, "site")
			c.begins(agent, cwd)
			for _, n := range []string{"first", "renewed"} {
				key, access, refresh := "made-up-key-"+n+"-0815", "made-up-access-"+n+"-0815", "made-up-refresh-"+n+"-0815"
				file := inJSON(map[string]any{"auth_mode": "chatgpt", "OPENAI_API_KEY": key,
					"tokens": map[string]any{"access_token": access, "refresh_token": refresh, "account_id": "acc"}})
				c.write(".codex/auth.json", file)
				c.goesOn(agent, c.runs(agent, cwd, "cat ~/.codex/auth.json", file, nil)...)
				c.staysOut(n, key, access, refresh)
			}
		})
	}
}

const madeUp = "made-up-value-of-a-project-0815"

// env writes an environment file with the value into a folder of the workspace; project: the folder is one.
func (c *typing) env(folder string, project bool) {
	c.Helper()
	if project {
		if err := os.MkdirAll(filepath.Join(c.space, folder, ".git"), 0o700); err != nil {
			c.Fatal(err)
		}
	}
	c.write(filepath.Join("work", folder, ".env"), "API_KEY="+madeUp+"\n")
}

// link makes an environment file of site that leads to target.
func (c *typing) link(folder, target string) {
	c.Helper()
	at := filepath.Join(c.space, folder, ".env")
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		c.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		c.Skip("this user may not make links")
	}
}

// A script prints a value, and neither its call nor its result says of which file. That file came, or got the value, while
// the script ran: after the line of the call went up.
func TestAValueThatNobodyNamesStaysHere(t *testing.T) {
	for _, tc := range []struct {
		name         string
		before, make func(c *typing)
	}{
		{"a clone", nil, func(c *typing) { c.env("fresh", true) }},
		{"deep in a clone", nil, func(c *typing) { c.env("fresh/apps/api", false); c.write("work/fresh/.git/HEAD", "") }},
		{"a clone in a new folder", nil, func(c *typing) { c.env("clients/new", true) }},
		{"a clone in a folder of a project", nil, func(c *typing) { c.env("site/packages/sub", true) }},
		{"a clone that a rule file leaves out", func(c *typing) { c.write("work/.lunafoldignore", "private/\n") }, func(c *typing) { c.env("private", true) }},
		{"a folder without git", nil, func(c *typing) { c.env("plain", false) }},
		{"the workspace's own folder", nil, func(c *typing) { c.env("", false) }},
		{"the project itself", nil, func(c *typing) { c.env("site", false) }},
		{"another value", func(c *typing) { c.write("work/site/.env", "API_KEY=made-up-value-from-before\n") }, func(c *typing) { c.env("site", false) }},
		{"another value deep in a project", func(c *typing) { c.write("work/site/apps/web/api/.env", "API_KEY=made-up-value-from-before\n") },
			func(c *typing) { c.env("site/apps/web/api", false) }},
		{"a link to a file outside", nil, func(c *typing) { c.link("site", c.write("vault/site.env", "API_KEY="+madeUp+"\n")) }},
		{"a link to another name, deep in a clone", nil, func(c *typing) {
			c.write("work/fresh/.git/HEAD", "")
			c.write("work/fresh/apps/api/shared.txt", "API_KEY="+madeUp+"\n")
			c.link("fresh/apps/api", "shared.txt")
		}},
		{"what a link leads to", func(c *typing) { c.link("site", c.write("vault/site.env", "API_KEY=made-up-value-from-before\n")) },
			func(c *typing) { c.write("vault/site.env", "API_KEY="+madeUp+"\n") }},
	} {
		for _, from := range []string{"", "site"} {
			if from == "" && tc.name == "a clone in a folder of a project" {
				continue // values.md §6.7: found where the conversation runs, not around every project
			}
			t.Run(tc.name+", from "+filepath.Join("work", from), func(t *testing.T) {
				c := newTyping(t)
				cwd := filepath.Join(c.space, from)
				if tc.before != nil {
					tc.before(c)
				}
				c.begins(claude.Kind, cwd)
				said := c.runs(claude.Kind, cwd, "node scripts/show.js", "the key is "+madeUp, nil)
				c.goesOn(claude.Kind, said[0])
				tc.make(c)
				c.goesOn(claude.Kind, said[1])
				c.staysOut(tc.name, madeUp)
			})
		}
	}
}

// A command makes an environment file and prints it. Where it was at work says only the line of its call, which went up
// before.
func TestTheFoldersAtWorkAreLookedAt(t *testing.T) {
	const folder = "a/b/api"
	for _, tc := range []struct {
		name, agent, command string
		more                 func(at string) map[string]any
		call                 func(c *typing, at string) map[string]any
	}{
		{name: "cd", agent: claude.Kind, command: "cd a/b/api && ./make-env && cat *"},
		{name: "cd twice", agent: claude.Kind, command: "cd a/b && (cd ./api; ./make-env; cat *)"},
		{name: "the folder of the line", agent: claude.Kind, call: func(c *typing, at string) map[string]any {
			return c.runs(claude.Kind, at, "./make-env && cat *", "", nil)[0]
		}},
		{name: "workdir", agent: codex.Kind, command: "./make-env && cat *", more: func(at string) map[string]any { return map[string]any{"workdir": at} }},
		{name: "cd in a text", agent: codex.Kind, command: "cd a/b/api && ./make-env && cat *"},
		{name: "cwd of an event", agent: codex.Kind, call: func(_ *typing, at string) map[string]any {
			return codexSays("event_msg", map[string]any{"type": "exec_command_begin", "call_id": "c1", "command": []any{"bash", "-lc", "./make-env"}, "cwd": at})
		}},
	} {
		t.Run(tc.agent+": "+tc.name, func(t *testing.T) {
			c := newTyping(t)
			cwd := filepath.Join(c.space, "site")
			at := filepath.Join(cwd, filepath.FromSlash(folder))
			if err := os.MkdirAll(at, 0o700); err != nil {
				t.Fatal(err)
			}
			c.begins(tc.agent, cwd)
			var more map[string]any
			if tc.more != nil {
				more = tc.more(at)
			}
			said := c.runs(tc.agent, cwd, tc.command, "API_KEY="+madeUp, more)
			if tc.call != nil {
				said[0] = tc.call(c, at)
			}
			c.goesOn(tc.agent, said[0])
			c.env("site/"+folder, false)
			c.goesOn(tc.agent, said[1])
			c.staysOut(tc.name, madeUp)
		})
	}
}

// A result that is too long for its line stands in a file of its own, and only that one names the environment file.
func TestAValueInALongResultStaysHere(t *testing.T) {
	c := newTyping(t)
	cwd := filepath.Join(c.space, "site")
	c.begins(claude.Kind, cwd)
	c.env("group/deep/new", true)
	printed := "../aaa/readme.md:1:API_KEY is needed\n../group/deep/new/.env:1:API_KEY=" + madeUp + "\n"
	at := c.write(filepath.Join(".claude", "projects", c.claude.ProjectDirName(cwd), claudeTalk, "tool-results", "t1.txt"), printed)
	c.goesOn(claude.Kind, c.runs(claude.Kind, cwd, "grep -rn API_KEY ..", "<persisted-output>\nOutput too large. Full output saved to: "+at+"\n</persisted-output>", nil)...)
	c.goesOn(claude.Kind, c.claudeSays("assistant", cwd, []any{map[string]any{"type": "text", "text": "done"}}))
	c.staysOut("a long result", madeUp)
}
