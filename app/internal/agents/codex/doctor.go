package codex

import (
	"context"

	"golang.org/x/mod/semver"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// DoctorChecks are the part of `lunafold doctor` that this adapter answers: its program and codex-acp. There are none on a
// computer without Codex.
func (a *Adapter) DoctorChecks(ctx context.Context) []contract.DoctorCheck {
	program, err := a.program()
	if err != nil {
		return nil
	}
	check := func(id, good, bad, fix string) contract.DoctorCheck {
		if bad == "" {
			return contract.DoctorCheck{ID: id, OK: true, Severity: "info", Message: good}
		}
		return contract.DoctorCheck{ID: id, Severity: "error", Message: bad, Fix: &fix}
	}
	bad := ""
	v, err := a.version(ctx, program)
	switch {
	case err != nil:
		bad = "Codex did not say its version."
	case semver.Compare("v"+v, "v"+contract.CodexMinVersion) < 0:
		bad = "Codex " + v + " is older than " + contract.CodexMinVersion + "."
	}
	out := []contract.DoctorCheck{check("codex_version", "Codex "+v+".", bad, "Update Codex.")}
	if bad = ""; !a.adapterInstalled() {
		bad = "codex-acp " + contract.CodexAcpVersion + " is not installed at " + a.o.AdapterPrefix + "."
	}
	return append(out, check("codex_acp", "codex-acp "+contract.CodexAcpVersion+".", bad, `Run "lunafold setup --adapter".`))
}
