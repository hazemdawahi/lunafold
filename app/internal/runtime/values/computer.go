package values

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// API is the part of the router that a computer needs (routerapi.Client).
type API interface {
	Values(ctx context.Context) (contract.ValuesView, error)
	PutValuesFile(ctx context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error)
	Devices(ctx context.Context) ([]contract.Device, error)
}

// Computer seals the environment files of this computer's projects for the machines whose keys it knows
// (values.md §3.3, §4).
type Computer struct {
	API API
	// Dir is ~/.lunafold: seal-keys.json holds the pinned keys, state/values.json what was sent or seen.
	Dir string
	// DeploymentID and DeviceID are this computer's hub and its own id there.
	DeploymentID string
	DeviceID     string
	Now          func() time.Time
}

// Report says what Send did: names of files and machines, and counts, never a value.
type Report struct {
	Project contract.ValuesProject
	// Machines are all of the deployment's, with what this computer knows of their keys. It seals for the known ones.
	Machines []MachineReport
	Files    []FileReport
	Left     []envfile.Left
	// Cut: the project has more files and folders than were looked at.
	Cut bool
}

// MachineReport is a machine and what this computer knows of its key.
type MachineReport struct {
	DeviceID, Name string
	Key            KeyState
}

// FileReport is one environment file: how many values it has, and the outcome for each machine by its device id.
type FileReport struct {
	Name     string
	Values   int
	Outcomes map[string]Outcome
}

// Outcome is what became of a file for one machine.
type Outcome string

const (
	// Sent: the router has a new copy.
	Sent Outcome = "sent"
	// Same: the router has this computer's copy already.
	Same Outcome = "same"
	// Other: the router has a copy from another computer, and the file here did not change since this one first saw it.
	Other Outcome = "other"
	// Refused: another copy came first twice, or the machine's key changed just now.
	Refused Outcome = "refused"
)

// WhyInner is why a file is left out that was sent under a project inside this one before (values.md §4.4).
const WhyInner = "inner"

// ErrOldHub: the router is from before environment values.
var ErrOldHub = errors.New("your hub is older than this Lunafold and cannot take environment values: update it")

// Send finds the environment files of the folder's project, a path in the space, and seals each for every machine whose key
// this computer knows (values.md §4). The latest edit wins, and a copy that this computer has not seen is never replaced.
func (c *Computer) Send(ctx context.Context, space contract.LocalSpace, folder string) (Report, error) {
	dir, err := os.OpenRoot(space.Path)
	if err != nil {
		return Report{}, err
	}
	defer dir.Close()
	root, err := envfile.ProjectRoot(dir, folder)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Project: contract.ValuesProject{SpaceID: space.SpaceID, Root: root}}
	found, left, cut, err := envfile.Find(ctx, dir, root)
	if err != nil {
		return rep, err
	}
	rep.Left, rep.Cut = left, cut
	keys, err := c.readPins()
	if err != nil {
		return rep, err
	}
	view, err := c.API.Values(ctx)
	if contract.IsCode(err, contract.CodeNotFound) {
		err = ErrOldHub
	}
	if err != nil {
		return rep, err
	}
	devices, err := c.API.Devices(ctx)
	if err == nil {
		err = c.forget(&keys, devices)
	}
	if err != nil {
		return rep, err
	}
	var known []contract.Device
	for _, d := range devices {
		if d.Kind != contract.DeviceMachine || d.RevokedAt != nil {
			continue
		}
		state := keys.state(d)
		rep.Machines = append(rep.Machines, MachineReport{d.DeviceID, d.Name, state})
		if state == KeyKnown {
			known = append(known, d)
		}
	}
	s := c.readSeen()
	for _, f := range found {
		ref := contract.ValuesFileRef{ValuesProject: rep.Project, Name: f.Name}
		if s.inner(ref, view) {
			rep.Left = append(rep.Left, envfile.Left{Name: f.Name, Why: WhyInner})
			continue
		}
		if !slices.Contains(s.Projects, rep.Project) {
			s.Projects = append(s.Projects, rep.Project)
		}
		out, err := c.sendFile(ctx, &s, view, ref, f, known)
		if err != nil {
			return rep, errors.Join(err, c.saveSeen(s))
		}
		rep.Files = append(rep.Files, FileReport{Name: f.Name, Values: len(f.Names), Outcomes: out})
	}
	return rep, c.saveSeen(s)
}

// sendFile decides for each machine whether its copy is sent (the table of values.md §4.4), and once more for those where
// another copy came first.
func (c *Computer) sendFile(ctx context.Context, s *seen, view contract.ValuesView, ref contract.ValuesFileRef, f envfile.Found, machines []contract.Device) (map[string]Outcome, error) {
	sum := sha256.Sum256(f.Text)
	text, names, out := hex.EncodeToString(sum[:]), envfile.Listed(f.Names), map[string]Outcome{}
	for again := false; ; again = true {
		var file contract.ValuesFile // what the router has of it
		i := slices.IndexFunc(view.Files, func(v contract.ValuesFile) bool { return v.ValuesFileRef == ref })
		if i >= 0 {
			file = view.Files[i]
		}
		var copies []contract.SealedCopy
		for _, d := range machines {
			var held contract.ValuesCopy
			if j := slices.IndexFunc(file.Copies, func(h contract.ValuesCopy) bool { return h.To == d.DeviceID }); j >= 0 {
				held = file.Copies[j]
			}
			last, looked := s.text(ref, d.DeviceID)
			has := held.SealKey != nil && *held.SealKey == d.SealKey
			// The file is as this computer remembers it, or it finds another one's copy for the first time.
			if same := looked && last == text || !looked && held.By != c.DeviceID; has && same {
				if out[d.DeviceID] = Same; held.By != c.DeviceID {
					out[d.DeviceID] = Other
				}
				s.note(ref, d, held.Version, text)
				continue
			}
			version := s.next(ref, d, held.Version)
			sealed, err := contract.Seal(d.SealKey, contract.EnvSealContext(c.DeploymentID, d.DeviceID, ref, version), f.Text)
			if err != nil {
				return nil, err
			}
			copies = append(copies, contract.SealedCopy{To: d.DeviceID, SealKey: d.SealKey, Version: version, Replaces: held.Version, Sealed: sealed})
			out[d.DeviceID] = Refused // until the router says otherwise
		}
		requests := slices.Collect(slices.Chunk(copies, contract.ValueCopiesPerRequestMax))
		if len(copies) == 0 && (i < 0 || file.By == c.DeviceID && !slices.Equal(file.Names, names)) {
			requests = [][]contract.SealedCopy{{}} // the names alone
		}
		stale := map[string]bool{}
		for _, part := range requests {
			res, err := c.API.PutValuesFile(ctx, contract.PutValuesFileRequest{ValuesFileRef: ref, Names: names, Copies: part})
			if err != nil {
				return nil, err
			}
			for _, r := range res.Copies {
				i := slices.IndexFunc(machines, func(d contract.Device) bool { return d.DeviceID == r.To })
				if stale[r.To] = r.Status == contract.CopyStale; r.Status == contract.CopyStored && out[r.To] == Refused && i >= 0 {
					out[r.To] = Sent
					s.note(ref, machines[i], r.Version, text)
				}
			}
		}
		machines = slices.DeleteFunc(slices.Clone(machines), func(d contract.Device) bool { return !stale[d.DeviceID] })
		if len(machines) == 0 || again {
			return out, nil
		}
		var err error
		if view, err = c.API.Values(ctx); err != nil {
			return nil, err
		}
	}
}

// seen is state/values.json: what this computer last sent or saw. It holds places, versions and hashes, and losing it only
// makes the computer look again.
type seen struct {
	Version int `json:"version"` // 1
	// Projects are all that were ever sent. Ids of spaces and devices are never used twice, so another hub's do no harm.
	Projects []contract.ValuesProject `json:"projects"`
	Copies   []seenCopy               `json:"copies"`
}

// seenCopy is a copy at the router, the machine's key it was for, and the SHA-256 of the text that this computer had then.
type seenCopy struct {
	contract.ValuesFileRef
	To      string `json:"to"`
	SealKey string `json:"sealKey"`
	Version int64  `json:"version"`
	Text    string `json:"sha256"`
}

func (c *Computer) seenFile() string { return filepath.Join(c.Dir, "state", "values.json") }

func (c *Computer) readSeen() seen {
	var s seen
	data, err := os.ReadFile(c.seenFile())
	if err != nil || json.Unmarshal(data, &s) != nil || s.Version != 1 {
		return seen{Version: 1}
	}
	return s
}

func (c *Computer) saveSeen(s seen) error {
	data, err := contract.Marshal(s)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(c.seenFile(), data, 0o600)
}

func (s *seen) find(f contract.ValuesFileRef, to string) int {
	return slices.IndexFunc(s.Copies, func(c seenCopy) bool { return c.ValuesFileRef == f && c.To == to })
}

func (s *seen) text(f contract.ValuesFileRef, to string) (sum string, ok bool) {
	if i := s.find(f, to); i >= 0 {
		return s.Copies[i].Text, true
	}
	return "", false
}

// next is the version of the next copy for a machine: one above the router's, or above the last one that this computer sent
// or saw for the machine's present key when that is higher. A router whose storage came back from an earlier time would else
// count up again through versions that the machine has taken, which it ignores (values.md §4.4).
func (s *seen) next(f contract.ValuesFileRef, d contract.Device, held int64) int64 {
	if i := s.find(f, d.DeviceID); i >= 0 && s.Copies[i].SealKey == d.SealKey {
		held = max(held, s.Copies[i].Version)
	}
	return held + 1
}

func (s *seen) note(f contract.ValuesFileRef, d contract.Device, version int64, text string) {
	c := seenCopy{f, d.DeviceID, d.SealKey, s.next(f, d, version) - 1, text}
	if i := s.find(f, d.DeviceID); i >= 0 {
		s.Copies[i] = c
	} else {
		s.Copies = append(s.Copies, c)
	}
}

// inner reports whether the file belongs to a project inside its own that was sent before, from here or from another
// computer: a machine that writes in the space can delete the inner project's .git (values.md §4.4).
func (s *seen) inner(f contract.ValuesFileRef, view contract.ValuesView) bool {
	projects := slices.Clone(s.Projects)
	for _, v := range view.Files {
		projects = append(projects, v.ValuesProject)
	}
	r := record{ValuesFileRef: f}
	return slices.ContainsFunc(projects, func(p contract.ValuesProject) bool {
		return p.SpaceID == f.SpaceID && len(p.Root) > len(f.Root) && strings.HasPrefix(r.path(), p.Root+"/")
	})
}
