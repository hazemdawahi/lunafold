package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

// runReview is `lunafold review` (state.md §10.1, §10.4): held machine changes to protected paths
// and rule files are listed, then accepted or rejected one by one.
func runReview(ctx context.Context, e *Env, args []string) error {
	c := e.client()
	if len(args) == 3 && (args[0] == "accept" || args[0] == "reject") {
		if args[0] == "accept" { // before anybody is asked for a yes that would change nothing
			items, _ := c.Reviews(ctx)
			for _, it := range items {
				if it.Namespace == args[1] && it.Path == args[2] && it.Waits != "" {
					return errors.New(it.Waits)
				}
			}
			return e.here(ctx, contract.HereAsk{Kind: contract.HereReview, SpaceID: args[1], Path: args[2]})
		}
		if err := c.Decide(ctx, control.ReviewDecision{Namespace: args[1], Path: args[2]}); err != nil {
			return err
		}
		e.printf("rejected %s\n", args[2])
		return nil
	}
	if len(args) != 0 {
		return usageError{"expected no arguments, or accept|reject <id> <path>"}
	}
	items, err := c.Reviews(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		e.printf("nothing to review\n")
		return nil
	}
	for _, it := range items {
		change := "changed"
		if it.Deleted {
			change = "deleted"
		}
		e.printf("%s  %s  %s by %s (%s)\n", it.Namespace, visible(it.Path), change, it.Writer, it.Kind)
		waits, question := it.Waits, "[a]ccept, [r]eject or [s]kip? "
		it = e.showChange(ctx, it)
		if waits != "" {
			e.printf("  %s\n", waits)
			question = "[r]eject or [s]kip? "
		}
		if !e.Interactive {
			continue
		}
		answer, err := e.ask(question)
		if err != nil {
			return err
		}
		switch strings.ToLower(answer) {
		case "a", "accept":
			if waits != "" {
				continue
			}
			err = e.here(ctx, contract.HereAsk{Kind: contract.HereReview, SpaceID: it.Namespace, Path: it.Path}, it)
		case "r", "reject":
			err = c.Decide(ctx, control.ReviewDecision{Namespace: it.Namespace, Path: it.Path})
		}
		if err != nil {
			return err
		}
	}
	if !e.Interactive {
		e.printf("decide with: lunafold review accept|reject <id> <path>\n")
	}
	return nil
}

// showChange prints what the change of it does, and gives it as it was read: it can be another one since the list was made. One
// that does not come says so, and goes on waiting.
func (e *Env) showChange(ctx context.Context, it control.ReviewItem) control.ReviewItem {
	c, err := e.client().ReviewChange(ctx, it.Namespace, it.Path)
	if err != nil {
		e.printf("  Lunafold cannot show this change now: %s\n", message(err))
		return it
	}
	for _, line := range reviewLines(c) {
		e.printf("  %s\n", line)
	}
	return c.ReviewItem
}

// ask prints a question and reads one answer line.
func (e *Env) ask(question string) (string, error) {
	fmt.Fprint(e.Stderr, question)
	return e.secretLine()
}

func (e *Env) secretLine() (string, error) {
	saved := e.Interactive
	e.Interactive = false
	defer func() { e.Interactive = saved }()
	return e.secret("")
}

// runSpaces is `lunafold spaces allow-secret <space> <pattern>` (config.md §1, SEC-7): it lists
// the files the pattern matches, asks to confirm, then adds it to the space's neverSyncOverrides.
func runSpaces(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "yes"); err != nil {
		return err
	}
	if len(pos) != 3 || pos[0] != "allow-secret" {
		return usageError{"expected: spaces allow-secret <workspace> <pattern>"}
	}
	name, pattern := pos[1], strings.TrimSpace(pos[2])
	if pattern == "" || strings.ContainsAny(pattern, "\n\r\x00") || strings.HasPrefix(pattern, "#") || len(pattern) > 512 {
		return usageError{"the pattern must be one gitignore line"}
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	sp, err := findSpace(cfg, name)
	if err != nil {
		return err
	}
	matches, err := matching(sp.Path, pattern)
	if err != nil {
		return err
	}
	for i, m := range matches {
		if i == 50 {
			e.printf("… and %d more\n", len(matches)-50)
			break
		}
		e.printf("%s\n", m)
	}
	e.printf("%d file(s) in %s match %q; they will sync even though they look like secrets.\n", len(matches), sp.Name, pattern)
	if slices.Contains(sp.NeverSyncOverrides, pattern) {
		e.printf("allowed %q in %s\n", pattern, sp.Name) // it was before
		return nil
	}
	ask := contract.HereAsk{Kind: contract.HereSecret, SpaceID: sp.SpaceID, Pattern: pattern}
	if _, yes := f["yes"]; !yes && !e.asksHere() {
		if !e.Interactive {
			return errors.New("confirm with --yes when not running in a terminal")
		}
		answer, err := e.ask("Allow? [y/N] ")
		if err != nil {
			return err
		}
		if a := strings.ToLower(answer); a != "y" && a != "yes" {
			e.printf("nothing changed\n")
			return nil
		}
	}
	return e.here(ctx, ask)
}

func findSpace(cfg contract.LaptopConfig, name string) (contract.LocalSpace, error) {
	for _, s := range cfg.Spaces {
		if s.SpaceID == name || s.Name == name {
			return s, nil
		}
	}
	return contract.LocalSpace{}, fmt.Errorf("no workspace named %q on this computer", name)
}

// matching lists the files under root that pattern matches (gitignore semantics), .git excluded.
func matching(root, pattern string) ([]string, error) {
	p := gitignore.ParsePattern(pattern, nil)
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return err
			}
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil || rel == "." {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if p.Match(parts, d.IsDir()) == gitignore.Exclude && !d.IsDir() {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out, err
}

// runBringBack is `lunafold bring-back <sessionId> [--now]` ("Switch to laptop") with the laptop's
// device token (auth.md §4.3): a reply the cloud machine works on ends there first (turn_end);
// --now stops it there, and it continues on this laptop (D-129).
func runBringBack(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err != nil {
		return err
	}
	if err := onlyFlags(f, "now"); err != nil {
		return err
	}
	if len(pos) != 1 || pos[0] == "" {
		return usageError{"expected one session id"}
	}
	sid, when := pos[0], contract.BringBackTurnEnd
	if _, now := f["now"]; now {
		when = contract.BringBackNow
	}
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	// The session is read first: the router's answer shows the move (state handoff), no longer the
	// reply it stopped. A router before 0.1.1 shows neither switch field and ignores when: it stops a
	// running reply also for turn_end.
	replying, legacy := false, false
	if d, err := api.Session(ctx, sid); err == nil {
		replying, legacy = d.Replying(), !d.Switchable() && !d.SwitchesAtReplyEnd()
	}
	changed, s, err := api.BringBack(ctx, sid, when)
	if err != nil {
		return err
	}
	switch {
	case !changed:
		e.printf("%s is not on the cloud machine\n", sid)
	case s != nil && s.SwitchesAtReplyEnd():
		e.printf("switching %s to this laptop when its reply ends\n", sid)
	case replying && (when == contract.BringBackNow || legacy), when == contract.BringBackNow && s != nil && s.Replying():
		e.printf("switching %s to this laptop now; its reply stops on the cloud machine and continues here\n", sid)
	default:
		e.printf("switching %s to this laptop\n", sid)
	}
	return nil
}

// runDevices lists devices with the device token; revoking one needs an admin token from the
// device-authorization flow, kept in memory for this one call (auth.md §4.1–§4.2).
func runDevices(ctx context.Context, e *Env, args []string) error {
	api, _, err := e.api(ctx)
	if err != nil {
		return err
	}
	switch {
	case len(args) == 0:
		devs, err := api.Devices(ctx)
		if err != nil {
			return err
		}
		for _, d := range devs {
			primary := ""
			if d.Primary {
				primary = " (primary)"
			}
			e.printf("%s  %-7s %s%s  %s\n", d.DeviceID, d.Kind, contract.HardwareText(d.Name), primary, d.Presence)
		}
		return nil
	case len(args) == 2 && args[0] == "revoke" && e.listed():
		return errors.New("your list of machines says who belongs to you. To take one off it: lunafold remove \"<name>\"")
	case len(args) == 2 && args[0] == "revoke":
		admin, err := e.adminToken(ctx, api, "revoke device "+args[1])
		if err != nil {
			return err
		}
		if _, err := api.WithToken(admin).Do(ctx, routerapi.Request{Method: http.MethodDelete, Path: "/v1/devices/" + url.PathEscape(args[1])}, nil); err != nil {
			return err
		}
		e.printf("device %s revoked\n", args[1])
		return nil
	}
	return usageError{"expected no arguments or revoke <deviceId>"}
}

// listed says whether this computer has a list of machines (trust.md §3).
func (e *Env) listed() bool { return signing.Open(e.paths().StateDir).Me() != "" }

// adminToken runs the device-authorization flow; the token lives only in this process's memory.
func (e *Env) adminToken(ctx context.Context, api *routerapi.Client, purpose string) (string, error) {
	flow := routerapi.AdminFlow{API: api, PollInterval: e.adminPoll, Show: func(r contract.AdminTokenRequest) {
		fmt.Fprintf(e.Stderr, "Approve this request on a signed-in Lunafold page:\n  %s\n  code: %s\n", r.VerifyURL, r.UserCode)
	}}
	tok, err := flow.Run(ctx, purpose)
	if err != nil {
		return "", err
	}
	return tok.Token, nil
}
