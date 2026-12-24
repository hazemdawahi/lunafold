package hoststop

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/hostfacts"
)

// Facts is this server's report for the router (power.md §10.1), without programs: from what the installation found out,
// looked at again now. It takes up to three times hostFactsTimeoutMs, so it runs beside the start. On another server than
// the one of the installation, and without an installation that wrote it down, there is no plan and nothing is allowed.
func Facts(ctx context.Context, machineID string, env func(string) string) contract.PowerReport {
	return facts(ctx, machineID, env, places())
}

func facts(ctx context.Context, machineID string, env func(string) string, places hostfacts.Options) contract.PowerReport {
	var f contract.HostFacts
	raw, err := base64.RawURLEncoding.DecodeString(env("LUNAFOLD_HOST_FACTS"))
	ok := err == nil && json.Unmarshal(raw, &f) == nil && f.Provider != ""
	if ok {
		f, ok = hostfacts.Refresh(ctx, f, places)
	}
	if !ok {
		return contract.PowerReport{Provider: contract.HostOther, NoPlan: contract.NoPlanIDs}
	}
	r := contract.PowerReport{Provider: f.Provider, Restart: f.ComesBack && env("LUNAFOLD_HOST_RESTART") == "yes"}
	plan, no := contract.PowerPlanOf(machineID, f)
	if no != "" {
		r.NoPlan = no
		return r
	}
	rule := env("LUNAFOLD_HOST_POWEROFF")
	if f.Provider == contract.HostHome && rule == "no" && f.PowerOffInside(true) != "no" {
		r.NoPlan = contract.NoPlanNotSeen // no laptop of the owner's saw it on its own network (power.md §1.3)
		return r
	}
	r.Plan, r.PlanHash = &plan, plan.Hash()
	r.Off = rule != "no" && rule == f.PowerOffInside(strings.HasPrefix(rule, "wakes:"))
	return r
}
