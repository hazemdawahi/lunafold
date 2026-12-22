package machinepower

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// entry is one adopted machine in power.json: ids, the tool's path and the name of its sign-in, never a credential.
type entry struct {
	Plan contract.PowerPlan `json:"plan"`
	SignIn
}

// Known are the machines that this computer adopted, each with the hash of its plan.
func (r *Runner) Known() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	machines, _ := r.load()
	out := map[string]string{}
	for id, e := range machines {
		out[id] = e.Plan.Hash()
	}
	return out
}

// Update takes over what changed about an adopted server while it stayed the same server: its size, its local disks, its
// network at home. A plan of another server, or of a machine that this computer did not adopt, changes nothing.
func (r *Runner) Update(p contract.PowerPlan) error {
	if err := p.Check(); err != nil {
		return contract.PowerError{Class: contract.PowerFailed, Message: err.Error()}
	}
	return r.change(func(machines map[string]entry) {
		if e, ok := machines[p.MachineID]; ok && e.Plan.Hash() == p.Hash() {
			machines[p.MachineID] = entry{p, e.SignIn}
		}
	})
}

// Forget ends the adoption of a machine; its tag stays at the provider.
func (r *Runner) Forget(machineID string) error {
	return r.change(func(machines map[string]entry) { delete(machines, machineID) })
}

// adopted is a machine's entry when its plan is the one that planHash names.
func (r *Runner) adopted(machineID, planHash string) (entry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	machines, err := r.load()
	e, ok := machines[machineID]
	if err != nil || !ok || e.Plan.Check() != nil || e.Plan.MachineID != machineID || e.Plan.Hash() != planHash {
		return entry{}, contract.PowerError{Class: contract.PowerNotAdopted}
	}
	return e, nil
}

// load reads the file. One that is no JSON adopts nothing, and the next change writes it anew.
func (r *Runner) load() (map[string]entry, error) {
	raw, err := os.ReadFile(r.o.File)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]entry{}, nil
	}
	if err != nil {
		return nil, err
	}
	machines := map[string]entry{}
	if err := json.Unmarshal(raw, &machines); err != nil {
		r.o.Log.Warn("the file of adopted machines is broken", "err", err)
		return map[string]entry{}, nil
	}
	return machines, nil
}

func (r *Runner) change(fn func(map[string]entry)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	machines, err := r.load()
	if err == nil {
		fn(machines)
		var raw []byte
		if raw, err = json.MarshalIndent(machines, "", "  "); err == nil {
			err = config.WriteFileAtomic(r.o.File, raw, 0o600)
		}
	}
	if err != nil {
		return contract.PowerError{Class: contract.PowerFailed, Message: err.Error()}
	}
	return nil
}
