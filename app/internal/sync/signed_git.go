package sync

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Git's own files under signed changes (state.md §18.11). They come and go like every other file; here is what is special: what git's
// code asks the hub is believed only when it checks out, and the commits that a change here would hide without its writer having seen
// them stay on refs of their own, since kept/files has the file of a ref and never the objects behind it.

// signerOn is en with the machine that signed it as its writer, and with that one's name on the list. What the hub says of both is not
// signed. While a lost machine counts here, what this computer only stands for (signLost) has that one as its writer: it is no work of its own.
func (e *engine) signerOn(en *contract.Entry, by contract.Machine) *contract.Entry {
	c := *en
	if m, lost := e.lostOne(en.DeviceID); lost && by.ID == e.book.Me() {
		by = m.Machine
	}
	c.DeviceID, c.DeviceName = by.ID, by.Name
	return &c
}

// hubNow is what the hub has at p now, as far as it counts: an entry that checks out and is not older than what this device knows there.
// known is false when nothing there counts: then nil is no delete, and nobody may take it for one. Without a Book it is indexEntry.
func (e *engine) hubNow(ctx context.Context, p string) (en *contract.Entry, known bool, err error) {
	if !e.signs() {
		en, err = e.indexEntry(ctx, p)
		return en, true, err
	}
	en, gone, err := e.indexNow(ctx, p)
	if err != nil {
		return nil, false, err
	}
	return e.counts(p, en, gone)
}

// counts is hubNow for what the hub says of p: the entry en, or the delete gone.
func (e *engine) counts(p string, en *contract.Entry, gone *contract.SignedGone) (*contract.Entry, bool, error) {
	if !e.signs() || en == nil && gone == nil {
		return en, !e.signs(), nil
	}
	in := incoming{Path: p, Entry: en}
	if en != nil {
		in.Signed = en.Signed
	} else {
		in.Signed = &gone.Signed
	}
	k, err := e.stamps.at(p)
	if err != nil {
		return nil, false, err
	}
	c := e.checkIn(in)
	if c.Why != "" || c.K.Stamp < k.Stamp {
		return nil, false, nil
	}
	if en != nil {
		en = e.signerOn(en, c.By)
	}
	return en, true, nil
}

// isObject reports a file of git's objects, those of a submodule too: its name says what is in it. So nobody keeps K of one or a delete.
func isObject(p string) bool {
	_, f := objectFile(p)
	return f != ""
}

// packedHere is the content id that the file of the ref at p would have, when git here has it in packed-refs alone: its file is gone,
// and the ref is not.
func (e *engine) packedHere(p string) (contentID string, ok bool) {
	g, inner := e.repoPath(p)
	if !strings.HasPrefix(inner, "refs/") {
		return "", false
	}
	f, err := e.packedRefs(g)
	id := f.refs[inner]
	if err != nil || id == "" {
		return "", false
	}
	_, contentID = refFile(id)
	return contentID, true
}

// refGoesAgain gives the ref at p its file back when git has it in packed-refs alone: the hub shows an older commit in a file of that
// name, and that one would hide the packed one on every machine that comes new. Only a file can go up on top of it.
func (e *engine) refGoesAgain(p string) {
	if _, packed := e.packedHere(p); !packed {
		return
	}
	g, inner := e.repoPath(p)
	f, err := e.packedRefs(g)
	if err == nil {
		err = e.giveFile(g, inner, f, nil)
	}
	if err != nil {
		e.log.Warn("giving a packed ref its file back", "path", p, "err", err)
	}
}

// listName is the name of the machine id on the list; one that left it has goneName.
func (e *engine) listName(id string) string {
	list := e.book.List()
	if i := slices.IndexFunc(list.Machines, func(m contract.Machine) bool { return m.ID == id }); i >= 0 {
		return list.Machines[i].Name
	}
	return goneName
}

// mayHide reports whether the change j may hide a commit whose writer and that of j did not see each other's, or cannot show it: its
// objects did not come (state.md §18.5).
func (e *engine) mayHide(j *dlJob) bool {
	if !e.signs() || !inGit(j.it.path) || isObject(j.it.path) {
		return false
	}
	g, inner := e.repoPath(j.it.path)
	return j.it.keep || j.it.both && j.it.was.is() || strings.HasPrefix(inner, "refs/") && !e.gitHasObjects(g, namedObjects(inner, j.data))
}

// keepShown keeps the commits that the file at the path of it names here, and that this device and the hub had both, on refs of their own
// before the change takes its place: its writer did not see them, or it is a server. One that has another name needs none. data is what comes, nil for a delete. What this device alone has is
// kept in the way of every day (keepOwn, unpack). Every machine gives them the same names.
func (e *engine) keepShown(ctx context.Context, it applyItem, data []byte) error {
	g, inner := e.repoPath(it.path)
	k := it.was
	if !k.is() {
		var err error
		if k, err = e.stamps.at(it.path); err != nil {
			return err
		}
	}
	switch {
	case inner == "packed-refs":
		f, err := e.packedRefs(g)
		if err != nil {
			return err
		}
		stored := parsePackedRefs(data)
		for ref, id := range f.refs {
			if stored[ref] == id || remoteRef(ref) || !e.synced(g, ref, id) {
				continue
			}
			if st, err := e.lstatPath(joinPath(g, ref)); err != nil {
				return err
			} else if st.Kind != kindNone {
				continue // its file counts
			}
			if !it.both && e.stillNamed(g, inner, id, data) {
				continue
			}
			if err := e.keepUnseen(it.both, g, ref, id, k); err != nil {
				return err
			}
		}
		return nil
	case inner == stashLog:
		here, err := e.fs.readFile(e.localPath(it.path), maxRefBytes)
		if err != nil {
			return err
		}
		var come bytes.Buffer
		if it.entry != nil {
			if err := e.writeChunks(ctx, &come, it.entry.Chunks); err != nil {
				return err
			}
		}
		return e.keepStashed(g, here, come.Bytes(), e.listName(k.By), time.UnixMilli(k.Stamp))
	case !keepsCommit(inner):
		return nil
	}
	here, err := e.fs.readFile(e.localPath(it.path), maxRefBytes)
	if isNotExist(err) {
		f, err := e.packedRefs(g)
		if id := f.refs[inner]; err == nil && id != "" {
			here = []byte(id)
		} else {
			return err
		}
	} else if err != nil {
		return err
	}
	id := strings.TrimSpace(string(here))
	if !isObjectID(id) || id == strings.TrimSpace(string(data)) || !it.both && e.stillNamed(g, inner, id, data) {
		return nil
	}
	return e.keepUnseen(it.both, g, inner, id, k)
}

// keepUnseen gives commit id, which the machine of k had at inner, a ref: a branch beside the first when two moved it (both), and after
// a step that nobody showed one in refs/lunafold/conflicts/, which git branch does not list.
func (e *engine) keepUnseen(both bool, g, inner, id string, k known) error {
	name, at := e.listName(k.By), time.UnixMilli(k.Stamp)
	if inner == stashRef && e.stashKept(g, id) {
		return nil // with its log
	}
	if both {
		return e.keepCommit(joinPath(g, inner), id, name, at)
	}
	ref := joinPath(g, keptRefs+"/"+refComponent(name)+"/"+at.UTC().Format("20060102T150405Z")+"/"+inner)
	if inner == stashRef { // as in keptRef
		ref += "-" + id[:keptDigits]
	}
	for _, p := range []string{ref, ref + "-" + id} {
		made, had, err := e.giveKept(p, id)
		if made {
			e.markDirty(p)
		}
		if made || had || err != nil {
			return err
		}
	}
	return nil
}

// unseen reports whether the delete of p, one of those that are being applied or wait, is of a machine that did not see what is here. A server's
// delete of what a computer wrote last counts as one (D-1460), but not that of a submodule or a linked worktree as a whole: there the owner is
// asked first (state.md §10.4), and his yes counts for all that the server had seen.
func (e *engine) unseen(p string) bool {
	hidden, goes := e.gitUnseen[p]
	if it, waits := e.deferred[p]; waits && it.op == contract.OpDelete && it.keep {
		hidden, goes = hidden || it.hidden, true
	}
	return goes && (hidden || e.goesWhole(p) == "")
}

// keepUnsigned puts the file name at p into kept/files before it goes with its repository: nobody signed a delete of it alone.
func (e *engine) keepUnsigned(p, name string) error {
	if !e.signs() {
		return nil
	}
	if repo, f := objectFile(p); f != "" {
		return e.keepObjects(repo)
	}
	place, err := e.keptFiles.put(e.fs, name)
	if err == nil && place != "" {
		e.noteReplaced(p)
	}
	return err
}

// keepObjects puts the objects of repo that are here and that no server wrote into one place in kept/files, before they go with a
// repository that a server deleted, or whose rest nobody signed a delete of: the refs are kept there, and say nothing without them. All
// of them go together, once.
func (e *engine) keepObjects(repo string) error {
	var paths, names []string
	for p, r := range e.recs {
		if in, _ := objectFile(p); repo != "" && in == repo && r.observed() && !r.OfServer && !e.gitKept[p] {
			paths, names = append(paths, p), append(names, e.localPath(p))
		}
	}
	if _, err := e.keptFiles.putAll(e.fs, names...); err != nil {
		return err
	}
	for _, p := range paths {
		e.gitKept[p] = true
	}
	return nil
}

// notesWait are the files of repo that name objects and that the hub has in a version which this device cannot check yet: they are of a
// newer program, or of a machine that is on no list here so far.
func (e *engine) notesWait(repo string) ([]string, error) {
	if !e.signs() {
		return nil, nil
	}
	notes, err := e.stamps.allNotes()
	var out []string
	for p, n := range notes {
		if (n.Reason == reasonFormat || n.Reason == reasonList || n.Reason == reasonUnknownWriter) && !n.Gone && e.namesObjects(repo, p) {
			out = append(out, p)
		}
	}
	return out, err
}

// gitVersion is the version of .git directory g at the hub, 0 when it was deleted there. It is the hub's word, and decides only what
// waits (state.md §18.11). When the hub shows nothing that counts, it is the one that this device knows.
func (e *engine) gitVersion(ctx context.Context, g string) (int64, error) {
	en, known, err := e.hubNow(ctx, g)
	if err != nil || en == nil && known {
		return 0, err
	}
	if r := e.recs[g]; en == nil && r != nil {
		return r.Version, nil
	} else if en == nil {
		return 0, nil
	}
	return en.Version, nil
}
