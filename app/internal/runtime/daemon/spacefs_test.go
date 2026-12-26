package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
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
	if w := st.Warnings; len(w) != 1 || w[0].Code != contract.WarnUnsafePath || w[0].Details["rule"] != "refused_folder" || w[0].Details["spaceId"] == "" ||
		w[0].Details["path"] != nil || strings.Contains(w[0].Message, "/") {
		t.Fatalf("warnings of a refused folder: %+v", w)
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

// D-426: what a Windows PC does not sync, and why. Where the folder really is counts.
func TestWindowsRefusal(t *testing.T) {
	const profile = `C:\Users\sam`
	for _, c := range []struct {
		name string
		f    windowsFolder
		want string
	}{
		{"a folder of the user", windowsFolder{real: `C:\Users\sam\dev`, system: "NTFS"}, ""},
		{"another disk", windowsFolder{real: `D:\work`, system: "NTFS"}, ""},
		{"a Dev Drive", windowsFolder{real: `E:\src`, system: "ReFS"}, ""},
		{"a file system Windows does not name", windowsFolder{real: `R:\dev`}, ""},
		{"Documents", windowsFolder{real: `C:\Users\sam\Documents\dev`, system: "NTFS"}, ""},
		{"a name like the profile's", windowsFolder{real: `C:\Users\sam2`, system: "NTFS"}, ""},

		{"a share", windowsFolder{path: `\\nas\code`, real: `\\nas\code`, remote: true}, `network drive (\\nas\code)`},
		{"a mapped drive", windowsFolder{path: `Z:\code`, real: `\\nas\share\code`, remote: true}, `Z:\code is on a network drive (\\nas\share\code)`},
		{"a mapped drive that is away", windowsFolder{path: `Z:\code`, real: `Z:\code`, remote: true}, `network drive (Z:\code)`},
		{"WSL", windowsFolder{real: `\\wsl.localhost\Ubuntu\home\sam\dev`, remote: true}, "inside WSL"},
		{"WSL by its old name", windowsFolder{real: `\\WSL$\Ubuntu\home\sam`, remote: true}, "inside WSL"},
		{"FAT", windowsFolder{real: `F:\dev`, system: "FAT32"}, "a FAT32 disk"},
		{"exFAT", windowsFolder{real: `F:\dev`, system: "exFAT"}, "an NTFS or ReFS disk"},
		{"OneDrive", windowsFolder{real: `C:\Users\sam\OneDrive\dev`, system: "NTFS", cloud: "OneDrive"}, `belongs to OneDrive, which`},
		{"a cloud drive", windowsFolder{real: `G:\My Drive`, system: "FAT32", cloud: "Google Drive"}, "belongs to Google Drive"},
		{"a whole drive", windowsFolder{real: `D:\`, system: "NTFS"}, "whole drive"},
		{"the profile", windowsFolder{real: `c:\users\SAM`, system: "NTFS"}, `for example C:\Users\sam\dev`},
		{"above the profile", windowsFolder{real: `C:\Users`, system: "NTFS"}, "whole user profile"},
	} {
		c.f.profile = profile
		if c.f.path == "" {
			c.f.path = c.f.real
		}
		got := windowsRefusal(c.f)
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestWindowsWarnings(t *testing.T) {
	guarded := []string{`C:\Users\sam\Documents`, `C:\Users\sam\Pictures`}
	at := func(real string) windowsFolder {
		return windowsFolder{path: real, real: real, profile: `C:\Users\sam`}
	}
	if got := windowsWarnings(at(`C:\Users\sam\dev`), guarded, `C:\Users\sam\dev\`+strings.Repeat("a", 242)); got != nil {
		t.Errorf("259 characters in an ordinary folder: %+v", got)
	}
	got := windowsWarnings(at(`C:\Users\Sam\documents\dev`), guarded, `C:\Users\sam\dev\`+strings.Repeat("a", 243))
	if len(got) != 2 || !strings.Contains(got[0].Message, "controlled folder access") || !strings.Contains(got[1].Message, "has 260 characters") ||
		!strings.Contains(got[1].Fix, "LongPathsEnabled") {
		t.Errorf("%+v", got)
	}
	if got := windowsWarnings(at(`C:\Users\sam\Documents2`), guarded, strings.Repeat("字", 200)); got != nil {
		t.Errorf("200 characters: %+v", got)
	}
	in := DoctorInput{SpaceWarn: got, Secrets: fakes.NewSecrets()}
	if c := checksByID(Doctor(context.Background(), in))["space_fs"]; c.OK || c.Severity != "warn" || c.Fix == nil {
		t.Errorf("doctor: %+v", c)
	}
}

// The syncer names a space's longest path when it can.
func TestDoctorAsksForTheLongestPath(t *testing.T) {
	d := &Daemon{Node: &node.Node{Syncer: fakes.NewSyncer()}}
	if d.longestPath(context.Background()) != nil {
		t.Error("a syncer that cannot say")
	}
	d.Node.Syncer = longSyncer{fakes.NewSyncer()}
	if got := d.longestPath(context.Background())("spc_a"); got != "long path of spc_a" {
		t.Errorf("%q", got)
	}
}

type longSyncer struct{ *fakes.Syncer }

func (longSyncer) LongestPath(_ context.Context, ns string) string { return "long path of " + ns }
