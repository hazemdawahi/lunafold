package signed

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// ErrNoAnswer: what came is not the answer of the machine that was asked. It is never shown.
var ErrNoAnswer = errors.New("this is no answer of the machine that was asked")

// NewAsk is an Ask16: it makes one question different from every other.
func NewAsk() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // it never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

// IsAsk reports whether a text is an Ask16.
func IsAsk(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == 16
}

// Question is what a computer asked a machine. Of the text only Ask, Of, Job, Tail, From and Find are looked at.
type Question struct {
	Machine string
	contract.AnswerText
}

// Read takes an answer to the question (jobs.md §15.6), with the result read into result. An error of the machine is a
// contract.Error, and everything that is not its answer ErrNoAnswer.
func (q Question) Read(ctx context.Context, b Book, s *contract.Signed, result any) (at int64, err error) {
	by, err := Check(ctx, b, contract.PurposeAnswer, s)
	if err != nil || by.ID != q.Machine {
		return 0, ErrNoAnswer
	}
	var a contract.AnswerText
	if json.Unmarshal([]byte(s.Text), &a) != nil || a.Ask != q.Ask || a.Of != q.Of || a.Job != q.Job || a.Find != q.Find ||
		!same(a.Tail, q.Tail) || !same(a.From, q.From) || a.At <= 0 || (a.Error == "") == (a.Result == nil) {
		return 0, ErrNoAnswer
	}
	if a.Error != "" {
		if !slices.Contains([]contract.ErrorCode{contract.CodeNotFound, contract.CodeForbidden, contract.CodeUnavailable}, a.Error) {
			return 0, ErrNoAnswer
		}
		return a.At, contract.NewError(a.Error, "")
	}
	if json.Unmarshal(a.Result, result) != nil {
		return 0, ErrNoAnswer
	}
	ok := false
	switch r := result.(type) {
	case *contract.JobStartResult:
		ok = goodStart(r, q.Job)
	case *contract.JobStopResult:
		r.Job, ok = Job(r.Job)
		ok = ok && r.Job.JobID == q.Job
	case *contract.JobReadResult:
		r.Job, ok = Job(r.Job)
		ok = ok && r.Job.JobID == q.Job && goodPart(r, q.From)
	}
	if !ok {
		return 0, ErrNoAnswer
	}
	return a.At, nil
}

func same(a, b *int64) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func goodStart(r *contract.JobStartResult, job string) bool {
	if !slices.Contains(contract.JobWaits, r.Waits) {
		r.Waits = ""
	}
	r.Notes = known(r.Notes)
	if r.State == contract.JobStartRefused {
		return r.Why == contract.JobStartSame && contract.IsJobID(r.JobID) ||
			r.JobID == job && slices.Contains(contract.JobStartWhys, r.Why)
	}
	return r.JobID == job && r.StartedAt != nil && *r.StartedAt >= 0 &&
		(r.State == contract.JobStartRuns || r.State == contract.JobStartWaits && r.Waits != "")
}

// goodPart: a part that was asked for from a byte on begins where the line of that byte begins, or says what is gone in between.
// Where the output is shorter than that by now, it was emptied.
func goodPart(r *contract.JobReadResult, from *int64) bool {
	if r.From < 0 || r.From > r.To || r.To > r.Size {
		return false
	}
	if from == nil || r.From <= *from || r.Size < *from {
		return true
	}
	return r.Gone != nil && r.Gone.From <= *from && r.Gone.To >= r.From
}

func known(notes []string) (out []string) {
	for _, n := range contract.JobNotes {
		if slices.Contains(notes, n) {
			out = append(out, n)
		}
	}
	return out
}

// Report reads what a device said of itself (jobs.md §15.6). ErrNoAnswer: it did not say that.
func Report(ctx context.Context, b Book, s *contract.Signed) (by contract.Machine, r contract.ReportText, err error) {
	if by, err = Check(ctx, b, contract.PurposeJobs, s); err != nil || json.Unmarshal([]byte(s.Text), &r) != nil || r.At <= 0 {
		return by, r, ErrNoAnswer
	}
	if r.End != nil && (len(r.Jobs) != 1 || r.End.From < 0 || r.End.From > r.End.Size) {
		return by, r, ErrNoAnswer
	}
	if r.Jobs != nil {
		good := []contract.JobRef{}
		for _, j := range r.Jobs[:min(len(r.Jobs), contract.JobsReportMax)] {
			if j, ok := Job(j); ok {
				good = append(good, j)
			}
		}
		r.Jobs = good
	}
	if r.End != nil && len(r.Jobs) != 1 {
		return by, r, ErrNoAnswer
	}
	return by, r, nil
}

var (
	spaceID   = regexp.MustCompile(`^` + contract.IDPrefixSpace + `[0-7][0-9a-hjkmnp-tv-z]{25}$`)
	sessionID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	nameWord  = regexp.MustCompile(`^[\p{L}\p{N}._/+:]([\p{L}\p{N}._/+:-]*[\p{L}\p{N}._/+-])?$`)
)

// Job is a job as a device names it with the fields that are right and no others (jobs.md §10); false when one that every job
// has is wrong.
func Job(j contract.JobRef) (contract.JobRef, bool) {
	whole := func(n *int64) *int64 {
		if n == nil || *n < 0 {
			return nil
		}
		return n
	}
	path := func(p string) bool { return lfsync.ValidPath(p) }
	if !contract.IsJobID(j.JobID) || !spaceID.MatchString(j.SpaceID) || j.Cwd != "" && !path(j.Cwd) || j.StartedAt < 0 ||
		j.EndedAt != nil && *j.EndedAt < 0 || j.SessionID != "" && !sessionID.MatchString(j.SessionID) {
		return j, false
	}
	if utf8.RuneCountInString(j.Name) > contract.JobNameMaxChars || strings.Contains(j.Name, "://") ||
		slices.ContainsFunc(strings.Split(j.Name, " "), func(w string) bool { return !nameWord.MatchString(w) || strings.HasSuffix(w, ":") }) {
		j.Name = ""
	}
	if j.Done, j.Total = whole(j.Done), whole(j.Total); j.Done == nil || j.Total == nil || *j.Total == 0 || *j.Done > *j.Total {
		j.Done, j.Total, j.Tests = nil, nil, false
	}
	j.QuietSince, j.EndSeq, j.Notes = whole(j.QuietSince), whole(j.EndSeq), known(j.Notes)
	if !slices.Contains(contract.JobStoppers, j.StoppedBy) {
		j.StoppedBy = ""
	}
	if j.From != nil {
		from := *j.From
		if utf8.RuneCountInString(from.Agent) > agentMax || strings.ContainsFunc(from.Agent, func(r rune) bool { return !unicode.IsPrint(r) }) {
			from.Agent = ""
		}
		if j.From = &from; !contract.IsDeviceID(from.DeviceID) {
			j.From = nil
		}
	}
	if j.EndedAt == nil {
		j.Failed, j.Lost, j.NotStarted, j.EndSeq = false, false, "", nil
		if !slices.Contains(contract.JobWaits, j.Waits) {
			j.Waits, j.CanClose = "", false
		}
	} else {
		j.QuietSince, j.Waits, j.CanClose = nil, "", false
		if !j.Failed || !slices.Contains(contract.JobNotStartedWhys, j.NotStarted) {
			j.NotStarted = ""
		}
	}
	j.OlderFiles = j.OlderFiles && j.NotStarted != ""
	if d := j.Databases; d != nil {
		files := slices.DeleteFunc(slices.Clone(d.Files), func(p string) bool { return !path(strings.TrimSuffix(p, "/")) })
		if files = files[:min(len(files), contract.FlushPendingMax)]; j.EndSeq == nil || len(files) == 0 || d.Count < int64(len(files)) {
			j.Databases = nil
		} else {
			j.Databases = &contract.JobDatabases{Count: d.Count, Files: files, Others: d.Others,
				Unfinished: slices.DeleteFunc(slices.Clone(d.Unfinished), func(p string) bool { return !slices.Contains(files, p) })}
		}
	}
	j.Results = goodResults(j.Results, j.EndedAt != nil)
	if j.Behind = goodStays(j.Behind); j.EndedAt == nil {
		j.Behind = nil
	}
	return j, true
}

// goodResults are the named results of a job with the fields that are right (jobs.md §13.12), nil when no name is; ended: its job is over.
func goodResults(r *contract.JobResults, ended bool) *contract.JobResults {
	if r == nil {
		return nil
	}
	out := &contract.JobResults{Named: slices.DeleteFunc(slices.Clone(r.Named[:min(len(r.Named), contract.RunResultsMax)]), badPath)}
	if len(out.Named) == 0 {
		return nil
	}
	if !ended || r.Files == nil || r.Bytes == nil || *r.Files < 0 || *r.Bytes < 0 {
		return out
	}
	out.Files, out.Bytes, out.Stays = r.Files, r.Bytes, goodStays(r.Stays)
	return out
}

// badPath reports whether p is no space path, also without the "/" of a folder.
func badPath(p string) bool { return !lfsync.ValidPath(strings.TrimSuffix(p, "/")) }

// goodStays are the files of s that are right, nil when none is.
func goodStays(s *contract.JobResultStays) *contract.JobResultStays {
	if s == nil {
		return nil
	}
	files := slices.DeleteFunc(slices.Clone(s.Files[:min(len(s.Files), contract.FlushPendingMax)]), func(f contract.JobResultFile) bool {
		return badPath(f.Path) || !slices.Contains(contract.JobResultWhys, f.Why) || f.Size != nil && *f.Size < 0
	})
	if len(files) == 0 || s.Count < int64(len(files)) {
		return nil
	}
	return &contract.JobResultStays{Count: s.Count, Files: files}
}
