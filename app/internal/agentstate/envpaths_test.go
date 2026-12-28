package agentstate_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

const namedValue = "a-marked-value-of-a-new-project-5512"

// learns has d keep the values out as the daemon does: of the environment files right in the folder that it is given. It
// says which folders that were.
func (d *device) learns(t *testing.T) *[]string {
	t.Helper()
	asked, values := &[]string{}, []string{ownSecret}
	d.deps.KeepOut = func(_ context.Context, folder string) {
		*asked = append(*asked, folder)
		for _, name := range []string{".env", ".env.local", ".dev.vars"} {
			if data, err := os.ReadFile(filepath.Join(folder, name)); err == nil && folder != "" {
				_, v, _ := strings.Cut(strings.TrimSpace(string(data)), "=")
				values = append(values, v)
			}
		}
		tok, err := agentstate.NewTokenizer(d.tok.Profile(), values...)
		must(t, err)
		*d.tok = *tok
	}
	d.restart(t)
	return asked
}

// A conversation reads the environment file of a project that was made a second ago, from the folder of the workspace and
// from another project, in every way that an agent has for it. The value is nowhere at the hub, and not on the other
// computer: the file is read before the first line with it goes up.
func TestAValueOfAnotherProjectStaysOut(t *testing.T) {
	const has = "API_KEY=" + namedValue
	bash := func(command string) map[string]any { return toolUse("t1", "Bash", map[string]any{"command": command}) }
	for _, tc := range []struct {
		name, from, project, file string
		call                      func(d *device, p string) map[string]any
		result                    string
	}{
		{"a file tool", "", "fresh", ".env", func(_ *device, p string) map[string]any {
			return toolUse("t1", "Read", map[string]any{"file_path": p})
		}, "     1\t" + has},
		{"a file tool from another project", "app", "fresh", ".env.local", func(_ *device, p string) map[string]any {
			return toolUse("t1", "Read", map[string]any{"file_path": p})
		}, "     1\t" + has},
		{"cat", "", "fresh", ".env", func(_ *device, p string) map[string]any { return bash("cat " + inShell(p) + " | head -3") }, has},
		{"cat in the folder below", "", "fresh", ".env", func(*device, string) map[string]any { return bash("cat fresh/.env") }, has},
		{"cat of a neighbour", "app", "fresh", ".dev.vars", func(*device, string) map[string]any { return bash("cat ../fresh/.dev.vars; ls") }, has},
		{"deep below", "app", "group/fresh", ".env", func(*device, string) map[string]any { return bash("(cat ./../group/fresh/.env)") }, has},
		{"a space in its name", "", "my shop", ".env", func(*device, string) map[string]any { return bash(`cat "my shop/.env"`) }, has},
		{"the home", "", "fresh", ".env", func(d *device, _ string) map[string]any { return bash("cat ~/dev/fresh/.env") }, has},
		{"what a search printed", "", "fresh", ".env", func(*device, string) map[string]any { return bash("grep -r API_KEY .") }, "./fresh/.env:1:" + has},
		{"what a search printed of another folder", "app", "fresh", ".env", func(d *device, _ string) map[string]any { return bash("rg API_KEY") },
			"../fresh/.env\n1:" + has},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := newTalk()
			a, st := k.watched(t, laptopID, "MacBook")
			b, _ := k.watched(t, otherID, "mini")
			for _, d := range []*device{a, b} {
				d.space = filepath.Join(d.home, "dev")
				tok, err := agentstate.NewTokenizer(contract.PathProfile{Home: d.home, Spaces: map[string]string{spaceID: d.space},
					ClaudeConfigDir: d.cfg}, ownSecret)
				must(t, err)
				typedOnly(&d.deps)
				d.tok, d.deps.Tokenizer = tok, tok
			}
			b.restart(t)
			asked := a.learns(t)
			cwd := filepath.Join(a.space, tc.from)
			must(t, os.MkdirAll(cwd, 0o700))
			p := filepath.Join(a.cfg, "projects", a.a.ProjectDirName(cwd), sid+".jsonl")
			writeFile(t, p, prompt(t, "u1", cwd, 1, "look at the new project")+reply(t, "a0", "m0", cwd, 2, text("I will")))
			a.run(t)
			env := filepath.Join(a.space, filepath.FromSlash(tc.project), tc.file)
			writeFile(t, env, has+"\n")
			call := reply(t, "a1", "m1", cwd, 3, tc.call(a, env))
			writeFile(t, p, read(t, p)+call+toolResult(t, "r1", "t1", cwd, tc.result, 4)+reply(t, "a2", "m2", cwd, 5, text("It is "+namedValue)))
			a.run(t)
			b.run(t)
			if !slices.Contains(*asked, filepath.Dir(env)) {
				t.Errorf("nobody read %s: %q", env, *asked)
			}
			st.noKey(t, namedValue)
			got, _ := k.stored(t, transcriptLP)
			if strings.Count(got, agentstate.SecretToken(namedValue)) != 2 {
				t.Errorf("stored %s", got)
			}
			there := b.texts(t)[sid]
			if there == "" || strings.Contains(there, namedValue) {
				t.Errorf("the other computer has %q", there)
			}
		})
	}
}

// inShell is a path as a command has it.
func inShell(p string) string {
	if p = strings.ReplaceAll(p, `\`, `/`); strings.Contains(p, " ") {
		return `"` + p + `"`
	}
	return p
}

// A path that does not exist, lies outside of the workspace, or is no environment file asks for nothing, and the
// conversation goes up as ever.
func TestAPathThatIsNotThereOpensNothing(t *testing.T) {
	k := newTalk()
	a := k.computer(t, laptopID, "MacBook", "dev/app")
	asked := a.learns(t)
	writeFile(t, filepath.Join(a.home, "elsewhere", ".env"), "API_KEY="+namedValue+"\n")
	writeFile(t, filepath.Join(a.space, "example", ".env.example"), "API_KEY=\n")
	must(t, os.MkdirAll(filepath.Join(a.space, "folder", ".env"), 0o700))
	outside := inShell(filepath.Join(a.home, "elsewhere", ".env"))
	a.writeTranscript(t, prompt(t, "u1", a.space, 1, "read process.env.API_KEY, import.meta.env and .env"),
		reply(t, "a1", "m1", a.space, 2,
			toolUse("t1", "Bash", map[string]any{"command": "cat gone/.env " + outside + " ../../elsewhere/.env folder/.env example/.env.example"}),
			toolUse("t2", "Read", map[string]any{"file_path": "\x00/.env"}),
			toolUse("t3", "Read", map[string]any{"file_path": strings.Repeat("../", 5000) + ".env"})),
		"{\"cwd\": not json .env\n")
	a.run(t)
	if got := slices.DeleteFunc(slices.Clone(*asked), func(s string) bool { return s == "" || s == a.space }); len(got) != 0 {
		t.Errorf("asked for %q", got)
	}
	if n := len(slices.DeleteFunc(slices.Clone(*asked), func(s string) bool { return s != "" })); n != 1 {
		t.Errorf("the projects around were looked for %d times", n)
	}
	if _, ok := k.stored(t, transcriptLP); !ok {
		t.Error("the conversation did not go up")
	}
}

// A command goes to a folder and prints what is there, without the name of a file. The folder is looked at before the lines go
// up (values.md §6.7), but none that is not there or lies outside of the workspace, and only while our own sessions are off.
func TestWhereACommandWentIsLookedAt(t *testing.T) {
	folders := func(asked *[]string, home string) []string {
		out := []string{}
		for _, dir := range *asked {
			if rel, err := filepath.Rel(home, dir); err == nil && rel != "." && dir != "" {
				out = append(out, filepath.ToSlash(rel))
			}
		}
		*asked = nil
		return out
	}
	k := newTalk()
	a := k.computer(t, laptopID, "MacBook", "dev/app")
	w := newWorld()
	own, _ := w.watched(t, laptopID, "MacBook")
	for _, d := range []*device{a, own} {
		for _, dir := range []string{"api/v2", "my api"} {
			must(t, os.MkdirAll(filepath.Join(d.space, filepath.FromSlash(dir)), 0o700))
		}
	}
	asked, askedOwn := a.learns(t), own.learns(t)
	k.begin(t, a)
	api, both, spaced := []string{"api"}, []string{"api", "api/v2"}, []string{"my api"}
	for i, tc := range []struct {
		command string
		want    []string
	}{
		{"cd api && cat *", api},
		{"make && cd ./api/; cat *", api},
		{"(cd api;cat *)", api},
		{"x=$(cd -P api && cat *)", api},
		{"pushd api && cat *", api},
		{"Set-Location -Path api; Get-Content *", api},
		{"cd ~/dev/app/api && cat *", api},
		{"cd " + inShell(filepath.Join(a.space, "api")) + "\ncat *", api},
		{"cd api && make && cd v2 && cat *", both},
		{"cd api/v2; cat *", both[1:]},
		{`cd "my api" && cat *`, spaced},
		{"cd 'my api'\ncat *", spaced},
		{`cd my\ api; cat *`, spaced},
		{"cd gone && cat *", nil},
		{"cd ..; cat *", nil},
		{"cd /; cat *", nil},
		{`cd "$DIR" && cat *`, nil},
		{"abcd api", nil},
	} {
		if strings.Contains(tc.command, `\ `) && runtime.GOOS == "windows" {
			continue
		}
		*asked = nil
		a.appendTranscript(t, k.turn(t, a, numbered(i))+reply(t, "c"+numbered(i), "n"+numbered(i), a.space, 2*k.turns+1, toolUse("t", "Bash", map[string]any{"command": tc.command})))
		a.run(t)
		if got := folders(asked, a.space); !slices.Equal(got, tc.want) {
			t.Errorf("%q: looked at %q, want %q", tc.command, got, tc.want)
		}
	}
	own.session(t, sid, 1, prompt(t, "u1", own.space, 1, "begin")+reply(t, "a1", "m1", own.space, 2, toolUse("t", "Bash", map[string]any{"command": "cd api && cat *"})))
	own.run(t)
	if _, ok := w.stored(t, transcriptLP); !ok || len(*askedOwn) != 1 || (*askedOwn)[0] != own.space {
		t.Errorf("with sessions of our own: stored %v, looked at %q", ok, *askedOwn)
	}
}

// An older session names the file of a project that nobody knows, and so does a long result of it in a file of its own. The
// values do not look like keys, which stay out of an older session anyway.
func TestAnOlderSessionIsLookedThrough(t *testing.T) {
	const another = "a-marked-value-of-another-project-7731"
	k := newTalk()
	a, st := k.watched(t, laptopID, "MacBook")
	typedOnly(&a.deps)
	a.learns(t)
	for project, value := range map[string]string{"fresh": namedValue, "other": another} {
		writeFile(t, filepath.Join(a.space, project, ".env"), "API_KEY="+value+"\n")
	}
	a.session(t, sid, 60, prompt(t, "u1", a.space, 1, "begin"), toolResult(t, "r1", "t1", a.space, "fresh/.env says "+namedValue, 2), reply(t, "a1", "m1", a.space, 3, text("done")))
	long := filepath.Join(strings.TrimSuffix(a.pathOf(sid), ".jsonl"), "tool-results", "t2.txt")
	writeFile(t, long, "other/.env says "+another+"\n")
	must(t, os.Chtimes(long, k.clock.Now().Add(-60*day), k.clock.Now().Add(-60*day)))
	a.sync(t)
	for lp, value := range map[string]string{transcriptLP: namedValue, "sessions/" + sid + "/dir/tool-results/t2.txt": another} {
		if got, ok := k.stored(t, lp); !ok || !strings.Contains(got, agentstate.SecretToken(value)) {
			t.Errorf("%s: stored %v %.300q", lp, ok, got)
		}
		st.noKey(t, value)
	}
}

// How long the look for environment files takes on 50 MB: LUNAFOLD_MEASURE=1 go test -run TestALongConversationIsLookedThrough -v
func TestALongConversationIsLookedThrough(t *testing.T) {
	size := 1 << 20
	if os.Getenv("LUNAFOLD_MEASURE") != "" {
		size = 50 << 20
	}
	took := func(keep bool) time.Duration {
		k := newTalk()
		a := k.computer(t, laptopID, "MacBook", "dev/app")
		if keep {
			a.learns(t)
		}
		writeFile(t, filepath.Join(a.space, "fresh", ".env"), "API_KEY="+namedValue+"\n")
		var b strings.Builder
		code := strings.Repeat("const url = process.env.API_URL ?? \"http://127.0.0.1\"; // see .env\n", 100)
		for i := 0; b.Len() < size; i++ {
			b.WriteString(toolResult(t, numbered(i), "t", a.space, code, i))
			if i%50 == 0 {
				b.WriteString(toolResult(t, numbered(i)+"x", "t", a.space, "fresh/.env:1:API_KEY="+namedValue, i))
			}
		}
		a.writeTranscript(t, b.String())
		start := time.Now()
		a.run(t)
		d := time.Since(start)
		if got, _ := k.stored(t, transcriptLP); keep && strings.Contains(got, namedValue) {
			t.Error("the value went up")
		}
		return d
	}
	without, with := took(false), took(true)
	t.Logf("%d MB: a pass takes %v without the look, %v with it", size>>20, without, with)
}
