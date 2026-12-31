package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// What the owner may allow on this computer alone (trust.md §5.1). Of a review and of a private project the daemon checks the yes. The
// two settings lie in config.json, which every program of his can write: there the command asks, and that is all that it is worth
// (trust.md §19).

func init() { yesSources[contract.WaitsHere] = askHeres }

// asksHere: this computer has a list of machines, so what only the owner may allow needs the key of his yes.
func (e *Env) asksHere() bool { return signing.Open(e.paths().StateDir).Begun() }

// here asks for the yes to one thing and does it. Without a list it only does it: its caller has asked where it asks. saw is the
// change that he has seen, of a review.
func (e *Env) here(ctx context.Context, ask contract.HereAsk, saw ...control.ReviewItem) error {
	if !e.asksHere() {
		return e.allow(ctx, contract.HereText{HereAsk: ask}, nil)
	}
	text, err := e.client().AskHere(ctx, ask)
	down := errors.Is(err, control.ErrDaemonDown)
	if down && (ask.Kind == contract.HereJobsOn || ask.Kind == contract.HereSecret) { // a setting needs no daemon
		text, err = ownText(ask)
	}
	var full *contract.Error
	if errors.As(err, &full) && full.Code == contract.CodeQueueFull {
		return errors.New(full.Message)
	}
	if err != nil {
		return err
	}
	var t contract.HereText
	if len(saw) > 0 && json.Unmarshal([]byte(text), &t) == nil && (t.ContentID != saw[0].ContentID || t.Stamp != saw[0].Stamp || t.From != saw[0].Writer) {
		return errors.New("another change of " + visible(ask.Path) + " waits by now. Look at it first: lunafold review")
	}
	_, a, err := e.openYes(ctx, false)
	if err != nil {
		return err
	}
	defer a.Close()
	err = e.askHere(ctx, a, text)
	switch {
	case !errors.Is(err, yes.ErrNoTerminal):
		return err
	case down: // nothing keeps the question: the person types the command himself
		words := []string{"jobs", "on"}
		if ask.Kind == contract.HereSecret {
			words = []string{"spaces", "allow-secret", ask.SpaceID, ask.Pattern}
		}
		return yesFailed(e, err, words...)
	}
	fmt.Fprintf(e.Stderr, "This needs your person's yes: they can give it %s.\n", e.howToSay())
	e.agentsShell()
	return errSilent
}

// howToSay is where the person gives a yes to what waits. The icon is named only where it runs (trust.md §12).
func (e *Env) howToSay() string {
	if e.hasIcon() {
		return "at Lunafold's icon, or with lunafold yes in a terminal of their own"
	}
	return "with lunafold yes in a terminal of their own"
}

// agentsShell says why nobody was asked where a variable says that an agent runs this. A person's own terminal can have it from the
// program that opened it.
func (e *Env) agentsShell() {
	if name := yes.UnderAgent(e.getenv); name != "" {
		fmt.Fprintf(e.Stderr, "This looks like an agent's shell (%s is set). Open a new terminal window and type it there.\n", name)
	}
}

func ownText(ask contract.HereAsk) (string, error) {
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	raw, err := json.Marshal(contract.HereText{HereAsk: ask, Nonce: base64.RawURLEncoding.EncodeToString(random)})
	return string(raw), err
}

// askHere asks about one text and does what it says after a yes. After a no the question is over, and nothing was changed. at is when
// something asked before, 0: the person typed the command just now. It is all that this computer knows of who that was.
func (e *Env) askHere(ctx context.Context, a *yes.Asker, text string, at ...int64) error {
	var t contract.HereText
	if err := json.Unmarshal([]byte(text), &t); err != nil {
		return err
	}
	q := yes.Question{Purpose: contract.PurposeHere, Texts: []string{text}}
	if t.Kind == contract.HereSecret {
		q.Lines = e.secretLines(t)
	}
	if len(at) > 0 && at[0] > 0 {
		q.Asked = "Asked at " + e.words().At(at[0]) + "."
	}
	_, signed, err := a.Ask(ctx, q)
	if errors.Is(err, yes.ErrNo) {
		_ = e.client().NoHere(ctx, t.HereAsk)
	}
	if err != nil {
		return err
	}
	return e.allow(ctx, t, &signed)
}

// askHeres asks about everything of this kind that waits, for `lunafold yes`.
func askHeres(ctx context.Context, e *Env, _ *signing.Disk, a *yes.Asker) (asked bool, err error) {
	waits, err := e.client().HereWaits(ctx)
	if errors.Is(err, control.ErrDaemonDown) {
		return false, nil
	}
	since := map[string]int64{} // when each of them was asked first
	if st, err := e.client().Status(ctx); err == nil {
		for _, w := range st.Yes {
			if w.Kind == contract.WaitsHere {
				since[w.ID] = w.Since
			}
		}
	}
	for _, t := range waits {
		text, err := e.client().AskHere(ctx, t.HereAsk) // the one that waits, as it is signed
		if err != nil {
			continue // it is over
		}
		asked = true
		err = e.askHere(ctx, a, text, since[t.Nonce])
		var said *contract.Error
		switch {
		case errors.As(err, &said):
			a.Tell(said.Message)
		case err != nil && !errors.Is(err, yes.ErrNo):
			return true, err
		}
	}
	return asked, err
}

// allow does the thing. yes is the owner's, nil without a list of machines.
func (e *Env) allow(ctx context.Context, t contract.HereText, yes *contract.Signed) error {
	switch t.Kind {
	case contract.HereReview:
		if err := e.client().Decide(ctx, control.ReviewDecision{Namespace: t.SpaceID, Path: t.Path, Accept: true, Yes: yes}); err != nil {
			return err
		}
		e.printf("accepted %s\n", t.Path)
	case contract.HereSyncAgain:
		if err := e.waits(func() error {
			return e.client().SyncAgain(ctx, contract.LocalProjectRequest{SpaceID: t.SpaceID, Path: t.Path, Yes: yes})
		}); err != nil {
			return err
		}
		e.printf("%s\n", statustext.SyncsAgain(path.Base(t.Path)))
	case contract.HereJobsOn:
		if err := e.setRunJobs(true); err != nil {
			return err
		}
		e.printf("Your other computers can run commands on this computer.\n")
	case contract.HereSecret:
		if err := e.allowSecret(t.SpaceID, t.Pattern); err != nil {
			return err
		}
	}
	if yes != nil && (t.Kind == contract.HereJobsOn || t.Kind == contract.HereSecret) {
		_ = e.client().NoHere(ctx, t.HereAsk) // it is answered
	}
	return nil
}

func (e *Env) setRunJobs(on bool) error {
	return config.Update(e.paths().ConfigFile, func(c *contract.LaptopConfig) error { c.RunJobs = &on; return nil })
}

func (e *Env) allowSecret(spaceID, pattern string) error {
	name := ""
	if err := config.Update(e.paths().ConfigFile, func(c *contract.LaptopConfig) error {
		for i := range c.Spaces {
			s := &c.Spaces[i]
			if s.SpaceID != spaceID {
				continue
			}
			name = s.Name
			if slices.Contains(s.NeverSyncOverrides, pattern) {
				return nil
			}
			if len(s.NeverSyncOverrides) >= config.MaxNeverSyncOverrides {
				return fmt.Errorf("a space has at most %d overrides", config.MaxNeverSyncOverrides)
			}
			s.NeverSyncOverrides = append(s.NeverSyncOverrides, pattern)
		}
		return nil
	}); err != nil {
		return err
	}
	e.printf("allowed %q in %s\n", pattern, name)
	return nil
}

// secretLines name some of the files that a pattern lets out.
func (e *Env) secretLines(t contract.HereText) []string {
	cfg, err := e.loadConfig()
	if err != nil {
		return nil
	}
	sp, err := findSpace(cfg, t.SpaceID)
	if err != nil {
		return nil
	}
	files, err := matching(sp.Path, t.Pattern)
	switch {
	case err != nil:
		return nil
	case len(files) == 0:
		return []string{"No file is there now that it names."}
	}
	line := "Now: " + strings.Join(files[:min(3, len(files))], ", ")
	if len(files) > 3 {
		line += fmt.Sprintf(" and %d more", len(files)-3)
	}
	return []string{line + "."}
}
