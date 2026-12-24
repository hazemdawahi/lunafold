//go:build linux

package daemon

import (
	"os"
	"path/filepath"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// spaceRefusal is why the linked folder at path is not synced on this computer, "" when it is
// (D-190). Its real path counts: a link into /mnt/c is on the Windows drive. A folder that cannot
// be resolved is the syncer's to report.
func spaceRefusal(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	return refusal(parseMountinfo(string(data)), real)
}

// spaceWarnings: doctor warns about places on Windows only (D-426).
func spaceWarnings(contract.LocalSpace, func(string) string) []SpaceWarning { return nil }
