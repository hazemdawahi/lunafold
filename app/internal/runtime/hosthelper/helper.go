// Package hosthelper is the helper on an own machine's host (power.md §6): the three files the installer writes there,
// and how the runner asks it from its container: package hoststop, and the runner itself about its graphics card.
package hosthelper

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Dir is the control folder in the machine's container. Only root can enter it: the runner, never an agent
// (machine.md §1.2). The helper takes only what root wrote there.
const Dir = "/run/lunafold-host"

// maxAgeS is how old a request may be when the helper acts on it: less than the runner waits, so that nothing powers
// the host off once the runner has given up. The clock of both is the host's, in whole seconds.
const maxAgeS = contract.HostAnswerMs/1000 - 2

var (
	//go:embed host.sh
	script string
	//go:embed host.path
	pathUnit string
	//go:embed host.service
	serviceUnit string
)

// containerName is the installer's rule for --name.
var containerName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// File returns one piece of the helper for the container called name: "script", "path" or "service" (power.md §6.2).
// poweroff is HostFacts.PowerOffInside: "no", "yes" or "wakes:<card>"; restart says whether the helper may restart this
// host. The script keeps both, and no request can change them.
func File(kind, name, poweroff string, restart bool) (string, error) {
	text := map[string]string{"script": script, "path": pathUnit, "service": serviceUnit}[kind]
	if text == "" {
		return "", fmt.Errorf("unknown piece %q of the helper: script, path or service", kind)
	}
	if !containerName.MatchString(name) {
		return "", fmt.Errorf("invalid name %q: lowercase letters, digits, '_' and '-' only", name)
	}
	card, wakes := strings.CutPrefix(poweroff, "wakes:")
	if poweroff != "no" && poweroff != "yes" && !(wakes && contract.FieldCardName.Valid(card)) {
		return "", fmt.Errorf("invalid rule %q for the power-off: no, yes or wakes:<card>", poweroff)
	}
	allowRestart := "no"
	if restart {
		allowRestart = "yes"
	}
	return strings.NewReplacer(
		"@NAME@", name,
		"@POWEROFF@", poweroff,
		"@RESTART@", allowRestart,
		"@MAX_AGE_S@", strconv.Itoa(maxAgeS),
		"@ANSWER_S@", strconv.Itoa(contract.HostAnswerMs/1000),
		"@BUSY_LOAD_HUNDREDTHS@", strconv.Itoa(contract.HostBusyLoadHundredths),
		"@BUSY_GPU_PERCENT@", strconv.Itoa(contract.HostBusyGpuPercent),
	).Replace(text), nil
}

// Answer is what the helper said (power.md §6.3). Word is "idle", "busy" for these Reasons, "refused", "off": the
// host goes down now, "restarting": it goes down and starts again, or "asked": the unit of the graphics card looks.
type Answer struct {
	Word    string
	Reasons []string
}

// ErrNoHelper: this host has no helper, or it gave no answer within hostAnswerMs. Then it does nothing later either.
var ErrNoHelper = errors.New("no helper on this host")

// asking lets one request through at a time: the folder has room for one.
var asking = make(chan struct{}, 1)

// Ask puts a request into the control folder dir and waits for the answer. verb is "check", "poweroff", "restart" or "gpu"; when
// is what may keep the host on: "idle", anything else that runs there, or "any", only what might keep it from starting again.
// When ctx ends first, the request is taken back, and nothing happens. One that the helper has already cannot be: its
// answer is waited for all the same, because the host may be going down.
func Ask(ctx context.Context, dir, verb, when string) (Answer, error) {
	select {
	case asking <- struct{}{}:
		defer func() { <-asking }()
	case <-ctx.Done():
		return Answer{}, ctx.Err()
	}
	now := time.Now()
	id := contract.NewULID(now)
	request, result, draft := filepath.Join(dir, "request"), filepath.Join(dir, "result"), filepath.Join(dir, ".request")
	// Renamed, it is there at once and whole. It is not synced to the disk: it has no worth after a power cut.
	err := os.WriteFile(draft, fmt.Appendf(nil, "%s %d %s %s\n", verb, now.Unix(), id, when), 0o600)
	if err == nil {
		err = os.Rename(draft, request)
	}
	if err != nil {
		return Answer{}, fmt.Errorf("%w: %w", ErrNoHelper, err)
	}
	answer := func() (Answer, bool) {
		raw, _ := os.ReadFile(result)
		f := strings.Fields(string(raw))
		if len(f) < 2 || f[1] != id {
			return Answer{}, false
		}
		_ = os.Remove(result)
		return Answer{Word: f[0], Reasons: f[2:]}, true
	}
	limit, given := time.After(contract.HostAnswerMs*time.Millisecond), ctx.Done()
	for {
		if a, ok := answer(); ok {
			return a, nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-given:
			if os.Remove(request) == nil {
				return Answer{}, ctx.Err()
			}
			given = nil // the helper has it
		case <-limit:
			// Taken back, it is never acted on. If the helper has it already, it answered before maxAgeS or never will.
			_ = os.Remove(request)
			if a, ok := answer(); ok {
				return a, nil
			}
			return Answer{}, fmt.Errorf("%w: no answer in %d ms", ErrNoHelper, contract.HostAnswerMs)
		}
	}
}
