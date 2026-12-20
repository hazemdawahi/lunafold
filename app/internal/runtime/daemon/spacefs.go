package daemon

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The kinds of file system a linked folder may not be on (D-190), and why.
const (
	fsWindowsDrive = "%s is on a Windows drive (%s at %s). Lunafold does not sync folders there: it is not told when a Windows " +
		"program changes a file, every file looks executable, and renames fail. Keep the project in the WSL file system: clone it " +
		"again under your home folder (or copy it with cp -r --no-preserve=mode,ownership), then link that folder"
	fsNetwork = "%s is on a network file system (%s at %s). Lunafold does not sync folders there: it is not told of changes " +
		"made on other computers. Keep the project on a local disk, then link that folder"
	fsFUSE = "%s is on a FUSE file system (%s at %s). Lunafold does not sync folders there: it is not told of changes made " +
		"behind the kernel's back, and renames can fail. Keep the project on a local disk, then link that folder"
	fsShared = "%s is in a folder the virtual machine's host shares (%s at %s). Lunafold does not sync folders there: it is " +
		"not told when the host changes a file. Keep the project on the virtual machine's own disk, then link that folder"
	fsNoPerms = "%s is on a disk without Unix permissions (%s at %s). Lunafold does not sync folders there: every file looks " +
		"executable. Keep the project on a Linux file system such as ext4, then link that folder"
)

// refusedFS maps each refused mount type to its message; every fuse.* type is FUSE too.
var refusedFS = map[string]string{
	"9p": fsWindowsDrive, "drvfs": fsWindowsDrive,
	"nfs": fsNetwork, "nfs4": fsNetwork, "cifs": fsNetwork, "smb3": fsNetwork, "smbfs": fsNetwork, "afs": fsNetwork,
	"ceph": fsNetwork, "glusterfs": fsNetwork, "lustre": fsNetwork, "ncpfs": fsNetwork, "davfs": fsNetwork,
	"fuse": fsFUSE, "fuseblk": fsFUSE,
	"virtiofs": fsShared, "vboxsf": fsShared, "prl_fs": fsShared,
	"vfat": fsNoPerms, "msdos": fsNoPerms, "exfat": fsNoPerms, "ntfs": fsNoPerms, "ntfs3": fsNoPerms,
}

type mount struct{ point, fstype string }

// parseMountinfo reads /proc/self/mountinfo: the mount point is field 5, the type follows "-".
func parseMountinfo(data string) []mount {
	var out []mount
	for _, line := range strings.Split(data, "\n") {
		f := strings.Fields(line)
		sep := slices.Index(f, "-")
		if sep < 6 || sep+1 >= len(f) {
			continue
		}
		out = append(out, mount{point: unescapeMount(f[4]), fstype: f[sep+1]})
	}
	return out
}

// unescapeMount undoes the kernel's octal escapes (\040 is a space).
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// refusal is why a linked folder whose real path is path is not synced on these mounts, "" when it
// is (D-190). Its mount is the longest mount point at or above it; of two at one point the later
// line, mounted on top, counts.
func refusal(mounts []mount, path string) string {
	best := -1
	for i, m := range mounts {
		under := m.point == "/" || path == m.point || strings.HasPrefix(path, m.point+"/")
		if under && (best < 0 || len(m.point) >= len(mounts[best].point)) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	m := mounts[best]
	msg, refused := refusedFS[m.fstype]
	if !refused && strings.HasPrefix(m.fstype, "fuse.") {
		msg, refused = fsFUSE, true
	}
	if !refused {
		return ""
	}
	return fmt.Sprintf(msg, path, m.fstype, m.point)
}

// checkSpaces records which spaces are refused and logs each new refusal once. The laptop only:
// the machine's folders may be on other file systems (D-190).
func (d *Daemon) checkSpaces(spaces []contract.LocalSpace) {
	check := d.opts.SpaceFS
	if check == nil {
		check = spaceRefusal
	}
	refused := map[string]string{}
	for _, s := range spaces {
		if msg := check(s.Path); msg != "" {
			refused[s.SpaceID] = msg
		}
	}
	d.cmu.Lock()
	old := d.refused
	d.refused = refused
	d.cmu.Unlock()
	for id, msg := range refused {
		if old[id] != msg {
			d.log.Error("linked folder not synced", "spaceId", id, "reason", msg)
		}
	}
}

// SpaceRefusals lists why each of spaces is not synced on this computer (D-190), for
// `lunafold doctor` while the daemon is down.
func SpaceRefusals(spaces []contract.LocalSpace) []string {
	var out []string
	for _, s := range spaces {
		if msg := spaceRefusal(s.Path); msg != "" {
			out = append(out, msg)
		}
	}
	return out
}

// refusals lists the messages of the refused spaces (lunafold doctor, space_fs).
func (d *Daemon) refusals() []string {
	d.cmu.Lock()
	defer d.cmu.Unlock()
	out := make([]string, 0, len(d.refused))
	for _, msg := range d.refused {
		out = append(out, msg)
	}
	slices.Sort(out)
	return out
}
