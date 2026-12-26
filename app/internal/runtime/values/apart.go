package values

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// Apart finds out whether somebody else could read what the owner's other computers send here (values.md §10.4): a company
// that manages this computer, or another person with admin rights. What cannot be found out before ctx ends counts as neither.
func Apart(ctx context.Context) contract.ValuesApart {
	company := make(chan bool, 1)
	go func() { company <- managed(ctx) }() // at the same time: a program that hangs keeps no other one from its answer
	other := shared(ctx)
	switch {
	case <-company:
		return contract.ValuesManaged
	case other:
		return contract.ValuesShared
	}
	return ""
}

// askGrace is for a program that is over while something it started keeps its output open.
const askGrace = time.Second

// ask is what a program of the system says; "" when it is not there or fails.
func ask(ctx context.Context, name string, args ...string) string {
	file, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	out, err := proc.Output(ctx, askGrace, os.Environ(), file, args...)
	if err != nil {
		return ""
	}
	return string(out)
}

// saysYes reports whether a line "<name> : <yes>" of a status stands in out, in any case.
func saysYes(out string, names ...string) bool {
	for line := range strings.Lines(out) {
		what, says, _ := strings.Cut(strings.ToLower(line), ":")
		for _, n := range names {
			if strings.TrimSpace(what) == n && strings.HasPrefix(strings.TrimSpace(says), "yes") {
				return true
			}
		}
	}
	return false
}

// macAdmins reads two answers of dscl: the members of the group admin, and all accounts with their numbers. It reports
// whether one is a person's, from 501 on, and not me.
func macAdmins(group, accounts string, me int) bool {
	_, members, ok := strings.Cut(group, "GroupMembership:")
	if !ok {
		return false
	}
	ids := map[string]int{}
	for line := range strings.Lines(accounts) {
		if f := strings.Fields(line); len(f) == 2 {
			ids[f[0]], _ = strconv.Atoi(f[1])
		}
	}
	for _, name := range strings.Fields(members) {
		if id := ids[name]; id > 500 && id != me {
			return true
		}
	}
	return false
}

// linuxAdmins does so with /etc/group and /etc/passwd: an account of a person has a number from 1000 on and a shell to sign
// in with, and is in a group that sudo lets do everything, by its list or as its own group.
func linuxAdmins(group, passwd string, me int) bool {
	members, groups := map[string]bool{}, map[string]bool{}
	for line := range strings.Lines(group) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 4 || f[0] != "sudo" && f[0] != "wheel" && f[0] != "admin" {
			continue
		}
		groups[f[2]] = true
		for _, name := range strings.Split(f[3], ",") {
			members[name] = true
		}
	}
	for line := range strings.Lines(passwd) {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 7 || !members[f[0]] && !groups[f[3]] {
			continue
		}
		id, err := strconv.Atoi(f[2])
		if err == nil && id >= 1000 && id < 65534 && id != me && !strings.HasSuffix(f[6], "/nologin") && !strings.HasSuffix(f[6], "/false") {
			return true
		}
	}
	return false
}
