package daemon

import (
	"context"
	"strings"
	"testing"
)

// A mount table as WSL 2 and a desktop Linux show it, in /proc/self/mountinfo's form.
const mountinfo = `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sdc rw
41 22 0:40 / /mnt/c rw,noatime - 9p C:\134 rw,aname=drvfs;path=C:\
42 22 0:41 / /mnt/nas rw - nfs4 nas:/export rw
43 22 0:42 / /home/me/remote rw,nosuid - fuse.sshfs me@host: rw
44 22 8:17 / /media/usb rw - exfat /dev/sdb1 rw
45 22 0:43 / /srv/data rw - btrfs /dev/sdd rw
46 22 0:44 / /tank rw - zfs tank rw
47 22 8:33 / /mnt/my\040disk rw - ntfs3 /dev/sde1 rw
48 22 0:45 / /srv/data rw - virtiofs share rw
`

// D-190: a linked folder on a Windows drive, a network or FUSE file system, a host's shared
// folder or a disk without Unix permissions is refused; ext4, btrfs and zfs are not. The longest
// mount point above the folder counts, and of two at one point the later one.
func TestSpaceRefusal(t *testing.T) {
	mounts := parseMountinfo(mountinfo)
	for _, c := range []struct{ path, want string }{
		{"/mnt/c/Users/me/proj", "Windows drive (9p at /mnt/c)"},
		{"/mnt/nas/proj", "network file system (nfs4 at /mnt/nas)"},
		{"/home/me/remote/proj", "FUSE file system (fuse.sshfs at /home/me/remote)"},
		{"/media/usb/proj", "without Unix permissions (exfat at /media/usb)"},
		{"/mnt/my disk/proj", "without Unix permissions (ntfs3 at /mnt/my disk)"},
		{"/srv/data/proj", "the virtual machine's host shares (virtiofs at /srv/data)"},
		{"/home/me/proj", ""},
		{"/mnt/cache/proj", ""},
		{"/tank/proj", ""},
	} {
		got := refusal(mounts, c.path)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.path, got, c.want)
		}
	}
	if got := refusal(parseMountinfo("45 22 0:43 / /srv/data rw - btrfs /dev/sdd rw\n"), "/srv/data/proj"); got != "" {
		t.Errorf("btrfs refused: %q", got)
	}
}

// The daemon does not sync a refused folder and says why in lunafold doctor (space_fs).
func TestDaemonSkipsARefusedFolder(t *testing.T) {
	e := newEnv(t)
	e.opts.SpaceFS = func(path string) string { return path + " is on a Windows drive (9p at /mnt/c)" }
	c, _ := e.start(t)
	ctx := context.Background()
	st, err := c.Status(ctx)
	if err != nil || len(st.Spaces) != 0 {
		t.Fatalf("status of a refused folder: %+v %v", st.Spaces, err)
	}
	checks, err := c.Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ch := range checks {
		found = found || ch.ID == "space_fs" && !ch.OK && ch.Severity == "error" && strings.Contains(ch.Message, "Windows drive")
	}
	if !found {
		t.Fatalf("no space_fs check: %+v", checks)
	}
}
