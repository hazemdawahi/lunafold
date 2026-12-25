package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
)

// Folder trust at the device (agents.md §3.9, D-344 to D-346, D-348): the device lists what a session folder's own files
// can run, on its own disk, and starts an agent there only when that list is trusted.

// folderTrust lists the session's folder on this device, for the owner's pick of the session.
func (s *session) folderTrust(ctx context.Context) (contract.FolderTrust, error) {
	root, ok := s.e.spaceRoot(s.spaceID)
	if !ok {
		root = s.cwdAbs
	}
	s.mu.Lock()
	picked := s.picked
	s.mu.Unlock()
	return s.ag.Adapter.FolderTrust(ctx, root, s.cwdAbs, picked)
}

// trusted reports whether an agent of the session may start on the folder's files as they are now.
func (s *session) trusted(ctx context.Context) bool {
	ft, err := s.folderTrust(ctx)
	s.mu.Lock()
	grant := s.grantTrust
	s.mu.Unlock()
	return err == nil && s.e.trustStarts(ft, grant)
}

// trustStarts decides whether an agent may start in a folder that lists ft: where the agent's own trust counts, or when
// every item is trusted (none listed included). The device decides on its own disk, so a router can widen nothing a
// laptop runs beyond the digests of its records, which come from a laptop's own lists.
func (e *Engine) trustStarts(ft contract.FolderTrust, grant *contract.TrustGrant) bool {
	return e.agentTrustCounts(ft, grant) || len(e.untrusted(ft, grant)) == 0
}

// agentTrusts reports whether ag itself trusts the folder of a new session, whatever else this device asks its owner.
func (e *Engine) agentTrusts(ctx context.Context, ag Agent, m *contract.SessionCreateMsg, mode string) bool {
	root, ok := e.spaceRoot(m.SpaceID)
	if a, adds := ag.Adapter.(interface {
		AgentTrusts(ctx context.Context, rootAbs, cwdAbs, picked string) bool
	}); adds {
		return ok && a.AgentTrusts(ctx, root, cwdAbs(root, m.Cwd), mode)
	}
	ft, err := ag.Adapter.FolderTrust(ctx, root, cwdAbs(root, m.Cwd), mode)
	return ok && err == nil && ft.AgentTrusted
}

// agentTrustCounts reports whether the agent's own trust of the folder decides: always on a laptop, where the owner's
// terminal runs the same files; on a machine, where it is the laptop's synced flag, only while the router holds no
// record of the folder (the first time).
func (e *Engine) agentTrustCounts(ft contract.FolderTrust, grant *contract.TrustGrant) bool {
	return ft.AgentTrusted && (e.d.Role != contract.DeviceMachine || grant == nil || !grant.Known)
}

// untrusted are the items that neither the router's records nor an answer the owner gave here covers.
func (e *Engine) untrusted(ft contract.FolderTrust, grant *contract.TrustGrant) []contract.TrustItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	rules := e.ownRulesLocked()
	return slices.DeleteFunc(grant.Uncovered(ft.Items), func(it contract.TrustItem) bool { return slices.Contains(rules, it.Digest) })
}

// waitForTrust reports that the agent of a granted session was not started, since its folder lists commands nobody
// trusted (D-348): the router keeps the list, the session waits as paused(trust_needed) and the owner's tap grants it
// again. The error is for a router that did not take the message: a session.error stops the session there, where a mere
// release would grant it again at once. With no router the release waits for it, and its next grant lists the folder again.
func (s *session) waitForTrust(ctx context.Context, ft contract.FolderTrust) error {
	res, err := contract.CallResult[contract.SessionTrustNeededResult](ctx, s.e.d.Router, &contract.SessionTrustNeededMsg{SessionID: s.id, Epoch: s.currentEpoch(), Trust: ft})
	if err == nil && res.Paused || contract.IsCode(err, contract.CodeUnavailable) {
		return nil
	}
	return contract.NewError(contract.CodeTrustRequired, trustRequiredText)
}

// trustRequired is the refusal of a folder that lists ft (stream.md §5).
func trustRequired(ft contract.FolderTrust) error {
	return contract.NewError(contract.CodeTrustRequired, trustRequiredText).
		WithDetails(map[string]any{"items": ft.Items, "agentTrusted": ft.AgentTrusted})
}

const trustRequiredText = "The folder's own files can run commands that you have not trusted, so the session did not start."

// noteTrust shows one canonical notice when a cut reply that this device continues runs commands of its folder that
// nobody trusted here (D-345): a reply that moves never waits for trust, its files ran with it where it was cut. The key
// is the news itself, so a session says the same thing once. Values that nobody allowed here are no such command: they are
// just not there, which the session says too, and its next prompt asks (values.md §6.5). So it asks about a project that this
// machine does not make ready yet (environment.md §10.4).
func (s *session) noteTrust(ctx context.Context) {
	e := s.e
	ft, err := s.folderTrust(ctx)
	if err != nil {
		e.log.Warn("folder trust not read", "sessionId", s.id, "code", string(contract.CodeOf(err)))
		return
	}
	s.mu.Lock()
	grant, epoch := s.grantTrust, s.epoch
	s.mu.Unlock()
	if e.trustStarts(ft, grant) {
		return
	}
	all := e.untrusted(ft, grant)
	values := func(it contract.TrustItem) bool { return it.Group == contract.TrustValues }
	news := slices.DeleteFunc(slices.Clone(all), func(it contract.TrustItem) bool { return values(it) || it.Group == contract.TrustSetup })
	if len(news) > 0 {
		notice, _ := contract.Marshal(map[string]string{"sessionUpdate": "notice", "severity": "info", "title": contract.TrustNoticeTitle, "description": contract.TrustSummary(news) + "."})
		_ = e.emit(ctx, s.id, epoch, e.event("notice:trust:"+digestKey(news), &contract.AcpUpdateData{Update: notice, Source: "runner"}))
	}
	if slices.ContainsFunc(all, values) {
		s.noteValues(ctx, "Nobody asked you about them for this machine yet. Your next message does.")
	}
	if len(news) < len(all) {
		s.asksNext()
	}
}

func digestKey(items []contract.TrustItem) string {
	var digests []string
	for _, it := range items {
		digests = append(digests, it.Digest)
	}
	slices.Sort(digests)
	return contract.SHA256Hex([]byte(strings.Join(digests, "\n")))[:16]
}

// ---- the owner's own allow rules ----

// An answer such as "Yes, and don't ask again for npm test" makes the agent write an allow rule into the folder's own
// settings, which a listing finds. The rule is the owner's, so this device remembers its digest and never asks about it.

func (e *Engine) ownRulesPath() string { return filepath.Join(e.d.StateDir, "own-rules.json") }

// ownRulesLocked are the digests of those rules, oldest first; e.mu is held.
func (e *Engine) ownRulesLocked() []string {
	if e.ownRules == nil {
		e.ownRules = []string{}
		if e.d.StateDir != "" {
			if data, err := os.ReadFile(e.ownRulesPath()); err == nil && json.Unmarshal(data, &e.ownRules) != nil {
				e.ownRules = []string{} // unreadable: those rules are asked about once
			}
		}
	}
	return e.ownRules
}

// rules are the allow rules and folders that the session folder's files hold now, by digest; nil where nothing there is
// ever asked about, or it cannot be read.
func (s *session) rules(ctx context.Context) map[string]bool {
	ft, err := s.folderTrust(ctx)
	if err != nil || ft.AgentTrusted && s.e.d.Role == contract.DeviceLaptop {
		return nil
	}
	out := map[string]bool{}
	for _, it := range ft.Items {
		if it.Group == contract.TrustApprovals {
			out[it.Digest] = true
		}
	}
	return out
}

// learnRules remembers the rules that appear in the folder's settings after an allow_always answer; before are the ones
// that stood there ahead of it. The agent writes them once it has the answer.
func (s *session) learnRules(before map[string]bool) {
	e := s.e
	ctx := context.WithoutCancel(e.runCtx())
	for _, d := range []time.Duration{agentFollowUp / 15, agentFollowUp / 5, agentFollowUp * 3 / 5} {
		if e.sleep(ctx, d) != nil {
			return
		}
		var fresh []string
		for digest := range s.rules(ctx) {
			if !before[digest] {
				fresh = append(fresh, digest)
			}
		}
		if len(fresh) > 0 {
			e.keepRules(fresh)
			return
		}
	}
}

func (e *Engine) keepRules(digests []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := append(slices.Clone(e.ownRulesLocked()), digests...)
	e.ownRules = list[max(0, len(list)-contract.TrustGrantItemsMax):]
	if e.d.StateDir == "" {
		return
	}
	data, _ := json.Marshal(e.ownRules)
	p := e.ownRulesPath()
	if err := os.WriteFile(p+".tmp", data, 0o600); err != nil {
		e.log.Warn("the owner's allow rules not kept", "error", err.Error())
		return
	}
	_ = ownfile.Replace(p+".tmp", p)
}

// ---- the lists of a laptop ----

// folder is a session folder of a space, for one kind of agent: each has its own list and its own trust.
type folder struct{ agent, spaceID, cwd string }

// readLists lists the folders of regs that the agent itself trusts on this laptop (D-345): with the lists on its
// registrations (attachLists) the router's record follows what the owner changes there, and a server asks only about
// what a server or the web changed. It takes at most trustListMaxPercent of the time, and is false when it is not due yet.
func (e *Engine) readLists(ctx context.Context, regs []contract.SessionRegistration) bool {
	e.mu.Lock()
	due := e.d.Role == contract.DeviceLaptop && !e.now().Before(e.listsDue)
	e.mu.Unlock()
	if !due {
		return false
	}
	start, lists := time.Now(), map[folder]*contract.FolderTrust{}
	for _, r := range regs {
		k := folder{r.Agent, r.SpaceID, r.Cwd}
		root, ok := e.spaceRoot(k.spaceID)
		ad, here := e.AdapterOf(r.Agent)
		if _, read := lists[k]; read || !ok || !here {
			continue
		}
		lists[k] = nil
		if ft, err := ad.FolderTrust(ctx, root, cwdAbs(root, k.cwd), ""); err == nil && ft.AgentTrusted {
			lists[k] = &ft
		}
	}
	e.mu.Lock()
	e.lists, e.listsDue = lists, e.now().Add(time.Since(start)*100/contract.TrustListMaxPercent)
	e.mu.Unlock()
	return true
}

// attachLists is regs with the last list of each folder on the newest registration of a session there.
func (e *Engine) attachLists(regs []contract.SessionRegistration) []contract.SessionRegistration {
	e.mu.Lock()
	lists := e.lists
	e.mu.Unlock()
	regs = slices.Clone(regs)
	newest := map[folder]int{}
	for i, r := range regs {
		k := folder{r.Agent, r.SpaceID, r.Cwd}
		if j, ok := newest[k]; lists[k] != nil && (!ok || r.UpdatedAt > regs[j].UpdatedAt) {
			newest[k] = i
		}
	}
	for k, i := range newest {
		regs[i].Trust = lists[k]
	}
	return regs
}
