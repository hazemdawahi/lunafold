package restore

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// Stays says why an environment file stays on the computer that has it (contracts/values.md §4.1).
var Stays = map[string]string{
	envfile.WhyTracked:    "git tracks it, and takes it along, readable at your hub",
	envfile.WhyTooLarge:   fmt.Sprintf("larger than %d KiB", contract.ValueFileMaxBytes>>10),
	envfile.WhyNotText:    "not a text file",
	envfile.WhyLink:       "a link",
	envfile.WhyUnreadable: "it cannot be read",
	envfile.WhyTooMany:    fmt.Sprintf("a project can have %d of them", contract.ValueFilesPerProjectMax),
}

// word is a name that may stand in a command to copy: a shell reads it as one word and does nothing with it. The router can
// send any other.
var word = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)

// ValuesLines says how many projects have their environment values on the computer me, and what the others wait for, in the
// words that the web app has too (contracts/values.md §10.6). They are numbers of projects, and the names of files that stay
// elsewhere, never one of a value. nil for an owner with one computer, for a hub that is older, and when no project has
// values. all: nothing is missing here.
func ValuesLines(view contract.ValuesView, me string, devices []contract.Device, now time.Time) (lines []string, all bool) {
	i := slices.IndexFunc(view.Computers, func(c contract.ValuesComputer) bool { return c.DeviceID == me })
	if i < 0 || len(view.Computers) < 2 || view.Computers[i].Projects == 0 {
		return nil, true
	}
	c := view.Computers[i]
	computer := func(id, removed string) string {
		for _, d := range devices {
			if d.DeviceID == id {
				removed = d.Name
			}
		}
		return name(removed, "another computer", 40)
	}
	count := func(n int64) string { return strconv.FormatInt(n, 10) }
	have := count(c.Here) + " of " + count(c.Projects) + " projects have their values."
	if c.Projects == 1 {
		have = count(c.Here) + " of 1 project has its values."
	}
	var coming, missing int64 // missing: another computer can send them
	for _, w := range c.Waits {
		switch w.Why {
		case contract.ValuesComing:
			coming += w.Projects
			missing += w.Projects
		case contract.ValuesOff, contract.ValuesOld:
			missing += w.Projects
		}
	}
	if c.Openable != nil { // the owner's key can, also what only a removed computer had
		missing = max(missing, *c.Openable)
	}
	switch {
	case c.Here >= c.Projects:
		return []string{have[:len(have)-1]}, true
	case missing > 0 && c.Apart == contract.ValuesManaged:
		return []string{"Managed by a company, so values stay away. To bring them, run there:", "lunafold values bring"}, false
	case missing > 0 && c.Apart == contract.ValuesShared:
		return []string{"Another person has admin rights here, so values stay away. To bring them, run there:", "lunafold values bring"}, false
	case missing > 0 && (c.Yes == nil || len(c.RefusedBy) > 0):
		return []string{count(missing) + verb(missing == 1, " project has", " projects have") + " values on your other computers."}, false
	case missing > 0 && c.HeldUntil != nil && time.UnixMilli(*c.HeldUntil).After(now):
		here := computer(me, "")
		if !word.MatchString(here) {
			here = me
		}
		return []string{"Values come at " + time.UnixMilli(*c.HeldUntil).In(now.Location()).Format("15:04") + ". This place is new to your computers.",
			"To bring them now, run on another of your computers:", "lunafold values allow " + here}, false
	}
	if coming > 0 {
		have += " " + count(coming) + verb(coming == 1, " is", " are") + " on the way."
	}
	lines = []string{have}
	for _, w := range c.Waits {
		n, by, one := count(w.Projects), computer(w.By, w.Name), w.Projects == 1
		switch w.Why {
		case contract.ValuesOff:
			lines = append(lines, n+verb(one, " waits", " wait")+" for "+by+" to be on")
		case contract.ValuesOld:
			lines = append(lines, n+verb(one, " waits", " wait")+" for "+by+" to update")
		case contract.ValuesGone:
			lines = append(lines, "Only "+by+" had the values of "+n+verb(one, " project.", " projects."))
		case contract.ValuesLater:
			lines = append(lines, n+verb(one, " has a newer value on ", " have newer values on ")+by)
		case contract.ValuesStays:
			lines = append(lines, n+verb(one, " has a file that stays on ", " have files that stay on ")+by)
			lines = append(lines, staying(view.Files, me, w.By)...)
		}
	}
	if c.Openable != nil && *c.Openable > 0 {
		lines = append(lines, count(*c.Openable)+" can come with Face ID")
	}
	return lines, false
}

// staying names the first files that the computer by keeps to itself and that me does not have.
func staying(files []contract.ValuesFile, me, by string) (lines []string) {
	more := 0
	for _, f := range files {
		switch {
		case f.Left == "" || f.By != by || slices.ContainsFunc(f.On, func(o contract.ValuesOn) bool { return o.DeviceID == me }):
		case len(lines) == maxNotes:
			more++
		case f.Left == envfile.WhyTracked && word.MatchString(f.Name):
			lines = append(lines, visible("Git has "+path.Join(f.Root, f.Name)+": run `git checkout -- "+f.Name+"` in "+cmp.Or(f.Root, "the linked folder")))
		default:
			lines = append(lines, visible(path.Join(f.Root, f.Name)+": "+cmp.Or(Stays[f.Left], "it is not sent")))
		}
	}
	if more > 0 {
		lines = append(lines, fmt.Sprintf("And %d more.", more))
	}
	return lines
}

// inOne are lines as sentences of one line, for a pipe. A command closes it.
func inOne(lines []string) string {
	out := slices.Clone(lines)
	for i, l := range out {
		if !strings.HasSuffix(l, ":") && !strings.HasPrefix(l, "lunafold ") {
			out[i] = end(l)
		}
	}
	return strings.Join(out, " ")
}
