package restore

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestTheLinesOfADatabase(t *testing.T) {
	up := Compose{Home: "/Users/a", Files: []string{"/Users/a/dev/shop/compose.yaml"}, Services: []string{"db"}}
	for _, c := range []struct {
		t    Trouble
		want string
	}{
		{Trouble{Kind: DockerWaits, Name: "Postgres", Fix: "open -a Docker"}, "shop: its Postgres starts by itself once Docker runs here. See it: lunafold back|To fix it: open -a Docker"},
		{Trouble{Kind: DockerWaits, Name: "Postgres and Redis"}, "shop: its Postgres and Redis start by themselves once Docker runs here. See it: lunafold back"},
		{Trouble{Kind: DockerRight, Name: "Redis"}, "shop: its Redis starts by itself once you may use Docker here. See it: lunafold back"},
		{Trouble{Kind: ComposeWaits, Name: "Redis"}, "shop: its Redis starts by itself once Docker Compose is here. See it: lunafold back"},
		{Trouble{Kind: EnvWaits, Name: "Postgres"}, "shop: its Postgres starts by itself once its .env is here. See it: lunafold back"},
		{Trouble{Kind: AsksMore, Name: "Postgres", File: "compose.yaml", What: Mounts, Fix: up.Command(Up)},
			"shop: its Postgres waits for you, since compose.yaml also mounts something from this computer.|Look at it first, then: cd ~/dev/shop && docker compose up -d db"},
		{Trouble{Kind: IsHere, Name: "Postgres", Fix: up.Command(Up)},
			"shop: its Postgres waits for you, since one is here already and does not run.|To fix it: cd ~/dev/shop && docker compose up -d db"},
		{Trouble{Kind: NameTaken, Name: "Postgres"}, "shop: its Postgres waits for you, since another project uses its name here."},
		{Trouble{Kind: NameTaken, Name: "Postgres and Redis"}, "shop: its Postgres and Redis wait for you, since another project uses its name here."},
		{Trouble{Kind: NotRead, Name: "Postgres", File: "compose.yaml", Fix: up.Command(Check)},
			"shop: its Postgres waits for you, since Docker cannot read compose.yaml.|To see it: cd ~/dev/shop && docker compose config -q"},
		{Trouble{Kind: NoPassword, Name: "Postgres"}, "shop: its Postgres waits for you, since its password is not here."},
		{Trouble{Kind: Yours, Name: "Supabase", Closed: true, Fix: Supabase("/Users/a", "/Users/a/dev/shop", false, "supabase/tap/supabase")},
			"shop: its Supabase waits for you. Start Docker first.|To fix it: brew install supabase/tap/supabase && cd ~/dev/shop && supabase start"},
		{Trouble{Kind: Yours, Name: "Supabase", Fix: Supabase("/Users/a", "/Users/a/dev/shop", false, "")}, "shop: its Supabase waits for you.|To fix it: cd ~/dev/shop && supabase start"},
		{Trouble{Kind: Yours, Name: "MySQL", Fix: up.Command(Up)}, "shop: its MySQL waits for you.|To fix it: cd ~/dev/shop && docker compose up -d db"},
		{Trouble{Kind: PortHis, Name: "Postgres", Port: 5432}, "shop: its Postgres wants port 5432, which your own Postgres has here."},
		{Trouble{Kind: PortTaken, Name: "Postgres", Port: 5432}, "shop: its Postgres wants port 5432, which another program has here."},
		{Trouble{Kind: NotFetched, Name: "Postgres", Said: `it said "no such host"`, Again: true},
			`shop: its Postgres did not come (Docker said "no such host"). It is tried again by itself.`},
		{Trouble{Kind: NotFetched, Name: "Postgres", Said: `it said "no matching manifest"`, Fix: up.Command(Up)},
			`shop: its Postgres did not come (Docker said "no matching manifest").|To see it: cd ~/dev/shop && docker compose up -d db`},
		{Trouble{Kind: NotStarted, Name: "Postgres", Fix: up.Command(Logs)}, "shop: its Postgres did not start.|To see it: cd ~/dev/shop && docker compose logs db"},
		{Trouble{Kind: NoAnswer, Name: "Postgres", Fix: up.Command(Logs)}, "shop: its Postgres does not answer.|To see it: cd ~/dev/shop && docker compose logs db"},
		{Trouble{Kind: StartRefused, Name: "Postgres", Said: `it said "no"`, Fix: up.Command(Up)},
			`shop: its Postgres did not start (Docker said "no").|To see it: cd ~/dev/shop && docker compose up -d db`},
		{Trouble{Kind: NothingThere, Name: "Postgres", Port: 5432, Fix: up.Command(Up)},
			"shop: it needs Postgres on port 5432, and nothing answers there.|To fix it: cd ~/dev/shop && docker compose up -d db"},
	} {
		c.t.Project = "shop"
		notes := Notes([]Trouble{c.t}, Homebrew{})
		for _, width := range []int{40, 100} {
			if got := said(t, notes, width); got != c.want {
				t.Errorf("kind %d at width %d\n got %s\nwant %s", c.t.Kind, width, got, c.want)
			}
		}
	}
	for _, c := range []struct {
		all  []Unstarted
		want string
	}{
		{[]Unstarted{{"postgresql@17", `it said "Bootstrap failed: 5"`}}, `postgresql@17 did not start (Homebrew said "Bootstrap failed: 5").|To fix it: brew services start postgresql@17`},
		{[]Unstarted{{Name: "redis"}}, `redis did not start.|To fix it: brew services start redis`},
		{[]Unstarted{{Name: "postgresql@17"}, {Name: "redis"}}, `2 of Homebrew's databases did not start.|To fix it: brew services start postgresql@17 && brew services start redis`},
	} {
		for _, width := range []int{40, 100} {
			if got := said(t, Notes(nil, Homebrew{Unstarted: c.all}), width); got != c.want {
				t.Errorf("at width %d\n got %s\nwant %s", width, got, c.want)
			}
		}
	}
}

// said are the lines of notes at that width: a sentence is put together again, and a command stands on a line of its own.
func said(t *testing.T, notes []Note, width int) string {
	t.Helper()
	var out []string
	for _, n := range notes {
		lines := n.Lines(width)
		if n.Fix != "" {
			last := len(lines) - 1
			out, lines = append(out, strings.Join(lines[:last], " "), lines[last]), lines[:last]
		} else {
			out = append(out, strings.Join(lines, " "))
		}
		check(t, lines, width)
	}
	return strings.Join(out, "|")
}

func TestWhatAComposeFileAsksFor(t *testing.T) {
	for what, want := range map[What]string{
		Mounts: "also mounts something from this computer", Builds: "builds its own image", OddImage: "uses an image that Lunafold does not know",
		MoreRights: "gives it more rights", OwnCommand: "runs it with its own command", AnotherFile: "takes in another file",
		FromServer: "was changed on a server", OddSetting: "has a setting that Lunafold does not know",
	} {
		got := said(t, Notes([]Trouble{{Project: "shop", Kind: AsksMore, Name: "Postgres and Redis", File: "docker-compose.yml", What: what}}, Homebrew{}), 40)
		if want = "shop: its Postgres and Redis wait for you, since docker-compose.yml " + want + "."; got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

// More than two projects with one line are counted. Their command stands there when it is the same for all of them.
func TestManyProjectsWithADatabase(t *testing.T) {
	const starts, waits = " have a database that starts by itself once ", " have a database that waits for you"
	for kind, want := range map[Kind]string{
		DockerWaits: starts + "Docker runs here. See it: lunafold back", DockerRight: starts + "you may use Docker here. See it: lunafold back",
		ComposeWaits: starts + "Docker Compose is here. See it: lunafold back", EnvWaits: starts + "their .env is here. See it: lunafold back",
		AsksMore: waits + ", since their Compose files ask for more than a database.", IsHere: waits + ", since one is here already and does not run.",
		NotRead: waits + ", since Docker cannot read their Compose files.", NoPassword: waits + ", since its password is not here.", Yours: waits + ".",
		PortHis: " have a database that wants the port of your own.", PortTaken: " have a database that wants the port of another program.",
		NotFetched: " have a database that did not come.", NotStarted: " have a database that did not start.",
		NoAnswer: " have a database that does not answer.", StartRefused: " have a database that did not start.",
		NothingThere: " need a database, and nothing answers where they look for it.", NameTaken: waits + ", since another project uses its name here.",
	} {
		all := []Trouble{{Project: "a", Kind: kind, Fix: "one"}, {Project: "b", Kind: kind, Fix: "one"}, {Project: "c", Kind: kind, Fix: "one"}}
		how := "To fix it: "
		if h := all[0].how(); h != "" {
			how = h
		}
		if got := said(t, Notes(all, Homebrew{}), 40); got != "3 projects"+want+"|"+how+"one" {
			t.Errorf("kind %d: %s", kind, got)
		}
		all[1].Fix = "another"
		if got := said(t, Notes(all, Homebrew{}), 100); got != "3 projects"+want+"|To see it: lunafold back --look" {
			t.Errorf("kind %d with other commands: %s", kind, got)
		}
	}
}

// A project has one line on its databases, that of the first step which stops one, beside the line of its packages.
func TestAProjectHasOneLineOnItsDatabases(t *testing.T) {
	for k := DockerWaits; k < kinds; k++ {
		if !slices.Contains(steps, k) {
			t.Errorf("kind %d is no step", k)
		}
	}
	all := []Trouble{{Project: "shop", Kind: NoProof}, {Project: "shop", Kind: NoAnswer, Name: "Redis"}, {Project: "shop", Kind: PortTaken, Name: "Postgres", Port: 5433},
		{Project: "blog", Kind: NotStarted, Name: "MySQL"}, {Project: "lab", Kind: NotStarted, Name: "Redis"}, {Project: "lab", Kind: NotStarted, Name: "Postgres"}}
	want := "shop: its packages wait for your look. None of your computers is known to have installed exactly these.|To see it: lunafold back --look|" +
		"shop: its Postgres wants port 5433, which another program has here.|blog: its MySQL did not start.|lab: its Redis did not start."
	if got := said(t, Notes(all, Homebrew{}), 100); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// Docker Desktop can be one of the tools that Homebrew brings: then its own line has the command, and this one has none.
func TestDockerIsSaidOnce(t *testing.T) {
	for _, c := range []struct {
		app, brew bool
		want      string
	}{{true, true, "open -a Docker"}, {true, false, "open -a Docker"}, {false, true, "brew install --cask docker-desktop && open -a Docker"}, {}} {
		if got := Docker(c.app, c.brew); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	all := []Trouble{{Project: "shop", Kind: DockerWaits, Name: "Postgres", Fix: Docker(false, true)}}
	for _, brew := range []Homebrew{{Password: []string{"docker-desktop"}}, {Failed: []string{"docker-desktop"}}, {Room: []string{"docker-desktop"}}} {
		notes := Notes(all, brew)
		if len(notes) != 2 || notes[0].Fix != "" {
			t.Errorf("%+v", notes)
		}
	}
	if all[0].Fix == "" {
		t.Error("the caller's own trouble changed")
	}
	if notes := Notes(all, Homebrew{Password: []string{"zoom"}}); notes[0].Fix != Docker(false, true) {
		t.Errorf("%+v", notes)
	}
}

// A tool from a tap can be the first half of a project's command: then it has no line of its own beside that one.
func TestAToolFromATapIsSaidOnce(t *testing.T) {
	const id, own = "supabase/tap/supabase", "supabase comes from its maker, not from Homebrew.|To have it here too: brew install supabase/tap/supabase"
	of := func(project, install string) Trouble {
		return Trouble{Project: project, Kind: Yours, Name: "Supabase", Closed: true, Fix: Supabase("/Users/a", "/Users/a/dev/"+project, false, install)}
	}
	line := func(project string) string {
		return project + ": its Supabase waits for you. Start Docker first.|To fix it: brew install supabase/tap/supabase && cd ~/dev/" + project + " && supabase start"
	}
	for _, c := range []struct {
		name    string
		all     []Trouble
		foreign []string
		want    string
	}{
		{"one project", []Trouble{of("shop", id)}, []string{id}, line("shop")},
		{"two projects", []Trouble{of("shop", id), of("base", id)}, []string{id}, line("shop") + "|" + line("base")},
		{"beside another tool", []Trouble{of("shop", id)}, []string{"hashicorp/tap/terraform", id},
			line("shop") + "|terraform comes from its maker, not from Homebrew.|To have it here too: brew install hashicorp/tap/terraform"},
		{"no project wants it", nil, []string{id}, own},
		{"the program is here", []Trouble{of("shop", "")}, []string{id}, "shop: its Supabase waits for you. Start Docker first.|To fix it: cd ~/dev/shop && supabase start|" + own},
		{"another tap's", []Trouble{of("shop", id)}, []string{"supabase/tap/supabase-beta"},
			line("shop") + "|supabase-beta comes from its maker, not from Homebrew.|To have it here too: brew install supabase/tap/supabase-beta"},
		{"nobody sees the command", []Trouble{of("a", id), of("b", id), of("c", id)}, []string{id}, "3 projects have a database that waits for you.|To see it: lunafold back --look|" + own},
	} {
		given := slices.Clone(c.foreign)
		if got := said(t, Notes(c.all, Homebrew{Foreign: given}), 200); got != c.want {
			t.Errorf("%s\n got %s\nwant %s", c.name, got, c.want)
		}
		if !slices.Equal(given, c.foreign) {
			t.Errorf("%s: the caller's own list changed: %q", c.name, given)
		}
	}
}

func TestTheQuietLines(t *testing.T) {
	blog := Compose{Home: "/Users/a", Files: []string{"/Users/a/dev/blog/compose.yaml"}, Services: []string{"db"}}
	shop := Compose{Home: "/Users/a", Files: []string{"/Users/a/dev/shop/compose.yaml"}, Services: []string{"db"}}
	change := shop.Command(Stop) + " && " + blog.Command(Up)
	want := "blog and shop use the same port. One of them can run at a time.|" +
		"To change over: cd ~/dev/shop && docker compose stop db && cd ~/dev/blog && docker compose up -d db|" +
		"The database of shop started empty. Run its migrations, or bring the data from your other computer.|" +
		"postgresql@18 started empty. Bring its data from your other computer if you need it."
	for _, width := range []int{40, 100} {
		if got := said(t, Told([]SamePort{{"shop", "blog", change}}, []string{"shop"}, []string{"postgresql@18"}), width); got != want {
			t.Errorf("at width %d\n got %s\nwant %s", width, got, want)
		}
	}
	const end = " started empty. Run their migrations, or bring the data from your other computer."
	for want, empty := range map[string][]string{"": nil, "The databases of shop and blog" + end: {"shop", "blog"}, "The databases of 3 projects" + end: {"a", "b", "c"}} {
		if got := said(t, Told(nil, empty, nil), 40); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

// The quiet lines come last, once in a pipe, and what they say is no reason to wait.
func TestQuietLinesOnAScreenAndInAPipe(t *testing.T) {
	quiet := Told(nil, []string{"shop"}, nil)
	before := Look(with(allHere), View{})
	next := Look(with(func(f *Facts) { allHere(f); f.Told = quiet }), before)
	if next.State != Everything || !strings.HasPrefix(text(next, 100), "\nEverything is back on ") || !strings.HasSuffix(text(next, 100), "\n"+quiet[0].Text+"\n") {
		t.Errorf("%d:%s", next.State, text(next, 100))
	}
	if got := next.Change(before); got != quiet[0].Text {
		t.Errorf("%q", got)
	}
	if got := Look(next.Facts, next).Change(next); got != "" {
		t.Errorf("twice: %q", got)
	}
	f := with(func(f *Facts) {
		allHere(f)
		f.Notes, f.Told = Notes(nil, Homebrew{Password: []string{"zoom"}, Missing: 2, Room: []string{"llvm"}}), quiet
	})
	if got := text(Look(f, View{}), 100); strings.Contains(got, "empty") || !strings.HasSuffix(got, "\nAnd 1 more. See them: lunafold back\n") {
		t.Errorf("a screen that is written again has to fit:%s", got)
	}
	v := Look(f, View{})
	v.Still = true
	if got := text(v, 100); !strings.HasSuffix(got, "--cask zoom\n"+quiet[0].Text+"\n") {
		t.Errorf("once:%s", got)
	}
}

func TestTheCommandRunsFromAnyFolder(t *testing.T) {
	for _, c := range []struct {
		files []string
		want  string
	}{
		{[]string{"/Users/a/dev/shop/docker-compose.yml"}, "cd ~/dev/shop && docker compose up -d db"},
		{[]string{"/Users/a/dev/shop/docker/dev.yml"}, "cd ~/dev/shop/docker && docker compose -f dev.yml up -d db"},
		{[]string{"/Users/a/dev/shop/compose.yaml", "/Users/a/dev/shop/dev/x.yaml"}, "cd ~/dev/shop && docker compose -f compose.yaml -f dev/x.yaml up -d db"},
		{[]string{"/Users/a/my shop/it's/compose.yaml"}, `cd ~/'my shop/it'\''s' && docker compose up -d db`},
		{[]string{"/work/$(id)/compose.yaml"}, "cd '/work/$(id)' && docker compose up -d db"},
		{[]string{"/Users/a/s/-x.yaml"}, "cd ~/s && docker compose -f ./-x.yaml up -d db"},
		{[]string{"/Users/a/s/=x.yaml"}, "cd ~/s && docker compose -f '=x.yaml' up -d db"},
		{[]string{"/Users/a/compose.yml"}, "cd ~ && docker compose up -d db"},
		{[]string{"/Users/a/s\u202e/compose.yaml"}, ""},
	} {
		of := Compose{Home: "/Users/a", Files: c.files, Services: []string{"db"}}
		if got := of.Command(Up); got != c.want {
			t.Errorf("%q\n got %s\nwant %s", c.files, got, c.want)
		}
		if got, want := of.Command(Check), strings.Replace(c.want, "up -d db", "config -q", 1); got != want { // it starts nothing, so it names no database
			t.Errorf("%q\n got %s\nwant %s", c.files, got, want)
		}
	}
	if got := Supabase("/Users/a", "/Users/a/dev/x", true, "supabase/tap/supabase"); got != "cd ~/dev/x && npx supabase start" {
		t.Error(got)
	}
}

// Every form of a command is one that a shell can read, and the folder's name stays a name.
func TestAShellReadsTheCommands(t *testing.T) {
	const own = `my 'shop' $(touch ran) "x" ` + "`id`" + ` ;&!*~`
	home := t.TempDir()
	dir := filepath.Join(home, "dev", own)
	one := Compose{Home: home, Files: []string{filepath.Join(dir, "compose.yaml")}, Services: []string{"db", "cache"}}
	two := Compose{Home: home, Files: []string{filepath.Join(dir, "it's.yml"), filepath.Join(dir, "-x", "=dev $1.yml")}, Services: []string{"db"}}
	away := Compose{Home: home, Files: []string{"/work/" + own + "/compose.yaml"}, Services: []string{"db"}}
	in := "cd <" + dir + ">\n"
	commands := map[string]string{
		one.Command(Up):   in + "docker <compose> <up> <-d> <db> <cache>\n",
		one.Command(Logs): in + "docker <compose> <logs> <db> <cache>\n",
		one.Command(Stop) + " && " + away.Command(Up): in + "docker <compose> <stop> <db> <cache>\ncd </work/" + own + ">\ndocker <compose> <up> <-d> <db>\n",
		two.Command(Up):    in + "docker <compose> <-f> <it's.yml> <-f> <./-x/=dev $1.yml> <up> <-d> <db>\n",
		one.Command(Check): in + "docker <compose> <config> <-q>\n",
		two.Command(Check): in + "docker <compose> <-f> <it's.yml> <-f> <./-x/=dev $1.yml> <config> <-q>\n",
		Supabase(home, dir, false, "supabase/tap/supabase"): "brew <install> <supabase/tap/supabase>\n" + in + "supabase <start>\n",
		Supabase(home, dir, false, ""):                      in + "supabase <start>\n",
		Supabase(home, dir, true, "supabase/tap/supabase"):  in + "npx <supabase> <start>\n",
		Docker(true, false):                                 "open <-a> <Docker>\n",
		Docker(false, true):                                 "brew <install> <--cask> <docker-desktop>\nopen <-a> <Docker>\n",
	}
	commands[Notes(nil, Homebrew{Unstarted: []Unstarted{{Name: "postgresql@17"}, {Name: "redis"}}})[0].Fix] = "brew <services> <start> <postgresql@17>\nbrew <services> <start> <redis>\n"
	const only = `say() { printf '%s' "$1"; shift; printf ' <%s>' "$@"; echo; }
cd() { say cd "$@"; }; docker() { say docker "$@"; }; brew() { say brew "$@"; }; supabase() { say supabase "$@"; }; npx() { say npx "$@"; }; open() { say open "$@"; }
`
	shells := 0
	for _, shell := range []string{"/bin/sh", "/bin/bash", "/bin/zsh"} {
		if _, err := os.Stat(shell); err != nil {
			continue
		}
		shells++
		for command, want := range commands {
			if out, err := exec.Command(shell, "-n", "-c", command).CombinedOutput(); err != nil || len(out) > 0 {
				t.Errorf("%s -n: %v %s\n%s", shell, err, out, command)
			}
			cmd := exec.Command(shell, "-c", only+command)
			cmd.Dir, cmd.Env = home, []string{"HOME=" + home}
			if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
				t.Errorf("%s: %v\n%s\n got %s\nwant %s", shell, err, command, out, want)
			}
		}
	}
	if shells == 0 && runtime.GOOS != "windows" {
		t.Error("no shell")
	}
	if left, _ := os.ReadDir(home); len(left) > 0 {
		t.Errorf("a name ran: %v", left)
	}
}
