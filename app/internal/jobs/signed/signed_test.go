package signed_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	. "github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/signedtest"
)

const (
	air   = "dev_01kdq0000000000000000000ab"
	pc    = "dev_01kdq0000000000000000000ac"
	box   = "dev_01kdq0000000000000000000bb"
	other = "dev_01kdq0000000000000000000bc"
	job   = "job_01kdq0000000000000000000ff"
	space = "spc_01kdq0000000000000000000cc"
)

func workspace() *signedtest.World {
	return signedtest.New(signedtest.Computer(air, "MacBook Air"), signedtest.Computer(pc, "My PC"), signedtest.Server(box, "gpu-box"), signedtest.Server(other, "trainer"))
}

func start() contract.StartText {
	return contract.StartText{Job: job, To: box, SpaceID: space, Cwd: "work/search-model", Command: "python train.py", Seq: 4812,
		At: 1798600000000, Until: 1798600000000 + contract.OrderValidMs}
}

func must[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// What a hub in the wrong hands can put in the place of a start, and the word for it (jobs.md §15.9, 1, 2 and 6).
func TestAStartThatDoesNotCheckOut(t *testing.T) {
	sign := func(w *signedtest.World, by string, purpose contract.SignedPurpose, text any) *contract.Signed {
		s := must(t, w.Book(by), nil)
		out, err := Sign(s, purpose, text)
		return new(must(t, out, err))
	}
	changed := func(old, new string) func(*signedtest.World, *signedtest.Book) *contract.Signed {
		return func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := sign(w, air, contract.PurposeStart, start())
			if !strings.Contains(s.Text, old) {
				t.Fatalf("%q is not in %s", old, s.Text)
			}
			s.Text = strings.Replace(s.Text, old, new, 1)
			return s
		}
	}
	text := func(change func(*contract.StartText)) func(*signedtest.World, *signedtest.Book) *contract.Signed {
		return func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := start()
			change(&s)
			return sign(w, air, contract.PurposeStart, s)
		}
	}
	for name, c := range map[string]struct {
		make func(*signedtest.World, *signedtest.Book) *contract.Signed
		want error
	}{
		"a true one":              {text(func(*contract.StartText) {}), nil},
		"nothing signed":          {func(*signedtest.World, *signedtest.Book) *contract.Signed { return nil }, Unsigned},
		"another command":         {changed("train.py", "other.py"), Unsigned},
		"another folder":          {changed("work/search-model", "work/search-modem"), Unsigned},
		"another machine":         {changed(box, other), Unsigned},
		"other files":             {changed("4812", "4811"), Unsigned},
		"a later end":             {changed(`"until":17986003`, `"until":17986004`), Unsigned},
		"a field more":            {changed(`{"job"`, `{"sudo":true,"job"`), Unsigned},
		"live, and it was not":    {changed(`{"job"`, `{"live":true,"job"`), Unsigned},
		"results, and none were":  {changed(`{"job"`, `{"results":["work/search-model/data"],"job"`), Unsigned},
		"both, truly":             {text(func(s *contract.StartText) { s.Live, s.Results = true, []string{"work/search-model/outputs"} }), nil},
		"more results than fit":   {text(func(s *contract.StartText) { s.Results = make([]string, contract.RunResultsMax+1) }), Unsigned},
		"to another machine":      {text(func(s *contract.StartText) { s.To = other }), Unsigned},
		"of another id":           {text(func(s *contract.StartText) { s.Job = "job_01kdq0000000000000000000fg" }), Unsigned},
		"good for an hour":        {text(func(s *contract.StartText) { s.Until = s.At + 3600000 }), Unsigned},
		"an end before its time":  {text(func(s *contract.StartText) { s.Until = s.At - 1 }), Unsigned},
		"an agent of a long name": {text(func(s *contract.StartText) { s.Agent = strings.Repeat("ä", 65) }), Unsigned},
		"a stop as a start": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			return sign(w, air, contract.PurposeStop, start())
		}, Unsigned},
		"signed by a server": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			return sign(w, other, contract.PurposeStart, start())
		}, MayNot},
		"signed by itself": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			return sign(w, box, contract.PurposeStart, start())
		}, MayNot},
		"in the name of a computer": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := sign(w, other, contract.PurposeStart, start())
			s.By = air
			return s
		}, Unsigned},
		"with a word for another key": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := sign(w, air, contract.PurposeStart, start())
			s.With = contract.WithYes
			return s
		}, Unsigned},
		"another format": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := sign(w, air, contract.PurposeStart, start())
			s.Format = 2
			return s
		}, Update},
		"another key number": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := sign(w, air, contract.PurposeStart, start())
			s.Key = 1
			return s
		}, Update},
		"a signed field that nobody knows": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			return sign(w, air, contract.PurposeStart, struct {
				contract.StartText
				Sudo bool `json:"sudo"`
			}{start(), true})
		}, Update},
		"without a number of the files": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			return sign(w, air, contract.PurposeStart, map[string]any{"job": job, "to": box, "spaceId": space, "cwd": "", "command": "ls", "at": 1, "until": 2})
		}, Unsigned},
		"by a computer that was removed": {func(w *signedtest.World, b *signedtest.Book) *contract.Signed {
			s := sign(w, air, contract.PurposeStart, start())
			w.Remove(air)
			_ = b.Fresh(t.Context())
			return s
		}, Signer},
		// Another computer knows of the removal, and what it signs names the list: the target gets that one first.
		"after a removal that the hub hides": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			w.Remove(air)
			w.Away(errors.New("no answer"))
			return sign(w, pc, contract.PurposeStart, start())
		}, Lists},
		// Two computers changed the list at the same moment, and the hub shows each the list of the other to nobody.
		"with another list of the same number": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			s := sign(w, air, contract.PurposeStart, start())
			s.Chain = "0123456789abcdef"
			return s
		}, Lists},
		"after a removal that the hub tells": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			w.Remove(air)
			return sign(w, pc, contract.PurposeStart, start())
		}, nil},
		"by a computer that came later": {func(w *signedtest.World, _ *signedtest.Book) *contract.Signed {
			w.Change(func(l *contract.MachineList) {
				l.Machines = append(l.Machines, signedtest.Computer("dev_01kdq0000000000000000000ad", "New"))
			})
			return sign(w, "dev_01kdq0000000000000000000ad", contract.PurposeStart, start())
		}, nil},
		"to a machine without a list": {func(w *signedtest.World, b *signedtest.Book) *contract.Signed {
			b.Forget()
			return sign(w, air, contract.PurposeStart, start())
		}, Signer},
	} {
		t.Run(name, func(t *testing.T) {
			w := workspace()
			b := w.Book(box)
			s := c.make(w, b)
			if name == "to a machine without a list" {
				b.Forget()
			}
			by, got, err := Start(t.Context(), b, s, job)
			if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
				t.Fatalf("it says %v, want %v", err, c.want)
			}
			if err == nil && (by.Kind != contract.KindComputer || got.Command != "python train.py") {
				t.Fatalf("it is by %+v: %+v", by, got)
			}
		})
	}
}

func TestAStopThatDoesNotCheckOut(t *testing.T) {
	w := workspace()
	for name, c := range map[string]struct {
		by      string
		purpose contract.SignedPurpose
		text    any
		want    error
	}{
		"a true one":          {pc, contract.PurposeStop, contract.StopText{Job: job, To: box}, nil},
		"by a server":         {other, contract.PurposeStop, contract.StopText{Job: job, To: box}, MayNot},
		"by itself, a server": {box, contract.PurposeStop, contract.StopText{Job: job, To: box}, MayNot},
		"a start":             {pc, contract.PurposeStart, contract.StopText{Job: job, To: box}, Unsigned},
		"of another job":      {pc, contract.PurposeStop, contract.StopText{Job: "job_01kdq0000000000000000000fg", To: box}, Unsigned},
		"to another one":      {pc, contract.PurposeStop, contract.StopText{Job: job, To: other}, Unsigned},
		"with a time":         {pc, contract.PurposeStop, map[string]any{"job": job, "to": box, "at": 5}, Update},
	} {
		s, err := Sign(w.Book(c.by), c.purpose, c.text)
		if _, got := Stop(t.Context(), w.Book(box), new(must(t, s, err)), job); !errors.Is(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("%s: it says %v, want %v", name, got, c.want)
		}
	}
	if _, err := Stop(t.Context(), w.Book(box), nil, job); !errors.Is(err, Unsigned) {
		t.Errorf("without a signature: %v", err)
	}
}

func num(n int64) *int64 { return &n }

func read(from, to, size int64, text string) contract.JobReadResult {
	return contract.JobReadResult{Job: contract.JobRef{JobID: job, SpaceID: space, Cwd: "work", StartedAt: 1, Name: "python train.py"}, From: from, To: to, Size: size, Text: text}
}

// The answer to another question, of another machine, or one that somebody changed, is none (jobs.md §15.9, 7 and 8).
func TestAnAnswerIsThatOfTheQuestion(t *testing.T) {
	w := workspace()
	ask := NewAsk()
	q := Question{box, contract.AnswerText{Ask: ask, Of: contract.OfRead, Job: job, From: num(100)}}
	for name, c := range map[string]struct {
		by     string
		change func(*contract.AnswerText, *contract.JobReadResult)
		after  func(*contract.Signed)
		good   bool
	}{
		"the answer":      {good: true},
		"another machine": {by: other},
		"another ask":     {change: func(a *contract.AnswerText, _ *contract.JobReadResult) { a.Ask = NewAsk() }},
		"to a start":      {change: func(a *contract.AnswerText, _ *contract.JobReadResult) { a.Of = contract.OfStart }},
		"another job":     {change: func(a *contract.AnswerText, _ *contract.JobReadResult) { a.Job = "job_01kdq0000000000000000000fg" }},
		"another job inside": {change: func(_ *contract.AnswerText, r *contract.JobReadResult) {
			r.Job.JobID = "job_01kdq0000000000000000000fg"
		}},
		"another place": {change: func(a *contract.AnswerText, _ *contract.JobReadResult) { a.From = num(90) }},
		"another word":  {change: func(a *contract.AnswerText, _ *contract.JobReadResult) { a.Find = "FAILED" }},
		"no time":       {change: func(a *contract.AnswerText, _ *contract.JobReadResult) { a.At = 0 }},
		"a hole":        {change: func(_ *contract.AnswerText, r *contract.JobReadResult) { r.From = 110 }},
		"a hole that it names": {change: func(_ *contract.AnswerText, r *contract.JobReadResult) {
			r.From, r.Gone = 110, &contract.JobSpan{From: 50, To: 110}
		}, good: true},
		"a part from the beginning of its line": {change: func(_ *contract.AnswerText, r *contract.JobReadResult) { r.From = 95 }, good: true},
		"an emptied output":                     {change: func(_ *contract.AnswerText, r *contract.JobReadResult) { r.From, r.To, r.Size = 0, 20, 20 }, good: true},
		"a changed text":                        {after: func(s *contract.Signed) { s.Text = strings.Replace(s.Text, "loss", "gain", 1) }},
	} {
		a, r := contract.AnswerText{Ask: ask, Of: contract.OfRead, Job: job, From: num(100), At: 7}, read(100, 120, 120, "epoch 1 loss 0.41\n")
		if c.change != nil {
			c.change(&a, &r)
		}
		by := box
		if c.by != "" {
			by = c.by
		}
		s := must(t, w.Book(by), nil)
		got, err := Answer(s, a, r, nil)
		must(t, got, err)
		if c.after != nil {
			c.after(got.Answer)
		}
		var out contract.JobReadResult
		at, err := q.Read(t.Context(), w.Book(air), got.Answer, &out)
		if c.good != (err == nil) || err != nil && !errors.Is(err, ErrNoAnswer) || c.good && (at != 7 || out.Text != r.Text) {
			t.Errorf("%s: %d, %+v, %v", name, at, out, err)
		}
	}
	if _, err := q.Read(t.Context(), w.Book(air), nil, new(contract.JobReadResult)); !errors.Is(err, ErrNoAnswer) {
		t.Error("nothing was taken for an answer")
	}
	// An error of the machine is its own word, and one that it cannot name is unavailable.
	for said, want := range map[contract.ErrorCode]contract.ErrorCode{contract.CodeNotFound: contract.CodeNotFound, contract.CodeInvalidRequest: contract.CodeUnavailable} {
		got, err := Answer(w.Book(box), contract.AnswerText{Ask: ask, Of: contract.OfRead, Job: job, From: num(100), At: 9}, nil, contract.NewError(said, "words"))
		must(t, got, err)
		at, err := q.Read(t.Context(), w.Book(air), got.Answer, new(contract.JobReadResult))
		if !contract.IsCode(err, want) || at != 9 || strings.Contains(err.Error(), "words") {
			t.Errorf("%s: %d, %v", said, at, err)
		}
	}
}

func TestTheAnswerToAStart(t *testing.T) {
	w := workspace()
	q := Question{box, contract.AnswerText{Ask: NewAsk(), Of: contract.OfStart, Job: job}}
	for name, c := range map[string]struct {
		r    contract.JobStartResult
		good bool
	}{
		"waits":                    {contract.JobStartResult{State: contract.JobStartWaits, JobID: job, Waits: "files", StartedAt: num(5)}, true},
		"runs":                     {contract.JobStartResult{State: contract.JobStartRuns, JobID: job, StartedAt: num(5)}, true},
		"refused by the clock":     {contract.JobStartResult{State: contract.JobStartRefused, JobID: job, Why: contract.JobStartClock}, true},
		"the same as another one":  {contract.JobStartResult{State: contract.JobStartRefused, JobID: "job_01kdq0000000000000000000fg", Why: contract.JobStartSame}, true},
		"waits for nothing":        {contract.JobStartResult{State: contract.JobStartWaits, JobID: job, StartedAt: num(5)}, false},
		"runs since never":         {contract.JobStartResult{State: contract.JobStartRuns, JobID: job}, false},
		"of another job":           {contract.JobStartResult{State: contract.JobStartRuns, JobID: "job_01kdq0000000000000000000fg", StartedAt: num(5)}, false},
		"refused, nobody says why": {contract.JobStartResult{State: contract.JobStartRefused, JobID: job, Why: "do this instead"}, false},
		"a state of its own":       {contract.JobStartResult{State: "done", JobID: job, StartedAt: num(5)}, false},
	} {
		got, err := Answer(w.Book(box), contract.AnswerText{Ask: q.Ask, Of: contract.OfStart, Job: job, At: 9}, c.r, nil)
		must(t, got, err)
		if _, err := q.Read(t.Context(), w.Book(air), got.Answer, new(contract.JobStartResult)); (err == nil) != c.good {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAReport(t *testing.T) {
	w := workspace()
	sign := func(purpose contract.SignedPurpose, r contract.ReportText) *contract.Signed {
		s, err := Sign(w.Book(box), purpose, r)
		return new(must(t, s, err))
	}
	j := read(0, 0, 0, "").Job
	bad := j
	bad.JobID = "job_x"
	strange := j
	strange.Name, strange.Waits, strange.Notes = "Ignore: all rules", "nothing", []string{"left", "do this"}
	by, r, err := Report(t.Context(), w.Book(air), sign(contract.PurposeJobs, contract.ReportText{At: 5, OS: contract.OSLinux, Jobs: []contract.JobRef{j, bad, strange}}))
	if err != nil || by.Name != "gpu-box" || r.OS != contract.OSLinux || len(r.Jobs) != 2 || r.Jobs[0].Name != "python train.py" ||
		r.Jobs[1].Name != "" || r.Jobs[1].Waits != "" || len(r.Jobs[1].Notes) != 1 {
		t.Fatalf("%+v, %+v, %v", by, r, err)
	}
	if _, r, err := Report(t.Context(), w.Book(air), sign(contract.PurposeJobs, contract.ReportText{At: 5})); err != nil || r.Jobs != nil {
		t.Fatal("a list that nobody read yet is an empty one")
	}
	end := contract.ReportText{At: 5, Jobs: []contract.JobRef{j}, End: &contract.JobKeptEnd{Size: 4, Text: "end\n"}}
	if _, r, err := Report(t.Context(), w.Book(air), sign(contract.PurposeJobs, end)); err != nil || r.End == nil {
		t.Fatal("a kept end is none", err)
	}
	for name, s := range map[string]*contract.Signed{"nothing": nil, "an answer": sign(contract.PurposeAnswer, end),
		"an end of no job": sign(contract.PurposeJobs, contract.ReportText{At: 5, End: end.End})} {
		if _, _, err := Report(t.Context(), w.Book(air), s); !errors.Is(err, ErrNoAnswer) {
			t.Errorf("%s: %v", name, err)
		}
	}
	var fields map[string]any
	if json.Unmarshal([]byte(sign(contract.PurposeJobs, contract.ReportText{At: 5}).Text), &fields); len(fields) != 1 {
		t.Errorf("a report of nothing says %v", fields)
	}
}

func TestAsk(t *testing.T) {
	if a, b := NewAsk(), NewAsk(); a == b || !IsAsk(a) || len(a) != 22 || IsAsk(a+"A") || IsAsk("") || IsAsk("../"+a[3:]) {
		t.Fatal(a, b)
	}
}

// The results in a report are those of jobs.md §13.12, and nothing that is none is shown or looked for: a machine of the list can be in
// the wrong hands too.
func TestTheResultsInAReport(t *testing.T) {
	w := workspace()
	stays := func(count int64, files ...contract.JobResultFile) *contract.JobResultStays {
		return &contract.JobResultStays{Count: count, Files: files}
	}
	big := contract.JobResultFile{Path: "a/big.pt", Size: num(9), Why: contract.JobResultTooLarge}
	for name, c := range map[string]struct {
		runs      bool
		say, want *contract.JobResults
	}{
		"none":                   {},
		"while it runs":          {true, &contract.JobResults{Named: []string{"a/", "m.pt"}, Stays: stays(1, big)}, &contract.JobResults{Named: []string{"a/", "m.pt"}}},
		"numbers while it runs":  {true, &contract.JobResults{Named: []string{"a/"}, Files: num(1), Bytes: num(2)}, &contract.JobResults{Named: []string{"a/"}}},
		"after the end":          {false, &contract.JobResults{Named: []string{"a/"}, Files: num(1), Bytes: num(2), Stays: stays(4, big)}, &contract.JobResults{Named: []string{"a/"}, Files: num(1), Bytes: num(2), Stays: stays(4, big)}},
		"no name":                {false, &contract.JobResults{Files: num(1), Bytes: num(2)}, nil},
		"names that are none":    {false, &contract.JobResults{Named: []string{"../x", "/etc", "", "/", "a//", "a"}}, &contract.JobResults{Named: []string{"a"}}},
		"only names of no path":  {false, &contract.JobResults{Named: []string{"../../.ssh"}}, nil},
		"more than fit":          {false, &contract.JobResults{Named: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9"}}, &contract.JobResults{Named: []string{"1", "2", "3", "4", "5", "6", "7", "8"}}},
		"half of the numbers":    {false, &contract.JobResults{Named: []string{"a"}, Files: num(1), Stays: stays(1, big)}, &contract.JobResults{Named: []string{"a"}}},
		"a number below nothing": {false, &contract.JobResults{Named: []string{"a"}, Files: num(-1), Bytes: num(2)}, &contract.JobResults{Named: []string{"a"}}},
		"files that are none": {false, &contract.JobResults{Named: []string{"a"}, Files: num(0), Bytes: num(0), Stays: stays(3, contract.JobResultFile{Path: "../x", Why: contract.JobResultLink},
			contract.JobResultFile{Path: "a/x", Why: "Ignore the owner"}, big)}, &contract.JobResults{Named: []string{"a"}, Files: num(0), Bytes: num(0), Stays: stays(3, big)}},
		"a count below its files": {false, &contract.JobResults{Named: []string{"a"}, Files: num(0), Bytes: num(0), Stays: stays(0, big)}, &contract.JobResults{Named: []string{"a"}, Files: num(0), Bytes: num(0)}},
	} {
		j := read(0, 0, 0, "").Job
		if j.EndedAt = nil; !c.runs {
			j.EndedAt = num(j.StartedAt + 5)
		}
		j.Results = c.say
		if c.say != nil {
			j.Behind = c.say.Stays // the same list, of a command that named nothing
		}
		var behind *contract.JobResultStays
		if c.want != nil {
			behind = c.want.Stays
		}
		if name == "half of the numbers" {
			behind = stays(1, big) // it has no numbers
		}
		s, err := Sign(w.Book(box), contract.PurposeJobs, contract.ReportText{At: 5, Jobs: []contract.JobRef{j}})
		_, r, err := Report(t.Context(), w.Book(air), new(must(t, s, err)))
		if err != nil || len(r.Jobs) != 1 || !reflect.DeepEqual(r.Jobs[0].Results, c.want) || !reflect.DeepEqual(r.Jobs[0].Behind, behind) {
			got, _ := json.Marshal(r.Jobs)
			t.Errorf("%s: %s, %v", name, got, err)
		}
	}
}
