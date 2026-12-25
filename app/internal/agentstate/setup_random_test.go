package agentstate_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// errKilled is what a test stops a computer's program with.
var errKilled = errors.New("killed")

// crowd is three computers that people work at in any order, and what has to be somewhere at the end.
type crowd struct {
	*fleet
	t    *testing.T
	r    *rand.Rand
	cs   []*computer
	n    int
	what map[string]string // a text that somebody wrote, and nobody took out who saw it: how it was written
	gone map[string]bool   // rules, hooks and servers that somebody took back
}

func (w *crowd) text(how string) string {
	w.n++
	s := fmt.Sprintf("w%04dx", w.n)
	w.what[s] = how
	return s
}

// took forgets the texts in seen: who wrote over them, or took them out, saw them.
func (w *crowd) took(seen string) {
	for s := range w.what {
		if strings.Contains(seen, s) {
			delete(w.what, s)
		}
	}
}

func (w *crowd) settings(c *computer) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal([]byte(c.read(w.t, "settings.json")), &m)
	return m
}

func (w *crowd) putSettings(c *computer, m map[string]any) {
	data, _ := json.MarshalIndent(m, "", "  ")
	c.write(w.t, "settings.json", string(data))
}

// edit is one thing that a person does at c.
func (w *crowd) edit(c *computer) string {
	t, r := w.t, w.r
	pick := func(list []string) string { return list[r.IntN(len(list))] }
	whole := pick([]string{"agents/a.md", "agents/b.md", "commands/c.md", "skills/s/SKILL.md", "skills/s/x.py", "skills/s/y.py"})
	now := c.read(t, "CLAUDE.md")
	lines := strings.SplitAfter(now, "\n")
	m := w.settings(c)
	perms, _ := m["permissions"].(map[string]any)
	if perms == nil {
		perms = map[string]any{}
	}
	allow, _ := perms["allow"].([]any)
	switch r.IntN(8) {
	case 0:
		return w.editHooks(c, m)
	case 1:
		return w.editServers(c)
	}
	switch k := r.IntN(20); {
	case k < 6:
		how := c.name + " wrote " + whole
		w.took(c.read(t, whole))
		c.write(t, whole, w.text(how)+"\n")
		return how
	case k < 7:
		w.took(c.read(t, whole))
		c.remove(t, whole)
		return c.name + " deleted " + whole
	case k < 8:
		for _, f := range []string{"SKILL.md", "x.py", "y.py"} {
			w.took(c.read(t, "skills/s/"+f))
		}
		c.remove(t, "skills/s")
		return c.name + " deleted the skill"
	case k < 11:
		at := r.IntN(len(lines) + 1)
		how := c.name + " added a line"
		c.write(t, "CLAUDE.md", strings.Join(slices.Insert(lines, at, w.text(how)+"\n"), ""))
		return how
	case k < 12 && now != "":
		at := r.IntN(len(lines))
		w.took(lines[at])
		c.write(t, "CLAUDE.md", strings.Join(slices.Delete(lines, at, at+1), ""))
		return c.name + " took a line out"
	case k < 15:
		key := pick([]string{"model", "language", "outputStyle"})
		how := c.name + " set " + key
		old, _ := m[key].(string)
		w.took(old)
		m[key] = w.text(how)
		w.putSettings(c, m)
		return how
	case k < 18 || len(allow) == 0:
		how := c.name + " allowed a rule"
		perms["allow"], m["permissions"] = append(allow, "Bash("+w.text(how)+")"), perms
		w.putSettings(c, m)
		return how
	default:
		at := r.IntN(len(allow))
		rule := allow[at].(string)
		w.took(rule)
		w.gone[rule] = true
		perms["allow"], m["permissions"] = slices.Delete(allow, at, at+1), perms
		w.putSettings(c, m)
		return c.name + " took back " + rule
	}
}

// editHooks adds a hook to the settings m of c, or takes one back.
func (w *crowd) editHooks(c *computer, m map[string]any) string {
	hooks, _ := m["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{"Stop": []any{}}
	}
	list, _ := hooks["Stop"].([]any)
	did := c.name + " added a hook"
	if len(list) > 0 && w.r.IntN(3) == 0 {
		did = c.name + " took back a hook"
		at := w.r.IntN(len(list))
		name := list[at].(map[string]any)["matcher"].(string)
		w.took(name)
		w.gone[name] = true
		list = slices.Delete(list, at, at+1)
	} else {
		list = append(list, map[string]any{"matcher": w.text(did), "hooks": []any{map[string]any{"type": "command", "command": "ls"}}})
	}
	hooks["Stop"], m["hooks"] = list, hooks
	w.putSettings(c, m)
	return did
}

func (w *crowd) servers(c *computer) (m, list map[string]any) {
	m = map[string]any{}
	_ = json.Unmarshal([]byte(c.read(w.t, "~/.claude.json")), &m)
	if list, _ = m["mcpServers"].(map[string]any); list == nil {
		list = map[string]any{}
	}
	return m, list
}

// editServers adds a server to Claude's other file on c, or takes one back.
func (w *crowd) editServers(c *computer) string {
	m, list := w.servers(c)
	did := c.name + " added a server"
	if names := slices.Sorted(maps.Keys(list)); len(names) > 0 && w.r.IntN(3) == 0 {
		did = c.name + " took back a server"
		name := names[w.r.IntN(len(names))]
		w.clock.Advance(contract.SetupOldCopyMs * time.Millisecond) // sooner it is the copy that Claude had in its memory
		w.took(name)
		w.gone[name] = true
		delete(list, name)
	} else {
		list[w.text(did)] = map[string]any{"command": "ls"}
	}
	m["mcpServers"] = list
	data, _ := json.Marshal(m)
	c.write(w.t, "~/.claude.json", string(data))
	return did
}

// starts is before c becomes a computer that knows nothing: what it has may come back then.
func (w *crowd) starts(c *computer) {
	w.clock.Advance(10 * time.Minute)
	c.run(w.t) // what it took back and did not send yet, nobody can know later
	has := c.read(w.t, "settings.json") + c.read(w.t, "~/.claude.json")
	maps.DeleteFunc(w.gone, func(name string, _ bool) bool { return strings.Contains(has, name) })
}

// raced is a pass of c in which other edits and commits right before one of c's commits; "" when c sends nothing.
func (w *crowd) raced(c, other *computer) (did string) {
	c.hub.onCommit = func(contract.CommitRequest) error {
		c.hub.onCommit = nil
		did = ", and meanwhile " + w.edit(other)
		other.run(w.t)
		return nil
	}
	c.run(w.t)
	c.hub.onCommit = nil
	return did
}

// unsaved is a pass of c whose state was not written: the power went right before.
func (w *crowd) unsaved(c *computer) {
	was := w.t.TempDir()
	must(w.t, os.CopyFS(filepath.Join(was, "state"), os.DirFS(c.state)))
	c.run(w.t)
	must(w.t, os.RemoveAll(c.state))
	must(w.t, os.CopyFS(c.state, os.DirFS(filepath.Join(was, "state"))))
	c.restart(w.t)
	c.run(w.t)
}

func (d *device) allowedOr() []string {
	var f struct {
		Permissions struct{ Allow []string }
	}
	data, _ := os.ReadFile(d.settingsPath())
	_ = json.Unmarshal(data, &f)
	return f.Permissions.Allow
}

// passKilled is a pass of c that ends at a place of the merge, as after a power cut, and the start after it.
func (w *crowd) passKilled(c *computer) {
	at, place := w.r.IntN(4), []string{"mergebase", "mergewrite", "save", "commit"}[w.r.IntN(4)]
	n := 0
	stop := func(op string) {
		if op == place {
			if n++; n > at {
				panic(errKilled)
			}
		}
	}
	agentstate.TraceDisk(w.t, func(op, _ string) { stop(op) })
	c.hub.committed = func() { stop("commit") }
	func() {
		defer func() {
			if v := recover(); v != nil && v != any(errKilled) {
				panic(v)
			}
		}()
		c.s.OnHead(ns, w.storage.Head(ns))
		_ = c.s.RunOnce(context.Background())
	}()
	agentstate.TraceDisk(w.t, nil)
	c.hub.committed = nil
	c.restart(w.t)
	c.run(w.t)
}

// check lets everybody meet and looks for what has to be there.
func (w *crowd) check(when string) {
	t := w.t
	t.Helper()
	later(t)
	for i := range 14 {
		w.clock.Advance([]time.Duration{debounce, 10 * time.Minute}[i%2])
		for _, c := range w.cs {
			c.run(t)
		}
	}
	tree := func(c *computer) map[string]string {
		out := map[string]string{}
		for _, dir := range []string{"agents", "commands", "skills"} {
			_ = filepath.WalkDir(filepath.Join(c.cfg, dir), func(p string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					rel, _ := filepath.Rel(c.cfg, p)
					data, _ := os.ReadFile(p)
					out[filepath.ToSlash(rel)] = string(data)
				}
				return nil
			})
		}
		out["CLAUDE.md"] = c.read(t, "CLAUDE.md")
		set := w.settings(c)
		if rules := c.allowedOr(); len(rules) > 0 { // a set: its order is no difference
			slices.Sort(rules)
			set["permissions"] = rules
		} else {
			delete(set, "permissions")
		}
		if hooks, _ := set["hooks"].(map[string]any); hooks != nil { // a set too
			list, _ := hooks["Stop"].([]any)
			slices.SortFunc(list, func(a, b any) int {
				return strings.Compare(a.(map[string]any)["matcher"].(string), b.(map[string]any)["matcher"].(string))
			})
			if len(list) == 0 {
				delete(set, "hooks")
			}
		}
		data, _ := json.Marshal(set)
		out["settings.json"] = string(data)
		_, list := w.servers(c)
		data, _ = json.Marshal(list)
		out["~/.claude.json"] = string(data)
		return out
	}
	first := tree(w.cs[0])
	for _, c := range w.cs[1:] {
		other := tree(c)
		for rel := range other {
			if other[rel] != first[rel] {
				t.Errorf("%s: %s is %q on %s and %q on %s", when, rel, first[rel], w.cs[0].name, other[rel], c.name)
			}
		}
		if len(first) != len(other) {
			t.Errorf("%s: %d files on %s, %d on %s", when, len(first), w.cs[0].name, len(other), c.name)
		}
	}
	var all strings.Builder
	for _, text := range first {
		all.WriteString(text)
	}
	now := all.String()
	for _, c := range w.cs {
		for _, set := range c.sets(t) {
			for _, it := range set.Items {
				data, err := os.ReadFile(filepath.Join(set.Dir, filepath.FromSlash(it.LogicalPath)))
				if err != nil {
					t.Fatal(err)
				}
				all.Write(data)
			}
		}
	}
	for s, how := range w.what {
		if !strings.Contains(all.String(), s) {
			t.Errorf("%s: %s (%s) is lost", when, s, how)
		}
	}
	for rule := range w.gone {
		if strings.Contains(now, rule) {
			t.Errorf("%s: %s is allowed again", when, rule)
		}
	}
	head := w.storage.Head(ns)
	for range 3 {
		w.clock.Advance(time.Hour)
		for _, c := range w.cs {
			c.run(t)
		}
	}
	if n := w.storage.Head(ns) - head; n != 0 {
		t.Errorf("%s: %d commits while nobody does anything", when, n)
	}
	w.what = map[string]string{} // what lies in kept/ goes after 30 days
}

// Three computers and 300 rounds of what people do: nothing is lost that is not kept, no file goes back and forth, and a
// rule, a hook or a server that was taken back stays away. Computers restart, lose their power, their state or all that is
// in Claude's folder, are set up again, find a hub that takes nothing, work at the same moment, and one is away for a month.
func TestThreeComputersInAnyOrder(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	if v := os.Getenv("LF_SEED"); v != "" {
		_, _ = fmt.Sscan(v, &seed)
	}
	t.Logf("LF_SEED=%d", seed)
	w := &crowd{fleet: newFleet(), t: t, r: rand.New(rand.NewPCG(seed, 1)), what: map[string]string{}, gone: map[string]bool{}}
	w.cs = []*computer{w.laptop(t, bookID, "MacBook", map[string]string{"CLAUDE.md": "be brief\n", "settings.json": `{"model":"opus","cleanupPeriodDays":99}`}),
		w.laptop(t, deskID, "Desktop", nil), w.laptop(t, laptop3ID, "Air", nil)}
	for i, c := range w.cs {
		c.session(t, numbered(i), 2, prompt(t, "u1", c.space, 1, "hello"))
	}
	w.check("at the start")
	away, ids := -1, 0
	for round := 1; round <= 300 && !t.Failed(); round++ {
		w.clock.Advance([]time.Duration{debounce, time.Minute, 10 * time.Minute}[w.r.IntN(3)])
		i := w.r.IntN(3)
		c := w.cs[i]
		did := w.edit(c)
		if i != away {
			switch k := w.r.IntN(40); {
			case k == 0:
				did += ", and lost its state"
				w.starts(c)
				if err := os.RemoveAll(filepath.Join(c.state, "agentstate")); err != nil {
					t.Fatal(err)
				}
				c.restart(t)
				c.run(t) // what the others take back before it meets them would come back with it
			case k == 1:
				ids++
				id := fmt.Sprintf("%s_%d", c.id, ids)
				did += ", and was set up again as " + id
				w.starts(c)
				now := w.clock.Now().UnixMilli()
				w.row(c.id).RevokedAt = &now
				w.row(id).Capabilities = []contract.Capability{contract.CapabilitySetupSync}
				c.id = id
				c.reinstall(t, id)
				c.run(t)
			case k < 5:
				c.restart(t)
			case k < 12:
				did += ", and was killed"
				w.passKilled(c)
			case k < 14:
				did += ", and its folder was emptied"
				w.starts(c)
				for j, other := range w.cs {
					if j != away {
						other.run(t) // who writes a file of the folder anew writes over his own: the others keep it
					}
				}
				w.clock.Advance(debounce)
				c.run(t) // and c keeps what one of them wrote over: what lies only in the folder goes with it
				emptied(t, c.cfg)
				if w.r.IntN(2) == 0 {
					did += ", and Claude made its settings again"
					c.write(t, "settings.json", "{}\n")
					c.session(t, numbered(100+round), 0, prompt(t, "u1", c.space, 1, "hello again"))
				}
			case k < 17:
				did += ", and the hub took nothing"
				code := []contract.ErrorCode{contract.CodeUnavailable, contract.CodeInsufficientStorage, contract.CodePlatformQuotaExceeded}[w.r.IntN(3)]
				c.hub.onCommit = func(contract.CommitRequest) error { return contract.NewError(code, "not now") }
				w.tries(1+w.r.IntN(3), time.Minute, c)
				c.hub.onCommit = nil
				w.clock.Advance(time.Hour)
			case k < 20:
				did += ", and its state was not saved"
				w.unsaved(c)
			case k < 25:
				if j := (i + 1 + w.r.IntN(2)) % 3; j != away {
					did += w.raced(c, w.cs[j])
				}
			}
		}
		t.Logf("%d: %s", round, did)
		for _, j := range w.r.Perm(3)[:1+w.r.IntN(3)] {
			if j != away {
				w.cs[j].run(t)
			}
		}
		if round%25 == 0 {
			w.check(fmt.Sprintf("after round %d", round))
			if away = -1; round%100 == 0 {
				away = w.r.IntN(3)
				t.Logf("%s is away for a month", w.cs[away].name)
				w.clock.Advance(31 * 24 * time.Hour)
			}
		}
	}
}
