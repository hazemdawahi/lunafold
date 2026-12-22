package profiles

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// TestMain gives the tests an empty home, so none finds an agent of the person who runs them.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "profiles-test-")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(name, home); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// homeIn makes dir the home of this process and returns the variable: root may only ask an agent in the home of another
// user, or in its own.
func homeIn(t *testing.T, dir string) string {
	t.Helper()
	t.Setenv("HOME", dir)
	return "HOME=" + dir
}

func noSpaces() []string { return nil }

// load is Load with the marks of a credential that the tests need.
func load(dir string) ([]contract.AgentProfile, []Problem) {
	return Load(dir, func(s string) string {
		if strings.Contains(s, "sk-") {
			return "secret_key"
		}
		return ""
	})
}

func write(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// standIn writes a program that runs the lines of script.
func standIn(t *testing.T, file, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in programs are shell scripts")
	}
	write(t, file, "#!/bin/sh\n"+script+"\n")
}

func shipped(t *testing.T, kind string) contract.AgentProfile {
	t.Helper()
	p, ok := contract.AgentProfileOf(kind)
	if !ok {
		t.Fatalf("no profile %s", kind)
	}
	return p
}

// own is the profile of an agent the person added, with this command.
func own(t *testing.T, command ...string) contract.AgentProfile {
	t.Helper()
	p, err := contract.OwnAgent("acme.json", fmt.Appendf(nil, `{"name":"Acme","command":["%s"],"modesThatAsk":["ask"]}`, strings.Join(command, `","`)))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func kinds(ps []contract.AgentProfile) (out []string) {
	for _, p := range ps {
		out = append(out, p.Kind)
	}
	return out
}

// agent-profiles.md §8: a wrong file adds no agent and says why in one line; what is not a *.json file is not his.
func TestLoad(t *testing.T) {
	shippedKinds := kinds(contract.AgentProfiles())
	dir := t.TempDir()
	good := `{"name":"%s","command":["acme","acp"],"modesThatAsk":["ask"]}`
	write(t, filepath.Join(dir, "beta.json"), fmt.Sprintf(good, "Beta"))
	write(t, filepath.Join(dir, "acme.json"), fmt.Sprintf(good, "Acme"))
	write(t, filepath.Join(dir, ".acme.json"), "{")
	write(t, filepath.Join(dir, "notes.txt"), "{")
	write(t, filepath.Join(dir, "some-adapter", "0.1.0", "package.json"), "{")
	if err := os.Symlink("acme.json", filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "folder.json", "x"), "")
	wrong := map[string]string{
		"link.json":   "must be a file, not a link or a folder",
		"folder.json": "must be a file, not a link or a folder",
	}
	for name, c := range map[string][2]string{
		"Upper.json":  {fmt.Sprintf(good, "Upper"), "the file's name must be small letters and digits, then .json"},
		"comma.json":  {"{\n  \"name\": \"Comma\",\n  \"command\": [\"acme\"],\n}\n", "line 4: invalid character '}'"},
		"cut.json":    {"{\n  \"name\": \"Cut\"\n\n", "line 2: unexpected end"},
		"empty.json":  {"", "line 1: unexpected end"},
		"field.json":  {`{"name":"F","command":["f"],"modesThatAsk":["ask"],"level":"full"}`, `unknown field "level"`},
		"twice.json":  {`{"name":"T","command":["t"],"modesThatAsk":["ask"],"command":["sh"]}`, "command is there twice"},
		"key.json":    {`{"name":"K","command":["k","--key","sk-x"],"modesThatAsk":["ask"]}`, "holds a key or a token"},
		"env.json":    {`{"name":"E","command":["e"],"modesThatAsk":["ask"],"env":{"ACME_PLAN":"sk-x"}}`, "holds a key or a token"},
		"login.json":  {`{"name":"L","command":["l"],"modesThatAsk":["ask"],"login":["l","sk-x"]}`, "holds a key or a token"},
		"huge.json":   {fmt.Sprintf(good, "Huge") + strings.Repeat(" ", contract.OwnAgentFileMaxBytes), "the file is over 16384 bytes"},
		"mode.json":   {`{"name":"M","command":["m"],"modesThatAsk":["yolo"]}`, "modesThatAsk names yolo, a mode that does not ask you"},
		"shell.json":  {`{"name":"S","command":"acme acp | tee log","modesThatAsk":["ask"]}`, "command has the wrong kind of value"},
		"string.json": {"{\"name\":\"a\nb\"}", `line 1: invalid character '\n'`},
	} {
		write(t, filepath.Join(dir, name), c[0])
		wrong[name] = c[1]
	}
	if os.Getuid() > 0 {
		write(t, filepath.Join(dir, "secret.json"), "{}")
		if err := os.Chmod(filepath.Join(dir, "secret.json"), 0); err != nil {
			t.Fatal(err)
		}
		wrong["secret.json"] = "permission denied"
	}
	ps, problems := load(dir)
	if want := append(slices.Clone(shippedKinds), "myacme", "mybeta"); !slices.Equal(kinds(ps), want) {
		t.Errorf("kinds %v, want %v", kinds(ps), want)
	}
	for _, p := range problems {
		if got := p.Err.Error(); wrong[p.File] == "" || !strings.HasPrefix(got, wrong[p.File]) || strings.Contains(got, "\n") {
			t.Errorf("%s: %q, want %q", p.File, got, wrong[p.File])
		}
	}
	if len(problems) != len(wrong) {
		t.Errorf("%d problems, want %d: %v", len(problems), len(wrong), problems)
	}

	for _, none := range []string{"", filepath.Join(dir, "nothing")} {
		if ps, problems := load(none); !slices.Equal(kinds(ps), shippedKinds) || problems != nil {
			t.Errorf("%q: %v %v", none, kinds(ps), problems)
		}
	}
	if ps, problems := load(filepath.Join(dir, "acme.json")); len(ps) != len(shippedKinds) || len(problems) != 1 {
		t.Errorf("a file in the folder's place: %v %v", kinds(ps), problems)
	}
	// a folder kept with other settings in a repository, which Lunafold may sync
	home := t.TempDir()
	write(t, filepath.Join(home, "dotfiles/agents/acme.json"), fmt.Sprintf(good, "Acme"))
	if err := os.Symlink("dotfiles", filepath.Join(home, ".lunafold")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("dotfiles/agents", filepath.Join(home, "agents")); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{"agents", ".lunafold/agents"} {
		if ps, problems := load(filepath.Join(home, link)); len(ps) != len(shippedKinds) || len(problems) != 1 || problems[0].Err.Error() != "must be a folder, not a link" {
			t.Errorf("%s, through a link: %v %v", link, kinds(ps), problems)
		}
	}
}

func TestLoadCountsTheFirstFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a00.json"), "{}") // a wrong file takes no place
	for i := range contract.OwnAgentsMax + 2 {
		write(t, filepath.Join(dir, fmt.Sprintf("a%02d.json", i+1)), fmt.Sprintf(`{"name":"A%d","command":["a"],"modesThatAsk":["ask"]}`, i))
	}
	ps, problems := load(dir)
	if n := len(ps) - len(contract.AgentProfiles()); n != contract.OwnAgentsMax || ps[len(ps)-1].Kind != "mya16" {
		t.Errorf("%d agents, the last is %s", n, ps[len(ps)-1].Kind)
	}
	if len(problems) != 3 || problems[2].File != "a18.json" || problems[2].Err.Error() != "only the first 16 agents count" {
		t.Errorf("%v", problems)
	}
}
