package cli

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// hereDaemon is a daemon that asks for a yes and writes down what comes. It checks the signature as the real one does.
type hereDaemon struct {
	control.Backend
	waits  []contract.HereText
	took   []string
	check  func(contract.Signed) error
	held   []control.ReviewItem
	change *control.ReviewChange // nil: the hub does not answer
	since  int64                 // of each question
}

func (h *hereDaemon) Status(context.Context) contract.DaemonStatus {
	var st contract.DaemonStatus
	for _, t := range h.waits {
		st.Yes = append(st.Yes, contract.WaitingYes{Kind: contract.WaitsHere, ID: t.Nonce, Since: h.since})
	}
	return st
}

func (h *hereDaemon) AskHere(_ context.Context, a contract.HereAsk) (string, error) {
	i := slices.IndexFunc(h.waits, func(t contract.HereText) bool { return t.HereAsk == a })
	if i < 0 {
		h.waits = append(h.waits, contract.HereText{HereAsk: a, Nonce: "AAECAwQFBgcICQoLDA0ODw"})
		i = len(h.waits) - 1
	}
	raw, err := json.Marshal(h.waits[i])
	return string(raw), err
}
func (h *hereDaemon) HereWaits(context.Context) []contract.HereText { return h.waits }
func (h *hereDaemon) NoHere(_ context.Context, a contract.HereAsk) error {
	h.waits = slices.DeleteFunc(h.waits, func(t contract.HereText) bool { return t.HereAsk == a })
	return nil
}
func (h *hereDaemon) Reviews(context.Context) ([]control.ReviewItem, error) { return h.held, nil }
func (h *hereDaemon) Change(context.Context, string, string) (control.ReviewChange, error) {
	if h.change == nil {
		return control.ReviewChange{}, contract.HubError(contract.ErrorBody{Code: contract.CodeUnavailable, Message: "give your code to example.test"}, 503)
	}
	return *h.change, nil
}
func (h *hereDaemon) take(what string, yes *contract.Signed) error {
	if yes == nil {
		return contract.NewError(contract.CodeForbidden, "no yes")
	}
	h.took = append(h.took, what)
	h.waits = nil
	return h.check(*yes)
}
func (h *hereDaemon) Decide(_ context.Context, d control.ReviewDecision) error {
	return h.take("accept "+d.Path, d.Yes)
}
func (h *hereDaemon) SyncAgain(_ context.Context, r contract.LocalProjectRequest) error {
	return h.take("sync "+r.Path, r.Yes)
}
func (h *hereDaemon) Projects(context.Context) contract.LocalProjects {
	return contract.LocalProjects{Projects: []contract.LocalProject{{SpaceID: signtest.SpaceID, Path: "own", Name: "own", Place: contract.PlaceHere}}}
}

// hereYes: the person answers one question in a terminal of his own. It is the daemon's, or the command's own where none runs.
func hereYes(t *testing.T, r *rig, w *signtest.World, ask contract.HereAsk, lines ...string) (said string, err error) {
	t.Helper()
	e, out, _ := r.env("")
	text, err := e.client().AskHere(t.Context(), ask)
	if errors.Is(err, control.ErrDaemonDown) {
		text, err = ownText(ask)
	}
	if err != nil {
		t.Fatal(err)
	}
	a, screen := theYesOf(t, w, w.M[0].Disk, lines...)
	err = e.askHere(t.Context(), a, text)
	return screen.String() + out.String(), err
}

// Four commands give this computer or another one more than it has. With a list a shell without a person changes nothing by them, also
// with --yes, and hears what its person can do; the question waits. The person's yes does it.
func TestWhatOnlyThePersonMayAllowHere(t *testing.T) {
	const words = "four words are good"
	r, w := valuesRig(t, contract.KindComputer)
	aPassword(t, w, words)
	d := w.M[0].Disk
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	be := &hereDaemon{check: func(s contract.Signed) error { _, err := d.Check(contract.PurposeHere, s); return err }}
	go func() { _ = (&control.Server{Backend: be, Here: be, Review: be}).Serve(t.Context(), l) }()
	settings := func() (on bool, patterns []string) {
		cfg, _, err := config.Load(config.PathsIn(filepath.Join(r.home, ".lunafold")).ConfigFile)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.RunJobs != nil && *cfg.RunJobs, cfg.Spaces[0].NeverSyncOverrides
	}
	agent := func(args ...string) (int, string, string) {
		e, out, errOut := r.env("", args...)
		e.Environ = append(e.Environ, "CLAUDECODE=1")
		code := Run(t.Context(), e)
		return code, out.String(), errOut.String()
	}
	if code, _, errOut := agent("jobs", "off"); code != 0 {
		t.Fatalf("less needs nobody: %d %q", code, errOut)
	}
	const shell = "This looks like an agent's shell (CLAUDECODE is set). Open a new terminal window and type it there.\n"
	const hears = "This needs your person's yes: they can give it with lunafold yes in a terminal of their own.\n" + shell
	commands := [][]string{
		{"review", "accept", signtest.SpaceID, "shop/.mcp.json"},
		{"projects", "--sync-again", "own"},
		{"jobs", "on"},
		{"spaces", "allow-secret", signtest.SpaceID, ".env.shared", "--yes"},
	}
	for i, args := range commands {
		code, out, errOut := agent(args...)
		on, patterns := settings()
		if code != exitError || !strings.HasSuffix(errOut, hears) || strings.Contains(out, "allowed") || on || len(patterns) > 0 || len(be.took) > 0 || len(be.waits) != i+1 {
			t.Fatalf("%q: %d %q %q, %v %q, took %q, waits %+v", args, code, out, errOut, on, patterns, be.took, be.waits)
		}
	}
	// Nothing waits for a new key or a new code: these name themselves.
	for _, args := range [][]string{{"yes", "--new-key"}, {"yes", "--new-code"}} {
		if code, _, errOut := agent(args...); code != exitUsage || errOut != "lunafold: this needs your yes. Run it in a terminal of your own: lunafold yes "+args[1]+"\n"+shell {
			t.Errorf("%q: %d %q", args, code, errOut)
		}
	}
	// The icon is named where the person can click it.
	e, _, _ := r.env("")
	end, _ := e.holdIcon()
	if _, _, errOut := agent("jobs", "on"); strings.Contains(errOut, "at Lunafold's icon, or with lunafold yes in a terminal of their own.") != yes.HasScreen(e.getenv) {
		t.Errorf("with the icon: %q", errOut)
	}
	end()

	// `lunafold yes`: a no to the first, a wrong password, then a yes to each.
	e, out, _ := r.env("")
	a, screen := theYesOf(t, w, d, "2", "1", "a wrong password", words)
	be.waits, be.since = be.waits[:2], time.Date(2026, 12, 30, 3, 12, 0, 0, time.Local).UnixMilli()
	e.Now = func() time.Time { return time.Date(2026, 12, 30, 9, 0, 0, 0, time.Local) }
	if asked, err := askHeres(t.Context(), &e, d, a); err != nil || !asked || !slices.Equal(be.took, []string{"sync own"}) {
		t.Fatalf("%v %v, took %q\n%s", asked, err, be.took, screen)
	}
	if !strings.Contains(screen.String(), "Asked at 03:12.") || !strings.Contains(screen.String(), "To see it first, type: lunafold review") {
		t.Errorf("the question does not say when it was asked, or how to see the change:\n%s", screen)
	}
	for _, ask := range []contract.HereAsk{{Kind: contract.HereReview, SpaceID: signtest.SpaceID, Path: "shop/.mcp.json"}, {Kind: contract.HereJobsOn},
		{Kind: contract.HereSecret, SpaceID: signtest.SpaceID, Pattern: ".env.shared"}} {
		text, _ := be.AskHere(t.Context(), ask)
		a, screen := theYesOf(t, w, d, "1", words)
		if err := e.askHere(t.Context(), a, text); err != nil || len(be.waits) != 0 {
			t.Fatalf("%+v: %v, waits %+v\n%s", ask, err, be.waits, screen)
		}
	}
	if on, patterns := settings(); !on || !slices.Equal(patterns, []string{".env.shared"}) || !slices.Equal(be.took, []string{"sync own", "accept shop/.mcp.json"}) {
		t.Fatalf("after his yes: %v %q %q\n%s", on, patterns, be.took, out)
	}
	// What is so already needs no yes, and says that it is so.
	for _, args := range commands[2:] {
		if code, out, errOut := agent(args...); code != 0 || out == "" {
			t.Errorf("%q again: %d %q %q", args, code, out, errOut)
		}
	}
}

// `lunafold review` shows what a change does before it asks. A change that cannot be shown says so, without a word of the hub, and
// goes on waiting; another one that came meanwhile is not the one that he saw (state.md §10.4).
func TestReviewShowsTheChange(t *testing.T) {
	r, w := valuesRig(t, contract.KindComputer)
	l, err := control.Listen(config.PathsIn(filepath.Join(r.home, ".lunafold")).Socket)
	if err != nil {
		t.Fatal(err)
	}
	item := control.ReviewItem{Namespace: signtest.SpaceID, Path: "shop/.mcp.json", Kind: "protected", Writer: "dev_s", ContentID: "c", Stamp: 5}
	be := &hereDaemon{held: []control.ReviewItem{item}, check: func(contract.Signed) error { return nil }}
	go func() { _ = (&control.Server{Backend: be, Here: be, Review: be}).Serve(t.Context(), l) }()
	code, out, _ := r.run(t, "", "review")
	if code != 0 || strings.Contains(out, "example.test") || !strings.Contains(out, "Lunafold cannot show this change now: your hub could not do this now. Try again in a minute") {
		t.Errorf("without the text: %d %q", code, out)
	}
	be.change = &control.ReviewChange{ReviewItem: item, Old: []byte("one\ntwo\n"), New: []byte("one\nthree\n"), Whole: true}
	if code, out, _ = r.run(t, "", "review"); code != 0 || !strings.Contains(out, "    one\n  - two\n  + three\n") {
		t.Errorf("the change: %d %q", code, out)
	}
	be.waits = []contract.HereText{{HereAsk: contract.HereAsk{Kind: contract.HereReview, SpaceID: item.Namespace, Path: item.Path}, From: "dev_s", ContentID: "another", Stamp: 6, Nonce: "AAECAwQFBgcICQoLDA0ODw"}}
	e, _, _ := r.env("")
	if err := e.here(t.Context(), be.waits[0].HereAsk, item); err == nil || !strings.Contains(err.Error(), "another change of shop/.mcp.json waits by now. Look at it first: lunafold review") || len(w.M[0].List().Machines) != 1 {
		t.Errorf("another change than the one he saw: %v", err)
	}
}
