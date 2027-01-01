package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// askedFile is state/unanswered/<jobId>.json (config.md §1): a start that went out, for as long as nobody knows what became of it. It
// outlives the program that sent it and a restart of the computer, so the next `jobs` can name the start (jobs.md §14.5, D-1493).
// state/asked/ is another note of the same start: that it can wait for the .env values (package asked).
type askedFile struct {
	V        int    `json:"v"`
	JobID    string `json:"jobId"`
	DeviceID string `json:"deviceId"`
	Machine  string `json:"machine"`
	Name     string `json:"name"` // the short name, never the command
	Since    int64  `json:"since"`
	Until    int64  `json:"until"` // no machine takes its order after that
}

func (t *There) askedDir() string           { return filepath.Join(t.StateDir, "unanswered") }
func (t *There) askedPath(id string) string { return filepath.Join(t.askedDir(), id+".json") }

// noteAsked is called right before the first PUT. A disk that takes no note holds up no start: the caller's own words still say it.
func (t *There) noteAsked(s *start) {
	v, _, _ := s.look()
	name, _ := strconv.Unquote(v.name)
	b, err := contract.Marshal(askedFile{V: 1, JobID: v.id, DeviceID: v.machine.ID, Machine: v.machine.Name, Name: name, Since: s.asked,
		Until: time.Now().Add((contract.OrderValidMs + contract.RunAskMs) * time.Millisecond).UnixMilli()}) // it is signed in the next moment
	if err == nil && os.MkdirAll(t.askedDir(), 0o700) == nil {
		_ = os.WriteFile(t.askedPath(v.id), b, 0o600)
	}
}

func (t *There) forgetAsked(id string) { _ = os.Remove(t.askedPath(id)) }

// asked is the start of such a note, as one of this process that nobody answered. nil: there is none.
func (t *There) asked(id string) *start {
	b, err := ownfile.Read(t.askedPath(id))
	var f askedFile
	if err != nil || json.Unmarshal(b, &f) != nil || f.JobID != id || t.find(id) != nil {
		return nil
	}
	t.Hub.Ordered(id, f.Until)
	m := t.machine(f.DeviceID)
	if m.Name == nameless {
		m.Name = nameOf(f.Machine)
	}
	return &start{asked: f.Since, until: f.Until, sent: true, done: func() {}, known: func() { t.forgetAsked(id) }, news: make(chan struct{}),
		v: view{id: id, name: NameOfCommand(f.Name), machine: m, phase: unknown}}
}

// askedBefore are those of programs that are gone. What is listed needs no note any more, and neither does one that is older than any command of a list.
func (t *There) askedBefore(now []Sending, listed map[string]bool) (out []*start) {
	files, _ := os.ReadDir(t.askedDir())
	sent := map[string]bool{}
	for _, s := range now {
		sent[s.JobID] = true
	}
	for _, en := range files {
		id, _ := strings.CutSuffix(en.Name(), ".json")
		if !contract.IsJobID(id) || sent[id] {
			continue
		}
		if st, err := en.Info(); listed[id] || err == nil && time.Since(st.ModTime()) > contract.JobKeepDays*24*time.Hour {
			t.forgetAsked(id)
		} else if s := t.asked(id); s != nil {
			out = append(out, s)
		}
	}
	return out
}
