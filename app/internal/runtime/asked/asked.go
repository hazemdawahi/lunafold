// Package asked remembers the commands that this computer started on a server and that can wait there for the owner's yes to the
// .env values of their project (trust.md §12). The program that signs a start writes it down before the start goes out. So the
// project of a question is the one of that start, and never one that a server or the hub names.
package asked

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/ownfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// Start is state/asked/<jobId>.json (config.md §1).
type Start struct {
	V        int                    `json:"v"`
	JobID    string                 `json:"jobId"`
	DeviceID string                 `json:"deviceId"`
	Project  contract.ValuesProject `json:"project"`
	Name     string                 `json:"name"`            // the command's short name, never the command
	Agent    string                 `json:"agent,omitempty"` // who asked, "" for a person
	At       int64                  `json:"at"`
}

func dir(state string) string { return filepath.Join(state, "asked") }

// Keep writes a start down.
func Keep(state string, s Start) error {
	s.V = 1
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir(state), 0o700); err != nil {
		return err
	}
	return config.WriteFileAtomic(filepath.Join(dir(state), s.JobID+".json"), append(raw, '\n'), 0o600)
}

// List has the starts that nobody forgot, the oldest first.
func List(state string) (out []Start) {
	files, _ := os.ReadDir(dir(state))
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok {
			continue
		}
		var s Start
		if raw, err := ownfile.Read(filepath.Join(dir(state), f.Name())); err == nil && json.Unmarshal(raw, &s) == nil && s.JobID == id {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Start) int { return cmp.Or(cmp.Compare(a.At, b.At), strings.Compare(a.JobID, b.JobID)) })
	return out
}

// Forget ends the question about these starts for good: they are over, or the person said no.
func Forget(state string, starts ...Start) {
	for _, s := range starts {
		_ = os.Remove(filepath.Join(dir(state), s.JobID+".json"))
	}
}

// Look sorts the starts by the signed list of machines and the signed reports of the servers. waits wait for the yes. over need
// none any more. Any other start is still on its way or gets ready.
func Look(starts []Start, l contract.MachineList, said map[string]contract.ReportText, now int64) (waits, over []Start) {
	for _, s := range starts {
		if !Needs(l, s.DeviceID, s.Project) {
			over = append(over, s)
			continue
		}
		r, heard := said[s.DeviceID]
		i := slices.IndexFunc(r.Jobs, func(j contract.JobRef) bool { return j.JobID == s.JobID })
		late := s.At + contract.OrderValidMs + contract.TrustClockSlackMs // no machine takes the start after that
		switch {
		case i < 0:
			if heard && r.At > late || !heard && now > late+contract.JobReportMs {
				over = append(over, s)
			}
		case r.Jobs[i].Waits == "env" && r.Jobs[i].EndedAt == nil:
			waits = append(waits, s)
		case r.Jobs[i].Waits == "" || r.Jobs[i].EndedAt != nil:
			over = append(over, s)
		}
	}
	return waits, over
}

// Needs reports whether device is a server of the list that may not have the .env values of p.
func Needs(l contract.MachineList, device string, p contract.ValuesProject) bool {
	i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == device })
	return i >= 0 && l.Machines[i].Kind == contract.KindServer && !l.Machines[i].Values.All && !slices.Contains(l.Machines[i].Values.Only, p)
}
