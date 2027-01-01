//go:build !windows

package starts

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
)

// Every word of a start that decides with which files a command runs, or what a person reads of it, is in the signed text (jobs.md
// §15.1). Whoever changes one there has no signed text any more, and what stands beside the text is not read.
func TestEveryWordOfAStartIsTheOneThatWasSigned(t *testing.T) {
	const older, stay, env, git, agent = `,"olderFiles":true`, `"stays":[{"why":"private","count":1,"files":["search-model/key.pem"]}]`, `,"withoutEnv":true`,
		`"git":{"name":"Ana","email":"ana@example.com"}`, `"agent":"Codex"`
	full := func(w *world) contract.StartText {
		s := w.startText()
		s.OlderFiles, s.WithoutEnv, s.Live, s.Results = true, true, true, []string{"search-model/outputs"}
		s.Stays = []contract.HomeFiles{{Why: contract.HomePrivate, Count: 1, Files: []string{"search-model/key.pem"}}}
		s.Git, s.Agent = &contract.GitAuthor{Name: "Ana", Email: "ana@example.com"}, "Codex"
		return s
	}
	for name, c := range map[string]struct {
		bare     bool
		old, new string
	}{
		"older files added":          {true, `"seq":5`, `"seq":5` + older},
		"older files taken away":     {false, older, ""},
		"older files turned off":     {false, older, `,"olderFiles":false`},
		"older files said twice":     {false, `"seq":5`, `"seq":5,"olderFiles":false`},
		"what stays added":           {true, `"seq":5`, `"seq":5,` + stay},
		"what stays taken away":      {false, "," + stay, ""},
		"what stays emptied":         {false, stay, `"stays":[]`},
		"another file stays":         {false, "key.pem", "train.py"},
		"for another reason":         {false, `"why":"private"`, `"why":"link"`},
		"more files stay":            {false, `"count":1`, `"count":9`},
		"without values added":       {true, `"seq":5`, `"seq":5` + env},
		"without values taken away":  {false, env, ""},
		"another author":             {false, `"Ana"`, `"Eve"`},
		"no author":                  {false, "," + git, ""},
		"another agent":              {false, agent, `"agent":"Claude"`},
		"an earlier number of files": {false, `"seq":5`, `"seq":4`},
		"no number of files":         {false, `"seq":5,`, ""},
		"another folder":             {false, `"cwd":"search-model"`, `"cwd":"demo"`},
		"another space":              {false, space, strings.Replace(space, "spc_01m4", "spc_01m5", 1)},
		"for another machine":        {false, here, desktop},
		"a word of a later Lunafold": {false, `"seq":5`, `"seq":5,"nice":true`},
		"with a space at the end":    {false, `}`, `} `},
	} {
		t.Run(name, func(t *testing.T) {
			in(t, nil, func(t *testing.T, w *world) {
				s := w.startText()
				if !c.bare {
					s = full(w)
				}
				m := w.signText(s, laptop)
				if !strings.Contains(m.Signed.Text, c.old) {
					t.Fatalf("%q is not in %s", c.old, m.Signed.Text)
				}
				m.Signed.Text = strings.Replace(m.Signed.Text, c.old, c.new, 1)
				w.refusesWith(m, signed.Unsigned)
			})
		})
	}
	beside := func(m *contract.JobStartMsg) {
		m.OlderFiles, m.WithoutEnv, m.Live, m.Seq, m.Results = !m.OlderFiles, true, true, 99, []string{"search-model/data"}
		m.Stays = []contract.HomeFiles{{Why: contract.HomeLink, Count: 7, Files: []string{"search-model/lie"}}}
		m.Git = &contract.GitAuthor{Name: "Eve", Email: "eve@example.com"}
	}
	for _, bare := range []bool{true, false} {
		t.Run(map[bool]string{true: "others beside a bare text", false: "others beside a full text"}[bare], func(t *testing.T) {
			in(t, func(w *world) { w.applied, w.o.Server = 0, true }, func(t *testing.T, w *world) {
				s := w.startText()
				if !bare {
					s = full(w)
				}
				m := w.signText(s, laptop)
				beside(m)
				if r, err := w.deliver(m); err != nil || r.State != contract.JobStartWaits {
					t.Fatalf("the answer is %+v, %v", r, err)
				}
				n := w.note(m.JobID)
				if n.TakesOlder == bare || n.WithoutEnv == bare || n.Keeps != bare || n.Seq != 5 || !slices.Equal(n.Results, s.Results) || len(n.Stays) != len(s.Stays) ||
					!bare && n.Stays[0].Files[0] != "search-model/key.pem" || (n.Git == nil) != bare || !bare && n.Git.Name != "Ana" {
					t.Fatalf("it is noted as %+v", n)
				}
			})
		})
	}
}

// One start with all of it: another command keeps its files and names results, newer files wait for it, and this start sees every
// edit, takes the older files, names results and has files that stay with the caller.
func TestAStartWithAllOfIt(t *testing.T) {
	sent := map[string]int{}
	inPlay(t, func(p *played) {
		p.send = func(paths []string, _ contract.ResultsEnd) (contract.SentResults, error) {
			sent[strings.Join(paths, " ")]++
			return contract.SentResults{Named: []string{"search-model/outputs/"}, Files: 2, Bytes: 40, Seq: 12}, nil
		}
		p.never = []contract.NotHere{{Path: "search-model/aux.c", Rule: "windows_reserved"}}
	}, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		a := p.startsAs(func(m *contract.JobStartMsg) {
			m.Command, m.Results = "python train.py", []string{"search-model/outputs"}
		})
		p.lists(contract.JobRunning, a)
		after(5 * time.Second)
		p.began(a)
		p.elsewhere(map[string]string{conf: "2"})
		p.aRound()

		all := func(m *contract.JobStartMsg) {
			m.Command, m.Live, m.Results = "npm run dev", true, []string{"search-model/logs"}
			m.Stays = []contract.HomeFiles{{Why: contract.HomePrivate, Count: 1, Files: []string{"search-model/server.pem"}}}
		}
		// Without the word for older files it does not start, says so and brings nothing home.
		b := p.startsAs(all)
		after(10 * time.Second)
		if n, said := p.note(b), p.says(b); n.State != ended || said != "python train.py runs on gpu-box and keeps the files that it started with, so your newest edits wait there: config.yaml." {
			t.Fatalf("it is %s %s: %q", n.State, n.Why, said)
		}
		if r := p.told(b); !r.OlderFiles || r.NotStarted != files {
			t.Fatalf("the list says %+v", r)
		}
		p.ran(1)

		*p.first = ""
		c := p.startsAs(func(m *contract.JobStartMsg) { all(m); m.OlderFiles = true })
		p.lists(contract.JobRunning, a, c)
		after(5 * time.Second)
		p.began(c)
		const want = "[Lunafold: this runs without the changes that wait here until python train.py ends.]\n" +
			"[Lunafold: aux.c is not on gpu-box, since Windows cannot hold this name. Rename it on a machine that has it.]\n" +
			"[Lunafold: server.pem stays on MacBook Air, since its name says that it can hold a key or a password.]"
		if *p.first != want {
			t.Fatalf("it begins with\n%s\nwant\n%s", *p.first, want)
		}

		// The first one ends: its results go once, and the edit comes, since the second one keeps nothing.
		p.oneRuns(c, a)
		after(looks + 15*time.Second)
		if p.heldAre(); p.has(conf) != "2" {
			t.Fatalf("it has %q", p.has(conf))
		}
		p.lists(contract.JobEnded, a, c)
		after(5 * time.Minute)
		if p.shows(a, 2); sent["search-model/outputs"] != 1 || sent["search-model/logs"] != 1 || len(sent) != 2 {
			t.Fatalf("what went home: %v", sent)
		}
		p.again()
		after(time.Hour)
		if len(sent) != 2 || p.has(conf) != "2" {
			t.Fatalf("after a restart: %v, %q", sent, p.has(conf))
		}
	})
}

// The first command, which names a result, ended a moment before the second one came, and nobody looked at the jobs since. The second one
// is not refused, has the newest edit, and its first line says which result of the first one is not here yet.
func TestTheSecondCommandAfterOneWithResults(t *testing.T) {
	inPlay(t, nil, func(t *testing.T, p *played) {
		p.elsewhere(map[string]string{conf: "1"})
		a := p.startsAs(func(m *contract.JobStartMsg) {
			m.Command, m.Results = "python train.py", []string{"search-model/outputs"}
		})
		p.lists(contract.JobRunning, a)
		after(5 * time.Second)
		p.elsewhere(map[string]string{conf: "2"})
		p.aRound()
		p.lists(contract.JobEnded, a)
		set(p.world, &p.coming, contract.MissingResults{Count: 1, Path: "search-model/outputs/model.pt", Rule: contract.ResultBusy})
		b := p.startsAs(func(m *contract.JobStartMsg) {
			m.Command, m.Results = "python eval.py", []string{"search-model/scores"}
		})
		p.oneRuns(b, a)
		after(looks + 15*time.Second)
		p.began(b)
		if p.has(conf) != "2" || *p.first != "[Lunafold: the newest outputs/model.pt of another command is not on gpu-box yet.]" {
			t.Fatalf("it has %q and begins with %q", p.has(conf), *p.first)
		}
	})
}
