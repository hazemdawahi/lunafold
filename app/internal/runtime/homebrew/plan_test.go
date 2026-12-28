package homebrew

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// list is a computer's list: "jq", "zed app", "terraform of hashicorp/tap", each with "50" for its megabytes.
func list(tools ...string) contract.HomebrewList {
	var l contract.HomebrewList
	for _, tool := range tools {
		words := strings.Fields(tool)
		p, cask := contract.HomebrewPackage{Name: words[0], Version: "1.0"}, false
		for n, w := range words[1:] {
			var mb int64
			if w == "app" {
				cask = true
			} else if w == "of" {
				p.Tap = words[n+2]
			} else if _, err := fmt.Sscanf(w, "%d", &mb); err == nil {
				mb *= 1e6
				p.Bytes = &mb
			}
		}
		if cask {
			l.Casks = append(l.Casks, p)
		} else {
			l.Formulae = append(l.Formulae, p)
		}
	}
	return l
}

func keysOf(items []Item) string {
	var out []string
	for _, i := range items {
		out = append(out, i.key())
	}
	return strings.Join(out, " ")
}

func leftOf(items []Item) string {
	var out []string
	for _, i := range items {
		out = append(out, i.ID()+" "+i.Is)
	}
	return strings.Join(out, ", ")
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if g, w := fmt.Sprint(got), fmt.Sprint(want); g != w {
		t.Errorf("%s: %s, want %s", what, g, w)
	}
}

func TestPlanOrder(t *testing.T) {
	all := []contract.HomebrewList{list("ripgrep", "zed app", "openjdk@17", "git", "arc app"), list("maven", "gradle", "jq", "git")}
	here := list()
	todo := Plan(all, &here, []string{"git", "openjdk", "maven"})
	same(t, "order", keysOf(todo.Install), "git openjdk@17 maven gradle jq ripgrep cask/arc cask/zed")
	var first []string
	for _, i := range todo.Install {
		if i.First {
			first = append(first, i.Name)
		}
	}
	same(t, "first", first, "[git openjdk@17 maven]")
}

func TestPlanLeavesOut(t *testing.T) {
	all := []contract.HomebrewList{
		list("jq", "-rf", "../x", "a/b/c", "Bad", "opencode", "claude-code app", "claude app", "codex app", "gemini-cli",
			"terraform of hashicorp/tap", "tool of evil/tap;rm", "vector of vectordotdev/brew"),
		list("vector", "zed app", "jq app")}
	here := list("jq", "htop")
	todo := Plan(all, &here, nil)
	same(t, "here", todo.Here, 1)
	same(t, "install", keysOf(todo.Install), "vector cask/claude cask/jq cask/zed") // the app "claude" is not the agent
	same(t, "left", leftOf(todo.Left), "hashicorp/tap/terraform foreign")

	todo = Plan(all, nil, nil) // no Homebrew: a command with brew would help nobody
	same(t, "without Homebrew", fmt.Sprint(todo.Here, len(todo.Install), len(todo.Left)), "0 5 0")
	same(t, "no lists", fmt.Sprintf("%+v", Plan(nil, &here, nil)), "{Here:0 Install:[] Failed:[] Said: Left:[]}")
}

// Homebrew puts one version of a tool in the place of another one without a word: who has one keeps it.
func TestPlanKeepsTheVersionThatIsHere(t *testing.T) {
	for _, c := range []struct{ theirs, mine, install string }{
		{"node", "node@22", ""},
		{"node@22", "node@24", ""},
		{"node@22", "node", "node@22"}, // stands beside it, and is linked nowhere
		{"node@20 node@22", "node@22", "node@20"},
		{"node node@22", "node@22", ""},
		{"nodenv node@22", "", "node@22 nodenv"},
	} {
		here := list(strings.Fields(c.mine)...)
		todo := Plan([]contract.HomebrewList{list(strings.Fields(c.theirs)...)}, &here, nil)
		same(t, c.theirs+" to "+c.mine, keysOf(todo.Install), c.install)
		same(t, c.theirs+" to "+c.mine+", here", todo.Here, len(strings.Fields(c.theirs))-len(strings.Fields(c.install)))
	}
}

func TestRoom(t *testing.T) {
	todo := Plan([]contract.HomebrewList{list("jq 2", "go"), list("jq 4", "jq 3")}, nil, nil)
	same(t, "unknown", todo.Install[0].Room(), int64(contract.ProjectPackagesRoomBytes))
	same(t, "the biggest of the lists", todo.Install[1].Room(), 6000000)
}

func TestMemory(t *testing.T) {
	all := []contract.HomebrewList{list("curl", "fd", "gone", "jq", "zed app", "zoom app", "wget")}
	now := time.Unix(1e9, 0)
	here := list("curl", "gone")
	var mem Memory
	mem.See(nil)
	mem.See(&here)
	here = list("curl") // the owner removed "gone"
	note := func(name string, cask bool, err error, at time.Time) { mem.Note(Item{Name: name, Cask: cask}, err, at) }
	note("fd", false, fmt.Errorf("%w: %w", ErrFailed, errors.New("no")), now)
	note("zed", true, nil, now) // from its maker's page: Homebrew's list never has it
	note("zoom", true, ErrPassword, now)
	for _, err := range []error{ErrBusy, context.Canceled, &machine.NoRoom{}} {
		note("jq", false, err, now)
	}
	look := func(at time.Time) string {
		t.Helper()
		b, err := json.Marshal(mem) // as the daemon keeps it
		if err != nil {
			t.Fatal(err)
		}
		mem = Memory{}
		if err := json.Unmarshal(b, &mem); err != nil {
			t.Fatal(err)
		}
		todo := Plan(all, &here, nil)
		mem.Apply(&todo, at)
		return fmt.Sprintf("%d %s[%s][%s]", todo.Here, keysOf(todo.Install), keysOf(todo.Failed), leftOf(todo.Left))
	}
	same(t, "at first", look(now), "2 jq wget[fd][zoom password]")
	same(t, "an hour later", look(now.Add(time.Hour)), "2 fd jq wget[][zoom password]")
	note("fd", false, ErrFailed, now)
	same(t, "a day after the second", look(now.Add(23*time.Hour)), "2 jq wget[fd][zoom password]")
	same(t, "then", look(now.Add(24*time.Hour)), "2 fd jq wget[][zoom password]")
	note("fd", false, nil, now)
	same(t, "installed", look(now), "3 jq wget[][zoom password]")
	note("wget", false, ErrUnbuilt, now)
	same(t, "one without a finished build", look(now), "3 jq[][wget unbuilt, zoom password]")
	mem.Refuse(Item{Name: "wget"})
	mem.Refuse(Item{Name: "jq"})
	same(t, "not on this Mac", look(now), "3 [][zoom password]")
	delete(mem.Tools, "wget")
	delete(mem.Tools, "jq")
	here = list("curl", "fd", "zoom app")
	mem.See(&here)
	same(t, "read again", look(now), "4 jq wget[][]")
	here = list("curl", "zoom app")
	same(t, "removed after its install", look(now), "3 jq wget[][]")
	if slices.ContainsFunc(Plan(all, nil, nil).Install, func(i Item) bool { return i.Tap != "" }) {
		t.Error("a tool of another tap comes by itself")
	}
}

// The line for two that failed says why only when both failed for the same reason.
func TestMemoryOfFailures(t *testing.T) {
	now := time.Unix(1e9, 0)
	here := list()
	var mem Memory
	fail := func(name, said string) {
		mem.Note(Item{Name: name}, fmt.Errorf("%w: %w", ErrFailed, &machine.ExitError{Tail: said}), now)
	}
	look := func() Todo {
		todo := Plan([]contract.HomebrewList{list("fd", "jq")}, &here, nil)
		mem.Apply(&todo, now)
		return todo
	}
	fail("fd", "Error: no network")
	if todo := look(); keysOf(todo.Failed) != "fd" || !strings.Contains(todo.Said, "no network") {
		t.Errorf("one: %+v", todo)
	}
	fail("jq", "Error: no network")
	if todo := look(); keysOf(todo.Failed) != "fd jq" || !strings.Contains(todo.Said, "no network") {
		t.Errorf("the same: %+v", todo)
	}
	fail("jq", "Error: no such file")
	if todo := look(); keysOf(todo.Failed) != "fd jq" || todo.Said != "" {
		t.Errorf("another reason: %+v", todo)
	}
}

// One computer where a database ran as a service is enough, also when the list of another one counts for the rest.
func TestPlanSaysWhatRanAsAService(t *testing.T) {
	there, bigger := list("postgresql@17 10", "jq", "redis of a/tap"), list("postgresql@17 20", "valkey")
	for i := range there.Formulae {
		there.Formulae[i].Started = true
	}
	got := ""
	for _, i := range Plan([]contract.HomebrewList{there, bigger}, &contract.HomebrewList{}, nil).Install {
		got += fmt.Sprint(i.Name, " ", i.Bytes, " ", i.Started, "; ")
	}
	same(t, "started", got, "jq 0 false; postgresql@17 20000000 true; valkey 0 false; ")
}
