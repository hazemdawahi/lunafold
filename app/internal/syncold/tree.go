package sync

import (
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

// same reports whether the folder id is the one that was recorded as was in the file record (state.md §9). Every record of a
// folder is compared here and nowhere else.
func (id treeID) same(was treeID, record string) bool {
	if was.Volume == "" {
		id.Volume = "" // the record says none, so the file system id has to be the recorded one
		// or the record came back with the folder's disk, whatever number that has now.
		if id.Birth != 0 && diskOf(record) == id.Fsid {
			was.Fsid = id.Fsid
		}
	}
	return id.lasting() == was.lasting()
}

// lasting is id without its file system id when the volume has an id of its own: the first one can be the number of the disk,
// which is another one after a restart. It stays when there is no birth time, since an inode number alone is given again.
func (id treeID) lasting() treeID {
	if id.Volume != "" && id.Birth != 0 {
		id.Fsid = ""
	}
	return id
}

// older reports whether the folder went back to an older state (D-712): a drive that was pulled forgets what it had only in memory,
// and an older copy of a whole disk has that disk's id. Whatever somebody does at a path gives a later time to the entry or to the
// folder it lies in. What has none is from before its record: nobody deleted, replaced or changed it. A record without a time (from
// before D-712, or of a path that is not here) says nothing.
func (e *engine) older() bool {
	for p, r := range e.recs {
		was := r.Local
		st, err := statBelow(e.fs.fd, e.localPath(p))
		if err == nil && unchanged(st, was) && st.exec() == was.exec() {
			if was.CtimeNs == 0 && st.CtimeNs != 0 { // from before D-712
				r.Local.CtimeNs, r.Local.Mounted, e.dirtyRecs[p] = st.CtimeNs, underAny(p, e.mounts), true
			}
			continue // nothing is lost. APFS writes the time of a rename seconds after the rename: a power cut leaves the one before
		}
		if e.away(p, was) {
			continue
		}
		if st.Kind == kindFile && st.CtimeNs == was.CtimeNs && st.Size < was.Size && !e.knownElsewhere(st) {
			return true // the disk has the name of a new file and not all of its text yet
		}
		for q, last := p, was.CtimeNs-1; err == nil && st.CtimeNs <= last; st, err = e.lstatPath(q) {
			if at := e.recs[q]; q == "" || at != nil && st.Kind != kindNone && st.Ino == at.Local.Ino && r.Version >= at.From {
				return true
			}
			// It is gone, or another one is there than p was recorded in: the folder above has the time when that was done. The recorded
			// one is too early for that as well: a rename gives the file and its folder one time, and the clock of a disk goes in steps
			// of up to 2 s.
			q, last = parentOf(q), was.CtimeNs
		}
	}
	return false
}

// knownElsewhere reports whether st is a file that is known at some path as it is, or was until lately, so it has all of its text: it
// was moved. Its time can be that of the file which was there before, since many files get the same one when they are written at once.
func (e *engine) knownElsewhere(st localStat) bool {
	for _, r := range e.recs {
		if st.sameFile(r.Local) {
			return true
		}
	}
	for _, f := range e.former {
		if f.record != nil && st.sameFile(f.record.Local) {
			return true
		}
	}
	return false
}

// away reports whether p, recorded as was, is out of sight and not deleted: the drive or volume it is on was mounted inside the
// workspace and is not, or one is mounted over it now. A record from before D-712 does not say where it was.
func (e *engine) away(p string, was localStat) bool {
	return was.CtimeNs != 0 && was.Mounted != underAny(p, e.mounts)
}

// Lost reports the same of one file that is gone from d and that the disk last changed at ctime (Ctime): nothing was done in the
// folder it lay in since, so the disk forgot the file and nobody deleted it. A ctime of 0 says nothing.
func (d *ConfinedDir) Lost(rel string, ctime int64) bool { return d.l.lost(rel, ctime) }

func (l *localFS) lost(rel string, ctime int64) bool {
	for rel != "" && ctime != 0 {
		rel = parentOf(rel)
		if st, err := l.lstat(rel); err != nil || st.Kind != kindNone {
			return err == nil && st.CtimeNs <= ctime
		}
	}
	return false
}

// Ctime is when the disk last changed the entry that ConfinedDir.Lstat described.
func Ctime(info fs.FileInfo) int64 {
	i, _ := info.(confinedInfo)
	return i.st.CtimeNs
}

// lookMounts lists what is mounted inside the workspace now, and the space paths of it.
func (e *engine) lookMounts() (mounted []volume, at []string) {
	mounted = e.volumes(e.fs.root)
	for _, v := range mounted {
		at = append(at, nfc(v.dir))
	}
	return mounted, at
}

// shifted reports whether the root is another folder, or a drive in it went or came, since the round looked at both. What a scan did
// not find then says nothing (state.md §9).
func (e *engine) shifted() bool {
	_, at := e.lookMounts()
	return e.fs.stale() || !slices.Equal(at, e.mounts)
}

// String is the identity in one word, with the volume's own id as a second one. A version from before D-710 writes and compares
// the first.
func (id treeID) String() string {
	return strings.TrimSpace(fmt.Sprintf("%s:%d:%d %s", id.Fsid, id.Ino, id.Birth, id.Volume))
}

// SameTree is same for two names that Identity gave: now, and was in the file record.
func SameTree(was, now, record string) bool {
	id := parseTree(now)
	return id.Ino != 0 && id.same(parseTree(was), record)
}

func parseTree(s string) (id treeID) {
	s, id.Volume, _ = strings.Cut(s, " ")
	f := strings.Split(s, ":")
	if n := len(f) - 2; n > 0 {
		id.Fsid = strings.Join(f[:n], ":")
		id.Ino, _ = strconv.ParseUint(f[n], 10, 64)
		id.Birth, _ = strconv.ParseInt(f[n+1], 10, 64)
	}
	return id
}
