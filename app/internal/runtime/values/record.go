package values

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/config"
)

// record is what a machine keeps of one environment file, in a folder that only root reads (values.md §6.2).
type record struct {
	contract.ValuesFileRef
	// Taken is the highest version taken, by the device id that this machine had then: the router counts for each device.
	// It stays when the values are out, so that an old copy never comes back as a new one (values.md §6.4).
	Taken map[string]int64 `json:"taken"`
	// Given are the texts that may stand in the file: the one given last, and one whose write was cut.
	Given [][]byte `json:"given"`
	// Next is a newer text that is not known to stand there; nil: none.
	Next []byte `json:"next"`
	// Seen is the file as it stood there last. What it has besides the given text are the machine's own values.
	Seen []byte `json:"seen"`
	// Folder is the space's folder that the file was written to; "" before the first time.
	Folder string `json:"folder"`
	// Ended: the owner took the yes back, and the values are not out of the file yet.
	Ended bool `json:"ended,omitempty"`
	// Again is the last time for which the owner asked for the computer's values here (values.md §6.6), and Anew that the
	// machine's own ones are still to leave the file.
	Again int64 `json:"again,omitempty"`
	Anew  bool  `json:"anew,omitempty"`
}

// path is the file's place in its space.
func (r *record) path() string {
	if r.Root == "" {
		return r.Name
	}
	return r.Root + "/" + r.Name
}

// texts are all that the router gave of the file and that may stand in it.
func (r *record) texts() [][]byte { return append(r.Given[:len(r.Given):len(r.Given)], r.Next) }

// holds reports whether the router gave a text of the file. A record without one only remembers versions.
func (r *record) holds() bool { return len(r.Given) > 0 || r.Next != nil }

// fresh reports whether a version is new to this machine as this device: above the highest one taken, or that same one
// again after its values went out, since the owner said yes again. Never an older one.
func (r *record) fresh(deviceID string, version int64) bool {
	taken := r.Taken[deviceID]
	return version > taken || version == taken && !r.holds()
}

// empty takes everything but the versions, and what the owner asked for already, out of the record.
func (r *record) empty() {
	*r = record{ValuesFileRef: r.ValuesFileRef, Taken: r.Taken, Again: r.Again}
}

// records are a deployment's records, one file each.
type records struct{ dir string }

func (s records) file(f contract.ValuesFileRef) string {
	sum := sha256.Sum256([]byte(f.SpaceID + "\x00" + f.Root + "\x00" + f.Name))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:])+".json")
}

// load reads them all. What a cut write left beside them goes. A damaged one counts as lost: the router gives its file
// again.
func (s records) load() (map[contract.ValuesFileRef]*record, error) {
	out := map[contract.ValuesFileRef]*record{}
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		r, err := s.read(filepath.Join(s.dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if r != nil {
			out[r.ValuesFileRef] = r
		}
	}
	return out, nil
}

// get is the record of one file, an empty one when there is none.
func (s records) get(f contract.ValuesFileRef) (*record, error) {
	r, err := s.read(s.file(f))
	if r == nil && (err == nil || os.IsNotExist(err)) {
		return &record{ValuesFileRef: f}, nil
	}
	return r, err
}

// read reads one record's file and removes one that holds none.
func (s records) read(p string) (*record, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var r record
	if json.Unmarshal(data, &r) != nil || p != s.file(r.ValuesFileRef) || !r.holds() && len(r.Taken) == 0 {
		return nil, os.Remove(p)
	}
	return &r, nil
}

func (s records) save(r *record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(s.file(r.ValuesFileRef), data, 0o600)
}
