package daemon

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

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

// Why a folder of a Windows PC is not synced (D-426).
const (
	winNetwork = "%s is on a network drive (%s). Lunafold does not sync folders there: it is not told of changes made on " +
		"other computers. Keep the project on a disk of this PC, then link that folder"
	winWSL = "%s is inside WSL (%s). Lunafold on Windows does not sync folders there: it is not told when a Linux program " +
		"changes a file. Set up Lunafold in WSL and link the folder there, or keep the project on a disk of this PC"
	winCloud = "%s belongs to %s, which fetches a file when it is read and may take it off this disk at any time. Lunafold " +
		"does not sync folders there. Move the project out of it, for example to %s, then link that folder"
	winDisk = "%s is on a %s disk. Lunafold does not sync folders there: such a disk keeps neither lasting file IDs nor exact " +
		"times. Keep the project on an NTFS or ReFS disk, then link that folder"
	winDrive = "%s is a whole drive. Lunafold syncs a folder, not a drive. Keep your projects in one, for example %s, then " +
		"link it"
	winProfile = "%s holds your whole user profile, with the settings and secrets of every program. Lunafold does not sync " +
		"it. Keep your projects in a folder of their own, for example %s, then link that folder"
)

// windowsFolder is what Windows says of a linked folder.
type windowsFolder struct {
	path    string // as linked
	real    string // without links, junctions and drives that stand for a share or for another folder
	remote  bool   // on another computer, or in WSL
	system  string // the file system of its disk, such as NTFS; "" when Windows does not say
	cloud   string // the cloud program whose sync folder it is or is in; "" for none
	profile string // the user's profile folder
}

// windowsRefusal is why a folder of a Windows PC is not synced, "" when it is (D-426).
func windowsRefusal(f windowsFolder) string {
	projects := f.profile + `\dev`
	host, _, _ := strings.Cut(strings.TrimPrefix(f.real, `\\`), `\`)
	switch {
	case f.remote && (strings.EqualFold(host, "wsl.localhost") || strings.EqualFold(host, "wsl$")):
		return fmt.Sprintf(winWSL, f.path, f.real)
	case f.remote:
		return fmt.Sprintf(winNetwork, f.path, f.real)
	case f.cloud != "":
		return fmt.Sprintf(winCloud, f.path, f.cloud, projects)
	case f.system != "" && f.system != "NTFS" && f.system != "ReFS":
		return fmt.Sprintf(winDisk, f.path, f.system)
	case len(f.real) <= len(`C:\`):
		return fmt.Sprintf(winDrive, f.path, projects)
	case inWindowsFolder(f.profile, f.real):
		return fmt.Sprintf(winProfile, f.path, projects)
	}
	return ""
}

// inWindowsFolder reports whether the path p is dir or below it; Windows folds names.
func inWindowsFolder(p, dir string) bool {
	return strings.HasPrefix(strings.ToLower(p)+`\`, strings.ToLower(strings.TrimRight(dir, `\`))+`\`)
}

// SpaceWarning is what `lunafold doctor` warns about a folder that is synced.
type SpaceWarning struct{ Message, Fix string }

// windowsWarnings are the warnings about a folder of a Windows PC (D-426). guarded are the folders that
// controlled folder access guards; longest is the longest path in f, "" where long paths are on.
func windowsWarnings(f windowsFolder, guarded []string, longest string) []SpaceWarning {
	var out []SpaceWarning
	for _, g := range guarded {
		if inWindowsFolder(f.real, g) {
			out = append(out, SpaceWarning{
				Message: f.path + " is in " + g + ", which Windows' controlled folder access guards. While that is on, Windows may " +
					"keep Lunafold, your agent and git from changing files there",
				Fix: "keep your projects outside of it, for example in " + f.profile + `\dev, or allow the programs in Windows ` +
					"Security > Virus & threat protection > Ransomware protection"})
			break
		}
	}
	if n := len(utf16.Encode([]rune(longest))); n >= contract.WindowsPathWarnChars {
		out = append(out, SpaceWarning{
			Message: fmt.Sprintf("%s has %d characters. Long paths are off on this PC, so many programs cannot open it", longest, n),
			Fix: `in PowerShell as an administrator: New-ItemProperty -Path HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem ` +
				"-Name LongPathsEnabled -Value 1 -PropertyType DWORD -Force. Then restart the PC"})
	}
	return out
}

// SpaceWarnings are the warnings about those of spaces that are synced, for `lunafold doctor`.
// longest finds the longest path of a space; nil while the daemon is down.
func SpaceWarnings(spaces []contract.LocalSpace, longest func(spaceID string) string) []SpaceWarning {
	var out []SpaceWarning
	for _, s := range spaces {
		out = append(out, spaceWarnings(s, longest)...)
	}
	return out
}

// longestPath asks the syncer for a space's longest path. It answers between two rounds, so doctor
// waits doctorStepTimeout at most.
func (d *Daemon) longestPath(ctx context.Context) func(spaceID string) string {
	s, ok := d.Node.Syncer.(interface {
		LongestPath(ctx context.Context, ns string) string
	})
	if !ok {
		return nil
	}
	return func(spaceID string) string {
		ctx, cancel := context.WithTimeout(ctx, doctorStepTimeout)
		defer cancel()
		return s.LongestPath(ctx, spaceID)
	}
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

// warnings tell the owner's other screens which linked folders do not sync here. Why has a path of this computer in it, so
// only `lunafold doctor` says that.
func (d *Daemon) warnings() []contract.Warning {
	d.cmu.Lock()
	defer d.cmu.Unlock()
	var out []contract.Warning
	for _, s := range d.cfg.Spaces {
		if d.refused[s.SpaceID] != "" {
			out = append(out, contract.Warning{Code: contract.WarnUnsafePath, Message: "A linked folder does not sync on this computer. lunafold doctor says why.",
				Details: map[string]any{"spaceId": s.SpaceID, "rule": "refused_folder"}})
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
